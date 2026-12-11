package oidc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/coreos/go-oidc/v3/oidc"
)

// ProbeIssuer runs OIDC discovery for issuer and fetches its JWKS. A missing jwks_uri, a failed
// fetch, or a document without a keys array is ErrInvalidToken. The client may be nil.
func ProbeIssuer(ctx context.Context, issuer string, client *http.Client) error {
	if client == nil {
		client = &http.Client{Timeout: DiscoveryTimeout}
	}
	dctx, cancel := context.WithTimeout(ctx, DiscoveryTimeout)
	defer cancel()
	p, err := oidc.NewProvider(oidc.ClientContext(dctx, client), issuer)
	if err != nil {
		return fmt.Errorf("%w: discovery: %v", ErrInvalidToken, err)
	}
	var meta struct {
		JWKSURI string `json:"jwks_uri"`
	}
	if err := p.Claims(&meta); err != nil || meta.JWKSURI == "" {
		return fmt.Errorf("%w: discovery has no jwks_uri", ErrInvalidToken)
	}
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, meta.JWKSURI, nil)
	if err != nil {
		return fmt.Errorf("%w: jwks: %v", ErrInvalidToken, err)
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: jwks: %v", ErrInvalidToken, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: jwks: %v", ErrInvalidToken, err)
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: jwks status %d", ErrInvalidToken, res.StatusCode)
	}
	var keys struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(body, &keys); err != nil || keys.Keys == nil {
		return fmt.Errorf("%w: jwks has no keys array", ErrInvalidToken)
	}
	return nil
}
