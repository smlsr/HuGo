package fakes_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

func TestAC1_RecordingFakesCaptureSentMessages(t *testing.T) {
	ctx := context.Background()

	t.Run("Push", func(t *testing.T) {
		pushFake := fakes.NewPush()
		var port ports.Push = pushFake

		msg := ports.PushMessage{
			AccountID:      "01JACME0000000000000000001",
			UserID:         "01JUSER0000000000000000001",
			DeviceID:       "01JDEV00000000000000000001",
			Platform:       ports.PushPlatformAPNs,
			Token:          "apns-token-1",
			Title:          "Approval requested",
			Body:           "Atlas wants to send email to dana@example.com",
			Category:       "approval",
			IdempotencyKey: "idem-push-1",
			Data:           map[string]string{"approval_id": "01JAPP1", "bot_id": "01JBOT1"},
			Actions: []ports.PushAction{
				{ID: "allow_once", Label: "Allow once"},
				{ID: "deny", Label: "Deny", Destructive: true},
			},
		}

		receipt, err := port.Send(ctx, msg)
		if err != nil {
			t.Fatalf("Push.Send returned error: %v", err)
		}
		if receipt.ProviderMessageID == "" {
			t.Fatalf("expected non-empty ProviderMessageID")
		}
		if receipt.Platform != ports.PushPlatformAPNs {
			t.Fatalf("receipt platform = %q, want %q", receipt.Platform, ports.PushPlatformAPNs)
		}

		// Mutate caller's map/slice to confirm recorded state is isolated.
		msg.Data["approval_id"] = "mutated"
		msg.Actions[0].Label = "mutated"

		// Send FCM and Web Push notifications as well.
		for _, platform := range []ports.PushPlatform{ports.PushPlatformFCM, ports.PushPlatformWeb} {
			if _, err := port.Send(ctx, ports.PushMessage{
				AccountID: "01JACME0000000000000000001",
				Platform:  platform,
				Token:     "token-" + string(platform),
				Title:     "Delivered",
			}); err != nil {
				t.Fatalf("Push.Send(%s) returned error: %v", platform, err)
			}
		}

		sent := pushFake.Sent()
		if len(sent) != 3 {
			t.Fatalf("len(Sent) = %d, want 3", len(sent))
		}
		if sent[0].Token != "apns-token-1" || sent[0].Title != "Approval requested" {
			t.Fatalf("unexpected first push message: %+v", sent[0])
		}
		if sent[0].Data["approval_id"] != "01JAPP1" {
			t.Fatalf("recorded Data was mutated: got %q, want %q", sent[0].Data["approval_id"], "01JAPP1")
		}
		if sent[0].Actions[0].Label != "Allow once" {
			t.Fatalf("recorded Actions were mutated: got %q, want %q", sent[0].Actions[0].Label, "Allow once")
		}
		if sent[1].Platform != ports.PushPlatformFCM || sent[2].Platform != ports.PushPlatformWeb {
			t.Fatalf("unexpected platforms: %q, %q", sent[1].Platform, sent[2].Platform)
		}
		if len(pushFake.Receipts()) != 3 {
			t.Fatalf("len(Receipts) = %d, want 3", len(pushFake.Receipts()))
		}
	})

	t.Run("Mail", func(t *testing.T) {
		mailFake := fakes.NewMail()
		var port ports.Mail = mailFake

		msg := ports.MailMessage{
			AccountID:      "01JACME0000000000000000001",
			From:           "atlas@acme.test",
			To:             []string{"owner@acme.test"},
			Subject:        "Weekly pipeline digest",
			TextBody:       "Pipeline summary attached.",
			Headers:        map[string]string{"X-Bot": "atlas"},
			Attachments:    []ports.MailAttachment{{Filename: "report.txt", ContentType: "text/plain", Content: []byte("hello")}},
			IdempotencyKey: "idem-mail-1",
		}

		receipt, err := port.Send(ctx, msg)
		if err != nil {
			t.Fatalf("Mail.Send returned error: %v", err)
		}
		if receipt.ProviderMessageID == "" {
			t.Fatalf("expected non-empty ProviderMessageID")
		}

		// Mutate caller slices/maps to confirm deep copy.
		msg.To[0] = "tampered@example.com"
		msg.Headers["X-Bot"] = "tampered"
		msg.Attachments[0].Content[0] = 'X'

		sent := mailFake.Sent()
		if len(sent) != 1 {
			t.Fatalf("len(Sent) = %d, want 1", len(sent))
		}
		if sent[0].To[0] != "owner@acme.test" || sent[0].Subject != "Weekly pipeline digest" {
			t.Fatalf("unexpected mail message: %+v", sent[0])
		}
		if sent[0].Headers["X-Bot"] != "atlas" {
			t.Fatalf("recorded mail Headers were mutated: %+v", sent[0].Headers)
		}
		if string(sent[0].Attachments[0].Content) != "hello" {
			t.Fatalf("recorded attachment was mutated: %q", string(sent[0].Attachments[0].Content))
		}
	})

	t.Run("InboundMailVerifier", func(t *testing.T) {
		secret := "inbound-mail-secret"
		verifierFake := fakes.NewInboundMailVerifier(secret)
		var port ports.InboundMailVerifier = verifierFake

		body, err := json.Marshal(ports.InboundMail{
			MessageID: "<msg-1@acme.test>",
			From:      "owner@acme.test",
			To:        []string{"atlas@in.hugo.test"},
			Subject:   "Run weekly summary",
			TextBody:  "Please compile this week's metrics.",
		})
		if err != nil {
			t.Fatalf("marshal inbound mail: %v", err)
		}

		headers := http.Header{}
		headers.Set(fakes.DefaultSignatureHeader, fakes.SignPayload(secret, body))

		got, err := port.Verify(ctx, ports.InboundMailRequest{
			Headers: headers,
			Body:    body,
		})
		if err != nil {
			t.Fatalf("InboundMailVerifier.Verify returned error: %v", err)
		}
		if got.MessageID != "<msg-1@acme.test>" || got.From != "owner@acme.test" {
			t.Fatalf("unexpected inbound mail: %+v", got)
		}
		if len(verifierFake.Verified()) != 1 {
			t.Fatalf("len(Verified) = %d, want 1", len(verifierFake.Verified()))
		}
	})

	t.Run("Billing", func(t *testing.T) {
		secret := "billing-webhook-secret"
		billingFake := fakes.NewBilling(secret)
		var port ports.Billing = billingFake

		session, err := port.CreateCheckout(ctx, ports.BillingCheckoutRequest{
			AccountID:      "01JACME0000000000000000001",
			AmountMicros:   25_000_000,
			Currency:       "USD",
			SuccessURL:     "https://hugo.localtest.me/billing?ok=1",
			CancelURL:      "https://hugo.localtest.me/billing?cancel=1",
			IdempotencyKey: "idem-chk-1",
		})
		if err != nil {
			t.Fatalf("Billing.CreateCheckout returned error: %v", err)
		}
		if session.ID == "" || session.URL == "" {
			t.Fatalf("expected checkout session ID and URL, got %+v", session)
		}
		if len(billingFake.Checkouts()) != 1 || len(billingFake.Sessions()) != 1 {
			t.Fatalf("expected 1 checkout and 1 session recorded")
		}

		payload, err := json.Marshal(ports.BillingWebhookEvent{
			EventID:           "evt_paid_1",
			Type:              "checkout.completed",
			AccountID:         "01JACME0000000000000000001",
			CheckoutSessionID: session.ID,
			ProviderRef:       "inv_123",
			AmountMicros:      25_000_000,
			Currency:          "USD",
			OccurredAt:        time.Now().UTC().Truncate(time.Second),
		})
		if err != nil {
			t.Fatalf("marshal webhook payload: %v", err)
		}

		ev, err := port.VerifyWebhook(ctx, ports.BillingWebhookRequest{
			Signature: fakes.SignPayload(secret, payload),
			Body:      payload,
		})
		if err != nil {
			t.Fatalf("Billing.VerifyWebhook returned error: %v", err)
		}
		if ev.EventID != "evt_paid_1" || ev.AmountMicros != 25_000_000 {
			t.Fatalf("unexpected webhook event: %+v", ev)
		}

		// Also verify header-based signature extraction.
		hdr := http.Header{}
		hdr.Set(fakes.DefaultSignatureHeader, fakes.SignPayload(secret, payload))
		if _, err := port.VerifyWebhook(ctx, ports.BillingWebhookRequest{
			Headers: hdr,
			Body:    payload,
		}); err != nil {
			t.Fatalf("Billing.VerifyWebhook (header) returned error: %v", err)
		}
		if len(billingFake.VerifiedWebhooks()) != 2 {
			t.Fatalf("len(VerifiedWebhooks) = %d, want 2", len(billingFake.VerifiedWebhooks()))
		}
	})

	t.Run("InferenceUpstream", func(t *testing.T) {
		infFake := fakes.NewInferenceUpstream()
		var port ports.InferenceUpstream = infFake

		vk, err := port.CreateVirtualKey(ctx, ports.VirtualKeyCreateRequest{
			AccountID:         "01JACME0000000000000000001",
			Name:              "acme-default",
			BudgetMicros:      50_000_000,
			BudgetResetPeriod: "monthly",
			IdempotencyKey:    "idem-vk-1",
		})
		if err != nil {
			t.Fatalf("CreateVirtualKey returned error: %v", err)
		}
		if vk.ID == "" || vk.Secret == "" {
			t.Fatalf("expected non-empty virtual key ID and secret: %+v", vk)
		}

		if err := port.SetBudget(ctx, ports.VirtualKeyBudgetRequest{
			KeyID:        vk.ID,
			AccountID:    vk.AccountID,
			BudgetMicros: 100_000_000,
		}); err != nil {
			t.Fatalf("SetBudget returned error: %v", err)
		}
		gotBudget, ok := infFake.BudgetFor(vk.ID)
		if !ok || gotBudget != 100_000_000 {
			t.Fatalf("BudgetFor(%q) = (%d, %v), want (100000000, true)", vk.ID, gotBudget, ok)
		}

		// Non-streaming completion.
		resp, err := port.Do(ctx, ports.InferenceRequest{
			AccountID:  vk.AccountID,
			VirtualKey: vk.Secret,
			Method:     http.MethodPost,
			Path:       "/v1/chat/completions",
			Model:      "hugo/smart",
			Body:       []byte(`{"model":"hugo/smart","messages":[{"role":"user","content":"hi"}]}`),
		})
		if err != nil {
			t.Fatalf("Do (non-streaming) returned error: %v", err)
		}
		rawBody, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read response body: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("StatusCode = %d, want 200", resp.StatusCode)
		}
		if resp.Usage == nil || resp.Usage.InputTokens != 12 || resp.Usage.OutputTokens != 7 {
			t.Fatalf("unexpected usage: %+v", resp.Usage)
		}
		if !strings.Contains(string(rawBody), `"hugo/smart"`) {
			t.Fatalf("expected model in fake LLM response body: %s", rawBody)
		}

		// Streaming SSE completion.
		streamResp, err := port.Do(ctx, ports.InferenceRequest{
			AccountID:  vk.AccountID,
			VirtualKey: vk.Secret,
			Method:     http.MethodPost,
			Path:       "/v1/chat/completions",
			Model:      "hugo/fast",
			Stream:     true,
			Body:       []byte(`{"model":"hugo/fast","stream":true}`),
		})
		if err != nil {
			t.Fatalf("Do (streaming) returned error: %v", err)
		}
		sseBody, err := io.ReadAll(streamResp.Body)
		_ = streamResp.Body.Close()
		if err != nil {
			t.Fatalf("read SSE body: %v", err)
		}
		if ct := streamResp.Headers.Get("Content-Type"); ct != "text/event-stream" {
			t.Fatalf("Content-Type = %q, want text/event-stream", ct)
		}
		if !strings.Contains(string(sseBody), "data: [DONE]") {
			t.Fatalf("expected SSE [DONE] sentinel, got: %s", sseBody)
		}

		if len(infFake.Requests()) != 2 {
			t.Fatalf("len(Requests) = %d, want 2", len(infFake.Requests()))
		}
		if len(infFake.VirtualKeys()) != 1 || len(infFake.BudgetUpdates()) != 1 {
			t.Fatalf("expected 1 virtual key and 1 budget update recorded")
		}
	})
}

func TestAC2_VerifyWebhookBadSignatureReturnsErrBadSignature(t *testing.T) {
	ctx := context.Background()
	secret := "super-secret-signing-key"
	billingFake := fakes.NewBilling(secret)
	var billingPort ports.Billing = billingFake

	payload := []byte(`{"event_id":"evt_1","type":"checkout.completed","account_id":"01JACME","amount_micros":1000000,"currency":"USD"}`)
	validSig := fakes.SignPayload(secret, payload)

	cases := []struct {
		name string
		req  ports.BillingWebhookRequest
	}{
		{
			name: "wrong explicit signature",
			req: ports.BillingWebhookRequest{
				Signature: "sha256=deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
				Body:      payload,
			},
		},
		{
			name: "wrong header signature",
			req: ports.BillingWebhookRequest{
				Headers: http.Header{fakes.DefaultSignatureHeader: []string{"sha256=0000"}},
				Body:    payload,
			},
		},
		{
			name: "missing signature",
			req: ports.BillingWebhookRequest{
				Body: payload,
			},
		},
		{
			name: "tampered payload with original signature",
			req: ports.BillingWebhookRequest{
				Signature: validSig,
				Body:      []byte(`{"event_id":"evt_1","type":"checkout.completed","account_id":"01JACME","amount_micros":999999999,"currency":"USD"}`),
			},
		},
		{
			name: "malformed non-hex signature",
			req: ports.BillingWebhookRequest{
				Signature: "sha256=not-hex!!!",
				Body:      payload,
			},
		},
	}

	for _, tc := range cases {
		t.Run("Billing/"+tc.name, func(t *testing.T) {
			_, err := billingPort.VerifyWebhook(ctx, tc.req)
			if !errors.Is(err, ports.ErrBadSignature) {
				t.Fatalf("VerifyWebhook error = %v, want errors.Is(err, ports.ErrBadSignature)", err)
			}
		})
	}

	if got := len(billingFake.VerifiedWebhooks()); got != 0 {
		t.Fatalf("expected 0 verified webhooks after bad signatures, got %d", got)
	}

	t.Run("InboundMailVerifier/bad signature", func(t *testing.T) {
		mailVerifier := fakes.NewInboundMailVerifier(secret)
		var verifierPort ports.InboundMailVerifier = mailVerifier

		_, err := verifierPort.Verify(ctx, ports.InboundMailRequest{
			Headers: http.Header{fakes.DefaultSignatureHeader: []string{"sha256=bad0"}},
			Body:    []byte(`{"message_id":"<m1>","from":"a@b.test","to":["bot@in.hugo.test"]}`),
		})
		if !errors.Is(err, ports.ErrBadSignature) {
			t.Fatalf("InboundMailVerifier.Verify error = %v, want ports.ErrBadSignature", err)
		}
		if len(mailVerifier.Verified()) != 0 {
			t.Fatalf("expected 0 verified inbound emails after bad signature")
		}
	})
}

func TestAC3_ConcurrencyCancellationAndErrorInjection(t *testing.T) {
	t.Run("cancelled context returns context.Canceled", func(t *testing.T) {
		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := fakes.NewPush().Send(cancelledCtx, ports.PushMessage{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Push.Send error = %v, want context.Canceled", err)
		}
		if _, err := fakes.NewMail().Send(cancelledCtx, ports.MailMessage{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Mail.Send error = %v, want context.Canceled", err)
		}
		if _, err := fakes.NewInboundMailVerifier("s").Verify(cancelledCtx, ports.InboundMailRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("InboundMailVerifier.Verify error = %v, want context.Canceled", err)
		}
		if _, err := fakes.NewBilling("s").CreateCheckout(cancelledCtx, ports.BillingCheckoutRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Billing.CreateCheckout error = %v, want context.Canceled", err)
		}
		if _, err := fakes.NewBilling("s").VerifyWebhook(cancelledCtx, ports.BillingWebhookRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Billing.VerifyWebhook error = %v, want context.Canceled", err)
		}
		inf := fakes.NewInferenceUpstream()
		if _, err := inf.Do(cancelledCtx, ports.InferenceRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("InferenceUpstream.Do error = %v, want context.Canceled", err)
		}
		if _, err := inf.CreateVirtualKey(cancelledCtx, ports.VirtualKeyCreateRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("InferenceUpstream.CreateVirtualKey error = %v, want context.Canceled", err)
		}
		if err := inf.SetBudget(cancelledCtx, ports.VirtualKeyBudgetRequest{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("InferenceUpstream.SetBudget error = %v, want context.Canceled", err)
		}
	})

	t.Run("error injection and reset", func(t *testing.T) {
		ctx := context.Background()

		pushFake := fakes.NewPush()
		pushFake.RejectToken("stale-token")
		if _, err := pushFake.Send(ctx, ports.PushMessage{Token: "stale-token"}); !errors.Is(err, ports.ErrPushTokenUnregistered) {
			t.Fatalf("Push.Send(stale-token) error = %v, want ports.ErrPushTokenUnregistered", err)
		}
		if len(pushFake.Sent()) != 0 {
			t.Fatalf("rejected push must not be recorded in Sent")
		}
		pushFake.Reset()
		if _, err := pushFake.Send(ctx, ports.PushMessage{Token: "stale-token"}); err != nil {
			t.Fatalf("Push.Send after Reset returned error: %v", err)
		}

		infFake := fakes.NewInferenceUpstream()
		infFake.SetDoError(ports.ErrUpstreamUnavailable)
		if _, err := infFake.Do(ctx, ports.InferenceRequest{Model: "hugo/fast"}); !errors.Is(err, ports.ErrUpstreamUnavailable) {
			t.Fatalf("InferenceUpstream.Do error = %v, want ports.ErrUpstreamUnavailable", err)
		}
		infFake.SetDoError(nil)
		infFake.EnqueueReply(fakes.FakeInferenceReply{
			StatusCode:        http.StatusOK,
			UpstreamRequestID: "scripted-req-1",
			Body:              []byte(`{"ok":true}`),
			Usage:             &ports.InferenceUsage{InputTokens: 3, OutputTokens: 4, TotalTokens: 7},
		})
		resp, err := infFake.Do(ctx, ports.InferenceRequest{Model: "hugo/fast"})
		if err != nil {
			t.Fatalf("InferenceUpstream.Do scripted reply error: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.UpstreamRequestID != "scripted-req-1" || string(body) != `{"ok":true}` {
			t.Fatalf("unexpected scripted reply: id=%q body=%q", resp.UpstreamRequestID, string(body))
		}
		infFake.SetResponder(func(_ context.Context, req ports.InferenceRequest) (ports.InferenceResponse, error) {
			return ports.InferenceResponse{
				StatusCode:        http.StatusAccepted,
				UpstreamRequestID: "custom-" + req.Model,
				Body:              io.NopCloser(strings.NewReader(`{"custom":true}`)),
			}, nil
		})
		customResp, err := infFake.Do(ctx, ports.InferenceRequest{Model: "hugo/smart"})
		if err != nil {
			t.Fatalf("InferenceUpstream.Do custom responder error: %v", err)
		}
		_ = customResp.Body.Close()
		if customResp.StatusCode != http.StatusAccepted || customResp.UpstreamRequestID != "custom-hugo/smart" {
			t.Fatalf("unexpected custom responder reply: %+v", customResp)
		}
		infFake.Reset()
		if len(infFake.Requests()) != 0 {
			t.Fatalf("expected 0 requests after Reset")
		}
	})

	t.Run("concurrent safety", func(t *testing.T) {
		ctx := context.Background()
		const workers = 16

		pushFake := fakes.NewPush()
		mailFake := fakes.NewMail()
		billingFake := fakes.NewBilling("sec")
		infFake := fakes.NewInferenceUpstream()

		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = pushFake.Send(ctx, ports.PushMessage{Platform: ports.PushPlatformFCM, Token: "tok"})
				_, _ = mailFake.Send(ctx, ports.MailMessage{From: "a@acme.test", To: []string{"b@acme.test"}})
				_, _ = billingFake.CreateCheckout(ctx, ports.BillingCheckoutRequest{AccountID: "01JACME", AmountMicros: 1000, Currency: "USD"})
				resp, err := infFake.Do(ctx, ports.InferenceRequest{Model: "hugo/fast"})
				if err == nil && resp.Body != nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
			}()
		}
		wg.Wait()

		if len(pushFake.Sent()) != workers || len(mailFake.Sent()) != workers || len(billingFake.Checkouts()) != workers || len(infFake.Requests()) != workers {
			t.Fatalf("unexpected concurrent counts: push=%d mail=%d billing=%d inf=%d",
				len(pushFake.Sent()), len(mailFake.Sent()), len(billingFake.Checkouts()), len(infFake.Requests()))
		}
	})
}
