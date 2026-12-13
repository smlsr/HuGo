// Package authproviders implements GET /api/v1/auth/providers
// (`listPublicAuthProviders`) returning sanitized public login provider
// metadata for login screens before a session exists (CAP-AUTH-GMAIL-JIT).
package authproviders

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RepoNameHandler is the app.Repos key for the public auth providers handler.
	RepoNameHandler = "cloud.api.authproviders"

	logEventName = "cloud.api.authproviders"
)

var validAccountSlugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// ProviderLister fetches sanitized enabled login providers from persistence.
type ProviderLister interface {
	ListPublicProviders(ctx context.Context, accountSlug string) ([]googlejitstore.PublicProvider, error)
}

// EnvProviderLister optionally filters public login providers for the active
// runtime environment using ports.Secrets (CR-022).
type EnvProviderLister interface {
	ListPublicProvidersForEnv(ctx context.Context, accountSlug, env string, secrets ports.Secrets) ([]googlejitstore.PublicProvider, error)
}

// Config configures the public auth providers HTTP handler.
type Config struct {
	Store   ProviderLister
	Env     string
	Secrets ports.Secrets
	Logger  *slog.Logger
}

// Handler serves `GET /api/v1/auth/providers` (`listPublicAuthProviders`).
type Handler struct {
	store   ProviderLister
	env     string
	secrets ports.Secrets
	logger  *slog.Logger
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Store == nil {
		return nil, errors.New("authproviders: store is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Handler{
		store:   cfg.Store,
		env:     strings.TrimSpace(cfg.Env),
		secrets: cfg.Secrets,
		logger:  logger,
	}, nil
}

// ListPublicAuthProviders handles `GET /api/v1/auth/providers` (gen.StrictServerInterface).
func (h *Handler) ListPublicAuthProviders(
	ctx context.Context,
	req gen.ListPublicAuthProvidersRequestObject,
) (gen.ListPublicAuthProvidersResponseObject, error) {
	if h == nil || h.store == nil {
		detail := "authentication provider catalog unavailable"
		return gen.ListPublicAuthProviders503ApplicationProblemPlusJSONResponse{
			UnavailableApplicationProblemPlusJSONResponse: gen.UnavailableApplicationProblemPlusJSONResponse{
				Type:   "about:blank",
				Title:  http.StatusText(http.StatusServiceUnavailable),
				Status: http.StatusServiceUnavailable,
				Code:   httpx.CodeUnavailable,
				Detail: &detail,
			},
		}, nil
	}

	slug := ""
	if req.Params.AccountSlug != nil {
		slug = strings.ToLower(strings.TrimSpace(*req.Params.AccountSlug))
		if slug != "" && !validAccountSlugRe.MatchString(slug) {
			pointer := "/account_slug"
			detail := "account_slug must be a lowercase alphanumeric slug"
			return gen.ListPublicAuthProviders400ApplicationProblemPlusJSONResponse{
				BadRequestApplicationProblemPlusJSONResponse: gen.BadRequestApplicationProblemPlusJSONResponse{
					Type:    "about:blank",
					Title:   http.StatusText(http.StatusBadRequest),
					Status:  http.StatusBadRequest,
					Code:    httpx.CodeInvalidRequest,
					Detail:  &detail,
					Pointer: &pointer,
				},
			}, nil
		}
	}

	var (
		rows []googlejitstore.PublicProvider
		err  error
	)
	if h.env != "" {
		if envStore, ok := h.store.(EnvProviderLister); ok {
			rows, err = envStore.ListPublicProvidersForEnv(ctx, slug, h.env, h.secrets)
		} else {
			rows, err = h.store.ListPublicProviders(ctx, slug)
		}
	} else {
		rows, err = h.store.ListPublicProviders(ctx, slug)
	}
	if err != nil {
		h.logger.LogAttrs(ctx, slog.LevelError, logEventName,
			slog.String("account_id", ""),
			slog.String("outcome", "list_providers_error"),
		)
		detail := "failed to load enabled authentication providers"
		return gen.ListPublicAuthProviders500ApplicationProblemPlusJSONResponse{
			InternalApplicationProblemPlusJSONResponse: gen.InternalApplicationProblemPlusJSONResponse{
				Type:   "about:blank",
				Title:  http.StatusText(http.StatusInternalServerError),
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: &detail,
			},
		}, nil
	}

	items := make([]gen.PublicAuthProvider, 0, len(rows))
	for _, r := range rows {
		items = append(items, gen.PublicAuthProvider{
			Idp:            r.IDP,
			DisplayName:    r.DisplayName,
			ProviderPreset: gen.OidcProviderPreset(googlejitstore.NormalizePreset(r.ProviderPreset)),
			JitProvision:   r.JITProvision,
			StartUrl:       r.StartURL,
		})
	}

	version := buildinfo.FullVersion()
	return gen.ListPublicAuthProviders200JSONResponse{
		Body: gen.PublicAuthProviderList{
			Items: items,
		},
		Headers: gen.ListPublicAuthProviders200ResponseHeaders{
			XHugoVersion: &version,
		},
	}, nil
}
