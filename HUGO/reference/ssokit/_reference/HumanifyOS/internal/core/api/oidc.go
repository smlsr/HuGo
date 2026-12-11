package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lib/pq"

	"bitbucket.org/ttec/humanifyos/internal/core/auth/sso"
	"bitbucket.org/ttec/humanifyos/internal/core/store"
	"bitbucket.org/ttec/humanifyos/pkg/common"
	"bitbucket.org/ttec/humanifyos/pkg/lib/httpserver"
	"bitbucket.org/ttec/humanifyos/pkg/lib/sso/provider"
)

// OIDCCatalog is the provider store the maintenance routes use. *store.Store implements it.
type OIDCCatalog interface {
	ListOIDCProviders(ctx context.Context) ([]store.OIDCProvider, error)
	CreateOIDCProvider(ctx context.Context, row store.OIDCProvider) (store.OIDCProvider, error)
	PatchOIDCProvider(ctx context.Context, id string, fields map[string]any) (store.OIDCProvider, error)
	GetOIDCProvider(ctx context.Context, id string) (store.OIDCProvider, error)
}

const (
	oidcCollection = "/oidc-providers"
	oidcItem       = "/oidc-providers/{id}"
	oidcTest       = "/oidc-providers/{id}:test"
)

var (
	oidcIDPPattern   = provider.IDPPattern
	oidcClaimPattern = provider.ClaimPattern
	// A Secret Manager resource name, secret key (e.g. TTECD_SSO_DEV or hos-dev-…), or secret value.
	oidcSecretRefPattern = provider.SecretRefPattern
	oidcCreateKeys       = map[string]bool{
		"enterprise_id": true, "client_id": true, "idp": true, "issuer": true, "audience": true,
		"scopes": true, "groups_claim": true, "redirect_uris": true, "secret_ref": true, "enabled": true,
	}
	oidcPatchKeys = map[string]bool{
		"client_id": true, "issuer": true, "audience": true, "scopes": true, "groups_claim": true,
		"redirect_uris": true, "secret_ref": true, "enabled": true,
	}
)

func init() { Register("oidc", mountOIDC) }

func (s *Server) oidcCatalog() OIDCCatalog {
	if s.deps.OIDC != nil {
		return s.deps.OIDC
	}
	if s.deps.Store != nil {
		return s.deps.Store
	}
	return nil
}

func mountOIDC(r chi.Router, s *Server) {
	if s.oidcCatalog() == nil {
		return
	}
	a := &oidcAPI{s: s}
	create := http.Handler(http.HandlerFunc(a.create))
	if s.deps.Idempotency != nil {
		create = s.Idempotent(create)
	}
	create = requireIdempotencyKey(create)
	r.Method(http.MethodGet, oidcCollection, http.HandlerFunc(a.list))
	r.Method(http.MethodPost, oidcCollection, create)
	r.Method(http.MethodPatch, oidcItem, http.HandlerFunc(a.patch))
	r.Method(http.MethodPost, oidcTest, http.HandlerFunc(a.test))
}

type oidcAPI struct{ s *Server }

type oidcView struct {
	ID           string   `json:"id"`
	EnterpriseID string   `json:"enterprise_id"`
	ClientID     *string  `json:"client_id,omitempty"`
	IDP          string   `json:"idp"`
	Issuer       string   `json:"issuer"`
	Audience     string   `json:"audience"`
	Scopes       []string `json:"scopes"`
	GroupsClaim  string   `json:"groups_claim"`
	RedirectURIs []string `json:"redirect_uris"`
	SecretRef    *string  `json:"secret_ref,omitempty"`
	SecretSet    bool     `json:"secret_set"`
	Enabled      bool     `json:"enabled"`
}

func oidcToView(row store.OIDCProvider) oidcView {
	scopes := []string(row.Scopes)
	if scopes == nil {
		scopes = []string{}
	}
	uris := []string(row.RedirectURIs)
	if uris == nil {
		uris = []string{}
	}
	return oidcView{
		ID: row.ID, EnterpriseID: row.EnterpriseID, ClientID: row.ClientID, IDP: row.IDP,
		Issuer: row.Issuer, Audience: row.Audience, Scopes: scopes, GroupsClaim: row.GroupsClaim,
		RedirectURIs: uris, SecretRef: row.SecretRef, SecretSet: row.SecretSet, Enabled: row.Enabled,
	}
}

// list is GET /v1/core/oidc-providers. The body is the provider rows and never includes secret_ref.
//
// Errors: 500 internal.
func (a *oidcAPI) list(w http.ResponseWriter, r *http.Request) {
	rows, err := a.s.oidcCatalog().ListOIDCProviders(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := make([]oidcView, 0, len(rows))
	for _, row := range rows {
		out = append(out, oidcToView(row))
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"providers": out})
}

// create is POST /v1/core/oidc-providers. A secret_ref is stored as a reference and omitted from
// the response. A raw client secret is refused.
//
// Errors: 422 validation_failed, 409 code_taken, 422 parent_mismatch, 500 internal.
func (a *oidcAPI) create(w http.ResponseWriter, r *http.Request) {
	fields, err := oidcRead(r, oidcCreateKeys)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	row, err := oidcRowFromCreate(fields)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	saved, err := a.s.oidcCatalog().CreateOIDCProvider(r.Context(), row)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusCreated, oidcToView(saved))
}

// patch is PATCH /v1/core/oidc-providers/{id}. An unknown id is 404 not_found. An empty body is
// 422 validation_failed.
//
// Errors: 404 not_found, 422 validation_failed, 409 code_taken, 500 internal.
func (a *oidcAPI) patch(w http.ResponseWriter, r *http.Request) {
	fields, err := oidcRead(r, oidcPatchKeys)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if len(fields) == 0 {
		a.fail(w, r, common.ErrValidationFailed().WithMessage("nothing to update"))
		return
	}
	patch, err := oidcPatchFields(fields)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	saved, err := a.s.oidcCatalog().PatchOIDCProvider(r.Context(), chi.URLParam(r, "id"), patch)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, oidcToView(saved))
}

// test is POST /v1/core/oidc-providers/{id}:test. It runs OIDC discovery and a JWKS fetch. An
// unknown id is 404 not_found. A failed probe is 422 validation_failed.
//
// Errors: 404 not_found, 422 validation_failed, 500 internal.
func (a *oidcAPI) test(w http.ResponseWriter, r *http.Request) {
	row, err := a.s.oidcCatalog().GetOIDCProvider(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if err := sso.ProbeIssuer(r.Context(), row.Issuer, nil); err != nil {
		a.fail(w, r, common.ErrValidationFailed().WithMessage("oidc discovery or jwks fetch failed"))
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "issuer": row.Issuer})
}

func (a *oidcAPI) fail(w http.ResponseWriter, r *http.Request, err error) {
	var perr *common.Error
	switch {
	case errors.As(err, &perr):
		common.WriteHTTP(w, perr)
	case errors.Is(err, store.ErrNotFound):
		common.WriteHTTP(w, common.ErrNotFound())
	case errors.Is(err, store.ErrConflict):
		common.WriteHTTP(w, common.ErrCodeTaken().WithMessage("an OIDC provider already holds this idp"))
	case errors.Is(err, store.ErrParentNotFound):
		common.WriteHTTP(w, common.ErrParentMismatch())
	case errors.Is(err, store.ErrNoDatabase):
		common.WriteHTTP(w, common.ErrInternal().WithMessage("database is not configured"))
	default:
		a.s.Log().Req(r.Context()).Error().Err(err).Str("route", r.URL.Path).Msg("core-api: oidc")
		common.WriteHTTP(w, common.ErrInternal())
	}
}

func oidcRead(r *http.Request, allowed map[string]bool) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := httpserver.ReadJSON(r, 0, &raw); err != nil {
		return nil, err
	}
	for key := range raw {
		if key == "client_secret" || key == "secret" || key == "secret_set" {
			return nil, common.ErrValidationFailed().WithMessage(key + " is not accepted")
		}
		if !allowed[key] {
			return nil, common.ErrValidationFailed().WithMessage(key + " is not a provider field")
		}
	}
	return raw, nil
}

func oidcRowFromCreate(raw map[string]json.RawMessage) (store.OIDCProvider, error) {
	var row store.OIDCProvider
	ent, err := oidcString(raw, "enterprise_id", true)
	if err != nil {
		return row, err
	}
	idp, err := oidcString(raw, "idp", true)
	if err != nil {
		return row, err
	}
	if !oidcIDPPattern.MatchString(idp) {
		return row, common.ErrValidationFailed().WithMessage("idp must be a short lowercase slug")
	}
	issuer, err := oidcString(raw, "issuer", true)
	if err != nil {
		return row, err
	}
	if err := oidcURL(issuer, "issuer"); err != nil {
		return row, err
	}
	audience, err := oidcString(raw, "audience", true)
	if err != nil {
		return row, err
	}
	if strings.TrimSpace(audience) == "" || strings.ContainsAny(audience, " \t\n") {
		return row, common.ErrValidationFailed().WithMessage("audience is the OIDC client id")
	}
	scopes := provider.DefaultScopes()
	if _, ok := raw["scopes"]; ok {
		scopes, err = oidcStrings(raw, "scopes")
		if err != nil {
			return row, err
		}
	}
	if !containsString(scopes, "openid") {
		return row, common.ErrValidationFailed().WithMessage("scopes must include openid")
	}
	claim := provider.DefaultGroupsClaim
	if _, ok := raw["groups_claim"]; ok {
		claim, err = oidcString(raw, "groups_claim", true)
		if err != nil {
			return row, err
		}
		if !oidcClaimPattern.MatchString(claim) {
			return row, common.ErrValidationFailed().WithMessage("groups_claim must be a claim name")
		}
	}
	var uris []string
	if _, ok := raw["redirect_uris"]; ok {
		uris, err = oidcStrings(raw, "redirect_uris")
		if err != nil {
			return row, err
		}
		for _, u := range uris {
			if err := oidcURL(u, "redirect_uris"); err != nil {
				return row, err
			}
		}
	}
	var clientID *string
	if v, ok := raw["client_id"]; ok && string(v) != "null" {
		s, err := oidcString(raw, "client_id", true)
		if err != nil {
			return row, err
		}
		clientID = &s
	}
	enabled := false
	if _, ok := raw["enabled"]; ok {
		enabled, err = oidcBool(raw, "enabled")
		if err != nil {
			return row, err
		}
	}
	var secret *string
	secretSet := false
	if _, ok := raw["secret_ref"]; ok {
		ref, err := oidcString(raw, "secret_ref", false)
		if err != nil {
			return row, err
		}
		if ref != "" {
			if !oidcSecretRefPattern.MatchString(ref) {
				return row, common.ErrValidationFailed().WithMessage("secret_ref must not contain whitespace").WithPointer("/secret_ref")
			}
			secret, secretSet = &ref, true
		}
	}
	row = store.OIDCProvider{
		EnterpriseID: ent, ClientID: clientID, IDP: idp, Issuer: issuer, Audience: audience,
		Scopes: pq.StringArray(scopes), GroupsClaim: claim, RedirectURIs: pq.StringArray(uris),
		SecretRef: secret, SecretSet: secretSet, Enabled: enabled,
	}
	return row, nil
}

func oidcPatchFields(raw map[string]json.RawMessage) (map[string]any, error) {
	out := map[string]any{}
	if _, ok := raw["client_id"]; ok {
		if string(raw["client_id"]) == "null" {
			out["client_id"] = nil
		} else {
			s, err := oidcString(raw, "client_id", true)
			if err != nil {
				return nil, err
			}
			out["client_id"] = s
		}
	}
	if _, ok := raw["issuer"]; ok {
		s, err := oidcString(raw, "issuer", true)
		if err != nil {
			return nil, err
		}
		if err := oidcURL(s, "issuer"); err != nil {
			return nil, err
		}
		out["issuer"] = s
	}
	if _, ok := raw["audience"]; ok {
		s, err := oidcString(raw, "audience", true)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(s) == "" {
			return nil, common.ErrValidationFailed().WithMessage("audience is the OIDC client id")
		}
		out["audience"] = s
	}
	if _, ok := raw["scopes"]; ok {
		ss, err := oidcStrings(raw, "scopes")
		if err != nil {
			return nil, err
		}
		if !containsString(ss, "openid") {
			return nil, common.ErrValidationFailed().WithMessage("scopes must include openid")
		}
		out["scopes"] = pq.StringArray(ss)
	}
	if _, ok := raw["groups_claim"]; ok {
		s, err := oidcString(raw, "groups_claim", true)
		if err != nil {
			return nil, err
		}
		if !oidcClaimPattern.MatchString(s) {
			return nil, common.ErrValidationFailed().WithMessage("groups_claim must be a claim name")
		}
		out["groups_claim"] = s
	}
	if _, ok := raw["redirect_uris"]; ok {
		ss, err := oidcStrings(raw, "redirect_uris")
		if err != nil {
			return nil, err
		}
		for _, u := range ss {
			if err := oidcURL(u, "redirect_uris"); err != nil {
				return nil, err
			}
		}
		out["redirect_uris"] = pq.StringArray(ss)
	}
	if _, ok := raw["enabled"]; ok {
		b, err := oidcBool(raw, "enabled")
		if err != nil {
			return nil, err
		}
		out["enabled"] = b
	}
	if _, ok := raw["secret_ref"]; ok {
		ref, err := oidcString(raw, "secret_ref", false)
		if err != nil {
			return nil, err
		}
		if ref != "" {
			if !oidcSecretRefPattern.MatchString(ref) {
				return nil, common.ErrValidationFailed().WithMessage("secret_ref must not contain whitespace").WithPointer("/secret_ref")
			}
			out["secret_ref"] = ref
			out["secret_set"] = true
		}
	}
	return out, nil
}

func oidcString(raw map[string]json.RawMessage, key string, required bool) (string, error) {
	v, ok := raw[key]
	if !ok || string(v) == "null" {
		if required {
			return "", common.ErrValidationFailed().WithMessage(key + " is required")
		}
		return "", nil
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", common.ErrValidationFailed().WithMessage(key + " must be a string")
	}
	s = strings.TrimSpace(s)
	if required && s == "" {
		return "", common.ErrValidationFailed().WithMessage(key + " is required")
	}
	return s, nil
}

func oidcStrings(raw map[string]json.RawMessage, key string) ([]string, error) {
	var ss []string
	if err := json.Unmarshal(raw[key], &ss); err != nil {
		return nil, common.ErrValidationFailed().WithMessage(key + " must be an array of strings")
	}
	if ss == nil {
		ss = []string{}
	}
	return ss, nil
}

func oidcBool(raw map[string]json.RawMessage, key string) (bool, error) {
	var b bool
	if err := json.Unmarshal(raw[key], &b); err != nil {
		return false, common.ErrValidationFailed().WithMessage(key + " must be a boolean")
	}
	return b, nil
}

func oidcURL(raw, field string) error {
	if !provider.IsHTTPURL(raw) {
		return common.ErrValidationFailed().WithMessage(field + " must be an absolute http(s) URL")
	}
	return nil
}

func containsString(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}
