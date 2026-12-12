package credentials

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultPageLimit = 50

	// RepoKeyCapabilitiesStore is the optional App.Repos lookup key for *capabilities.Store.
	RepoKeyCapabilitiesStore = "capabilities.store"
	// RepoKeyCredentialsDB is the optional App.Repos lookup key for *gorm.DB backing credentials.
	RepoKeyCredentialsDB = "credentials.db"
)

// repoMetadataUpdater applies atomic conditional metadata-only PATCH updates
// and visibility-filtered paginated reads directly against the SQL credentials
// table without ever touching or reading encrypted envelope material.
type repoMetadataUpdater struct {
	repo vault.Repository
	db   *gorm.DB
}

var (
	_ MetadataUpdater       = (*repoMetadataUpdater)(nil)
	_ VisibleMetadataLister = (*repoMetadataUpdater)(nil)
)

// NewRepoMetadataUpdater constructs a MetadataUpdater (which also implements
// VisibleMetadataLister) backed by repo and the SQL *gorm.DB hosting the
// `credentials` and `credential_grants` tables.
func NewRepoMetadataUpdater(repo vault.Repository, db *gorm.DB) MetadataUpdater {
	if repo == nil || db == nil {
		return nil
	}
	return &repoMetadataUpdater{repo: repo, db: db}
}

func (u *repoMetadataUpdater) UpdateMetadata(ctx context.Context, upd MetadataUpdate) (ports.CredentialMeta, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.CredentialMeta{}, err
	}
	if !isValidULID(upd.ID) {
		return ports.CredentialMeta{}, ports.ErrNotFound
	}

	cols := map[string]any{
		"version": gorm.Expr("version + 1"),
	}
	if upd.Name != nil {
		cols["name"] = *upd.Name
	}
	if upd.SitePatterns != nil {
		raw, err := json.Marshal(*upd.SitePatterns)
		if err != nil {
			return ports.CredentialMeta{}, err
		}
		cols["site_patterns"] = capabilities.JSONRaw(raw)
	}
	if upd.UsernameHint != nil {
		if *upd.UsernameHint == "" {
			cols["username_hint"] = nil
		} else {
			cols["username_hint"] = *upd.UsernameHint
		}
	}
	if upd.AllowedTools != nil {
		raw, err := json.Marshal(*upd.AllowedTools)
		if err != nil {
			return ports.CredentialMeta{}, err
		}
		cols["allowed_tools"] = capabilities.JSONRaw(raw)
	}

	// Conditional single-statement UPDATE guarded by tenant, active status, and
	// expected version so concurrent rotations or revocations can never be
	// overwritten or un-revoked. Ciphertext, dek_wrapped, key_version,
	// rotated_at, and revoked_at are intentionally omitted from SET.
	res := u.db.WithContext(ctx).
		Model(&capabilities.Credential{}).
		Where("account_id = ? AND id = ? AND revoked_at IS NULL AND version = ?", acct, upd.ID, upd.ExpectedVersion).
		Updates(cols)
	if res.Error != nil {
		return ports.CredentialMeta{}, mapSQLUpdateError(res.Error)
	}
	if res.RowsAffected == 0 {
		meta, getErr := u.repo.GetMeta(ctx, upd.ID)
		if getErr != nil {
			return ports.CredentialMeta{}, getErr
		}
		if meta.RevokedAt != nil {
			return ports.CredentialMeta{}, ports.ErrCredentialRevoked
		}
		return ports.CredentialMeta{}, ports.ErrConflict
	}
	return u.repo.GetMeta(ctx, upd.ID)
}

func (u *repoMetadataUpdater) ListVisibleMeta(
	ctx context.Context,
	opts ports.ListOpts,
	viewerUserID string,
	isAdmin bool,
) (ports.Page[ports.CredentialMeta], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[ports.CredentialMeta]{}, err
	}
	afterID, err := decodeListCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ports.CredentialMeta]{}, err
	}
	limit := clampListLimit(opts.Limit)

	q := u.db.WithContext(ctx).Model(&capabilities.Credential{}).
		Select(
			"id", "account_id", "scope", "owner_user_id", "name", "kind",
			"site_patterns", "username_hint", "key_version", "allowed_tools",
			"created_by", "rotated_at", "last_used_at", "revoked_at", "version", "created_at",
		).
		Where("account_id = ?", acct)

	if !isAdmin {
		q = q.Where("(scope <> ? OR owner_user_id = ? OR (owner_user_id IS NULL AND created_by = ?))",
			string(ports.CredentialScopeUser), viewerUserID, viewerUserID)
	}
	if v := opts.Filter["scope"]; v != "" {
		q = q.Where("scope = ?", v)
	}
	if v := opts.Filter["kind"]; v != "" {
		q = q.Where("kind = ?", v)
	}
	if v := opts.Filter["name"]; v != "" {
		q = q.Where("name = ?", v)
	}
	if v := opts.Filter["include_revoked"]; v != "true" {
		q = q.Where("revoked_at IS NULL")
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []capabilities.Credential
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ports.CredentialMeta]{}, mapSQLUpdateError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeListCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}

	credIDs := make([]string, len(rows))
	for i := range rows {
		credIDs[i] = rows[i].ID
	}
	grantsByCred := make(map[string][]string, len(rows))
	if len(credIDs) > 0 {
		var grants []capabilities.CredentialGrant
		if err := u.db.WithContext(ctx).
			Where("account_id = ? AND credential_id IN ?", acct, credIDs).
			Order("bot_id ASC").
			Find(&grants).Error; err != nil {
			return ports.Page[ports.CredentialMeta]{}, mapSQLUpdateError(err)
		}
		for _, g := range grants {
			grantsByCred[g.CredentialID] = append(grantsByCred[g.CredentialID], g.BotID)
		}
	}

	items := make([]ports.CredentialMeta, len(rows))
	for i := range rows {
		meta, convErr := credentialRowToMeta(rows[i], grantsByCred[rows[i].ID])
		if convErr != nil {
			return ports.Page[ports.CredentialMeta]{}, convErr
		}
		items[i] = meta
	}
	return ports.Page[ports.CredentialMeta]{Items: items, NextCursor: nextCursor}, nil
}

func credentialRowToMeta(row capabilities.Credential, botIDs []string) (ports.CredentialMeta, error) {
	var patterns []string
	if len(row.SitePatterns) > 0 {
		if err := json.Unmarshal(row.SitePatterns, &patterns); err != nil {
			return ports.CredentialMeta{}, fmt.Errorf("%w: decode site_patterns", ports.ErrInvalidInput)
		}
	}
	var tools []string
	if len(row.AllowedTools) > 0 {
		if err := json.Unmarshal(row.AllowedTools, &tools); err != nil {
			return ports.CredentialMeta{}, fmt.Errorf("%w: decode allowed_tools", ports.ErrInvalidInput)
		}
	}
	allowedBots := make([]string, len(botIDs))
	copy(allowedBots, botIDs)
	return ports.CredentialMeta{
		ID:            row.ID,
		AccountID:     row.AccountID,
		Scope:         ports.CredentialScope(row.Scope),
		OwnerUserID:   row.OwnerUserID,
		Name:          row.Name,
		Kind:          ports.CredentialKind(row.Kind),
		SitePatterns:  patterns,
		UsernameHint:  row.UsernameHint,
		KeyVersion:    row.KeyVersion,
		AllowedTools:  tools,
		AllowedBotIDs: allowedBots,
		CreatedBy:     row.CreatedBy,
		RotatedAt:     row.RotatedAt,
		LastUsedAt:    row.LastUsedAt,
		RevokedAt:     row.RevokedAt,
		Version:       row.Version,
		CreatedAt:     row.CreatedAt,
	}, nil
}

func mapSQLUpdateError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ports.ErrConflict
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "unique constraint") || strings.Contains(lower, "duplicate key") {
		return ports.ErrConflict
	}
	return err
}

func clampListLimit(limit int) int {
	if limit <= 0 {
		return defaultPageLimit
	}
	if limit > maxListLimit {
		return maxListLimit
	}
	return limit
}

func encodeListCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeListCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return string(raw), nil
}

type credentialsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so the 7 credential vault operations are
// served by h while every other OpenAPI operation delegates to base (defaulting
// to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newCredentialsServer(base, h, nil)
	s.resolve()
	return s
}

func newCredentialsServer(base gen.ServerInterface, h *Handler, a *app.App) *credentialsServer {
	if prev, ok := base.(*credentialsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &credentialsServer{handler: h, base: base, app: a}
}

func (s *credentialsServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *credentialsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *credentialsServer) ListCredentials(w http.ResponseWriter, r *http.Request, params gen.ListCredentialsParams) {
	s.handler.ListCredentials(w, r, params)
}

func (s *credentialsServer) CreateCredential(w http.ResponseWriter, r *http.Request, params gen.CreateCredentialParams) {
	s.handler.CreateCredential(w, r, params)
}

func (s *credentialsServer) GetCredential(w http.ResponseWriter, r *http.Request, credentialId string) {
	s.handler.GetCredential(w, r, credentialId)
}

func (s *credentialsServer) UpdateCredential(w http.ResponseWriter, r *http.Request, credentialId string, params gen.UpdateCredentialParams) {
	s.handler.UpdateCredential(w, r, credentialId, params)
}

func (s *credentialsServer) DeleteCredential(w http.ResponseWriter, r *http.Request, credentialId string, params gen.DeleteCredentialParams) {
	s.handler.DeleteCredential(w, r, credentialId, params)
}

func (s *credentialsServer) RotateCredential(w http.ResponseWriter, r *http.Request, credentialId string, params gen.RotateCredentialParams) {
	s.handler.RotateCredential(w, r, credentialId, params)
}

func (s *credentialsServer) PutCredentialGrants(w http.ResponseWriter, r *http.Request, credentialId string, params gen.PutCredentialGrantsParams) {
	s.handler.PutCredentialGrants(w, r, credentialId, params)
}

// WireApp registers the 7 encrypted credential vault HTTP operations onto
// hugo-cloud's API App from cmd/hugo-cloud/wire.go. It always wraps a.Server
// on RoleAPI so unconfigured or degraded vault/enforcer dependencies fail
// closed with 503 application/problem+json + Cache-Control: no-store rather
// than falling through to bare 501 gen.Unimplemented{}.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	enf := resolveEnforcer(a)
	credRepo := resolveCredentialRepo(a)
	auditSink, refusalAuditor := resolveAuditSinks(a)
	capStore := resolveCapabilitiesStore(a)
	credDB := resolveCredentialsDB(a, capStore)

	// Only bind capabilities.Store's own ports.Tx (never an unrelated store's
	// a.Tx such as mcpskills.Store whose txCtxKey does not govern capabilities).
	var capTx ports.Tx
	if capStore != nil {
		capTx = capStore
	}

	vaultSvc := resolveCredentialVault(a, credRepo, auditSink, capTx)
	metaUpdater := NewRepoMetadataUpdater(credRepo, credDB)
	var visibleLister VisibleMetadataLister
	if l, ok := metaUpdater.(VisibleMetadataLister); ok {
		visibleLister = l
	}

	var idemRepo ports.Repo[httpx.IdempotencyRecord]
	if a.Repos != nil {
		idemRepo = a.Repos.Idempotency
	}

	var credDeleter CredentialDeleter
	if d, ok := credRepo.(CredentialDeleter); ok {
		credDeleter = d
	}

	handler := NewHandler(Config{
		Vault:             vaultSvc,
		MetadataUpdater:   metaUpdater,
		VisibleLister:     visibleLister,
		CredentialDeleter: credDeleter,
		Enforcer:          enf,
		AuditSink:         auditSink,
		RefusalAuditor:    refusalAuditor,
		Events:            NewBusEventPublisher(a.Bus, a.Clock),
		IdempotencyRepo:   idemRepo,
		Tx:                capTx,
		Clock:             a.Clock,
		Logger:            a.Logger,
		Tracer:            noopTracer(a),
	})

	srv := newCredentialsServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

func resolveCapabilitiesStore(a *app.App) *capabilities.Store {
	if a == nil {
		return nil
	}
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup(RepoKeyCapabilitiesStore); ok && raw != nil {
			if st, ok := raw.(*capabilities.Store); ok && st != nil {
				return st
			}
		}
	}
	if st, ok := a.Tx.(*capabilities.Store); ok && st != nil {
		return st
	}
	return nil
}

func resolveCredentialsDB(a *app.App, capStore *capabilities.Store) *gorm.DB {
	if capStore != nil && capStore.DB() != nil {
		return capStore.DB()
	}
	if a == nil || a.Repos == nil {
		return nil
	}
	if raw, ok := a.Repos.Lookup(RepoKeyCredentialsDB); ok && raw != nil {
		if db, ok := raw.(*gorm.DB); ok && db != nil {
			return db
		}
	}
	if raw, ok := a.Repos.Lookup("core.store"); ok && raw != nil {
		if st, ok := raw.(*corestore.Store); ok && st != nil && st.DB() != nil {
			return st.DB()
		}
	}
	return nil
}

func resolveEnforcer(a *app.App) Enforcer {
	if a == nil {
		return nil
	}
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := raw.(Enforcer); ok && enf != nil {
				return enf
			}
		}
	}
	if a.Enforcer != nil {
		return a.Enforcer
	}
	return nil
}

func resolveCredentialRepo(a *app.App) vault.Repository {
	if a == nil || a.Repos == nil {
		return nil
	}
	raw, ok := a.Repos.Lookup(capabilities.RepoNameCredentials)
	if !ok || raw == nil {
		return nil
	}
	repo, ok := raw.(vault.Repository)
	if !ok {
		return nil
	}
	return repo
}

func resolveAuditSinks(a *app.App) (vault.AuditSink, enforcer.AuditRecorder) {
	if a == nil || a.Repos == nil {
		return nil, nil
	}
	var sink vault.AuditSink
	var refusal enforcer.AuditRecorder

	for _, key := range []string{vault.CloudRepoKeyAuditSink, "policy.audit_recorder", "approvals.audit_chain"} {
		raw, ok := a.Repos.Lookup(key)
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case vault.AuditSink:
			if sink == nil {
				sink = v
			}
		case *audit.Recorder:
			if sink == nil && v != nil {
				sink = vault.NewPolicyAuditSink(v)
			}
		case *approvals.AuditChain:
			if v != nil {
				if sink == nil {
					sink = buildPolicyAuditSink(a, v)
				}
				if refusal == nil {
					refusal = enforcer.NewAuditChainAdapter(v)
				}
			}
		case audit.Chain:
			if sink == nil && v != nil {
				sink = buildPolicyAuditSink(a, v)
			}
		}
	}

	if sink == nil || refusal == nil {
		if rawStore, ok := a.Repos.Lookup("core.store"); ok {
			if store, ok := rawStore.(*corestore.Store); ok && store != nil && store.DB() != nil {
				if appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); err == nil {
					if sink == nil {
						sink = buildPolicyAuditSink(a, appStore.AuditChain())
					}
					if refusal == nil {
						refusal = enforcer.NewAuditChainAdapter(appStore.AuditChain())
					}
				}
			}
		}
	}
	return sink, refusal
}

func buildPolicyAuditSink(a *app.App, chain audit.Chain) vault.AuditSink {
	var opts []audit.Option
	if a != nil && a.Clock != nil {
		opts = append(opts, audit.WithClock(a.Clock))
	}
	if a != nil && a.Logger != nil {
		opts = append(opts, audit.WithLogger(a.Logger))
	}
	return vault.NewPolicyAuditSink(audit.New(chain, opts...))
}

func resolveCredentialVault(a *app.App, credRepo vault.Repository, auditSink vault.AuditSink, capTx ports.Tx) ports.CredentialVault {
	if a == nil || a.Repos == nil {
		return nil
	}
	if raw, ok := a.Repos.Lookup(vault.CloudRepoKeyCredentialVault); ok && raw != nil {
		if svc, ok := raw.(ports.CredentialVault); ok && svc != nil {
			return svc
		}
	}
	if credRepo == nil || auditSink == nil || a.Secrets == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wrapper, err := vault.NewKeyWrapperFromSecrets(ctx, a.Secrets, vault.DefaultKMSKeySecretRef)
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelWarn, LogEvent,
				slog.String("service", ServiceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("operation", "wire"),
				slog.String("credential_id", ""),
				slog.String("outcome", "kms_init_skipped"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return nil
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
			ring.Close()
		}
		return nil
	}

	opts := []vault.ServiceOption{
		vault.WithTx(capTx),
		vault.WithAuditSink(auditSink),
		vault.WithPolicy(a.Policy),
		vault.WithClock(a.Clock),
		vault.WithLogger(a.Logger),
	}
	if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		opts = append(opts, vault.WithTracer(a.Telemetry.TracerProvider.Tracer("github.com/hugo-ai/hugo/internal/vault")))
	}
	svc, err := vault.NewService(credRepo, cipher, opts...)
	if err != nil {
		if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
			ring.Close()
		}
		return nil
	}
	if ring, ok := wrapper.(*vault.LocalKeyRing); ok {
		a.AddCloser(func(context.Context) error {
			ring.Close()
			return nil
		})
	}
	a.Repos.Register(vault.CloudRepoKeyCredentialVault, svc)
	return svc
}

func noopTracer(a *app.App) trace.Tracer {
	if a != nil && a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		return a.Telemetry.TracerProvider.Tracer("github.com/hugo-ai/hugo/internal/cloud/api/credentials")
	}
	return nil
}
