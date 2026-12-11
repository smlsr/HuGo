package ports

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// ErrBadSignature is returned when a webhook, inbound email, or signed artifact
// fails cryptographic signature verification.
var ErrBadSignature = errors.New("ports: bad signature")

// BillingCheckoutRequest requests creation of a hosted checkout session to purchase
// prepaid credit for an account. Amounts are expressed in micro-units of Currency
// (1,000,000 micros = 1.00 unit, e.g. USD).
type BillingCheckoutRequest struct {
	AccountID      string
	AmountMicros   int64
	Currency       string
	SuccessURL     string
	CancelURL      string
	IdempotencyKey string
	Metadata       map[string]string
}

// BillingCheckoutSession describes a provider-hosted checkout session returned to
// the caller for user redirection.
type BillingCheckoutSession struct {
	ID        string
	URL       string
	ExpiresAt time.Time
}

// BillingWebhookRequest carries the raw HTTP webhook payload and signature metadata
// delivered by the billing provider. Callers may supply the signature explicitly
// via Signature or leave it in Headers for provider-specific extraction.
type BillingWebhookRequest struct {
	Headers   http.Header
	Signature string
	Body      []byte
}

// BillingWebhookEvent is a verified billing provider notification used to credit
// account balances and reconcile invoices idempotently by EventID.
type BillingWebhookEvent struct {
	EventID           string    `json:"event_id"`
	Type              string    `json:"type"`
	AccountID         string    `json:"account_id"`
	CheckoutSessionID string    `json:"checkout_session_id,omitempty"`
	ProviderRef       string    `json:"provider_ref,omitempty"`
	AmountMicros      int64     `json:"amount_micros"`
	Currency          string    `json:"currency"`
	OccurredAt        time.Time `json:"occurred_at"`
	RawPayload        []byte    `json:"-"`
}

// Billing abstracts the external payment and checkout provider for HUGO Inference
// and compute credit purchases. VerifyWebhook must return ErrBadSignature when the
// provider signature is missing or invalid.
type Billing interface {
	CreateCheckout(ctx context.Context, req BillingCheckoutRequest) (BillingCheckoutSession, error)
	VerifyWebhook(ctx context.Context, req BillingWebhookRequest) (BillingWebhookEvent, error)
}
