package providers

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
)

const (
	// DefaultStateTTL is the 10-minute lifetime for pending SSO browser states
	// (docs/spec/AUTH-TENANCY.md §§3-4).
	DefaultStateTTL = ssooidc.StateTTL

	stateEnvelopeVersion byte = 1
	stateDEKBytes             = 32
	stateMaxKeyLen            = 512
)

// ErrStateNotFound is returned by StateStore.Consume when a state is unknown,
// already consumed, or expired. It unwraps to both ports.ErrNotFound and
// ssooidc.ErrBrowserState.
var ErrStateNotFound = &multiError{
	msg:     "auth/providers: sso state not found",
	targets: []error{ports.ErrNotFound, ssooidc.ErrBrowserState},
}

// ErrInvalidEnvelope indicates corrupted, truncated, or tampered sso_states
// ciphertext.
var ErrInvalidEnvelope = errors.New("auth/providers: invalid sso state envelope")

// StateRepo is the persistence port for `sso_states` rows.
// *corestore.SSOStateRepo implements this interface directly.
type StateRepo interface {
	Put(ctx context.Context, item corestore.SSOState) error
	Consume(ctx context.Context, state string, now time.Time) (corestore.SSOState, error)
	PruneExpired(ctx context.Context, now time.Time) (int64, error)
}

var _ StateRepo = (*corestore.SSOStateRepo)(nil)

// StateOption customizes StateStore construction.
type StateOption func(*StateStore)

// WithStateClock injects a ports.Clock (default: RealClock).
func WithStateClock(clock ports.Clock) StateOption {
	return func(s *StateStore) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithStateTTL overrides the pending state TTL. It must be > 0 and <= DefaultStateTTL.
func WithStateTTL(ttl time.Duration) StateOption {
	return func(s *StateStore) {
		if ttl > 0 && ttl <= DefaultStateTTL {
			s.ttl = ttl
		}
	}
}

// WithStateLogger attaches a structured logger to StateStore.
func WithStateLogger(logger *slog.Logger) StateOption {
	return func(s *StateStore) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithStateRand injects a deterministic randomness source for unit tests.
func WithStateRand(r io.Reader) StateOption {
	return func(s *StateStore) {
		if r != nil {
			s.rand = r
		}
	}
}

// StateStore implements github.com/ttec-digital-humanify/ssokit/oidc.StateStore
// backed by the shared `sso_states` table so multi-replica API pods can finish
// logins started on any replica. Each row is single-use, bounded to a 10-minute
// TTL, and envelope-encrypted with a per-state AES-256-GCM DEK wrapped under
// the KMS `tokens` key (`env:KMS_KEY_TOKENS`), protecting Pending.ClientSecret,
// PKCE verifier, and nonce at rest.
type StateStore struct {
	repo      StateRepo
	wrapper   vault.KeyWrapper
	ownedRing *vault.LocalKeyRing
	clock     ports.Clock
	ttl       time.Duration
	rand      io.Reader
	logger    *slog.Logger
}

var _ ssooidc.StateStore = (*StateStore)(nil)

// NewTokensKeyWrapperFromSecrets resolves the KMS `tokens` key material from
// ports.Secrets (defaulting to DefaultTokensKMSKeyRef = "env:KMS_KEY_TOKENS")
// and returns a vault.KeyWrapper (GCPKMSWrapper for Cloud KMS resource names or
// LocalKeyRing for local/CI keys).
func NewTokensKeyWrapperFromSecrets(ctx context.Context, secrets ports.Secrets, secretRef string) (vault.KeyWrapper, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if secrets == nil {
		return nil, fmt.Errorf("%w: secrets port is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(secretRef) == "" {
		secretRef = DefaultTokensKMSKeyRef
	}
	parsed, err := ports.ParseSecretRef(secretRef)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid tokens kms key reference", ports.ErrInvalidSecretRef)
	}
	raw, err := secrets.Get(ctx, parsed.String())
	if err != nil {
		return nil, fmt.Errorf("%w: failed to read tokens kms key", ssooidc.ErrProviderUnavailable)
	}

	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || isPlaceholderSecret(trimmed) {
		return nil, fmt.Errorf("%w: tokens kms key is unconfigured", ports.ErrInvalidInput)
	}
	return vault.NewKeyWrapperFromSecrets(ctx, secrets, parsed.String())
}

// NewStateStore builds a shared oidc.StateStore over repo using wrapper (KMS
// `tokens` key) for envelope encryption.
func NewStateStore(repo StateRepo, wrapper vault.KeyWrapper, opts ...StateOption) (*StateStore, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: nil state repo", ports.ErrInvalidInput)
	}
	if wrapper == nil {
		return nil, fmt.Errorf("%w: nil kms key wrapper", ports.ErrInvalidInput)
	}
	s := &StateStore{
		repo:    repo,
		wrapper: wrapper,
		clock:   ports.RealClock{},
		ttl:     DefaultStateTTL,
		rand:    rand.Reader,
		logger:  slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// NewStateStoreFromCore builds a shared oidc.StateStore over a *corestore.Store.
func NewStateStoreFromCore(cs *corestore.Store, wrapper vault.KeyWrapper, opts ...StateOption) (*StateStore, error) {
	if cs == nil {
		return nil, fmt.Errorf("%w: nil core store", ports.ErrInvalidInput)
	}
	return NewStateStore(cs.SSOStates(), wrapper, opts...)
}

// NewStateStoreFromSecrets resolves the KMS `tokens` key from secrets and
// constructs a shared oidc.StateStore over repo. Call Close on shutdown to zero
// local key material.
func NewStateStoreFromSecrets(ctx context.Context, repo StateRepo, secrets ports.Secrets, secretRef string, opts ...StateOption) (*StateStore, error) {
	wrapper, err := NewTokensKeyWrapperFromSecrets(ctx, secrets, secretRef)
	if err != nil {
		return nil, err
	}
	st, err := NewStateStore(repo, wrapper, opts...)
	if err != nil {
		if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
			ring.Close()
		}
		return nil, err
	}
	if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
		st.ownedRing = ring
	}
	return st, nil
}

// Close zeroes any local key ring material owned by this StateStore.
func (s *StateStore) Close() error {
	if s.ownedRing != nil {
		s.ownedRing.Close()
		s.ownedRing = nil
	}
	return nil
}

// pendingRecord is the authenticated JSON payload stored inside the AES-256-GCM
// envelope in sso_states.pending.
type pendingRecord struct {
	IDP          string    `json:"idp"`
	ReturnTo     string    `json:"return_to"`
	Nonce        string    `json:"nonce"`
	Verifier     string    `json:"verifier"`
	ClientID     string    `json:"client_id"`
	ClientSecret string    `json:"client_secret,omitempty"`
	Issuer       string    `json:"issuer"`
	Scopes       []string  `json:"scopes,omitempty"`
	Expires      time.Time `json:"expires"`
}

// Put encrypts p with a fresh AES-256-GCM DEK wrapped under the KMS `tokens`
// key and persists it in `sso_states` with a maximum lifetime of 10 minutes.
func (s *StateStore) Put(ctx context.Context, state string, p ssooidc.Pending) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateStateKey(state); err != nil {
		s.logOutcome(ctx, slog.LevelWarn, "state_put_invalid_key")
		return err
	}

	now := s.now().UTC().Truncate(time.Microsecond)
	expires := p.Expires.UTC().Truncate(time.Microsecond)
	if expires.IsZero() {
		expires = now.Add(s.ttl)
	} else if maxExp := now.Add(s.ttl); expires.After(maxExp) {
		expires = maxExp
	}
	p.Expires = expires

	envelope, err := s.sealPending(ctx, state, p)
	if err != nil {
		s.logOutcome(ctx, slog.LevelError, "state_put_encrypt_error")
		return fmt.Errorf("%w: encrypt sso state", ssooidc.ErrProviderUnavailable)
	}

	// Best-effort purge of expired states before inserting the new row.
	if _, pruneErr := s.repo.PruneExpired(ctx, expires.Add(-s.ttl)); pruneErr != nil {
		s.logOutcome(ctx, slog.LevelWarn, "state_prune_error")
	}

	if err := s.repo.Put(ctx, corestore.SSOState{
		State:     state,
		Pending:   envelope,
		ExpiresAt: expires,
	}); err != nil {
		s.logOutcome(ctx, slog.LevelError, "state_put_store_error")
		return fmt.Errorf("%w: store sso state", ssooidc.ErrProviderUnavailable)
	}

	s.logOutcome(ctx, slog.LevelInfo, "state_put_ok", slog.String("idp", p.IDP))
	return nil
}

// Take atomically consumes and decrypts state if it exists and has not expired
// at now. Unknown, already-consumed, and expired states return (Pending{}, false, nil)
// per ssokit's oidc.StateStore contract. Storage or KMS errors return a non-nil
// error wrapping oidc.ErrProviderUnavailable.
func (s *StateStore) Take(ctx context.Context, state string, now time.Time) (ssooidc.Pending, bool, error) {
	pend, err := s.Consume(ctx, state, now)
	if err != nil {
		if errors.Is(err, ErrStateNotFound) {
			return ssooidc.Pending{}, false, nil
		}
		return ssooidc.Pending{}, false, err
	}
	return pend, true, nil
}

// Consume atomically consumes and decrypts state, returning ErrStateNotFound
// (unwrapping to both ports.ErrNotFound and ssooidc.ErrBrowserState) when the
// state is unknown, already consumed, or expired at now.
func (s *StateStore) Consume(ctx context.Context, state string, now time.Time) (ssooidc.Pending, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ssooidc.Pending{}, err
	}
	if validateStateKey(state) != nil {
		return ssooidc.Pending{}, ErrStateNotFound
	}
	if now.IsZero() {
		now = s.now()
	}
	nowUTC := now.UTC()

	row, err := s.repo.Consume(ctx, state, nowUTC)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			s.logOutcome(ctx, slog.LevelInfo, "state_not_found")
			return ssooidc.Pending{}, ErrStateNotFound
		}
		s.logOutcome(ctx, slog.LevelError, "state_consume_error")
		return ssooidc.Pending{}, fmt.Errorf("%w: consume sso state", ssooidc.ErrProviderUnavailable)
	}

	pend, err := s.openPending(ctx, state, row.Pending)
	if err != nil {
		s.logOutcome(ctx, slog.LevelError, "state_decrypt_error")
		return ssooidc.Pending{}, fmt.Errorf("%w: decrypt sso state", ssooidc.ErrProviderUnavailable)
	}

	// Defense in depth against database column tampering: verify the authenticated
	// expiry timestamp stored inside the GCM ciphertext as well.
	if !nowUTC.Before(pend.Expires.UTC()) {
		s.logOutcome(ctx, slog.LevelInfo, "state_expired")
		return ssooidc.Pending{}, ErrStateNotFound
	}

	s.logOutcome(ctx, slog.LevelInfo, "state_consumed", slog.String("idp", pend.IDP))
	return pend, nil
}

// PruneExpired deletes expired rows from `sso_states` and returns the number
// of purged rows.
func (s *StateStore) PruneExpired(ctx context.Context, now time.Time) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if now.IsZero() {
		now = s.now()
	}
	n, err := s.repo.PruneExpired(ctx, now.UTC())
	if err != nil {
		s.logOutcome(ctx, slog.LevelError, "state_prune_error")
		return 0, err
	}
	return n, nil
}

func (s *StateStore) sealPending(ctx context.Context, state string, p ssooidc.Pending) ([]byte, error) {
	var scopes []string
	if p.Scopes != nil {
		scopes = make([]string, len(p.Scopes))
		copy(scopes, p.Scopes)
	}
	rec := pendingRecord{
		IDP:          p.IDP,
		ReturnTo:     p.ReturnTo,
		Nonce:        p.Nonce,
		Verifier:     p.Verifier,
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		Issuer:       p.Issuer,
		Scopes:       scopes,
		Expires:      p.Expires.UTC(),
	}
	plain, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(plain)

	dek := make([]byte, stateDEKBytes)
	if _, err := io.ReadFull(s.rand, dek); err != nil {
		return nil, err
	}
	defer zeroBytes(dek)

	wrappedDEK, keyVersion, err := s.wrapper.WrapDEK(ctx, dek, buildStateDEKAAD(state))
	if err != nil {
		return nil, err
	}
	if len(keyVersion) == 0 || len(keyVersion) > 0xffff {
		return nil, ErrInvalidEnvelope
	}
	if len(wrappedDEK) == 0 || len(wrappedDEK) > 0xffff {
		return nil, ErrInvalidEnvelope
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(s.rand, nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plain, buildStatePayloadAAD(state, keyVersion))

	// Binary envelope layout:
	// [1B version][2B keyVersionLen][keyVersion][2B wrappedDEKLen][wrappedDEK][12B nonce][sealed]
	totalLen := 1 + 2 + len(keyVersion) + 2 + len(wrappedDEK) + len(nonce) + len(sealed)
	out := make([]byte, 0, totalLen)
	out = append(out, stateEnvelopeVersion)
	out = binary.BigEndian.AppendUint16(out, uint16(len(keyVersion)))
	out = append(out, keyVersion...)
	out = binary.BigEndian.AppendUint16(out, uint16(len(wrappedDEK)))
	out = append(out, wrappedDEK...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func (s *StateStore) openPending(ctx context.Context, state string, blob []byte) (ssooidc.Pending, error) {
	if len(blob) < 1+2+2 || blob[0] != stateEnvelopeVersion {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	pos := 1
	kvLen := int(binary.BigEndian.Uint16(blob[pos : pos+2]))
	pos += 2
	if kvLen == 0 || pos+kvLen+2 > len(blob) {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	keyVersion := string(blob[pos : pos+kvLen])
	pos += kvLen

	wdLen := int(binary.BigEndian.Uint16(blob[pos : pos+2]))
	pos += 2
	if wdLen == 0 || pos+wdLen > len(blob) {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	wrappedDEK := blob[pos : pos+wdLen]
	pos += wdLen

	dek, err := s.wrapper.UnwrapDEK(ctx, keyVersion, wrappedDEK, buildStateDEKAAD(state))
	if err != nil {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	defer zeroBytes(dek)
	if len(dek) != stateDEKBytes {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}

	block, err := aes.NewCipher(dek)
	if err != nil {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	if len(blob)-pos < gcm.NonceSize()+gcm.Overhead() {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	nonce := blob[pos : pos+gcm.NonceSize()]
	sealed := blob[pos+gcm.NonceSize():]

	plain, err := gcm.Open(nil, nonce, sealed, buildStatePayloadAAD(state, keyVersion))
	if err != nil {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	defer zeroBytes(plain)

	var rec pendingRecord
	if err := json.Unmarshal(plain, &rec); err != nil {
		return ssooidc.Pending{}, ErrInvalidEnvelope
	}
	var scopes []string
	if rec.Scopes != nil {
		scopes = make([]string, len(rec.Scopes))
		copy(scopes, rec.Scopes)
	}
	return ssooidc.Pending{
		IDP:          rec.IDP,
		ReturnTo:     rec.ReturnTo,
		Nonce:        rec.Nonce,
		Verifier:     rec.Verifier,
		ClientID:     rec.ClientID,
		ClientSecret: rec.ClientSecret,
		Issuer:       rec.Issuer,
		Scopes:       scopes,
		Expires:      rec.Expires.UTC(),
	}, nil
}

func (s *StateStore) now() time.Time {
	if s.clock != nil {
		return s.clock.Now()
	}
	return time.Now()
}

func (s *StateStore) logOutcome(ctx context.Context, level slog.Level, outcome string, extra ...slog.Attr) {
	if s.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	s.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func buildStateDEKAAD(state string) []byte {
	return []byte("hugo:auth:sso-state-dek:v1\x00" + state)
}

func buildStatePayloadAAD(state, keyVersion string) []byte {
	return []byte("hugo:auth:sso-state-payload:v1\x00" + state + "\x00" + keyVersion)
}

func validateStateKey(state string) error {
	if state == "" || len(state) > stateMaxKeyLen || hasWhitespaceOrControl(state) {
		return fmt.Errorf("%w: invalid sso state key", ports.ErrInvalidInput)
	}
	return nil
}

func isPlaceholderSecret(v string) bool {
	return strings.HasPrefix(v, "__GENERATE") && strings.HasSuffix(v, "__")
}
