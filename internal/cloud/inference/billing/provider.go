// Package billing implements HUGO Cloud credits, hosted checkout, invoices,
// signed provider webhooks, usage reporting/export, monthly HUGO Cloud spend
// budgets, rate-card listing, and nightly provider reconciliation (INFER-CREDITS, CR-012).
package billing

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultWebhookSecretRef is the scheme-prefixed ports.Secrets reference used
	// to verify signed billing webhooks (see pkg/ports/secrets.go and
	// docs/spec/CONFIG-KEYS.md).
	DefaultWebhookSecretRef = "env:BILLING_WEBHOOK_SECRET"

	// DefaultWebhookSecretGSMRef and DefaultWebhookSecretGSMID are the GCP
	// Secret Manager fallback references used in non-local cloud deployments
	// when env:BILLING_WEBHOOK_SECRET is unset (CR-042).
	DefaultWebhookSecretGSMRef = "gsm:BILLING_WEBHOOK_SECRET"
	DefaultWebhookSecretGSMID  = "hugo-billing-webhook-secret"

	// HeaderHugoSignature carries HMAC-SHA256 webhook signatures (`sha256=<hex>`).
	HeaderHugoSignature = "X-Hugo-Signature"

	// HeaderStripeSignature carries Stripe-compatible webhook signatures (`t=<unix>,v1=<hex>`).
	HeaderStripeSignature = "Stripe-Signature"

	defaultCheckoutBaseURL = "https://billing.hugo.localtest.me/checkout"
	defaultSessionTTL      = 30 * time.Minute
	maxCheckoutRespBytes   = 64 << 10
)

// ErrWebhookSecretUnavailable indicates that the server-side webhook signing
// secret could not be resolved (missing, invalid secret ref, placeholder value,
// or backend error), distinct from ports.ErrBadSignature (caller signature mismatch).
var ErrWebhookSecretUnavailable = errors.New("billing: webhook secret unavailable")

var _ ports.Billing = (*HMACBillingProvider)(nil)

// ProviderConfig configures HMACBillingProvider.
type ProviderConfig struct {
	Secrets             ports.Secrets
	WebhookSecretRef    string
	FallbackSecretRefs  []string
	StaticWebhookSecret string

	// CheckoutBaseURL is the hosted checkout URL prefix when running without a
	// remote checkout endpoint (e.g. local compose or unit tests).
	CheckoutBaseURL string

	// CheckoutEndpoint optionally points at a hugo-fakes or external checkout
	// double (`POST <CheckoutEndpoint>`) to create sessions over HTTP.
	CheckoutEndpoint string
	HTTPClient       *http.Client

	// StripeTolerance optionally bounds timestamp skew on Stripe-Signature
	// headers. Zero disables replay-window enforcement (useful for static fixtures).
	StripeTolerance time.Duration

	Clock ports.Clock
}

// HMACBillingProvider implements ports.Billing using HMAC-SHA256 webhook
// verification (supporting both X-Hugo-Signature and Stripe-Signature formats)
// and configurable hosted checkout sessions (local or hugo-fakes HTTP double;
// zero live vendor SDKs).
type HMACBillingProvider struct {
	secrets            ports.Secrets
	webhookSecretRef   string
	fallbackSecretRefs []string
	staticSecret       string
	checkoutBaseURL    string
	checkoutEndpoint   string
	httpClient         *http.Client
	stripeTolerance    time.Duration
	clock              ports.Clock

	mu        sync.Mutex
	byIdemKey map[string]ports.BillingCheckoutSession
}

// NewHMACBillingProvider creates a provider implementing ports.Billing.
func NewHMACBillingProvider(cfg ProviderConfig) *HMACBillingProvider {
	ref := strings.TrimSpace(cfg.WebhookSecretRef)
	if ref == "" {
		ref = DefaultWebhookSecretRef
	}
	var fallbacks []string
	if len(cfg.FallbackSecretRefs) > 0 {
		seen := make(map[string]struct{}, len(cfg.FallbackSecretRefs))
		for _, r := range cfg.FallbackSecretRefs {
			trimmed := strings.TrimSpace(r)
			if trimmed == "" || trimmed == ref {
				continue
			}
			if _, dup := seen[trimmed]; dup {
				continue
			}
			seen[trimmed] = struct{}{}
			fallbacks = append(fallbacks, trimmed)
		}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.CheckoutBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultCheckoutBaseURL
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &HMACBillingProvider{
		secrets:            cfg.Secrets,
		webhookSecretRef:   ref,
		fallbackSecretRefs: fallbacks,
		staticSecret:       cfg.StaticWebhookSecret,
		checkoutBaseURL:    baseURL,
		checkoutEndpoint:   strings.TrimSpace(cfg.CheckoutEndpoint),
		httpClient:         client,
		stripeTolerance:    cfg.StripeTolerance,
		clock:              clk,
		byIdemKey:          make(map[string]ports.BillingCheckoutSession),
	}
}

// SignHugoWebhook computes the canonical `sha256=<hex>` HMAC-SHA256 signature
// header for payload using secret.
func SignHugoWebhook(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// SignStripeWebhook computes a Stripe-compatible `t=<unix>,v1=<hex>` signature
// header for payload at ts using secret.
func SignStripeWebhook(secret string, ts time.Time, payload []byte) string {
	unixStr := strconv.FormatInt(ts.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(unixStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return fmt.Sprintf("t=%s,v1=%s", unixStr, hex.EncodeToString(mac.Sum(nil)))
}

// CreateCheckout creates a hosted checkout session for prepaid HUGO Cloud credits.
func (p *HMACBillingProvider) CreateCheckout(ctx context.Context, req ports.BillingCheckoutRequest) (ports.BillingCheckoutSession, error) {
	if err := ctx.Err(); err != nil {
		return ports.BillingCheckoutSession{}, err
	}
	acctID := strings.TrimSpace(req.AccountID)
	if acctID == "" || req.AmountMicros <= 0 {
		return ports.BillingCheckoutSession{}, fmt.Errorf("%w: account_id and positive amount_micros are required", ports.ErrInvalidInput)
	}
	currency := strings.ToLower(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = "usd"
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	cacheKey := acctID + "|" + idemKey
	if idemKey != "" {
		p.mu.Lock()
		if existing, ok := p.byIdemKey[cacheKey]; ok {
			p.mu.Unlock()
			return existing, nil
		}
		p.mu.Unlock()
	}

	if p.checkoutEndpoint != "" {
		sess, err := p.createRemoteCheckout(ctx, req, currency)
		if err != nil {
			return ports.BillingCheckoutSession{}, err
		}
		if idemKey != "" {
			p.mu.Lock()
			p.byIdemKey[cacheKey] = sess
			p.mu.Unlock()
		}
		return sess, nil
	}

	now := p.clock.Now().UTC()
	id := "cs_" + storebilling.NewULID(now)
	u := p.checkoutBaseURL + "/" + url.PathEscape(id)
	sess := ports.BillingCheckoutSession{
		ID:        id,
		URL:       u,
		ExpiresAt: now.Add(defaultSessionTTL),
	}
	if idemKey != "" {
		p.mu.Lock()
		p.byIdemKey[cacheKey] = sess
		p.mu.Unlock()
	}
	return sess, nil
}

func (p *HMACBillingProvider) createRemoteCheckout(ctx context.Context, req ports.BillingCheckoutRequest, currency string) (ports.BillingCheckoutSession, error) {
	body := map[string]any{
		"account_id":    strings.TrimSpace(req.AccountID),
		"amount_micros": req.AmountMicros,
		"currency":      currency,
		"success_url":   strings.TrimSpace(req.SuccessURL),
		"cancel_url":    strings.TrimSpace(req.CancelURL),
		"metadata":      req.Metadata,
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return ports.BillingCheckoutSession{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.checkoutEndpoint, bytes.NewReader(raw))
	if err != nil {
		return ports.BillingCheckoutSession{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if k := strings.TrimSpace(req.IdempotencyKey); k != "" {
		httpReq.Header.Set("Idempotency-Key", k)
	}

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return ports.BillingCheckoutSession{}, fmt.Errorf("%w: checkout provider request failed", ports.ErrUpstreamUnavailable)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxCheckoutRespBytes))
	if err != nil {
		return ports.BillingCheckoutSession{}, fmt.Errorf("%w: checkout provider response read failed", ports.ErrUpstreamUnavailable)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.BillingCheckoutSession{}, fmt.Errorf("%w: checkout provider returned HTTP %d", ports.ErrUpstreamUnavailable, resp.StatusCode)
	}

	var decoded struct {
		ID        string     `json:"id"`
		URL       string     `json:"url"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(respBytes, &decoded); err != nil {
		return ports.BillingCheckoutSession{}, fmt.Errorf("%w: invalid checkout provider response", ports.ErrUpstreamUnavailable)
	}
	id := strings.TrimSpace(decoded.ID)
	checkoutURL := strings.TrimSpace(decoded.URL)
	if id == "" || checkoutURL == "" {
		return ports.BillingCheckoutSession{}, fmt.Errorf("%w: checkout provider omitted session id or url", ports.ErrUpstreamUnavailable)
	}
	exp := p.clock.Now().UTC().Add(defaultSessionTTL)
	if decoded.ExpiresAt != nil && !decoded.ExpiresAt.IsZero() {
		exp = decoded.ExpiresAt.UTC()
	}
	return ports.BillingCheckoutSession{
		ID:        id,
		URL:       checkoutURL,
		ExpiresAt: exp,
	}, nil
}

// VerifyWebhook validates the cryptographic HMAC-SHA256 webhook signature and
// parses the provider webhook payload into a canonical BillingWebhookEvent.
func (p *HMACBillingProvider) VerifyWebhook(ctx context.Context, req ports.BillingWebhookRequest) (ports.BillingWebhookEvent, error) {
	if err := ctx.Err(); err != nil {
		return ports.BillingWebhookEvent{}, err
	}
	secret, err := p.resolveWebhookSecret(ctx)
	if err != nil {
		return ports.BillingWebhookEvent{}, err
	}

	sig := strings.TrimSpace(req.Signature)
	stripeSig := ""
	if req.Headers != nil {
		if sig == "" {
			sig = strings.TrimSpace(req.Headers.Get(HeaderHugoSignature))
		}
		stripeSig = strings.TrimSpace(req.Headers.Get(HeaderStripeSignature))
	}

	verified := false
	if sig != "" {
		if strings.Contains(sig, "v1=") {
			verified = p.verifyStripeSignature(secret, sig, req.Body)
		} else {
			verified = verifyHugoSignature(secret, sig, req.Body)
		}
	}
	if !verified && stripeSig != "" {
		verified = p.verifyStripeSignature(secret, stripeSig, req.Body)
	}
	if !verified {
		return ports.BillingWebhookEvent{}, ports.ErrBadSignature
	}

	return parseWebhookEvent(req.Body, p.clock.Now().UTC())
}

func (p *HMACBillingProvider) resolveWebhookSecret(ctx context.Context) (string, error) {
	staticSecret := strings.TrimSpace(p.staticSecret)
	usableStatic := staticSecret != "" && !strings.HasPrefix(staticSecret, "__GENERATE")

	if p.secrets != nil && p.webhookSecretRef != "" {
		if _, parseErr := ports.ParseSecretRef(p.webhookSecretRef); parseErr != nil {
			if usableStatic {
				return staticSecret, nil
			}
			return "", fmt.Errorf("%w: %w", ErrWebhookSecretUnavailable, parseErr)
		}
		raw, err := p.secrets.Get(ctx, p.webhookSecretRef)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				if fallback, ok := p.resolveFallbackWebhookSecrets(ctx); ok {
					return fallback, nil
				}
				if usableStatic {
					return staticSecret, nil
				}
			}
			return "", fmt.Errorf("%w: %w", ErrWebhookSecretUnavailable, err)
		}
		s := strings.TrimSpace(raw)
		if strings.HasPrefix(strings.ToLower(s), "gsm:") {
			indirectRef := "gsm:" + strings.TrimSpace(s[4:])
			if resolved, ok := p.resolveSingleGSMRef(ctx, indirectRef); ok {
				return resolved, nil
			}
			// Explicit gsm: override on the primary ref must fail closed rather
			// than silently falling back to default GSM or static secrets.
			return "", fmt.Errorf("%w: unresolved gsm secret reference", ErrWebhookSecretUnavailable)
		}
		if s == "" {
			if fallback, ok := p.resolveFallbackWebhookSecrets(ctx); ok {
				return fallback, nil
			}
			if usableStatic {
				return staticSecret, nil
			}
			return "", fmt.Errorf("%w: empty or placeholder secret", ErrWebhookSecretUnavailable)
		}
		if strings.HasPrefix(s, "__GENERATE") {
			if usableStatic {
				return staticSecret, nil
			}
			return "", fmt.Errorf("%w: empty or placeholder secret", ErrWebhookSecretUnavailable)
		}
		return s, nil
	}
	if usableStatic {
		return staticSecret, nil
	}
	return "", fmt.Errorf("%w: webhook secret not configured", ErrWebhookSecretUnavailable)
}

func (p *HMACBillingProvider) resolveFallbackWebhookSecrets(ctx context.Context) (string, bool) {
	if p.secrets == nil || len(p.fallbackSecretRefs) == 0 {
		return "", false
	}
	for _, ref := range p.fallbackSecretRefs {
		if resolved, ok := p.resolveSingleGSMRef(ctx, ref); ok {
			return resolved, true
		}
	}
	return "", false
}

func (p *HMACBillingProvider) resolveSingleGSMRef(ctx context.Context, ref string) (string, bool) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", false
	}
	raw, err := p.secrets.Get(ctx, parsed.String())
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "__GENERATE") || strings.HasPrefix(strings.ToLower(s), "gsm:") {
		return "", false
	}
	return s, true
}

func verifyHugoSignature(secret, headerVal string, payload []byte) bool {
	trimmed := strings.TrimSpace(headerVal)
	trimmed = strings.TrimPrefix(trimmed, "sha256=")
	providedBytes, err := hex.DecodeString(trimmed)
	if err != nil || len(providedBytes) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return hmac.Equal(mac.Sum(nil), providedBytes)
}

func (p *HMACBillingProvider) verifyStripeSignature(secret, headerVal string, payload []byte) bool {
	var tsStr string
	var sigs []string
	for _, part := range strings.Split(headerVal, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		switch k {
		case "t":
			tsStr = v
		case "v1":
			if v != "" {
				sigs = append(sigs, v)
			}
		}
	}
	if tsStr == "" || len(sigs) == 0 {
		return false
	}
	tsUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || tsUnix <= 0 {
		return false
	}
	if p.stripeTolerance > 0 {
		skew := p.clock.Now().UTC().Sub(time.Unix(tsUnix, 0).UTC())
		if skew < 0 {
			skew = -skew
		}
		if skew > p.stripeTolerance {
			return false
		}
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(tsStr))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	expected := mac.Sum(nil)
	for _, s := range sigs {
		decoded, decErr := hex.DecodeString(s)
		if decErr != nil || len(decoded) != sha256.Size {
			continue
		}
		if hmac.Equal(expected, decoded) {
			return true
		}
	}
	return false
}

func parseWebhookEvent(body []byte, now time.Time) (ports.BillingWebhookEvent, error) {
	var raw struct {
		EventID           string     `json:"event_id"`
		ID                string     `json:"id"`
		Type              string     `json:"type"`
		AccountID         string     `json:"account_id"`
		CheckoutSessionID string     `json:"checkout_session_id"`
		ProviderRef       string     `json:"provider_ref"`
		AmountMicros      int64      `json:"amount_micros"`
		Currency          string     `json:"currency"`
		OccurredAt        *time.Time `json:"occurred_at"`
		Created           int64      `json:"created"`
		Data              *struct {
			Object struct {
				ID                string            `json:"id"`
				AmountTotal       int64             `json:"amount_total"`
				AmountPaid        int64             `json:"amount_paid"`
				AmountMicros      int64             `json:"amount_micros"`
				Currency          string            `json:"currency"`
				ClientReferenceID string            `json:"client_reference_id"`
				AccountID         string            `json:"account_id"`
				Metadata          map[string]string `json:"metadata"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ports.BillingWebhookEvent{}, fmt.Errorf("%w: invalid webhook JSON payload", ports.ErrInvalidInput)
	}

	ev := ports.BillingWebhookEvent{
		EventID:           firstNonEmpty(raw.EventID, raw.ID),
		Type:              strings.TrimSpace(raw.Type),
		AccountID:         strings.TrimSpace(raw.AccountID),
		CheckoutSessionID: strings.TrimSpace(raw.CheckoutSessionID),
		ProviderRef:       strings.TrimSpace(raw.ProviderRef),
		AmountMicros:      raw.AmountMicros,
		Currency:          strings.ToLower(strings.TrimSpace(raw.Currency)),
		OccurredAt:        now.UTC(),
		RawPayload:        append([]byte(nil), body...),
	}
	if raw.OccurredAt != nil && !raw.OccurredAt.IsZero() {
		ev.OccurredAt = raw.OccurredAt.UTC()
	} else if raw.Created > 0 {
		ev.OccurredAt = time.Unix(raw.Created, 0).UTC()
	}

	if raw.Data != nil {
		obj := raw.Data.Object
		if ev.CheckoutSessionID == "" {
			ev.CheckoutSessionID = strings.TrimSpace(obj.ID)
		}
		if ev.AccountID == "" {
			ev.AccountID = firstNonEmpty(obj.AccountID, obj.Metadata["account_id"], obj.ClientReferenceID)
		}
		if ev.Currency == "" {
			ev.Currency = strings.ToLower(strings.TrimSpace(obj.Currency))
		}
		if ev.AmountMicros == 0 {
			if obj.AmountMicros > 0 {
				ev.AmountMicros = obj.AmountMicros
			} else if v := strings.TrimSpace(obj.Metadata["amount_micros"]); v != "" {
				if parsed, err := strconv.ParseInt(v, 10, 64); err == nil && parsed > 0 {
					ev.AmountMicros = parsed
				}
			} else if obj.AmountTotal > 0 {
				// Stripe amounts are integer minor units (USD cents = 10,000 micros).
				ev.AmountMicros = obj.AmountTotal * 10_000
			} else if obj.AmountPaid > 0 {
				ev.AmountMicros = obj.AmountPaid * 10_000
			}
		}
	}

	if ev.ProviderRef == "" {
		ev.ProviderRef = firstNonEmpty(ev.CheckoutSessionID, ev.EventID)
	}
	if ev.Currency == "" {
		ev.Currency = "usd"
	}

	if ev.EventID == "" || ev.Type == "" {
		return ports.BillingWebhookEvent{}, fmt.Errorf("%w: webhook event_id and type are required", ports.ErrInvalidInput)
	}
	if ev.AmountMicros < 0 {
		return ports.BillingWebhookEvent{}, fmt.Errorf("%w: webhook amount_micros must be non-negative", ports.ErrInvalidInput)
	}
	return ev, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
