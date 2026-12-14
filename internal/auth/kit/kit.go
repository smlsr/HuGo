// Package kit wraps github.com/ttec-digital-humanify/ssokit for HUGO with
// configuration wiring, OpenTelemetry spans (hugo.auth.*), the hugo.auth.logins
// counter (docs/spec/OBSERVABILITY.md), and AUTH-TENANCY.md §4 error mapping.
package kit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	sso "github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Span names emitted by Kit around ssokit operations.
const (
	SpanAuthStart    = "hugo.auth.start"
	SpanAuthComplete = "hugo.auth.complete"
	SpanAuthValidate = "hugo.auth.validate"
	SpanAuthLink     = "hugo.auth.link"
)

// Low-cardinality outcome labels recorded on hugo.auth.logins and spans.
const (
	OutcomeSuccess             = "success"
	OutcomeInvalidToken        = "invalid_token"
	OutcomeInvalidState        = "invalid_state"
	OutcomeInvalidReturnTo     = "invalid_return_to"
	OutcomeProviderUnavailable = "provider_unavailable"
	OutcomeUnknownUser         = "unknown_user"
	OutcomeNoActiveAccount     = "no_active_account"
	OutcomeBindRace            = "bind_race"
	OutcomeError               = "error"
)

const (
	logEventAuth = "auth.auth_ssokit_dep"
	unknownIDP   = "unknown"
)

// ErrDirectoryNotImplemented is returned by UnimplementedDirectory methods.
var ErrDirectoryNotImplemented = errors.New("auth/kit: link.Directory not implemented")

// ErrLinkerNotConfigured is returned when Link is called on a Kit constructed
// without a link.Directory.
var ErrLinkerNotConfigured = errors.New("auth/kit: linker is not configured")

// Type aliases re-exporting ssokit's host-implemented storage contracts so
// downstream auth packages share one vocabulary.
type (
	Directory     = link.Directory
	ScopePolicy   = link.ScopePolicy
	ProviderStore = provider.Store
	StateStore    = ssooidc.StateStore
)

// UnimplementedDirectory is a compile-time-verified skeleton of ssokit's eight
// link.Directory methods (AUTH-TENANCY.md §3, AUTH-DIRECTORY).
type UnimplementedDirectory struct{}

var _ link.Directory = UnimplementedDirectory{}

// AccountBySubject implements link.Directory.
func (UnimplementedDirectory) AccountBySubject(context.Context, string, string) (link.Account, error) {
	return link.Account{}, ErrDirectoryNotImplemented
}

// AccountsByLogin implements link.Directory.
func (UnimplementedDirectory) AccountsByLogin(context.Context, string, string) ([]link.Account, error) {
	return nil, ErrDirectoryNotImplemented
}

// Account implements link.Directory.
func (UnimplementedDirectory) Account(context.Context, string) (link.Account, error) {
	return link.Account{}, ErrDirectoryNotImplemented
}

// BindSubject implements link.Directory.
func (UnimplementedDirectory) BindSubject(context.Context, string, string, string, link.Event) (bool, error) {
	return false, ErrDirectoryNotImplemented
}

// GroupRoles implements link.Directory.
func (UnimplementedDirectory) GroupRoles(context.Context, string, string, []string) ([]link.GroupRole, error) {
	return nil, ErrDirectoryNotImplemented
}

// ApplySync implements link.Directory.
func (UnimplementedDirectory) ApplySync(context.Context, link.SyncPlan) error {
	return ErrDirectoryNotImplemented
}

// TouchLogin implements link.Directory.
func (UnimplementedDirectory) TouchLogin(context.Context, string, time.Time) error {
	return ErrDirectoryNotImplemented
}

// AppendEvent implements link.Directory.
func (UnimplementedDirectory) AppendEvent(context.Context, link.Event) error {
	return ErrDirectoryNotImplemented
}

// Config configures a Kit backed by github.com/ttec-digital-humanify/ssokit.
type Config struct {
	// StaticIssuersJSON is an optional JSON object parsed by oidc.ParseIssuers.
	StaticIssuersJSON string
	// StaticIssuers is an optional map merged on top of StaticIssuersJSON.
	StaticIssuers ssooidc.Issuers

	// Providers is an optional stored provider.Store adapted via provider.Lookup
	// and provider.Parties when IssuerLookup / Parties are not explicitly set.
	Providers provider.Store
	// IssuerLookup overrides provider.Lookup(Providers) when non-nil.
	IssuerLookup ssooidc.IssuerLookup
	// Parties overrides provider.Parties(Providers) when non-nil.
	Parties ssooidc.PartySource

	// States is the OIDC browser StateStore. Nil uses oidc.NewMemoryStates().
	States ssooidc.StateStore
	// Secrets resolves provider SecretRef values for Browser. Nil keeps public PKCE.
	Secrets func(ctx context.Context, ref string) (string, error)
	// HTTPClient is used for discovery, JWKS, and token exchange.
	HTTPClient *http.Client

	// Directory is the host link.Directory implementation. When set, Policy must
	// also be provided so a link.Linker is built.
	Directory link.Directory
	// Policy guards every IdP group mapping before granting a role.
	Policy link.ScopePolicy
	// Org optionally restricts Link matching to a single org/account.
	Org string

	// Now overrides the clock for Validator, Browser, and Linker.
	Now func() time.Time
	// Nonce optionally supplies deterministic nonces for tests.
	Nonce func() (string, error)
	// NewID optionally overrides grant and audit event ID generation in Linker.
	NewID func(time.Time) string

	// TracerProvider overrides otel.GetTracerProvider() when non-nil.
	TracerProvider trace.TracerProvider
	// MeterProvider overrides otel.GetMeterProvider() when non-nil.
	MeterProvider metric.MeterProvider
	// AuthLogins optionally reuses an existing hugo.auth.logins counter.
	AuthLogins *telemetry.Int64Counter
	// AuthDecisions optionally reuses an existing hugo.auth.decisions counter.
	AuthDecisions *telemetry.Int64Counter
	// Logger optionally records structured auth.auth_ssokit_dep audit/telemetry logs.
	Logger *slog.Logger
}

// Kit bundles ssokit's Validator, Browser, and Linker with OpenTelemetry spans
// (hugo.auth.*) and the hugo.auth.logins counter.
type Kit struct {
	validator     *ssooidc.Validator
	browser       *ssooidc.Browser
	linker        *link.Linker
	tracer        trace.Tracer
	authLogins    telemetry.Int64Counter
	authDecisions telemetry.Int64Counter
	logger        *slog.Logger
}

// New constructs a Kit from cfg.
func New(cfg Config) (*Kit, error) {
	issuers, err := ssooidc.ParseIssuers(cfg.StaticIssuersJSON)
	if err != nil {
		return nil, err
	}
	for idp, ic := range cfg.StaticIssuers {
		if strings.TrimSpace(idp) == "" || strings.TrimSpace(ic.Issuer) == "" || strings.TrimSpace(ic.Audience) == "" {
			return nil, fmt.Errorf("auth/kit: static issuer %q requires issuer and audience", idp)
		}
		if ic.GroupsClaim == "" {
			ic.GroupsClaim = ssooidc.DefaultGroupsClaim
		}
		issuers[idp] = ic
	}

	var valOpts []ssooidc.ValidatorOption
	switch {
	case cfg.IssuerLookup != nil:
		valOpts = append(valOpts, ssooidc.WithIssuerLookup(cfg.IssuerLookup))
	case cfg.Providers != nil:
		valOpts = append(valOpts, ssooidc.WithIssuerLookup(provider.Lookup(cfg.Providers)))
	}
	if cfg.HTTPClient != nil {
		valOpts = append(valOpts, ssooidc.WithHTTPClient(cfg.HTTPClient))
	}
	if cfg.Now != nil {
		valOpts = append(valOpts, ssooidc.WithClock(cfg.Now))
	}
	validator := ssooidc.NewValidator(issuers, valOpts...)

	parties := cfg.Parties
	if parties == nil && cfg.Providers != nil {
		parties = provider.Parties(cfg.Providers)
	}
	browser := ssooidc.NewBrowser(ssooidc.BrowserDeps{
		Parties: parties,
		States:  cfg.States,
		Client:  cfg.HTTPClient,
		Secrets: cfg.Secrets,
		Now:     cfg.Now,
		Nonce:   cfg.Nonce,
	})

	var linker *link.Linker
	if cfg.Directory != nil {
		linker, err = link.New(link.Config{
			Directory: cfg.Directory,
			Policy:    cfg.Policy,
			Org:       cfg.Org,
			Now:       cfg.Now,
			NewID:     cfg.NewID,
		})
		if err != nil {
			return nil, err
		}
	}

	tp := cfg.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	tracer := tp.Tracer(telemetry.InstrumentationName)

	var authLogins telemetry.Int64Counter
	if cfg.AuthLogins != nil {
		authLogins = *cfg.AuthLogins
	} else {
		mp := cfg.MeterProvider
		if mp == nil {
			mp = otel.GetMeterProvider()
		}
		authLogins, err = telemetry.NewAuthLogins(mp.Meter(telemetry.InstrumentationName))
		if err != nil {
			return nil, err
		}
	}

	var authDecisions telemetry.Int64Counter
	if cfg.AuthDecisions != nil {
		authDecisions = *cfg.AuthDecisions
	} else {
		mp := cfg.MeterProvider
		if mp == nil {
			mp = otel.GetMeterProvider()
		}
		if mp != nil {
			if ac, acErr := telemetry.NewAuthDecisions(mp.Meter(telemetry.InstrumentationName)); acErr == nil {
				authDecisions = ac
			}
		}
	}

	return &Kit{
		validator:     validator,
		browser:       browser,
		linker:        linker,
		tracer:        tracer,
		authLogins:    authLogins,
		authDecisions: authDecisions,
		logger:        cfg.Logger,
	}, nil
}

// Validator returns the underlying ssokit OIDC token validator.
func (k *Kit) Validator() *ssooidc.Validator {
	if k == nil {
		return nil
	}
	return k.validator
}

// Browser returns the underlying ssokit OIDC browser flow runner.
func (k *Kit) Browser() *ssooidc.Browser {
	if k == nil {
		return nil
	}
	return k.browser
}

// Linker returns the underlying ssokit account linker (nil if no Directory was configured).
func (k *Kit) Linker() *link.Linker {
	if k == nil {
		return nil
	}
	return k.linker
}

// Start runs ssokit Browser.Start inside span hugo.auth.start.
func (k *Kit) Start(ctx context.Context, idp, returnTo string) (string, error) {
	if k == nil || k.browser == nil {
		return "", ssooidc.ErrProviderUnavailable
	}
	idpLabel := sanitizeIDPLabel(idp)
	ctx, span := k.tracer.Start(ctx, SpanAuthStart,
		trace.WithAttributes(attribute.String("idp", idpLabel)),
	)
	defer span.End()

	authorizeURL, err := k.browser.Start(ctx, idp, returnTo)
	if err != nil {
		outcome := classifyOutcome(err)
		span.SetAttributes(attribute.String("outcome", outcome))
		span.SetStatus(codes.Error, outcome)
		k.recordLoginMetric(ctx, outcome, idpLabel)
		k.logOutcome(ctx, "", outcome, idpLabel, "start")
		return "", err
	}

	span.SetAttributes(attribute.String("outcome", OutcomeSuccess))
	span.SetStatus(codes.Ok, "")
	return authorizeURL, nil
}

// Complete runs ssokit Browser.Complete inside span hugo.auth.complete.
// Authorization codes, states, and returned id_tokens are never added to spans or logs.
func (k *Kit) Complete(ctx context.Context, code, state string) (ssooidc.Callback, error) {
	if k == nil || k.browser == nil {
		return ssooidc.Callback{}, ssooidc.ErrProviderUnavailable
	}
	ctx, span := k.tracer.Start(ctx, SpanAuthComplete)
	defer span.End()

	cb, err := k.browser.Complete(ctx, code, state)
	if err != nil {
		outcome := classifyOutcome(err)
		span.SetAttributes(
			attribute.String("idp", unknownIDP),
			attribute.String("outcome", outcome),
		)
		span.SetStatus(codes.Error, outcome)
		k.recordLoginMetric(ctx, outcome, unknownIDP)
		k.logOutcome(ctx, "", outcome, unknownIDP, "complete")
		return ssooidc.Callback{}, err
	}

	idpLabel := sanitizeIDPLabel(cb.IDP)
	span.SetAttributes(
		attribute.String("idp", idpLabel),
		attribute.String("outcome", OutcomeSuccess),
	)
	span.SetStatus(codes.Ok, "")
	return cb, nil
}

// Validate runs ssokit Validator.Validate inside span hugo.auth.validate.
// Raw id_tokens, nonces, and emails are never attached to spans or logs.
func (k *Kit) Validate(ctx context.Context, idp, rawIDToken, nonce string) (sso.Identity, error) {
	if k == nil || k.validator == nil {
		return sso.Identity{}, ssooidc.ErrInvalidToken
	}
	idpLabel := sanitizeIDPLabel(idp)
	ctx, span := k.tracer.Start(ctx, SpanAuthValidate,
		trace.WithAttributes(attribute.String("idp", idpLabel)),
	)
	defer span.End()

	id, err := k.validator.Validate(ctx, idp, rawIDToken, nonce)
	if err != nil {
		outcome := classifyOutcome(err)
		span.SetAttributes(attribute.String("outcome", outcome))
		span.SetStatus(codes.Error, outcome)
		k.recordLoginMetric(ctx, outcome, idpLabel)
		k.logOutcome(ctx, "", outcome, idpLabel, "validate")
		return sso.Identity{}, err
	}

	span.SetAttributes(attribute.String("outcome", OutcomeSuccess))
	span.SetStatus(codes.Ok, "")
	return id, nil
}

// Link runs ssokit Linker.Link inside span hugo.auth.link and increments
// hugo.auth.logins with outcome and idp. Emails are never logged on auth refusal.
func (k *Kit) Link(ctx context.Context, id sso.Identity) ([]link.Account, error) {
	idpLabel := sanitizeIDPLabel(id.IDP)
	if k == nil {
		return nil, ErrLinkerNotConfigured
	}
	ctx, span := k.tracer.Start(ctx, SpanAuthLink,
		trace.WithAttributes(attribute.String("idp", idpLabel)),
	)
	defer span.End()

	if k.linker == nil {
		span.SetAttributes(attribute.String("outcome", OutcomeError))
		span.SetStatus(codes.Error, OutcomeError)
		k.recordLoginMetric(ctx, OutcomeError, idpLabel)
		k.logOutcome(ctx, "", OutcomeError, idpLabel, "link")
		return nil, ErrLinkerNotConfigured
	}

	accounts, err := k.linker.Link(ctx, id)
	if err != nil {
		outcome := classifyOutcome(err)
		span.SetAttributes(attribute.String("outcome", outcome))
		span.SetStatus(codes.Error, outcome)
		k.recordLoginMetric(ctx, outcome, idpLabel)
		k.logOutcome(ctx, "", outcome, idpLabel, "link")
		return nil, err
	}

	span.SetAttributes(
		attribute.String("outcome", OutcomeSuccess),
		attribute.Int("account_count", len(accounts)),
	)
	span.SetStatus(codes.Ok, "")
	k.recordLoginMetric(ctx, OutcomeSuccess, idpLabel)

	accountID := ""
	if len(accounts) > 0 {
		accountID = accounts[0].Org
	}
	k.logOutcome(ctx, accountID, OutcomeSuccess, idpLabel, "link")
	return accounts, nil
}

// ValidateAndLink validates rawIDToken (checking nonce when non-empty) and
// links the resulting identity to active accounts.
func (k *Kit) ValidateAndLink(ctx context.Context, idp, rawIDToken, nonce string) (sso.Identity, []link.Account, error) {
	id, err := k.Validate(ctx, idp, rawIDToken, nonce)
	if err != nil {
		return sso.Identity{}, nil, err
	}
	accounts, err := k.Link(ctx, id)
	if err != nil {
		return sso.Identity{}, nil, err
	}
	return id, accounts, nil
}

func (k *Kit) recordLoginMetric(ctx context.Context, outcome, idp string) {
	k.authLogins.Add(
		ctx,
		1,
		attribute.String("outcome", outcome),
		attribute.String("idp", idp),
	)
	decOutcome := "deny"
	switch outcome {
	case OutcomeSuccess:
		decOutcome = "allow"
	case OutcomeProviderUnavailable, OutcomeError:
		decOutcome = "error"
	}
	k.authDecisions.Add(
		ctx,
		1,
		attribute.String("flow", "oidc_sso"),
		attribute.String("outcome", decOutcome),
	)
}

func (k *Kit) logOutcome(ctx context.Context, accountID, outcome, idp, step string) {
	if k.logger == nil {
		return
	}
	// Never log tokens, secrets, passwords, message content, or email on auth refusal.
	k.logger.InfoContext(ctx, logEventAuth,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("idp", idp),
		slog.String("step", step),
	)
}

func classifyOutcome(err error) string {
	switch {
	case err == nil:
		return OutcomeSuccess
	case errors.Is(err, ssooidc.ErrInvalidToken):
		return OutcomeInvalidToken
	case errors.Is(err, ssooidc.ErrBrowserState):
		return OutcomeInvalidState
	case errors.Is(err, ssooidc.ErrReturnTo):
		return OutcomeInvalidReturnTo
	case errors.Is(err, ssooidc.ErrProviderUnavailable):
		return OutcomeProviderUnavailable
	case errors.Is(err, link.ErrUnknownUser):
		return OutcomeUnknownUser
	case errors.Is(err, link.ErrNoActiveAccount):
		return OutcomeNoActiveAccount
	case errors.Is(err, link.ErrBindRace):
		return OutcomeBindRace
	default:
		return OutcomeError
	}
}

func sanitizeIDPLabel(idp string) string {
	s := strings.ToLower(strings.TrimSpace(idp))
	if s == "" || !provider.IDPPattern.MatchString(s) {
		return unknownIDP
	}
	return s
}
