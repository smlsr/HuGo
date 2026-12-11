// Package fakes provides thread-safe, in-memory recording fakes for the
// outbound and upstream ports defined by CON-PORTS-MISC: ports.Push,
// ports.Mail, ports.InboundMailVerifier, ports.Billing, and
// ports.InferenceUpstream.
//
// No fake in this package performs network I/O or calls a live vendor.
package fakes

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// DefaultSignatureHeader is the HTTP header name inspected by the fake
// Billing and InboundMailVerifier implementations when verifying signatures.
const DefaultSignatureHeader = "X-Hugo-Signature"

var (
	_ ports.Push                = (*Push)(nil)
	_ ports.Mail                = (*Mail)(nil)
	_ ports.InboundMailVerifier = (*InboundMailVerifier)(nil)
	_ ports.Billing             = (*Billing)(nil)
	_ ports.InferenceUpstream   = (*InferenceUpstream)(nil)
)

// SignPayload returns a "sha256=<hex>" HMAC-SHA256 signature over payload
// using secret. Tests can use it to produce valid signatures for the fake
// Billing and InboundMailVerifier ports.
func SignPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func verifySignature(secret, provided string, payload []byte) bool {
	if secret == "" || provided == "" {
		return false
	}
	sigHex := strings.TrimPrefix(strings.TrimSpace(provided), "sha256=")
	got, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	want := mac.Sum(nil)
	return hmac.Equal(got, want)
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	return maps.Clone(in)
}

func cloneHeader(in http.Header) http.Header {
	if in == nil {
		return nil
	}
	return in.Clone()
}

func clonePushMessage(msg ports.PushMessage) ports.PushMessage {
	cp := msg
	cp.Data = cloneStringMap(msg.Data)
	if msg.Actions != nil {
		cp.Actions = slices.Clone(msg.Actions)
	}
	return cp
}

func cloneAttachments(in []ports.MailAttachment) []ports.MailAttachment {
	if in == nil {
		return nil
	}
	out := make([]ports.MailAttachment, len(in))
	for i, a := range in {
		out[i] = ports.MailAttachment{
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Content:     bytes.Clone(a.Content),
		}
	}
	return out
}

func cloneMailMessage(msg ports.MailMessage) ports.MailMessage {
	cp := msg
	cp.To = slices.Clone(msg.To)
	cp.CC = slices.Clone(msg.CC)
	cp.BCC = slices.Clone(msg.BCC)
	cp.Headers = cloneStringMap(msg.Headers)
	cp.Attachments = cloneAttachments(msg.Attachments)
	return cp
}

func cloneInboundMail(msg ports.InboundMail) ports.InboundMail {
	cp := msg
	cp.To = slices.Clone(msg.To)
	cp.Headers = cloneStringMap(msg.Headers)
	cp.Attachments = cloneAttachments(msg.Attachments)
	return cp
}

func cloneCheckoutRequest(req ports.BillingCheckoutRequest) ports.BillingCheckoutRequest {
	cp := req
	cp.Metadata = cloneStringMap(req.Metadata)
	return cp
}

func cloneWebhookEvent(ev ports.BillingWebhookEvent) ports.BillingWebhookEvent {
	cp := ev
	cp.RawPayload = bytes.Clone(ev.RawPayload)
	return cp
}

func cloneInferenceRequest(req ports.InferenceRequest) ports.InferenceRequest {
	cp := req
	cp.Headers = cloneHeader(req.Headers)
	cp.Body = bytes.Clone(req.Body)
	return cp
}

// Push is a thread-safe recording fake implementing ports.Push.
type Push struct {
	mu             sync.Mutex
	seq            int
	sent           []ports.PushMessage
	receipts       []ports.PushReceipt
	rejectedTokens map[string]struct{}
	sendErr        error
}

// NewPush returns a new empty recording Push fake.
func NewPush() *Push {
	return &Push{
		rejectedTokens: make(map[string]struct{}),
	}
}

// Send records msg and returns a deterministic PushReceipt unless the context
// is cancelled, the token is marked rejected (ports.ErrPushTokenUnregistered),
// or a send error was injected.
func (f *Push) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	if err := ctx.Err(); err != nil {
		return ports.PushReceipt{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.sendErr != nil {
		return ports.PushReceipt{}, f.sendErr
	}
	if _, rejected := f.rejectedTokens[msg.Token]; rejected {
		return ports.PushReceipt{}, ports.ErrPushTokenUnregistered
	}

	f.seq++
	receipt := ports.PushReceipt{
		ProviderMessageID: fmt.Sprintf("fake-push-%d", f.seq),
		Platform:          msg.Platform,
		AcceptedAt:        time.Now().UTC(),
	}
	f.sent = append(f.sent, clonePushMessage(msg))
	f.receipts = append(f.receipts, receipt)
	return receipt, nil
}

// Sent returns a copy of all push messages accepted by Send in call order.
func (f *Push) Sent() []ports.PushMessage {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.PushMessage, len(f.sent))
	for i, msg := range f.sent {
		out[i] = clonePushMessage(msg)
	}
	return out
}

// Receipts returns a copy of all receipts returned by Send in call order.
func (f *Push) Receipts() []ports.PushReceipt {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.receipts)
}

// RejectToken configures Send to return ports.ErrPushTokenUnregistered whenever
// called with token.
func (f *Push) RejectToken(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.rejectedTokens == nil {
		f.rejectedTokens = make(map[string]struct{})
	}
	f.rejectedTokens[token] = struct{}{}
}

// ClearRejectedTokens removes all unregistered-token rejections.
func (f *Push) ClearRejectedTokens() {
	f.mu.Lock()
	defer f.mu.Unlock()

	clear(f.rejectedTokens)
}

// SetSendError injects an error returned by subsequent Send calls. Pass nil to clear.
func (f *Push) SetSendError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sendErr = err
}

// Reset clears recorded messages, receipts, rejected tokens, and injected errors.
func (f *Push) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.seq = 0
	f.sent = nil
	f.receipts = nil
	clear(f.rejectedTokens)
	f.sendErr = nil
}

// Mail is a thread-safe recording fake implementing ports.Mail.
type Mail struct {
	mu       sync.Mutex
	seq      int
	sent     []ports.MailMessage
	receipts []ports.MailReceipt
	sendErr  error
}

// NewMail returns a new empty recording Mail fake.
func NewMail() *Mail {
	return &Mail{}
}

// Send records msg and returns a deterministic MailReceipt unless the context
// is cancelled or a send error was injected.
func (f *Mail) Send(ctx context.Context, msg ports.MailMessage) (ports.MailReceipt, error) {
	if err := ctx.Err(); err != nil {
		return ports.MailReceipt{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.sendErr != nil {
		return ports.MailReceipt{}, f.sendErr
	}

	f.seq++
	receipt := ports.MailReceipt{
		ProviderMessageID: fmt.Sprintf("fake-mail-%d", f.seq),
		AcceptedAt:        time.Now().UTC(),
	}
	f.sent = append(f.sent, cloneMailMessage(msg))
	f.receipts = append(f.receipts, receipt)
	return receipt, nil
}

// Sent returns a copy of all outbound emails accepted by Send in call order.
func (f *Mail) Sent() []ports.MailMessage {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.MailMessage, len(f.sent))
	for i, msg := range f.sent {
		out[i] = cloneMailMessage(msg)
	}
	return out
}

// Receipts returns a copy of all receipts returned by Send in call order.
func (f *Mail) Receipts() []ports.MailReceipt {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.receipts)
}

// SetSendError injects an error returned by subsequent Send calls. Pass nil to clear.
func (f *Mail) SetSendError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sendErr = err
}

// Reset clears recorded messages, receipts, and injected errors.
func (f *Mail) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.seq = 0
	f.sent = nil
	f.receipts = nil
	f.sendErr = nil
}

// InboundMailVerifier is a thread-safe recording fake implementing
// ports.InboundMailVerifier using HMAC-SHA256 signature verification.
type InboundMailVerifier struct {
	mu              sync.Mutex
	secret          string
	signatureHeader string
	verified        []ports.InboundMail
	verifyErr       error
}

// NewInboundMailVerifier returns an InboundMailVerifier fake that validates
// requests signed with secret in DefaultSignatureHeader.
func NewInboundMailVerifier(secret string) *InboundMailVerifier {
	return &InboundMailVerifier{
		secret:          secret,
		signatureHeader: DefaultSignatureHeader,
	}
}

// Verify validates the HMAC-SHA256 signature on req and decodes req.Body as
// JSON into a ports.InboundMail. Invalid or missing signatures return
// ports.ErrBadSignature without recording the message.
func (f *InboundMailVerifier) Verify(ctx context.Context, req ports.InboundMailRequest) (ports.InboundMail, error) {
	if err := ctx.Err(); err != nil {
		return ports.InboundMail{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.verifyErr != nil {
		return ports.InboundMail{}, f.verifyErr
	}

	headerName := f.signatureHeader
	if headerName == "" {
		headerName = DefaultSignatureHeader
	}
	var provided string
	if req.Headers != nil {
		provided = req.Headers.Get(headerName)
	}
	if !verifySignature(f.secret, provided, req.Body) {
		return ports.InboundMail{}, ports.ErrBadSignature
	}

	var mail ports.InboundMail
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &mail); err != nil {
			return ports.InboundMail{}, fmt.Errorf("fakes: decode inbound mail: %w", err)
		}
	}
	if mail.ReceivedAt.IsZero() {
		mail.ReceivedAt = time.Now().UTC()
	}

	f.verified = append(f.verified, cloneInboundMail(mail))
	return cloneInboundMail(mail), nil
}

// Verified returns a copy of all inbound emails accepted by Verify in call order.
func (f *InboundMailVerifier) Verified() []ports.InboundMail {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.InboundMail, len(f.verified))
	for i, msg := range f.verified {
		out[i] = cloneInboundMail(msg)
	}
	return out
}

// SetSignatureHeader overrides the HTTP header read for inbound mail signatures.
func (f *InboundMailVerifier) SetSignatureHeader(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.signatureHeader = name
}

// SetVerifyError injects an error returned by subsequent Verify calls. Pass nil to clear.
func (f *InboundMailVerifier) SetVerifyError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.verifyErr = err
}

// Reset clears recorded verified emails and injected errors while keeping the secret.
func (f *InboundMailVerifier) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.verified = nil
	f.verifyErr = nil
}

// Billing is a thread-safe recording fake implementing ports.Billing with
// HMAC-SHA256 webhook signature verification.
type Billing struct {
	mu               sync.Mutex
	seq              int
	webhookSecret    string
	signatureHeader  string
	checkouts        []ports.BillingCheckoutRequest
	sessions         []ports.BillingCheckoutSession
	verifiedWebhooks []ports.BillingWebhookEvent
	checkoutErr      error
	webhookErr       error
}

// NewBilling returns a Billing fake that validates webhook payloads signed
// with webhookSecret.
func NewBilling(webhookSecret string) *Billing {
	return &Billing{
		webhookSecret:   webhookSecret,
		signatureHeader: DefaultSignatureHeader,
	}
}

// CreateCheckout records req and returns a deterministic hosted checkout session.
func (f *Billing) CreateCheckout(ctx context.Context, req ports.BillingCheckoutRequest) (ports.BillingCheckoutSession, error) {
	if err := ctx.Err(); err != nil {
		return ports.BillingCheckoutSession{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.checkoutErr != nil {
		return ports.BillingCheckoutSession{}, f.checkoutErr
	}

	f.seq++
	id := fmt.Sprintf("chk_fake_%d", f.seq)
	session := ports.BillingCheckoutSession{
		ID:        id,
		URL:       "https://billing.fake.local/checkout/" + id,
		ExpiresAt: time.Now().UTC().Add(30 * time.Minute),
	}
	f.checkouts = append(f.checkouts, cloneCheckoutRequest(req))
	f.sessions = append(f.sessions, session)
	return session, nil
}

// VerifyWebhook validates the HMAC-SHA256 signature carried in req.Signature
// (falling back to the configured signature HTTP header in req.Headers) and
// decodes req.Body as JSON into a ports.BillingWebhookEvent. Missing or invalid
// signatures return ports.ErrBadSignature without recording the event.
func (f *Billing) VerifyWebhook(ctx context.Context, req ports.BillingWebhookRequest) (ports.BillingWebhookEvent, error) {
	if err := ctx.Err(); err != nil {
		return ports.BillingWebhookEvent{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.webhookErr != nil {
		return ports.BillingWebhookEvent{}, f.webhookErr
	}

	provided := req.Signature
	if provided == "" && req.Headers != nil {
		headerName := f.signatureHeader
		if headerName == "" {
			headerName = DefaultSignatureHeader
		}
		provided = req.Headers.Get(headerName)
	}
	if !verifySignature(f.webhookSecret, provided, req.Body) {
		return ports.BillingWebhookEvent{}, ports.ErrBadSignature
	}

	var event ports.BillingWebhookEvent
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &event); err != nil {
			return ports.BillingWebhookEvent{}, fmt.Errorf("fakes: decode billing webhook: %w", err)
		}
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	event.RawPayload = bytes.Clone(req.Body)

	f.verifiedWebhooks = append(f.verifiedWebhooks, cloneWebhookEvent(event))
	return cloneWebhookEvent(event), nil
}

// Checkouts returns a copy of all checkout requests recorded by CreateCheckout.
func (f *Billing) Checkouts() []ports.BillingCheckoutRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.BillingCheckoutRequest, len(f.checkouts))
	for i, req := range f.checkouts {
		out[i] = cloneCheckoutRequest(req)
	}
	return out
}

// Sessions returns a copy of all checkout sessions issued by CreateCheckout.
func (f *Billing) Sessions() []ports.BillingCheckoutSession {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.sessions)
}

// VerifiedWebhooks returns a copy of all webhook events accepted by VerifyWebhook.
func (f *Billing) VerifiedWebhooks() []ports.BillingWebhookEvent {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.BillingWebhookEvent, len(f.verifiedWebhooks))
	for i, ev := range f.verifiedWebhooks {
		out[i] = cloneWebhookEvent(ev)
	}
	return out
}

// SetSignatureHeader overrides the HTTP header inspected by VerifyWebhook when
// req.Signature is empty.
func (f *Billing) SetSignatureHeader(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.signatureHeader = name
}

// SetCheckoutError injects an error returned by subsequent CreateCheckout calls.
func (f *Billing) SetCheckoutError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.checkoutErr = err
}

// SetWebhookError injects an error returned by subsequent VerifyWebhook calls.
func (f *Billing) SetWebhookError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.webhookErr = err
}

// Reset clears recorded checkouts, sessions, verified webhooks, and injected errors
// while keeping the webhook secret.
func (f *Billing) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.seq = 0
	f.checkouts = nil
	f.sessions = nil
	f.verifiedWebhooks = nil
	f.checkoutErr = nil
	f.webhookErr = nil
}

// FakeInferenceReply defines a scripted reply returned by InferenceUpstream.Do.
type FakeInferenceReply struct {
	StatusCode        int
	Headers           http.Header
	Body              []byte
	UpstreamRequestID string
	Usage             *ports.InferenceUsage
	Err               error
}

// InferenceResponder is an optional dynamic handler installed on the fake
// InferenceUpstream to generate custom responses per request.
type InferenceResponder func(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error)

// InferenceUpstream is a thread-safe recording fake LLM gateway implementing
// ports.InferenceUpstream.
type InferenceUpstream struct {
	mu            sync.Mutex
	reqSeq        int
	keySeq        int
	requests      []ports.InferenceRequest
	keys          []ports.VirtualKey
	budgets       map[string]int64
	budgetUpdates []ports.VirtualKeyBudgetRequest
	replies       []FakeInferenceReply
	responder     InferenceResponder
	doErr         error
	keyErr        error
	budgetErr     error
}

// NewInferenceUpstream returns a new recording fake LLM InferenceUpstream.
func NewInferenceUpstream() *InferenceUpstream {
	return &InferenceUpstream{
		budgets: make(map[string]int64),
	}
}

// Do records req and returns either an injected error, the configured responder
// result, the next queued FakeInferenceReply, or a default deterministic
// OpenAI-compatible JSON or SSE fake LLM response with 12 input / 7 output tokens.
func (f *InferenceUpstream) Do(ctx context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error) {
	if err := ctx.Err(); err != nil {
		return ports.InferenceResponse{}, err
	}

	f.mu.Lock()
	f.requests = append(f.requests, cloneInferenceRequest(req))
	if f.doErr != nil {
		err := f.doErr
		f.mu.Unlock()
		return ports.InferenceResponse{}, err
	}
	if f.responder != nil {
		responder := f.responder
		f.mu.Unlock()
		return responder(ctx, cloneInferenceRequest(req))
	}
	f.reqSeq++
	reqSeq := f.reqSeq
	var scripted *FakeInferenceReply
	if len(f.replies) > 0 {
		reply := f.replies[0]
		f.replies = f.replies[1:]
		scripted = &reply
	}
	f.mu.Unlock()

	if scripted != nil {
		if scripted.Err != nil {
			return ports.InferenceResponse{}, scripted.Err
		}
		status := scripted.StatusCode
		if status == 0 {
			status = http.StatusOK
		}
		headers := cloneHeader(scripted.Headers)
		if headers == nil {
			headers = make(http.Header)
		}
		upID := scripted.UpstreamRequestID
		if upID == "" {
			upID = fmt.Sprintf("fake-inf-%d", reqSeq)
		}
		var usage *ports.InferenceUsage
		if scripted.Usage != nil {
			u := *scripted.Usage
			usage = &u
		}
		return ports.InferenceResponse{
			StatusCode:        status,
			Headers:           headers,
			Body:              io.NopCloser(bytes.NewReader(bytes.Clone(scripted.Body))),
			UpstreamRequestID: upID,
			Usage:             usage,
		}, nil
	}

	return defaultFakeLLMResponse(reqSeq, req), nil
}

func defaultFakeLLMResponse(seq int, req ports.InferenceRequest) ports.InferenceResponse {
	upID := fmt.Sprintf("fake-inf-%d", seq)
	model := req.Model
	if model == "" {
		model = "hugo/fast"
	}
	usage := &ports.InferenceUsage{
		InputTokens:  12,
		OutputTokens: 7,
		TotalTokens:  19,
	}

	headers := make(http.Header)
	headers.Set("X-Request-Id", upID)

	if req.Stream {
		headers.Set("Content-Type", "text/event-stream")
		chunk1, _ := json.Marshal(map[string]any{
			"id":     upID,
			"object": "chat.completion.chunk",
			"model":  model,
			"choices": []map[string]any{
				{
					"index": 0,
					"delta": map[string]any{"role": "assistant", "content": "ok"},
				},
			},
		})
		chunk2, _ := json.Marshal(map[string]any{
			"id":      upID,
			"object":  "chat.completion.chunk",
			"model":   model,
			"choices": []map[string]any{},
			"usage": map[string]any{
				"prompt_tokens":     usage.InputTokens,
				"completion_tokens": usage.OutputTokens,
				"total_tokens":      usage.TotalTokens,
			},
		})
		var buf bytes.Buffer
		buf.WriteString("data: ")
		buf.Write(chunk1)
		buf.WriteString("\n\ndata: ")
		buf.Write(chunk2)
		buf.WriteString("\n\ndata: [DONE]\n\n")
		return ports.InferenceResponse{
			StatusCode:        http.StatusOK,
			Headers:           headers,
			Body:              io.NopCloser(bytes.NewReader(buf.Bytes())),
			UpstreamRequestID: upID,
			Usage:             usage,
		}
	}

	headers.Set("Content-Type", "application/json")
	payload, _ := json.Marshal(map[string]any{
		"id":     upID,
		"object": "chat.completion",
		"model":  model,
		"choices": []map[string]any{
			{
				"index":         0,
				"finish_reason": "stop",
				"message": map[string]any{
					"role":    "assistant",
					"content": "ok",
				},
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     usage.InputTokens,
			"completion_tokens": usage.OutputTokens,
			"total_tokens":      usage.TotalTokens,
		},
	})
	return ports.InferenceResponse{
		StatusCode:        http.StatusOK,
		Headers:           headers,
		Body:              io.NopCloser(bytes.NewReader(payload)),
		UpstreamRequestID: upID,
		Usage:             usage,
	}
}

// CreateVirtualKey mints and records a deterministic fake virtual key with its
// initial budget cap.
func (f *InferenceUpstream) CreateVirtualKey(ctx context.Context, req ports.VirtualKeyCreateRequest) (ports.VirtualKey, error) {
	if err := ctx.Err(); err != nil {
		return ports.VirtualKey{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.keyErr != nil {
		return ports.VirtualKey{}, f.keyErr
	}

	f.keySeq++
	key := ports.VirtualKey{
		ID:           fmt.Sprintf("vk_id_%d", f.keySeq),
		AccountID:    req.AccountID,
		Secret:       fmt.Sprintf("vk_secret_%d", f.keySeq),
		BudgetMicros: req.BudgetMicros,
		CreatedAt:    time.Now().UTC(),
	}
	f.keys = append(f.keys, key)
	if f.budgets == nil {
		f.budgets = make(map[string]int64)
	}
	f.budgets[key.ID] = req.BudgetMicros
	return key, nil
}

// SetBudget records req and updates the in-memory budget cap for req.KeyID.
func (f *InferenceUpstream) SetBudget(ctx context.Context, req ports.VirtualKeyBudgetRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.budgetErr != nil {
		return f.budgetErr
	}

	f.budgetUpdates = append(f.budgetUpdates, req)
	if f.budgets == nil {
		f.budgets = make(map[string]int64)
	}
	f.budgets[req.KeyID] = req.BudgetMicros
	for i := range f.keys {
		if f.keys[i].ID == req.KeyID {
			f.keys[i].BudgetMicros = req.BudgetMicros
		}
	}
	return nil
}

// Requests returns a copy of all inference requests recorded by Do in call order.
func (f *InferenceUpstream) Requests() []ports.InferenceRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.InferenceRequest, len(f.requests))
	for i, req := range f.requests {
		out[i] = cloneInferenceRequest(req)
	}
	return out
}

// VirtualKeys returns a copy of all virtual keys minted by CreateVirtualKey.
func (f *InferenceUpstream) VirtualKeys() []ports.VirtualKey {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.keys)
}

// BudgetFor returns the current budget cap in micros for keyID, if recorded.
func (f *InferenceUpstream) BudgetFor(keyID string) (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	budget, ok := f.budgets[keyID]
	return budget, ok
}

// BudgetUpdates returns a copy of all budget updates recorded by SetBudget.
func (f *InferenceUpstream) BudgetUpdates() []ports.VirtualKeyBudgetRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.budgetUpdates)
}

// EnqueueReply appends a scripted reply to be returned by subsequent Do calls.
func (f *InferenceUpstream) EnqueueReply(reply FakeInferenceReply) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cp := reply
	cp.Headers = cloneHeader(reply.Headers)
	cp.Body = bytes.Clone(reply.Body)
	if reply.Usage != nil {
		u := *reply.Usage
		cp.Usage = &u
	}
	f.replies = append(f.replies, cp)
}

// SetResponder installs a custom callback invoked by Do. Pass nil to revert to
// queued replies or the default fake LLM response.
func (f *InferenceUpstream) SetResponder(fn InferenceResponder) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.responder = fn
}

// SetDoError injects an error returned by subsequent Do calls (for example,
// ports.ErrUpstreamUnavailable). Pass nil to clear.
func (f *InferenceUpstream) SetDoError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.doErr = err
}

// SetKeyError injects an error returned by subsequent CreateVirtualKey calls.
func (f *InferenceUpstream) SetKeyError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.keyErr = err
}

// SetBudgetError injects an error returned by subsequent SetBudget calls.
func (f *InferenceUpstream) SetBudgetError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.budgetErr = err
}

// Reset clears recorded requests, keys, budgets, scripted replies, and errors.
func (f *InferenceUpstream) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reqSeq = 0
	f.keySeq = 0
	f.requests = nil
	f.keys = nil
	clear(f.budgets)
	f.budgetUpdates = nil
	f.replies = nil
	f.responder = nil
	f.doErr = nil
	f.keyErr = nil
	f.budgetErr = nil
}
