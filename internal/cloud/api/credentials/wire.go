package credentials

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel/trace"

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

// repoMetadataUpdater applies optimistic metadata-only PATCH updates directly
// against vault.Repository (*capabilities.CredentialRepo) without touching
// encrypted envelope material or bumping rotated_at.
type repoMetadataUpdater struct {
	repo vault.Repository
	tx   ports.Tx
}

// NewRepoMetadataUpdater constructs a MetadataUpdater backed by repo and optional tx.
func NewRepoMetadataUpdater(repo vault.Repository, tx ports.Tx) MetadataUpdater {
	if repo == nil {
		return nil
	}
	return &repoMetadataUpdater{repo: repo, tx: tx}
}

func (u *repoMetadataUpdater) UpdateMetadata(ctx context.Context, upd MetadataUpdate) (ports.CredentialMeta, error) {
	apply := func(opCtx context.Context) error {
		existing, err := u.repo.Get(opCtx, upd.ID)
		if err != nil {
			return err
		}
		if existing.RevokedAt != nil {
			return ports.ErrCredentialRevoked
		}
		if existing.Version != upd.ExpectedVersion {
			return ports.ErrConflict
		}
		if upd.Name != nil {
			existing.Name = *upd.Name
		}
		if upd.SitePatterns != nil {
			raw, err := json.Marshal(*upd.SitePatterns)
			if err != nil {
				return err
			}
			existing.SitePatterns = capabilities.JSONRaw(raw)
		}
		if upd.UsernameHint != nil {
			if *upd.UsernameHint == "" {
				existing.UsernameHint = nil
			} else {
				v := *upd.UsernameHint
				existing.UsernameHint = &v
			}
		}
		if upd.AllowedTools != nil {
			raw, err := json.Marshal(*upd.AllowedTools)
			if err != nil {
				return err
			}
			existing.AllowedTools = capabilities.JSONRaw(raw)
		}
		existing.Version++
		return u.repo.Put(opCtx, existing)
	}

	if u.tx != nil {
		if err := u.tx.InTx(ctx, apply); err != nil {
			return ports.CredentialMeta{}, err
		}
	} else {
		if err := apply(ctx); err != nil {
			return ports.CredentialMeta{}, err
		}
	}
	return u.repo.GetMeta(ctx, upd.ID)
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
// hugo-cloud's API App from cmd/hugo-cloud/wire.go whenever the credential
// repository/vault, Casbin enforcer, and audit sink are configured.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	enf := resolveEnforcer(a)
	if enf == nil {
		return
	}

	credRepo := resolveCredentialRepo(a)
	auditSink, refusalAuditor := resolveAuditSinks(a)

	vaultSvc := resolveCredentialVault(a, credRepo, auditSink)
	if vaultSvc == nil {
		return
	}

	var tracer = noopTracer(a)
	handler := NewHandler(Config{
		Vault:           vaultSvc,
		MetadataUpdater: NewRepoMetadataUpdater(credRepo, a.Tx),
		Enforcer:        enf,
		AuditSink:       auditSink,
		RefusalAuditor:  refusalAuditor,
		Events:          NewBusEventPublisher(a.Bus, a.Clock),
		IdempotencyRepo: a.Repos.Idempotency,
		Tx:              a.Tx,
		Clock:           a.Clock,
		Logger:          a.Logger,
		Tracer:          tracer,
	})

	srv := newCredentialsServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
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

func resolveCredentialVault(a *app.App, credRepo vault.Repository, auditSink vault.AuditSink) ports.CredentialVault {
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
		vault.WithTx(a.Tx),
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
