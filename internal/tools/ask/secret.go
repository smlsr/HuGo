package ask

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MaxSecretNameLen bounds the symbolic keychain name accepted by request_secret.
	MaxSecretNameLen = 128
)

var requestSecretInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"description":{"description":"Optional plain-language explanation of why the secret is needed.","type":"string"},"expires_in_sec":{"description":"Optional card expiration duration in seconds.","minimum":1,"type":"integer"},"name":{"description":"Symbolic keychain name under which the secret will be stored (e.g. crm_password).","type":"string"},"prompt":{"description":"Optional plain-language prompt shown on the masked secret-entry card.","type":"string"},"site":{"description":"Optional site hostname associated with the secret.","type":"string"}},"required":["name"],"type":"object"}`)

// RequestSecretArgs defines the JSON input accepted by `request_secret`.
// It intentionally exposes no value field so the model can never pass a raw secret.
type RequestSecretArgs struct {
	Name         string `json:"name"`
	Prompt       string `json:"prompt,omitempty"`
	Description  string `json:"description,omitempty"`
	Site         string `json:"site,omitempty"`
	ExpiresInSec int    `json:"expires_in_sec,omitempty"`
}

// SecretCard describes a masked-entry secret card awaiting a person's input.
// SecretCard NEVER carries a secret value.
type SecretCard struct {
	ID             string    `json:"id"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id"`
	ConversationID string    `json:"conversation_id"`
	RunID          string    `json:"run_id"`
	CallID         string    `json:"call_id"`
	Kind           string    `json:"kind"`
	SecretName     string    `json:"secret_name"`
	KeychainRef    string    `json:"keychain_ref"`
	Prompt         string    `json:"prompt"`
	Site           string    `json:"site,omitempty"`
	Masked         bool      `json:"masked"`
	Status         string    `json:"status"`
	AnsweredBy     string    `json:"answered_by,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
}

// SecretAnswerInput carries a person's masked secret submission or cancellation.
// Value is written strictly to ports.Secrets ("keychain:<name>") and never enters
// the transcript, event log, checkpoints, or telemetry.
type SecretAnswerInput struct {
	CardID         string
	Value          string
	Cancelled      bool
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// String redacts Value so accidental formatting never exposes the secret.
func (in SecretAnswerInput) String() string {
	return fmt.Sprintf("SecretAnswerInput{CardID:%q, Cancelled:%t, AnsweredBy:%q, Value:%s}",
		in.CardID, in.Cancelled, in.AnsweredBy, telemetry.RedactedPlaceholder)
}

// LogValue redacts Value for slog structured logging.
func (in SecretAnswerInput) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("card_id", in.CardID),
		slog.Bool("cancelled", in.Cancelled),
		slog.String("value", telemetry.RedactedPlaceholder),
	)
}

// SecretAnswerResult summarizes the resolved secret card without ever carrying the secret value.
type SecretAnswerResult struct {
	Card        SecretCard
	SecretName  string
	KeychainRef string
	UserAnswer  park.UserAnswer
	Resume      *park.Result
}

// KeychainRef formats a validated symbolic secret name into its canonical
// ports.Secrets keychain reference ("keychain:<name>").
func KeychainRef(name string) string {
	return string(ports.SecretSchemeKeychain) + ":" + strings.TrimSpace(name)
}

// FormatStoredSecretResult returns the canonical non-secret tool result returned
// to the model when request_secret is answered ("stored: <name>").
func FormatStoredSecretResult(name string) string {
	return "stored: " + strings.TrimSpace(name)
}

// ValidateSecretName validates a symbolic secret name safe for keychain storage
// and model tool results.
func ValidateSecretName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: secret name is required", ports.ErrInvalidInput)
	}
	if len(name) > MaxSecretNameLen {
		return "", fmt.Errorf("%w: secret name exceeds %d characters", ports.ErrInvalidInput, MaxSecretNameLen)
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") {
		return "", fmt.Errorf("%w: invalid secret name path syntax", ports.ErrInvalidInput)
	}
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') || (first >= '0' && first <= '9') || first == '_') {
		return "", fmt.Errorf("%w: secret name must start with an alphanumeric character or underscore", ports.ErrInvalidInput)
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '_' || r == '-' || r == '.' || r == '/'
		if !ok {
			return "", fmt.Errorf("%w: secret name contains unsupported character", ports.ErrInvalidInput)
		}
	}
	if _, err := ports.ParseSecretRef(KeychainRef(name)); err != nil {
		return "", err
	}
	return name, nil
}

// RequestSecretHandler implements loop.ToolHandler for `request_secret`.
func (t *Toolset) RequestSecretHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.ask.request_secret",
		trace.WithAttributes(attribute.String("tool", ToolRequestSecret)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc.AccountID, tc.BotID, tc.RunID, ToolRequestSecret, "cancelled")
		return loop.ToolResult{Content: ResultCancelled, IsError: true, Summary: "request_secret cancelled"}, err
	}

	acct, err := resolveAccountID(ctx, tc.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		t.logOutcome(ctx, tc.AccountID, tc.BotID, tc.RunID, ToolRequestSecret, "invalid_account")
		return loop.ToolResult{Content: "invalid account context", IsError: true, Summary: "request_secret invalid account"}, err
	}

	var args RequestSecretArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSecret, "invalid_input")
		return loop.ToolResult{Content: "invalid request_secret arguments", IsError: true, Summary: "request_secret invalid arguments"}, err
	}

	card, waitReq, err := t.prepareSecretCard(acct, tc, args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSecret, "invalid_input")
		return loop.ToolResult{Content: err.Error(), IsError: true, Summary: "request_secret invalid arguments"}, err
	}

	t.mu.Lock()
	t.secretCards[cardKey{accountID: acct, id: card.ID}] = &secretRecord{card: card}
	t.mu.Unlock()

	span.SetStatus(codes.Ok, "parked")
	t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSecret, "parked")
	return loop.ToolResult{}, park.NewWaitUserError(waitReq)
}

func (t *Toolset) prepareSecretCard(acct string, tc loop.ToolContext, args RequestSecretArgs) (SecretCard, park.WaitUserRequest, error) {
	name, err := ValidateSecretName(args.Name)
	if err != nil {
		return SecretCard{}, park.WaitUserRequest{}, err
	}

	var site string
	if strings.TrimSpace(args.Site) != "" {
		site, err = normalizeSiteHost(args.Site)
		if err != nil {
			return SecretCard{}, park.WaitUserRequest{}, err
		}
	}

	promptRaw := strings.TrimSpace(args.Prompt)
	if promptRaw == "" {
		promptRaw = strings.TrimSpace(args.Description)
	}
	if promptRaw == "" {
		promptRaw = fmt.Sprintf("Enter secret %s", name)
	}
	if len(promptRaw) > MaxPromptBytes {
		return SecretCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: prompt exceeds %d bytes", ports.ErrInvalidInput, MaxPromptBytes)
	}

	now := t.nowUTC()
	expiresAt, expiresISO, err := resolveExpiry(now, args.ExpiresInSec)
	if err != nil {
		return SecretCard{}, park.WaitUserRequest{}, err
	}

	prompt := t.scrub(promptRaw)
	cardID := t.nextID("sec")
	ref := KeychainRef(name)

	card := SecretCard{
		ID:             cardID,
		AccountID:      acct,
		BotID:          strings.TrimSpace(tc.BotID),
		ConversationID: strings.TrimSpace(tc.ConversationID),
		RunID:          strings.TrimSpace(tc.RunID),
		CallID:         strings.TrimSpace(tc.Call.ID),
		Kind:           park.WaitKindSecret,
		SecretName:     name,
		KeychainRef:    ref,
		Prompt:         prompt,
		Site:           site,
		Masked:         true,
		Status:         CardStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
		ExpiresAt:      expiresAt,
	}

	waitReq := park.WaitUserRequest{
		WaitID:    cardID,
		Kind:      park.WaitKindSecret,
		Prompt:    prompt,
		Summary:   fmt.Sprintf("Request secret %s", name),
		Site:      site,
		ExpiresAt: expiresISO,
		Metadata: map[string]string{
			"secret_name":  name,
			"keychain_ref": ref,
			"masked":       "true",
		},
	}
	return card, waitReq, nil
}

// GetSecretCard returns metadata for a request_secret card scoped to the caller's tenant.
func (t *Toolset) GetSecretCard(ctx context.Context, cardID string) (SecretCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SecretCard{}, err
	}
	trimmed := strings.TrimSpace(cardID)
	if trimmed == "" {
		return SecretCard{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.secretCards[cardKey{accountID: acct, id: trimmed}]
	if !ok {
		return SecretCard{}, ports.ErrNotFound
	}
	return rec.card, nil
}

// ListPendingSecrets returns all pending request_secret cards for the caller's tenant
// (optionally filtered by botID), sorted deterministically by creation time then ID.
func (t *Toolset) ListPendingSecrets(ctx context.Context, botID string) ([]SecretCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botFilter := strings.TrimSpace(botID)

	t.mu.Lock()
	out := make([]SecretCard, 0)
	for k, rec := range t.secretCards {
		if k.accountID != acct || rec.card.Status != CardStatusPending {
			continue
		}
		if botFilter != "" && rec.card.BotID != botFilter {
			continue
		}
		out = append(out, rec.card)
	}
	t.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// AnswerSecret stores the person's secret value strictly in ports.Secrets under
// "keychain:<name>" and resumes the parked run with ONLY the symbolic result
// `stored: <name>` (or `cancelled` on cancel). The secret value never enters the
// model transcript, event log, SQLite checkpoint, or telemetry.
func (t *Toolset) AnswerSecret(ctx context.Context, in SecretAnswerInput) (SecretAnswerResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.ask.answer_secret",
		trace.WithAttributes(attribute.String("tool", ToolRequestSecret)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SecretAnswerResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		return SecretAnswerResult{}, err
	}
	if err := validateHumanAnswerSource(in.AnsweredBy, in.Origin, in.Untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		t.logOutcome(ctx, acct, "", "", ToolRequestSecret, "untrusted_rejected")
		return SecretAnswerResult{}, err
	}

	cardID := strings.TrimSpace(in.CardID)
	if cardID == "" {
		return SecretAnswerResult{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	actor := strings.TrimSpace(in.AnsweredBy)
	now := t.nowUTC()

	t.mu.Lock()
	key := cardKey{accountID: acct, id: cardID}
	rec, ok := t.secretCards[key]
	if !ok {
		t.mu.Unlock()
		return SecretAnswerResult{}, ports.ErrNotFound
	}
	if rec.inFlight {
		t.mu.Unlock()
		return SecretAnswerResult{}, ErrCardAlreadyResolved
	}
	if rec.card.Status != CardStatusPending {
		if idemKey != "" && rec.idempotencyKey == idemKey && rec.cachedAnswer != nil {
			res := SecretAnswerResult{
				Card:        rec.card,
				SecretName:  rec.card.SecretName,
				KeychainRef: rec.card.KeychainRef,
				UserAnswer:  cloneUserAnswer(*rec.cachedAnswer),
				Resume:      cloneParkResult(rec.cachedResume),
			}
			cachedErr := rec.cachedErr
			t.mu.Unlock()
			span.SetStatus(codes.Ok, "idempotent_replay")
			return res, cachedErr
		}
		t.mu.Unlock()
		return SecretAnswerResult{}, ErrCardAlreadyResolved
	}
	if !in.Cancelled && !rec.card.ExpiresAt.IsZero() && now.After(rec.card.ExpiresAt) {
		t.mu.Unlock()
		return SecretAnswerResult{}, ErrCardExpired
	}

	if !in.Cancelled {
		if t.secrets == nil {
			t.mu.Unlock()
			span.SetStatus(codes.Error, "secrets_unavailable")
			return SecretAnswerResult{}, ErrSecretsUnavailable
		}
		if in.Value == "" {
			t.mu.Unlock()
			span.SetStatus(codes.Error, "invalid_input")
			return SecretAnswerResult{}, fmt.Errorf("%w: secret value is required", ports.ErrInvalidInput)
		}
	}

	rec.inFlight = true
	cardSnap := rec.card
	resumer := t.resumer
	t.mu.Unlock()

	releaseInFlight := func() {
		t.mu.Lock()
		rec.inFlight = false
		t.mu.Unlock()
	}

	var (
		userAns        park.UserAnswer
		nextStatus     string
		runtimeSecrets []contextasm.NamedSecret
	)

	if in.Cancelled {
		nextStatus = CardStatusCancelled
		userAns = park.UserAnswer{
			AnswerID:   t.nextID("ans"),
			AnsweredBy: actor,
			AnsweredAt: now,
			Cancelled:  true,
			ToolOutput: &ports.ToolOutput{
				Content: ResultCancelled,
				IsError: false,
			},
		}
	} else {
		if putErr := t.secrets.Put(ctx, cardSnap.KeychainRef, in.Value); putErr != nil {
			releaseInFlight()
			safeErr := redactSecretFromError(putErr, cardSnap.SecretName, in.Value)
			span.RecordError(safeErr)
			span.SetStatus(codes.Error, "keychain_error")
			t.logOutcome(ctx, acct, cardSnap.BotID, cardSnap.RunID, ToolRequestSecret, "keychain_error")
			return SecretAnswerResult{}, fmt.Errorf("ask: store secret %q: %w", cardSnap.SecretName, safeErr)
		}
		nextStatus = CardStatusAnswered
		userAns = park.UserAnswer{
			AnswerID:      t.nextID("ans"),
			SecretRefName: cardSnap.SecretName,
			AnsweredBy:    actor,
			AnsweredAt:    now,
			ToolOutput: &ports.ToolOutput{
				Content: FormatStoredSecretResult(cardSnap.SecretName),
				IsError: false,
			},
		}
		runtimeSecrets = []contextasm.NamedSecret{
			{Name: cardSnap.SecretName, Value: in.Value},
		}
	}

	var (
		resumeRes *park.Result
		resumeErr error
	)
	if resumer != nil {
		resumeRes, resumeErr = resumer.Resume(ctx, park.ResumeRequest{
			RunID:          cardSnap.RunID,
			WaitID:         cardSnap.ID,
			AccountID:      acct,
			IdempotencyKey: idemKey,
			User:           &userAns,
			Secrets:        runtimeSecrets,
		})
		if resumeErr != nil && !in.Cancelled {
			resumeErr = redactSecretFromError(resumeErr, cardSnap.SecretName, in.Value)
		}
	}

	t.mu.Lock()
	rec.inFlight = false
	if resumeErr != nil && resumeRes == nil {
		t.mu.Unlock()
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_failed")
		t.logOutcome(ctx, acct, cardSnap.BotID, cardSnap.RunID, ToolRequestSecret, "resume_failed")
		return SecretAnswerResult{}, resumeErr
	}
	rec.card.Status = nextStatus
	rec.card.AnsweredBy = actor
	rec.card.UpdatedAt = now
	rec.idempotencyKey = idemKey
	ansCopy := cloneUserAnswer(userAns)
	rec.cachedAnswer = &ansCopy
	rec.cachedResume = cloneParkResult(resumeRes)
	rec.cachedErr = resumeErr
	finalCard := rec.card
	t.mu.Unlock()

	outcome := "stored"
	if in.Cancelled {
		outcome = "cancelled"
	}
	if resumeErr != nil {
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_error")
	} else {
		span.SetStatus(codes.Ok, outcome)
	}
	t.logOutcome(ctx, acct, finalCard.BotID, finalCard.RunID, ToolRequestSecret, outcome)

	return SecretAnswerResult{
		Card:        finalCard,
		SecretName:  finalCard.SecretName,
		KeychainRef: finalCard.KeychainRef,
		UserAnswer:  cloneUserAnswer(userAns),
		Resume:      cloneParkResult(resumeRes),
	}, resumeErr
}

// redactSecretFromError strips raw, URL-encoded, and base64-encoded forms of secretVal
// from err so an underlying store or driver error can never leak secret material.
func redactSecretFromError(err error, secretName, secretVal string) error {
	if err == nil || secretVal == "" {
		return err
	}
	msg := err.Error()
	repl := "[secret:" + secretName + "]"
	variants := []string{
		secretVal,
		url.QueryEscape(secretVal),
		url.PathEscape(secretVal),
		base64.StdEncoding.EncodeToString([]byte(secretVal)),
		base64.RawStdEncoding.EncodeToString([]byte(secretVal)),
		base64.URLEncoding.EncodeToString([]byte(secretVal)),
		base64.RawURLEncoding.EncodeToString([]byte(secretVal)),
	}
	changed := false
	for _, v := range variants {
		if v == "" {
			continue
		}
		if strings.Contains(msg, v) {
			msg = strings.ReplaceAll(msg, v, repl)
			changed = true
		}
	}
	if !changed {
		return err
	}
	return fmt.Errorf("%s", telemetry.ScrubString(msg, false))
}
