package ports

import (
	"context"
	"net/http"
	"time"
)

// MailAttachment is a single binary attachment carried on an outbound or inbound email.
type MailAttachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

// MailMessage is a single outbound email sent through the configured mail provider.
type MailMessage struct {
	AccountID      string
	From           string
	To             []string
	CC             []string
	BCC            []string
	ReplyTo        string
	Subject        string
	TextBody       string
	HTMLBody       string
	Headers        map[string]string
	Attachments    []MailAttachment
	IdempotencyKey string
}

// MailReceipt confirms that the mail provider accepted a MailMessage for delivery.
type MailReceipt struct {
	ProviderMessageID string
	AcceptedAt        time.Time
}

// Mail delivers outbound email messages through a swappable provider adapter.
type Mail interface {
	Send(ctx context.Context, msg MailMessage) (MailReceipt, error)
}

// InboundMailRequest carries the raw HTTP headers and payload delivered to the
// inbound email webhook endpoint for signature verification and parsing.
type InboundMailRequest struct {
	Headers http.Header
	Body    []byte
}

// InboundMail is a verified, provider-neutral representation of an email received
// for a bot's inbound trigger address.
type InboundMail struct {
	MessageID   string            `json:"message_id"`
	From        string            `json:"from"`
	To          []string          `json:"to"`
	Subject     string            `json:"subject"`
	TextBody    string            `json:"text_body"`
	HTMLBody    string            `json:"html_body"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachments []MailAttachment  `json:"attachments,omitempty"`
	ReceivedAt  time.Time         `json:"received_at"`
}

// InboundMailVerifier authenticates and decodes inbound mail provider webhooks.
// Implementations must return ErrBadSignature when the provider signature is
// missing, malformed, or does not match the payload.
type InboundMailVerifier interface {
	Verify(ctx context.Context, req InboundMailRequest) (InboundMail, error)
}
