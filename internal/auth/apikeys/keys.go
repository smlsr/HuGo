// Package apikeys implements scoped account API keys (`hugo_sk_…`) for HUGO
// (docs/spec/AUTH-TENANCY.md, ticket AUTH-APIKEYS).
//
// Keys are generated with cryptographically secure randomness, returned in
// plaintext exactly once on creation, and persisted solely as lowercase hex
// SHA-256 hashes in the tenant-scoped `api_keys` table. Every requested scope
// is validated against the canonical Casbin policy matrix
// (`config/casbin/policy.csv`) and capped by the creator's effective Casbin
// permissions through `internal/authz/enforcer`. Granted scopes are stored as
// Casbin `p, key:<id>, acct:<account_id>, <obj>, <act>, allow` rows so every
// downstream request authenticated by an API key passes the exact same Casbin
// enforcer as user sessions.
package apikeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// KeyPrefix is the canonical prefix for every account API key secret.
	KeyPrefix = "hugo_sk_"

	// KeySubjectPrefix prefixes API key identifiers in Casbin subjects
	// (`key:<id>`).
	KeySubjectPrefix = "key:"

	// AuthMethodAPIKey identifies API-key-authenticated principals.
	AuthMethodAPIKey = "api_key"

	// MaxKeyNameLength bounds human-readable API key names.
	MaxKeyNameLength = 120

	// DefaultKeyBytes is the number of cryptographic random bytes encoded after
	// KeyPrefix (32 bytes = 256 bits of entropy).
	DefaultKeyBytes = 32

	// LogEvent is the structured log event name for AUTH-APIKEYS.
	LogEvent = "auth.auth_apikeys"
)

// Repository defines the persistence contract required by Service and
// BearerAuthenticator. `*corestore.APIKeyRepo` satisfies this interface.
type Repository interface {
	ports.APIKeyRepo[corestore.APIKey]
	GetByKeyHash(ctx context.Context, keyHash string) (corestore.APIKey, error)
	TouchLastUsed(ctx context.Context, id string, at time.Time) error
}

// MutationAuditEvent captures a tamper-evident audit entry for API key create
// and revoke operations without ever carrying secrets, hashes, or emails.
type MutationAuditEvent struct {
	At        time.Time
	AccountID string
	Actor     string
	Action    string
	KeyID     string
	Outcome   string
}

// MutationAuditor persists non-refusal API key lifecycle audit events.
type MutationAuditor interface {
	RecordAPIKeyMutation(ctx context.Context, ev MutationAuditEvent) error
}

// AuditChainMutationAuditor persists MutationAuditEvent rows onto the
// hash-chained `audit_events` table via `*approvals.AuditChain`.
type AuditChainMutationAuditor struct {
	chain *approvals.AuditChain
}

// NewAuditChainMutationAuditor constructs a MutationAuditor backed by chain.
func NewAuditChainMutationAuditor(chain *approvals.AuditChain) *AuditChainMutationAuditor {
	return &AuditChainMutationAuditor{chain: chain}
}

// RecordAPIKeyMutation appends a hash-chained audit row for an API key create
// or revoke lifecycle event. No key material, hash, or caller email is stored.
func (a *AuditChainMutationAuditor) RecordAPIKeyMutation(ctx context.Context, ev MutationAuditEvent) error {
	if a == nil || a.chain == nil {
		return nil
	}
	acctID := strings.TrimSpace(ev.AccountID)
	if acctID == "" {
		return nil
	}
	actor := sanitizeActor(ev.Actor)
	kind := string(ports.ActionKindCredentialChange)
	target := "api_key"
	if id := strings.TrimSpace(ev.KeyID); id != "" {
		target = "api_key:" + id
	}
	outcome := strings.TrimSpace(ev.Outcome)
	if outcome == "" {
		outcome = "allow"
	}
	acctCtx := ports.WithAccount(ctx, acctID)
	_, err := a.chain.Append(acctCtx, approvals.AuditEvent{
		AccountID: acctID,
		At:        ev.At,
		Actor:     actor,
		Action:    strings.TrimSpace(ev.Action),
		Kind:      &kind,
		Target:    &target,
		Outcome:   outcome,
	})
	return err
}

// Scope represents one parsed Casbin `(obj, act)` capability scope requested
// for an API key.
type Scope struct {
	Obj string
	Act string
	Raw string
}

// Canonical returns the canonical `obj:act` representation persisted in
// `api_keys.scopes` and returned in API responses.
func (s Scope) Canonical() string {
	return s.Obj + ":" + s.Act
}

// SubjectForKey formats an API key identifier as a Casbin subject (`key:<id>`).
func SubjectForKey(keyID string) string {
	trimmed := strings.TrimSpace(keyID)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, KeySubjectPrefix) {
		return trimmed
	}
	return KeySubjectPrefix + trimmed
}

// KeyIDFromSubject extracts the ULID from a `key:<id>` Casbin subject.
func KeyIDFromSubject(sub string) (string, bool) {
	trimmed := strings.TrimSpace(sub)
	if !strings.HasPrefix(trimmed, KeySubjectPrefix) {
		return "", false
	}
	id := strings.TrimSpace(strings.TrimPrefix(trimmed, KeySubjectPrefix))
	if id == "" {
		return "", false
	}
	return id, true
}

// HashKey computes the deterministic lowercase hex SHA-256 digest of a
// plaintext API key secret. Only this digest is persisted in `api_keys.key_hash`.
func HashKey(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// GenerateKey generates a new high-entropy `hugo_sk_…` API key and returns both
// the one-time plaintext secret and its SHA-256 hex digest.
func GenerateKey() (plaintext string, keyHash string, err error) {
	return generateKeyFromReader(rand.Reader)
}

func generateKeyFromReader(r io.Reader) (string, string, error) {
	if r == nil {
		r = rand.Reader
	}
	buf := make([]byte, DefaultKeyBytes)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", "", fmt.Errorf("apikeys: generate random key: %w", err)
	}
	plaintext := KeyPrefix + base64.RawURLEncoding.EncodeToString(buf)
	return plaintext, HashKey(plaintext), nil
}

// ParseScope parses a scope specification in either `obj:act` (e.g.
// `inference:use`) or whitespace-separated `obj act` (e.g. `member admin`)
// form. Wildcards, empty tokens, and malformed strings are rejected with a
// field validation error naming the offending scope.
func ParseScope(raw string) (Scope, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Scope{}, &httpx.FieldError{
			Field:   "/scopes",
			Message: "scope must not be empty",
		}
	}

	var obj, act string
	if strings.Contains(trimmed, ":") {
		parts := strings.Split(trimmed, ":")
		if len(parts) != 2 || strings.ContainsAny(trimmed, " \t\r\n") {
			return Scope{}, &httpx.FieldError{
				Field:   "/scopes",
				Message: fmt.Sprintf("invalid scope %q: expected obj:act", trimmed),
			}
		}
		obj, act = parts[0], parts[1]
	} else {
		fields := strings.Fields(trimmed)
		if len(fields) != 2 {
			return Scope{}, &httpx.FieldError{
				Field:   "/scopes",
				Message: fmt.Sprintf("invalid scope %q: expected obj:act", trimmed),
			}
		}
		obj, act = fields[0], fields[1]
	}

	if obj == "" || act == "" || strings.Contains(obj, "*") || strings.Contains(act, "*") {
		return Scope{}, &httpx.FieldError{
			Field:   "/scopes",
			Message: fmt.Sprintf("invalid scope %q: wildcards and empty tokens are not allowed", trimmed),
		}
	}

	return Scope{Obj: obj, Act: act, Raw: trimmed}, nil
}

var (
	defaultMatrixOnce sync.Once
	defaultMatrix     map[enforcer.Permission]struct{}
	defaultMatrixErr  error
)

// ValidMatrixScopes returns a copy of all valid `(obj, act)` capability pairs
// declared in HUGO's canonical Casbin matrix (`config/casbin/policy.csv`).
func ValidMatrixScopes() (map[enforcer.Permission]struct{}, error) {
	defaultMatrixOnce.Do(func() {
		rows, err := authzload.ParseDefaultPolicy()
		if err != nil {
			defaultMatrixErr = fmt.Errorf("apikeys: parse default casbin policy matrix: %w", err)
			return
		}
		m := make(map[enforcer.Permission]struct{}, len(rows))
		for _, row := range rows {
			if row.Eft == "allow" && row.Obj != "" && row.Act != "" {
				m[enforcer.Permission{Obj: row.Obj, Act: row.Act}] = struct{}{}
			}
		}
		defaultMatrix = m
	})
	if defaultMatrixErr != nil {
		return nil, defaultMatrixErr
	}
	out := make(map[enforcer.Permission]struct{}, len(defaultMatrix))
	for k := range defaultMatrix {
		out[k] = struct{}{}
	}
	return out, nil
}

// ServiceConfig configures an account API key Service.
type ServiceConfig struct {
	// Repo stores tenant-scoped `api_keys` rows (SHA-256 hashes only).
	Repo Repository

	// Enforcer is the shared Casbin enforcer used to cap creator scopes and
	// persist/revoke `p, key:<id>, acct:<account_id>, obj, act, allow` rows.
	Enforcer *enforcer.Enforcer

	// Auditor optionally records authorization refusal audit events (e.g.
	// cross-tenant 404).
	Auditor enforcer.AuditRecorder

	// MutationAuditor optionally records hash-chained create/revoke audit events.
	MutationAuditor MutationAuditor

	// Logger receives structured `auth.auth_apikeys` log events without tokens,
	// secrets, hashes, passwords, message content, or emails on auth refusal.
	Logger *slog.Logger

	// Clock supplies deterministic timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock

	// RandReader supplies entropy for key generation. Defaults to crypto/rand.Reader.
	RandReader io.Reader

	// AllowedMatrix optionally overrides the canonical `(obj, act)` scope set
	// loaded from `config/casbin/policy.csv`.
	AllowedMatrix map[enforcer.Permission]struct{}
}

// Service manages scoped account API keys (`create`, `list`, `revoke`) and
// keeps Casbin `key:<id>` policy rows synchronized across replicas.
type Service struct {
	repo            Repository
	enforcer        *enforcer.Enforcer
	auditor         enforcer.AuditRecorder
	mutationAuditor MutationAuditor
	logger          *slog.Logger
	clock           ports.Clock
	randReader      io.Reader
	matrix          map[enforcer.Permission]struct{}
}

// NewService validates cfg and returns a ready-to-use Service.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Repo == nil {
		return nil, errors.New("apikeys: repository must not be nil")
	}
	if cfg.Enforcer == nil {
		return nil, errors.New("apikeys: enforcer must not be nil")
	}

	var matrix map[enforcer.Permission]struct{}
	if len(cfg.AllowedMatrix) > 0 {
		matrix = make(map[enforcer.Permission]struct{}, len(cfg.AllowedMatrix))
		for k := range cfg.AllowedMatrix {
			matrix[k] = struct{}{}
		}
	} else {
		var err error
		matrix, err = ValidMatrixScopes()
		if err != nil {
			return nil, err
		}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	rr := cfg.RandReader
	if rr == nil {
		rr = rand.Reader
	}

	return &Service{
		repo:            cfg.Repo,
		enforcer:        cfg.Enforcer,
		auditor:         cfg.Auditor,
		mutationAuditor: cfg.MutationAuditor,
		logger:          logger,
		clock:           clk,
		randReader:      rr,
		matrix:          matrix,
	}, nil
}

// Enforcer returns the Casbin enforcer associated with s.
func (s *Service) Enforcer() *enforcer.Enforcer {
	if s == nil {
		return nil
	}
	return s.enforcer
}

// Auditor returns the refusal audit recorder configured on s, if any.
func (s *Service) Auditor() enforcer.AuditRecorder {
	if s == nil {
		return nil
	}
	return s.auditor
}

// Create mints a new scoped API key for creator's account, validates every
// requested scope against the Casbin policy matrix, caps every scope by
// creator's own Casbin permissions, stores only the SHA-256 hash in `api_keys`,
// installs `p, key:<id>, acct:<account_id>, <obj>, <act>, allow` rows in
// Casbin, and returns the plaintext `hugo_sk_…` secret once.
func (s *Service) Create(ctx context.Context, creator enforcer.Principal, name string, rawScopes []string) (gen.ApiKeyCreated, error) {
	if s == nil {
		return gen.ApiKeyCreated{}, errors.New("apikeys: service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(creator.Subject) == "" || strings.TrimSpace(creator.AccountID) == "" {
		return gen.ApiKeyCreated{}, enforcer.ErrUnauthenticated
	}

	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return gen.ApiKeyCreated{}, &httpx.FieldError{
			Field:   "/name",
			Message: "name is required",
		}
	}
	if utf8.RuneCountInString(trimmedName) > MaxKeyNameLength {
		return gen.ApiKeyCreated{}, &httpx.FieldError{
			Field:   "/name",
			Message: fmt.Sprintf("name must be at most %d characters", MaxKeyNameLength),
		}
	}
	if len(rawScopes) == 0 {
		return gen.ApiKeyCreated{}, &httpx.FieldError{
			Field:   "/scopes",
			Message: "at least one scope is required",
		}
	}

	parsed := make([]Scope, 0, len(rawScopes))
	seen := make(map[enforcer.Permission]struct{}, len(rawScopes))
	creatorDom := creator.Domain()

	for _, raw := range rawScopes {
		sc, err := ParseScope(raw)
		if err != nil {
			s.logEvent(ctx, creator.AccountID, "invalid_scope")
			return gen.ApiKeyCreated{}, err
		}
		perm := enforcer.Permission{Obj: sc.Obj, Act: sc.Act}
		if _, ok := s.matrix[perm]; !ok {
			s.logEvent(ctx, creator.AccountID, "unknown_scope")
			return gen.ApiKeyCreated{}, &httpx.FieldError{
				Field:   "/scopes",
				Message: fmt.Sprintf("unknown scope %q", sc.Raw),
			}
		}

		// Scope cap: the creator may never mint a key carrying a permission
		// that the creator itself is not granted by Casbin in this account.
		allowed, err := s.enforcer.Enforce(ctx, creator.Subject, creatorDom, sc.Obj, sc.Act)
		if err != nil {
			return gen.ApiKeyCreated{}, fmt.Errorf("apikeys: enforce creator scope cap: %w", err)
		}
		if !allowed {
			s.logEvent(ctx, creator.AccountID, "scope_exceeded")
			return gen.ApiKeyCreated{}, &httpx.FieldError{
				Field:   "/scopes",
				Message: fmt.Sprintf("scope %q exceeds caller permissions", sc.Raw),
			}
		}

		if _, dup := seen[perm]; !dup {
			seen[perm] = struct{}{}
			parsed = append(parsed, sc)
		}
	}

	slices.SortFunc(parsed, func(a, b Scope) int {
		if a.Obj != b.Obj {
			return strings.Compare(a.Obj, b.Obj)
		}
		return strings.Compare(a.Act, b.Act)
	})
	canonicalScopes := make([]string, len(parsed))
	for i, sc := range parsed {
		canonicalScopes[i] = sc.Canonical()
	}

	plaintext, keyHash, err := generateKeyFromReader(s.randReader)
	if err != nil {
		return gen.ApiKeyCreated{}, err
	}

	now := s.clock.Now().UTC()
	keyID := corestore.NewULID()
	row := corestore.APIKey{
		ID:        keyID,
		AccountID: creator.AccountID,
		Name:      trimmedName,
		KeyHash:   keyHash,
		Scopes:    corestore.StringSliceJSON(canonicalScopes),
		CreatedAt: now,
	}

	acctCtx := ports.WithAccount(ctx, creator.AccountID)
	if err := s.repo.Put(acctCtx, row); err != nil {
		s.logEvent(ctx, creator.AccountID, "store_put_failed")
		return gen.ApiKeyCreated{}, fmt.Errorf("apikeys: persist key: %w", err)
	}

	keySub := SubjectForKey(keyID)
	keyDom := enforcer.DomainForAccount(creator.AccountID)
	added := make([]Scope, 0, len(parsed))
	for _, sc := range parsed {
		if _, err := s.enforcer.AddPolicy(ctx, keySub, keyDom, sc.Obj, sc.Act, "allow"); err != nil {
			// Roll back any Casbin rows and the api_keys record on partial failure.
			for _, prev := range added {
				_, _ = s.enforcer.RemovePolicy(ctx, keySub, keyDom, prev.Obj, prev.Act, "allow")
			}
			_ = s.repo.Delete(acctCtx, keyID)
			s.logEvent(ctx, creator.AccountID, "policy_add_failed")
			return gen.ApiKeyCreated{}, fmt.Errorf("apikeys: install casbin scope policy: %w", err)
		}
		added = append(added, sc)
	}

	if s.mutationAuditor != nil {
		_ = s.mutationAuditor.RecordAPIKeyMutation(ctx, MutationAuditEvent{
			At:        now,
			AccountID: creator.AccountID,
			Actor:     creator.Subject,
			Action:    "api_key.create",
			KeyID:     keyID,
			Outcome:   "allow",
		})
	}
	s.logEvent(ctx, creator.AccountID, "created")

	secretCopy := plaintext
	return gen.ApiKeyCreated{
		Id:        keyID,
		Name:      trimmedName,
		Scopes:    canonicalScopes,
		Key:       &secretCopy,
		CreatedAt: now,
	}, nil
}

// List returns a paginated list of API key projections for principal's account.
// Plaintext secrets and SHA-256 hashes are never included.
func (s *Service) List(ctx context.Context, principal enforcer.Principal, opts ports.ListOpts) (gen.ApiKeyList, error) {
	if s == nil {
		return gen.ApiKeyList{}, errors.New("apikeys: service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(principal.AccountID) == "" {
		return gen.ApiKeyList{}, enforcer.ErrUnauthenticated
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	page, err := s.repo.List(acctCtx, opts)
	if err != nil {
		return gen.ApiKeyList{}, fmt.Errorf("apikeys: list keys: %w", err)
	}

	items := make([]gen.ApiKey, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, toGenAPIKey(row))
	}
	out := gen.ApiKeyList{Items: items}
	if page.NextCursor != "" {
		nc := page.NextCursor
		out.NextCursor = &nc
	}

	s.logEvent(ctx, principal.AccountID, "listed")
	return out, nil
}

// GetMetadata loads one tenant-scoped API key projection without any secret
// material (used for idempotent create replay without persisting plaintext).
func (s *Service) GetMetadata(ctx context.Context, accountID, keyID string) (gen.ApiKey, error) {
	if s == nil {
		return gen.ApiKey{}, errors.New("apikeys: service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	acctCtx := ports.WithAccount(ctx, accountID)
	row, err := s.repo.Get(acctCtx, keyID)
	if err != nil {
		return gen.ApiKey{}, err
	}
	return toGenAPIKey(row), nil
}

// Revoke marks an API key revoked in principal's account, removes all Casbin
// `p, key:<id>, ...` rows, and notifies peer replicas so revocation takes
// effect across the fleet immediately (well within 2 s). Addressing a missing
// or cross-tenant key returns `ports.ErrNotFound`.
func (s *Service) Revoke(ctx context.Context, principal enforcer.Principal, keyID string) error {
	if s == nil {
		return errors.New("apikeys: service is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(principal.AccountID) == "" {
		return enforcer.ErrUnauthenticated
	}

	trimmedID := strings.TrimSpace(keyID)
	if trimmedID == "" || !corestore.IsValidULID(trimmedID) {
		s.logEvent(ctx, principal.AccountID, "not_found")
		return ports.ErrNotFound
	}

	acctCtx := ports.WithAccount(ctx, principal.AccountID)
	row, err := s.repo.Get(acctCtx, trimmedID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			s.logEvent(ctx, principal.AccountID, "not_found")
			return ports.ErrNotFound
		}
		return fmt.Errorf("apikeys: lookup key for revoke: %w", err)
	}

	now := s.clock.Now().UTC()
	if row.RevokedAt == nil {
		row.RevokedAt = &now
		if err := s.repo.Put(acctCtx, row); err != nil {
			s.logEvent(ctx, principal.AccountID, "revoke_store_failed")
			return fmt.Errorf("apikeys: mark key revoked: %w", err)
		}
	}

	if err := s.removeKeyPolicies(ctx, row.ID, row.AccountID, row.Scopes); err != nil {
		s.logEvent(ctx, principal.AccountID, "revoke_policy_failed")
		return err
	}

	if s.mutationAuditor != nil {
		_ = s.mutationAuditor.RecordAPIKeyMutation(ctx, MutationAuditEvent{
			At:        now,
			AccountID: principal.AccountID,
			Actor:     principal.Subject,
			Action:    "api_key.revoke",
			KeyID:     row.ID,
			Outcome:   "allow",
		})
	}
	s.logEvent(ctx, principal.AccountID, "revoked")
	return nil
}

// EnsureKeyPolicies reconciles Casbin `p, key:<id>, acct:<account_id>, obj, act, allow`
// rows for an active (non-revoked) API key. When Casbin already matches
// row.Scopes, it performs zero writes. This guarantees API keys continue to
// work seamlessly even after a process restart or a `policy.csv` reload.
func (s *Service) EnsureKeyPolicies(ctx context.Context, row corestore.APIKey) error {
	if s == nil || s.enforcer == nil || s.enforcer.Synced() == nil {
		return errors.New("apikeys: enforcer is not initialized")
	}
	if row.RevokedAt != nil {
		return s.removeKeyPolicies(ctx, row.ID, row.AccountID, row.Scopes)
	}

	sub := SubjectForKey(row.ID)
	dom := enforcer.DomainForAccount(row.AccountID)

	desired := make(map[enforcer.Permission]struct{}, len(row.Scopes))
	for _, raw := range row.Scopes {
		sc, err := ParseScope(raw)
		if err != nil {
			continue
		}
		perm := enforcer.Permission{Obj: sc.Obj, Act: sc.Act}
		if _, ok := s.matrix[perm]; ok {
			desired[perm] = struct{}{}
		}
	}

	existingRules, err := s.enforcer.Synced().GetFilteredPolicy(0, sub)
	if err != nil {
		return fmt.Errorf("apikeys: read existing casbin key policies: %w", err)
	}

	existing := make(map[enforcer.Permission]struct{}, len(existingRules))
	var stale [][]string
	for _, rule := range existingRules {
		// p = sub, dom, obj, act, eft
		if len(rule) < 5 {
			stale = append(stale, rule)
			continue
		}
		if rule[1] != dom || rule[4] != "allow" {
			stale = append(stale, rule)
			continue
		}
		perm := enforcer.Permission{Obj: rule[2], Act: rule[3]}
		if _, ok := desired[perm]; !ok {
			stale = append(stale, rule)
			continue
		}
		existing[perm] = struct{}{}
	}

	if len(stale) == 0 && len(existing) == len(desired) {
		return nil
	}

	for _, rule := range stale {
		if len(rule) >= 5 {
			_, _ = s.enforcer.RemovePolicy(ctx, rule[0], rule[1], rule[2], rule[3], rule[4])
		}
	}
	for perm := range desired {
		if _, ok := existing[perm]; ok {
			continue
		}
		if _, err := s.enforcer.AddPolicy(ctx, sub, dom, perm.Obj, perm.Act, "allow"); err != nil {
			return fmt.Errorf("apikeys: restore casbin key policy: %w", err)
		}
	}
	return nil
}

func (s *Service) removeKeyPolicies(ctx context.Context, keyID, accountID string, scopes []string) error {
	if s == nil || s.enforcer == nil {
		return nil
	}
	sub := SubjectForKey(keyID)
	dom := enforcer.DomainForAccount(accountID)

	removedAny := false
	for _, raw := range scopes {
		sc, err := ParseScope(raw)
		if err != nil {
			continue
		}
		removed, err := s.enforcer.RemovePolicy(ctx, sub, dom, sc.Obj, sc.Act, "allow")
		if err != nil {
			return fmt.Errorf("apikeys: remove casbin key policy: %w", err)
		}
		if removed {
			removedAny = true
		}
	}

	// Sweep any residual rules belonging to `key:<id>` regardless of domain/effect.
	if synced := s.enforcer.Synced(); synced != nil {
		if leftover, err := synced.GetFilteredPolicy(0, sub); err == nil {
			for _, rule := range leftover {
				if len(rule) >= 5 {
					removed, rErr := s.enforcer.RemovePolicy(ctx, rule[0], rule[1], rule[2], rule[3], rule[4])
					if rErr != nil {
						return fmt.Errorf("apikeys: sweep casbin key policy: %w", rErr)
					}
					if removed {
						removedAny = true
					}
				}
			}
		}
	}

	// Explicitly broadcast watcher notification so peer replicas reload even when
	// rows were already removed or persisted out-of-band.
	if !removedAny {
		_ = s.enforcer.NotifyChange(ctx)
	}
	return nil
}

func (s *Service) logEvent(ctx context.Context, accountID, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", strings.TrimSpace(outcome)),
	)
}

func toGenAPIKey(row corestore.APIKey) gen.ApiKey {
	scopes := make([]string, len(row.Scopes))
	copy(scopes, row.Scopes)
	out := gen.ApiKey{
		Id:        row.ID,
		Name:      row.Name,
		Scopes:    scopes,
		CreatedAt: row.CreatedAt.UTC(),
	}
	if row.LastUsedAt != nil {
		t := row.LastUsedAt.UTC()
		out.LastUsedAt = &t
	}
	if row.RevokedAt != nil {
		t := row.RevokedAt.UTC()
		out.RevokedAt = &t
	}
	return out
}

func sanitizeActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" {
		return "anonymous"
	}
	if strings.Contains(trimmed, "@") {
		return "redacted"
	}
	return trimmed
}
