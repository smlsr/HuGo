package ingress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// InboundEmailStore persists tenant-scoped inbound_emails rows.
type InboundEmailStore interface {
	ports.InboundEmailRepo[storeroutines.InboundEmail]
}

// BotTarget identifies the tenant account and bot resolved from an inbound
// email recipient address.
type BotTarget struct {
	AccountID   string
	BotID       string
	BotName     string
	AccountSlug string
	MatchedAddr string
}

// BotAddressResolver maps one or more recipient email addresses on an inbound
// message to the target bot and tenant account.
type BotAddressResolver interface {
	ResolveBotAddress(ctx context.Context, recipients []string) (BotTarget, error)
}

// BotAddressResolverFunc adapts a function to BotAddressResolver.
type BotAddressResolverFunc func(ctx context.Context, recipients []string) (BotTarget, error)

// ResolveBotAddress calls f(ctx, recipients).
func (f BotAddressResolverFunc) ResolveBotAddress(ctx context.Context, recipients []string) (BotTarget, error) {
	if f == nil {
		return BotTarget{}, ports.ErrNotFound
	}
	return f(ctx, recipients)
}

// --- Inbound Email Handler ---

// ReceiveInboundEmail serves `POST /api/v1/inbound-email`.
//
// Processing pipeline:
//  1. Enforce the 1 MiB body limit before verification or storage.
//  2. Verify the provider signature through `ports.InboundMailVerifier` (401 on
//     bad/missing signature with zero blobs/rows stored; never logs email or
//     body content on auth refusal).
//  3. Map the recipient address (`mail.To`) to the target bot via
//     `BotAddressResolver` (404 when no bot address matches).
//  4. Derive a deterministic `event_id` from `Idempotency-Key`, `mail.MessageID`,
//     or raw body SHA-256 hash and deduplicate replays.
//  5. Store the raw email payload and every attachment as content-addressed
//     blobs under the target tenant, then persist the `inbound_emails` row.
//  6. Dispatch matching enabled `email`-triggered routines for the bot with the
//     email metadata, attachment blob SHAs, and `<untrusted_content>` wrapped
//     body (`taint.SourceEmail`, DOMAIN-FLOWS.md F2).
func (h *Handler) ReceiveInboundEmail(w http.ResponseWriter, r *http.Request, params gen.ReceiveInboundEmailParams) {
	ctx := r.Context()

	// Enforce 1 MiB body limit before signature verification or storage.
	body, tooLarge, err := h.readBoundedBody(r)
	if tooLarge {
		h.logOutcome(ctx, "", "", "", "email_payload_too_large")
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusRequestEntityTooLarge),
			Status:  http.StatusRequestEntityTooLarge,
			Code:    httpx.CodePayloadTooLarge,
			Detail:  fmt.Sprintf("inbound email payload exceeds maximum allowed size of %d bytes", h.maxBodyBytes),
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}
	if err != nil {
		h.logOutcome(ctx, "", "", "", "email_read_error")
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	if h.mailVerifier == nil || h.inboundEmails == nil || h.botAddresses == nil {
		h.logOutcome(ctx, "", "", "", "email_ingress_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, ports.ErrProviderUnavailable)
		return
	}

	verified, err := h.mailVerifier.Verify(ctx, ports.InboundMailRequest{
		Headers: r.Header.Clone(),
		Body:    body,
	})
	if err != nil {
		if errors.Is(err, ports.ErrBadSignature) {
			// Never log sender email, subject, body, or secret on auth refusal.
			h.rejectUnverified(w, ctx, "inbound-email", "", "", "email_bad_signature", "missing or invalid inbound email signature")
			return
		}
		h.logOutcome(ctx, "", "", "", "email_verify_invalid")
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusBadRequest),
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "malformed inbound email payload",
			TraceID: httpx.TraceIDFromContext(ctx),
		})
		return
	}

	target, err := h.botAddresses.ResolveBotAddress(ctx, verified.To)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logOutcome(ctx, "", "", "", "email_bot_not_found")
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, err)
			return
		}
		h.logOutcome(ctx, "", "", "", "email_bot_resolve_error")
		httpx.FromError(w, r, err)
		return
	}

	tenantCtx := ports.WithAccount(ctx, target.AccountID)

	providerTS := extractProviderTimestamp(r, verified.ReceivedAt)
	eventID, problem := deriveEmailEventID(r, params.IdempotencyKey, verified.MessageID, body, providerTS)
	if problem != nil {
		problem.TraceID = httpx.TraceIDFromContext(ctx)
		httpx.WriteProblem(w, *problem)
		return
	}

	// Serialize concurrent duplicate deliveries for the same (account, bot, event_id).
	msgDedupeKey := "email:" + target.BotID + ":" + eventID
	unlock := h.lockDelivery(target.AccountID + "|" + msgDedupeKey)
	defer unlock()

	// Always pass actual ingestion wall-clock time as ScheduledAt so delayed
	// inbound emails carrying older provider timestamps are never dropped as
	// skipped_late by cloud.Dispatcher.
	now := h.clock.Now().UTC()

	matches, err := h.findMatchingEmailTriggers(tenantCtx, target.BotID, verified)
	if err != nil {
		h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_trigger_lookup_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	emailID := deterministicInboundEmailID(target.AccountID, target.BotID, eventID)

	// When no routine matches this email, deduplicate at the message level so
	// repeated deliveries do not create duplicate receipts.
	if len(matches) == 0 {
		claimStatus, existingReceipt, claimErr := h.claimDelivery(tenantCtx, target.BotID, msgDedupeKey, now)
		if claimErr != nil {
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_dedupe_error")
			httpx.FromError(w, r.WithContext(tenantCtx), claimErr)
			return
		}
		if claimStatus == deliveryClaimDuplicate {
			if existingReceipt.ID == "" {
				existingReceipt.ID = emailID
			}
			if existingReceipt.EventID == "" {
				existingReceipt.EventID = eventID
			}
			if existingReceipt.CreatedAt.IsZero() {
				existingReceipt.CreatedAt = now
			}
			if existingReceipt.BlobSHA == "" {
				sum := sha256.Sum256(body)
				existingReceipt.BlobSHA = hex.EncodeToString(sum[:])
			}
			if len(existingReceipt.AttachmentSHAs) == 0 && len(verified.Attachments) > 0 {
				attSHAs := make([]string, 0, len(verified.Attachments))
				for _, att := range verified.Attachments {
					s := sha256.Sum256(att.Content)
					attSHAs = append(attSHAs, hex.EncodeToString(s[:]))
				}
				existingReceipt.AttachmentSHAs = attSHAs
			}
			dispatched := false
			duplicate := true
			status := "duplicate"
			createdAt := existingReceipt.CreatedAt.UTC()
			resp := gen.WebhookEndpoint{
				Id:             strPtrNonEmpty(existingReceipt.ID),
				BotId:          strPtr(target.BotID),
				EventId:        strPtr(existingReceipt.EventID),
				BlobSha:        strPtrNonEmpty(existingReceipt.BlobSHA),
				AttachmentShas: slicePtr(existingReceipt.AttachmentSHAs),
				Dispatched:     &dispatched,
				Duplicate:      &duplicate,
				Status:         strPtr(status),
				CreatedAt:      &createdAt,
			}
			stampResponseHeaders(w)
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_duplicate")
			_ = httpx.WriteJSON(w, http.StatusOK, resp)
			return
		}

		completed := false
		defer func() {
			if !completed {
				h.releaseDelivery(tenantCtx, target.BotID, msgDedupeKey)
			}
		}()

		rawCT := normalizeMediaType(r.Header.Get("Content-Type"), "application/json")
		bodyBlob, err := h.storeBlob(tenantCtx, target.AccountID, body, rawCT)
		if err != nil {
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_blob_error")
			httpx.FromError(w, r.WithContext(tenantCtx), err)
			return
		}
		attachmentSHAs := make([]string, 0, len(verified.Attachments))
		for _, att := range verified.Attachments {
			attCT := normalizeMediaType(att.ContentType, "application/octet-stream")
			attBlob, attErr := h.storeBlob(tenantCtx, target.AccountID, att.Content, attCT)
			if attErr != nil {
				h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_attachment_blob_error")
				httpx.FromError(w, r.WithContext(tenantCtx), attErr)
				return
			}
			attachmentSHAs = append(attachmentSHAs, attBlob.SHA256)
		}
		if err := h.ensureInboundEmailRow(tenantCtx, emailID, target, verified, bodyBlob.SHA256, now); err != nil {
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_store_error")
			httpx.FromError(w, r.WithContext(tenantCtx), err)
			return
		}

		completed = true
		receipt := deliveryReceipt{
			ID:             emailID,
			BotID:          target.BotID,
			EventID:        eventID,
			BlobSHA:        bodyBlob.SHA256,
			AttachmentSHAs: attachmentSHAs,
			CreatedAt:      now,
		}
		h.completeDelivery(tenantCtx, target.BotID, msgDedupeKey, receipt)

		dispatched := false
		duplicate := false
		status := "accepted"
		resp := gen.WebhookEndpoint{
			Id:             strPtr(emailID),
			BotId:          strPtr(target.BotID),
			EventId:        strPtr(eventID),
			BlobSha:        strPtr(bodyBlob.SHA256),
			AttachmentShas: slicePtr(attachmentSHAs),
			Dispatched:     &dispatched,
			Duplicate:      &duplicate,
			Status:         strPtr(status),
			CreatedAt:      &now,
		}
		stampResponseHeaders(w)
		h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_accepted")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	// Store raw email payload as a content-addressed blob.
	rawCT := normalizeMediaType(r.Header.Get("Content-Type"), "application/json")
	bodyBlob, err := h.storeBlob(tenantCtx, target.AccountID, body, rawCT)
	if err != nil {
		h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_blob_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	// Store every attachment as its own content-addressed blob.
	attachmentSHAs := make([]string, 0, len(verified.Attachments))
	for _, att := range verified.Attachments {
		attCT := normalizeMediaType(att.ContentType, "application/octet-stream")
		attBlob, attErr := h.storeBlob(tenantCtx, target.AccountID, att.Content, attCT)
		if attErr != nil {
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_attachment_blob_error")
			httpx.FromError(w, r.WithContext(tenantCtx), attErr)
			return
		}
		attachmentSHAs = append(attachmentSHAs, attBlob.SHA256)
	}

	if err := h.ensureInboundEmailRow(tenantCtx, emailID, target, verified, bodyBlob.SHA256, now); err != nil {
		h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_store_error")
		httpx.FromError(w, r.WithContext(tenantCtx), err)
		return
	}

	fromAddr := strings.TrimSpace(verified.From)
	if fromAddr == "" {
		fromAddr = "unknown@invalid"
	}

	inlineText := buildInboundEmailInlineText(verified)
	wrapped, truncated := WrapUntrustedContent(taint.SourceEmail, []byte(inlineText), defaultMaxInlineBodyBytes)
	toSummary := target.MatchedAddr
	if toSummary == "" && len(verified.To) > 0 {
		toSummary = verified.To[0]
	}

	payloadDoc := UntrustedIngressPayload{
		Kind:              "email",
		Source:            taint.SourceEmail,
		Untrusted:         true,
		TaintRequired:     true,
		EventID:           eventID,
		BlobSHA:           bodyBlob.SHA256,
		ContentType:       rawCT,
		InboundEmailID:    emailID,
		From:              fromAddr,
		To:                toSummary,
		Subject:           verified.Subject,
		ProviderTimestamp: providerTS,
		AttachmentSHAs:    attachmentSHAs,
		WrappedContent:    wrapped,
		Truncated:         truncated,
	}
	payloadBytes, err := json.Marshal(payloadDoc)
	if err != nil {
		h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_marshal_error")
		httpx.ErrorContext(w, tenantCtx, http.StatusInternalServerError, httpx.CodeInternal, err)
		return
	}

	var (
		fireIDs           []string
		primaryRoutineID  string
		primaryFireID     string
		anyClaimed        bool
		anyDispatched     bool
		anyDuplicate      bool
		firstActiveStatus fire.RunStatus
		firstCreatedAt    time.Time
	)

	// Deduplicate inbound email deliveries per (routine.ID, trigger.ID, msgDedupeKey)
	// so that if Routine 1 succeeds and Routine 2 fails transiently, Routine 1 stays
	// completed while Routine 2's claim is released and executes cleanly on retry.
	for _, m := range matches {
		routineDedupeKey := msgDedupeKey + ":r:" + m.routine.ID + ":" + m.trigger.ID
		claimStatus, existingRoutineRec, claimErr := h.claimDelivery(tenantCtx, m.routine.ID, routineDedupeKey, now)
		if claimErr != nil {
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_dedupe_error")
			httpx.FromError(w, r.WithContext(tenantCtx), claimErr)
			return
		}
		if claimStatus == deliveryClaimDuplicate {
			dupCreatedAt := existingRoutineRec.CreatedAt.UTC()
			if dupCreatedAt.IsZero() {
				dupCreatedAt = now
			}
			dupFireID := existingRoutineRec.FireID
			if dupFireID == "" {
				dupFireID = fire.FireID(m.routine.ID, m.trigger.ID, dupCreatedAt, eventID)
			}
			if dupFireID != "" {
				fireIDs = append(fireIDs, dupFireID)
			}
			if primaryRoutineID == "" {
				primaryRoutineID = m.routine.ID
				primaryFireID = dupFireID
			}
			if firstCreatedAt.IsZero() {
				firstCreatedAt = dupCreatedAt
			}
			anyDuplicate = true
			continue
		}

		res, fireErr := h.dispatcher.Fire(tenantCtx, cloud.DispatchRequest{
			Routine:     toFireRoutine(m.routine),
			Trigger:     toFireTrigger(m.trigger),
			ScheduledAt: now,
			EventID:     eventID,
			Payload:     payloadBytes,
		})
		if fireErr != nil {
			if !res.Dispatched {
				h.releaseDelivery(tenantCtx, m.routine.ID, routineDedupeKey)
				h.logOutcome(tenantCtx, target.AccountID, target.BotID, "", "email_dispatch_error")
				httpx.FromError(w, r.WithContext(tenantCtx), fireErr)
				return
			}
			// commands.Enqueue already durably committed routine.fire for this
			// routine before a post-enqueue failure. Seal its dedupe receipt
			// without releasing so retries skip this routine as duplicate while
			// still allowing any remaining matched routines to execute.
			fireID := res.FireID
			if fireID == "" {
				fireID = fire.FireID(m.routine.ID, m.trigger.ID, now, eventID)
			}
			routineReceipt := deliveryReceipt{
				ID:             emailID,
				RoutineID:      m.routine.ID,
				BotID:          target.BotID,
				EventID:        eventID,
				FireID:         fireID,
				BlobSHA:        bodyBlob.SHA256,
				AttachmentSHAs: attachmentSHAs,
				CreatedAt:      now,
			}
			h.completeDelivery(tenantCtx, m.routine.ID, routineDedupeKey, routineReceipt)
			h.logOutcome(tenantCtx, target.AccountID, target.BotID, fireID, "email_post_dispatch_error")
			httpx.FromError(w, r.WithContext(tenantCtx), fireErr)
			return
		}

		routineReceipt := deliveryReceipt{
			ID:             emailID,
			RoutineID:      m.routine.ID,
			BotID:          target.BotID,
			EventID:        eventID,
			FireID:         res.FireID,
			BlobSHA:        bodyBlob.SHA256,
			AttachmentSHAs: attachmentSHAs,
			CreatedAt:      now,
		}
		h.completeDelivery(tenantCtx, m.routine.ID, routineDedupeKey, routineReceipt)

		if res.FireID != "" {
			fireIDs = append(fireIDs, res.FireID)
		}
		if primaryRoutineID == "" {
			primaryRoutineID = m.routine.ID
			primaryFireID = res.FireID
		}
		if firstCreatedAt.IsZero() {
			firstCreatedAt = now
		}
		if res.Claimed {
			anyClaimed = true
			if res.Dispatched {
				anyDispatched = true
			}
			if firstActiveStatus == "" {
				firstActiveStatus = res.Status
			}
		} else {
			anyDuplicate = true
		}
	}

	dispatched := anyClaimed
	duplicate := !anyClaimed && anyDuplicate
	status := "accepted"
	outcome := "email_accepted"
	switch {
	case anyClaimed:
		if firstActiveStatus != "" {
			status = string(firstActiveStatus)
		} else if anyDispatched {
			status = string(fire.StatusDispatched)
		} else {
			status = string(fire.StatusPending)
		}
		outcome = "email_dispatched"
	case duplicate:
		status = "duplicate"
		outcome = "email_duplicate"
	}

	respCreatedAt := now
	if duplicate && !firstCreatedAt.IsZero() {
		respCreatedAt = firstCreatedAt.UTC()
	}

	resp := gen.WebhookEndpoint{
		Id:             strPtr(emailID),
		RoutineId:      strPtrNonEmpty(primaryRoutineID),
		BotId:          strPtr(target.BotID),
		EventId:        strPtr(eventID),
		FireId:         strPtrNonEmpty(primaryFireID),
		FireIds:        slicePtrNonEmpty(fireIDs),
		BlobSha:        strPtr(bodyBlob.SHA256),
		AttachmentShas: slicePtr(attachmentSHAs),
		Dispatched:     &dispatched,
		Duplicate:      &duplicate,
		Status:         strPtr(status),
		CreatedAt:      &respCreatedAt,
	}

	stampResponseHeaders(w)
	h.logOutcome(tenantCtx, target.AccountID, target.BotID, primaryFireID, outcome)
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

const crockfordBase32Alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func deterministicInboundEmailID(accountID, botID, eventID string) string {
	sum := sha256.Sum256([]byte("hugo:inbound_email_id:v1|" + accountID + "|" + botID + "|" + eventID))
	var out [26]byte
	for i := range out {
		out[i] = crockfordBase32Alphabet[sum[i]&31]
	}
	return string(out[:])
}

func (h *Handler) ensureInboundEmailRow(ctx context.Context, emailID string, target BotTarget, verified ports.InboundMail, blobSHA string, now time.Time) error {
	if _, err := h.inboundEmails.Get(ctx, emailID); err == nil {
		return nil
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}

	receivedAt := now.UTC()
	if isValidJSONTimestamp(verified.ReceivedAt) {
		receivedAt = verified.ReceivedAt.UTC()
	}
	fromAddr := strings.TrimSpace(verified.From)
	if fromAddr == "" {
		fromAddr = "unknown@invalid"
	}
	var subjectPtr *string
	if subj := strings.TrimSpace(verified.Subject); subj != "" {
		subjectPtr = &subj
	}
	return h.inboundEmails.Put(ctx, storeroutines.InboundEmail{
		ID:         emailID,
		AccountID:  target.AccountID,
		BotID:      target.BotID,
		FromAddr:   fromAddr,
		Subject:    subjectPtr,
		BlobSHA:    blobSHA,
		ReceivedAt: receivedAt,
	})
}

type emailRoutineMatch struct {
	routine storeroutines.Routine
	trigger storeroutines.RoutineTrigger
}

type emailTriggerSpec struct {
	From            string `json:"from"`
	SubjectContains string `json:"subject_contains"`
}

func (h *Handler) findMatchingEmailTriggers(ctx context.Context, botID string, msg ports.InboundMail) ([]emailRoutineMatch, error) {
	var out []emailRoutineMatch
	var cursor string
	for {
		page, err := h.routines.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  100,
			Filter: map[string]string{
				"bot_id":  botID,
				"enabled": "true",
			},
		})
		if err != nil {
			return nil, err
		}
		for _, routine := range page.Items {
			if !routine.Enabled {
				continue
			}
			var tCursor string
			for {
				tPage, err := h.triggers.List(ctx, ports.ListOpts{
					Cursor: tCursor,
					Limit:  100,
					Filter: map[string]string{"routine_id": routine.ID},
				})
				if err != nil {
					return nil, err
				}
				for _, trig := range tPage.Items {
					if fire.TriggerKind(trig.Kind) != fire.TriggerEmail {
						continue
					}
					if emailTriggerMatches(trig.Spec, msg) {
						out = append(out, emailRoutineMatch{routine: routine, trigger: trig})
					}
				}
				if tPage.NextCursor == "" {
					break
				}
				tCursor = tPage.NextCursor
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return out, nil
}

func emailTriggerMatches(specRaw storeroutines.JSONB, msg ports.InboundMail) bool {
	trimmedSpec := bytes.TrimSpace(specRaw)
	if len(trimmedSpec) == 0 {
		return true
	}
	var spec emailTriggerSpec
	if err := json.Unmarshal(trimmedSpec, &spec); err != nil {
		// Fail closed on corrupt/unparseable trigger specifications.
		return false
	}
	if fromFilter := strings.ToLower(strings.TrimSpace(spec.From)); fromFilter != "" {
		_, senderDomain, senderFull, senderOK := parseStrictEmailAddress(msg.From)
		if !senderOK {
			return false
		}
		if strings.HasPrefix(fromFilter, "@") || !strings.Contains(fromFilter, "@") {
			wantDomain := strings.TrimSpace(strings.TrimPrefix(fromFilter, "@"))
			if !isValidEmailDomain(wantDomain) || senderDomain != wantDomain {
				return false
			}
		} else {
			_, _, filterFull, filterOK := parseStrictEmailAddress(fromFilter)
			if !filterOK || senderFull != filterFull {
				return false
			}
		}
	}
	if subjFilter := strings.ToLower(strings.TrimSpace(spec.SubjectContains)); subjFilter != "" {
		if !strings.Contains(strings.ToLower(msg.Subject), subjFilter) {
			return false
		}
	}
	return true
}

func parseStrictEmailAddress(raw string) (local, domain, full string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", "", false
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed == nil {
		return "", "", "", false
	}
	addr := strings.ToLower(strings.TrimSpace(parsed.Address))
	if addr == "" || strings.ContainsAny(addr, " \t\r\n<>") {
		return "", "", "", false
	}
	localPart, domainPart, hasAt := strings.Cut(addr, "@")
	if !hasAt || localPart == "" || !isValidEmailDomain(domainPart) {
		return "", "", "", false
	}
	return localPart, domainPart, localPart + "@" + domainPart, true
}

func isValidEmailDomain(domain string) bool {
	if domain == "" || len(domain) > 253 || strings.ContainsAny(domain, " \t\r\n@<>/?#,;\"'`\\") {
		return false
	}
	if strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
			if !isAlphaNum && c != '-' {
				return false
			}
		}
	}
	return true
}

func deriveEmailEventID(r *http.Request, paramIdemKey *gen.IdempotencyKey, messageID string, body []byte, providerTS *time.Time) (string, *httpx.Problem) {
	rawIdem := ""
	if r != nil {
		rawIdem = r.Header.Get(httpx.HeaderIdempotencyKey)
	}
	if rawIdem == "" && paramIdemKey != nil {
		rawIdem = *paramIdemKey
	}
	if strings.TrimSpace(rawIdem) != "" {
		if !isValidIdempotencyKey(rawIdem) {
			return "", &httpx.Problem{
				Type:    httpx.DefaultProblemType,
				Title:   http.StatusText(http.StatusBadRequest),
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			}
		}
		return strings.TrimSpace(rawIdem), nil
	}
	if mid := strings.TrimSpace(messageID); mid != "" {
		sanitized := strings.ReplaceAll(mid, "|", "_")
		if len(sanitized) <= 128 {
			return "msgid:" + sanitized, nil
		}
		sum := sha256.Sum256([]byte(mid))
		return "msgid-sha256:" + hex.EncodeToString(sum[:]), nil
	}
	sum := sha256.Sum256(body)
	if providerTS != nil && !providerTS.IsZero() {
		return "sha256:" + hex.EncodeToString(sum[:]) + ":ts:" + providerTS.UTC().Truncate(time.Minute).Format("20060102T1504Z"), nil
	}
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func buildInboundEmailInlineText(msg ports.InboundMail) string {
	var sb strings.Builder
	sb.WriteString("From: ")
	sb.WriteString(strings.TrimSpace(msg.From))
	sb.WriteByte('\n')
	if len(msg.To) > 0 {
		sb.WriteString("To: ")
		sb.WriteString(strings.Join(msg.To, ", "))
		sb.WriteByte('\n')
	}
	if subj := strings.TrimSpace(msg.Subject); subj != "" {
		sb.WriteString("Subject: ")
		sb.WriteString(subj)
		sb.WriteByte('\n')
	}
	sb.WriteByte('\n')
	if strings.TrimSpace(msg.TextBody) != "" {
		sb.WriteString(msg.TextBody)
	} else if strings.TrimSpace(msg.HTMLBody) != "" {
		sb.WriteString(msg.HTMLBody)
	}
	return sb.String()
}

func slicePtr(in []string) *[]string {
	if in == nil {
		empty := []string{}
		return &empty
	}
	cp := make([]string, len(in))
	copy(cp, in)
	return &cp
}

func slicePtrNonEmpty(in []string) *[]string {
	if len(in) == 0 {
		return nil
	}
	cp := make([]string, len(in))
	copy(cp, in)
	return &cp
}

// --- HMACInboundMailVerifier (ports.InboundMailVerifier adapter) ---

var _ ports.InboundMailVerifier = (*HMACInboundMailVerifier)(nil)

// HMACInboundMailVerifier is the concrete `ports.InboundMailVerifier` adapter
// (docs/spec/PORTS.md, CONFIG-KEYS.md `MAIL_INBOUND_SECRET`) verifying
// `X-Hugo-Signature: sha256=<hex>` over the raw request body using constant-time
// HMAC-SHA256 and decoding canonical inbound email JSON payloads.
type HMACInboundMailVerifier struct {
	secret          string
	signatureHeader string
}

// NewHMACInboundMailVerifier constructs an HMACInboundMailVerifier using secret.
// When secret is empty, Verify fails closed with ports.ErrBadSignature.
func NewHMACInboundMailVerifier(secret string) *HMACInboundMailVerifier {
	return &HMACInboundMailVerifier{
		secret:          strings.TrimSpace(secret),
		signatureHeader: HeaderSignature,
	}
}

// Verify authenticates req's HMAC signature and decodes the inbound email JSON
// payload into ports.InboundMail. Missing/invalid signatures return
// ports.ErrBadSignature.
func (v *HMACInboundMailVerifier) Verify(ctx context.Context, req ports.InboundMailRequest) (ports.InboundMail, error) {
	if err := ctx.Err(); err != nil {
		return ports.InboundMail{}, err
	}
	if v == nil || v.secret == "" {
		return ports.InboundMail{}, ports.ErrBadSignature
	}
	hdrName := v.signatureHeader
	if hdrName == "" {
		hdrName = HeaderSignature
	}
	sig := ""
	if req.Headers != nil {
		sig = req.Headers.Get(hdrName)
	}
	if !VerifySignature(v.secret, sig, req.Body) {
		return ports.InboundMail{}, ports.ErrBadSignature
	}
	return decodeInboundMailJSON(req.Body)
}

type rawInboundAttachment struct {
	Filename      string `json:"filename"`
	FilenameAlt   string `json:"Filename"`
	ContentType   string `json:"content_type"`
	ContentTypeA  string `json:"ContentType"`
	ContentBase64 string `json:"content_base64"`
	Content       []byte `json:"content"`
	ContentAlt    []byte `json:"Content"`
}

type rawInboundMailPayload struct {
	MessageID   string                 `json:"message_id"`
	From        string                 `json:"from"`
	To          json.RawMessage        `json:"to"`
	Subject     string                 `json:"subject"`
	TextBody    string                 `json:"text_body"`
	Text        string                 `json:"text"`
	HTMLBody    string                 `json:"html_body"`
	HTML        string                 `json:"html"`
	Headers     map[string]string      `json:"headers"`
	Attachments []rawInboundAttachment `json:"attachments"`
	ReceivedAt  *time.Time             `json:"received_at"`
}

func decodeInboundMailJSON(body []byte) (ports.InboundMail, error) {
	if len(body) == 0 {
		return ports.InboundMail{}, fmt.Errorf("%w: empty inbound mail body", ports.ErrInvalidInput)
	}
	var raw rawInboundMailPayload
	if err := json.Unmarshal(body, &raw); err != nil {
		return ports.InboundMail{}, fmt.Errorf("%w: decode inbound mail json: %v", ports.ErrInvalidInput, err)
	}

	var recipients []string
	if len(raw.To) > 0 && string(raw.To) != "null" {
		var list []string
		if err := json.Unmarshal(raw.To, &list); err == nil {
			for _, addr := range list {
				if trimmed := strings.TrimSpace(addr); trimmed != "" {
					recipients = append(recipients, trimmed)
				}
			}
		} else {
			var single string
			if err := json.Unmarshal(raw.To, &single); err == nil {
				for _, part := range strings.Split(single, ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						recipients = append(recipients, trimmed)
					}
				}
			}
		}
	}

	textBody := raw.TextBody
	if textBody == "" {
		textBody = raw.Text
	}
	htmlBody := raw.HTMLBody
	if htmlBody == "" {
		htmlBody = raw.HTML
	}

	attachments := make([]ports.MailAttachment, 0, len(raw.Attachments))
	for _, a := range raw.Attachments {
		fn := a.Filename
		if fn == "" {
			fn = a.FilenameAlt
		}
		ct := a.ContentType
		if ct == "" {
			ct = a.ContentTypeA
		}
		var data []byte
		switch {
		case len(a.Content) > 0:
			data = a.Content
		case len(a.ContentAlt) > 0:
			data = a.ContentAlt
		case a.ContentBase64 != "":
			decoded, err := base64.StdEncoding.DecodeString(a.ContentBase64)
			if err != nil {
				decoded, err = base64.RawStdEncoding.DecodeString(a.ContentBase64)
				if err != nil {
					return ports.InboundMail{}, fmt.Errorf("%w: invalid attachment base64", ports.ErrInvalidInput)
				}
			}
			data = decoded
		}
		attachments = append(attachments, ports.MailAttachment{
			Filename:    fn,
			ContentType: ct,
			Content:     data,
		})
	}

	out := ports.InboundMail{
		MessageID:   raw.MessageID,
		From:        raw.From,
		To:          recipients,
		Subject:     raw.Subject,
		TextBody:    textBody,
		HTMLBody:    htmlBody,
		Headers:     raw.Headers,
		Attachments: attachments,
	}
	if raw.ReceivedAt != nil {
		out.ReceivedAt = raw.ReceivedAt.UTC()
	}
	return out, nil
}

// --- Bot Address Resolution ---

// StaticBotAddressResolver resolves recipient email addresses from an explicit
// map of lowercase email addresses (or local parts) to BotTarget.
type StaticBotAddressResolver struct {
	ByAddress map[string]BotTarget
}

// ResolveBotAddress matches the first recognized recipient address in ByAddress.
func (r *StaticBotAddressResolver) ResolveBotAddress(_ context.Context, recipients []string) (BotTarget, error) {
	if r == nil || len(r.ByAddress) == 0 {
		return BotTarget{}, ports.ErrNotFound
	}
	for _, raw := range recipients {
		addr := strings.ToLower(extractEmailAddress(raw))
		if addr == "" {
			continue
		}
		if t, ok := r.ByAddress[addr]; ok {
			t.MatchedAddr = addr
			return t, nil
		}
		if local, _, ok := strings.Cut(addr, "@"); ok {
			if t, ok := r.ByAddress[local]; ok {
				t.MatchedAddr = addr
				return t, nil
			}
		}
	}
	return BotTarget{}, ports.ErrNotFound
}

// StoreBotAddressResolver resolves inbound bot email addresses against
// corestore.AccountRepo and storebots.BotRepo.
//
// Supported address formats (case-insensitive):
//   - `<bot_id>@<domain>` or `bot-<bot_id>@<domain>`
//   - `<bot_slug>+<account_slug>@<domain>` or `<bot_slug>.<account_slug>@<domain>`
//   - `<bot_slug>@<account_slug>.<domain>`
//   - `<bot_slug>@<domain>` (when unambiguous across active accounts)
type StoreBotAddressResolver struct {
	accounts *corestore.AccountRepo
	bots     *storebots.BotRepo
}

// NewStoreBotAddressResolver builds a store-backed BotAddressResolver.
func NewStoreBotAddressResolver(accounts *corestore.AccountRepo, bots *storebots.BotRepo) *StoreBotAddressResolver {
	return &StoreBotAddressResolver{
		accounts: accounts,
		bots:     bots,
	}
}

// ResolveBotAddress maps recipients to an active bot across accounts.
func (r *StoreBotAddressResolver) ResolveBotAddress(ctx context.Context, recipients []string) (BotTarget, error) {
	if r == nil || r.accounts == nil || r.bots == nil {
		return BotTarget{}, ports.ErrNotFound
	}

	parsed := make([]parsedRecipient, 0, len(recipients))
	for _, raw := range recipients {
		addr := strings.ToLower(extractEmailAddress(raw))
		local, domain, ok := strings.Cut(addr, "@")
		if !ok || local == "" {
			continue
		}
		parsed = append(parsed, parsedRecipient{
			addr:   addr,
			local:  local,
			domain: domain,
		})
	}
	if len(parsed) == 0 {
		return BotTarget{}, ports.ErrNotFound
	}

	var exactMatch *BotTarget
	var slugMatches []BotTarget

	var acctCursor string
	for {
		acctPage, err := r.accounts.List(ctx, ports.ListOpts{Cursor: acctCursor, Limit: 100})
		if err != nil {
			return BotTarget{}, err
		}
		for _, acct := range acctPage.Items {
			acctCtx := ports.WithAccount(ctx, acct.ID)
			acctSlug := strings.ToLower(strings.TrimSpace(acct.Slug))

			var botCursor string
			for {
				botPage, err := r.bots.List(acctCtx, ports.ListOpts{Cursor: botCursor, Limit: 100})
				if err != nil {
					return BotTarget{}, err
				}
				for _, bot := range botPage.Items {
					if bot.DeletedAt != nil {
						continue
					}
					botIDLower := strings.ToLower(strings.TrimSpace(bot.ID))
					botSlug := slugify(bot.Name)

					for _, p := range parsed {
						cand := BotTarget{
							AccountID:   acct.ID,
							BotID:       bot.ID,
							BotName:     bot.Name,
							AccountSlug: acct.Slug,
							MatchedAddr: p.addr,
						}
						// 1. Direct bot ID match (unambiguous).
						if p.local == botIDLower || p.local == "bot-"+botIDLower || p.local == "bot."+botIDLower {
							return cand, nil
						}
						// 2. Explicit bot_slug + account_slug match (unambiguous).
						if botSlug != "" && acctSlug != "" {
							if p.local == botSlug+"+"+acctSlug ||
								p.local == botSlug+"."+acctSlug ||
								(p.local == botSlug && strings.HasPrefix(p.domain, acctSlug+".")) {
								exactMatch = &cand
							}
						}
						// 3. Plain bot_slug match (accepted if unique across accounts).
						if botSlug != "" && p.local == botSlug {
							slugMatches = append(slugMatches, cand)
						}
					}
				}
				if botPage.NextCursor == "" {
					break
				}
				botCursor = botPage.NextCursor
			}
		}
		if acctPage.NextCursor == "" {
			break
		}
		acctCursor = acctPage.NextCursor
	}

	if exactMatch != nil {
		return *exactMatch, nil
	}
	if len(slugMatches) == 1 {
		return slugMatches[0], nil
	}
	return BotTarget{}, ports.ErrNotFound
}

type parsedRecipient struct {
	addr   string
	local  string
	domain string
}

func extractEmailAddress(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if addr, err := mail.ParseAddress(trimmed); err == nil && addr != nil && strings.TrimSpace(addr.Address) != "" {
		return strings.TrimSpace(addr.Address)
	}
	return strings.Trim(trimmed, "<> ")
}

func slugify(raw string) string {
	var sb strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
			prevDash = false
		} else if !prevDash && sb.Len() > 0 {
			sb.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(sb.String(), "-")
}
