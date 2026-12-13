package ingress_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/ingress"
	envsecrets "github.com/hugo-ai/hugo/internal/secrets/env"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestBugbotR2_1_PastProviderTimestampsNeverTriggerSkippedLate verifies Round 2 Finding 1:
// Delayed webhooks (>1h old X-Hugo-Timestamp / X-Webhook-Timestamp) and delayed
// inbound emails (>1h old received_at) pass actual ingestion time `now` as
// `ScheduledAt` to cloud.Dispatcher.Fire so EvaluateLateness (1h window) never
// drops them as `skipped_late`, while preserving `provider_timestamp` in payload
// metadata and deriving minute-bucketed fallback event IDs only when no explicit
// delivery/message ID header exists.
func TestBugbotR2_1_PastProviderTimestampsNeverTriggerSkippedLate(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "r2-1-kms-shared-key-0123456789abcdef")
	t.Setenv("MAIL_INBOUND_SECRET", testInboundSecret)

	t.Run("delayed_webhook_with_3h_old_provider_timestamp_dispatches_not_skipped_late", func(t *testing.T) {
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sharedCmds := &recordingCommands{}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "r2-1-kms-shared-key-0123456789abcdef",
		})
		pod := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)

		rotRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		// Provider timestamp is 3 hours older than ingestion wall clock (> 1h lateness window).
		oldTS := fixedNow.Add(-3 * time.Hour).Truncate(time.Second)
		body := []byte(`{"event":"delayed-webhook-retry"}`)
		headers := map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderTimestamp: oldTS.Format(time.RFC3339),
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}

		rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if rec.Code != http.StatusOK {
			t.Fatalf("delayed webhook status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp gen.WebhookEndpoint
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Dispatched == nil || !*resp.Dispatched {
			t.Fatalf("delayed webhook must dispatch, got %+v", resp)
		}
		if resp.Status == nil || *resp.Status == string(fire.StatusSkippedLate) {
			t.Fatalf("delayed webhook was falsely dropped as skipped_late: status=%v", resp.Status)
		}
		if *resp.Status != string(fire.StatusDispatched) {
			t.Fatalf("delayed webhook status=%q, want %q", *resp.Status, fire.StatusDispatched)
		}
		if resp.EventId == nil || !strings.Contains(*resp.EventId, ":ts:") {
			t.Fatalf("expected minute-bucketed fallback event_id without Idempotency-Key, got %v", resp.EventId)
		}

		cmds := sharedCmds.All()
		if len(cmds) != 1 {
			t.Fatalf("expected 1 routine.fire command enqueued, got %d", len(cmds))
		}
		var fireCmd cloud.RoutineFireCommand
		if err := json.Unmarshal(cmds[0].Payload, &fireCmd); err != nil {
			t.Fatalf("unmarshal FireCommand: %v", err)
		}
		var ingressPayload ingress.UntrustedIngressPayload
		if err := json.Unmarshal(fireCmd.Payload, &ingressPayload); err != nil {
			t.Fatalf("unmarshal UntrustedIngressPayload: %v", err)
		}
		if ingressPayload.ProviderTimestamp == nil || !ingressPayload.ProviderTimestamp.Equal(oldTS) {
			t.Fatalf("provider_timestamp=%v, want %s", ingressPayload.ProviderTimestamp, oldTS.Format(time.RFC3339))
		}

		// Retrying the same delayed webhook 10 minutes later is deduplicated cleanly.
		clk.Advance(10 * time.Minute)
		retryRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if retryRec.Code != http.StatusOK {
			t.Fatalf("retry status=%d body=%s", retryRec.Code, retryRec.Body.String())
		}
		var retryResp gen.WebhookEndpoint
		_ = json.Unmarshal(retryRec.Body.Bytes(), &retryResp)
		if retryResp.Duplicate == nil || !*retryResp.Duplicate || retryResp.Dispatched == nil || *retryResp.Dispatched {
			t.Fatalf("expected duplicate=true dispatched=false on retry, got %+v", retryResp)
		}
		if len(sharedCmds.All()) != 1 {
			t.Fatalf("retry dispatched duplicate command: len=%d", len(sharedCmds.All()))
		}

		// Distinct event with the same body but a different provider timestamp minute MUST dispatch.
		laterTS := oldTS.Add(5 * time.Minute)
		headersLater := map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderTimestamp: laterTS.Format(time.RFC3339),
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}
		laterRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headersLater)
		if laterRec.Code != http.StatusOK {
			t.Fatalf("later distinct event status=%d body=%s", laterRec.Code, laterRec.Body.String())
		}
		var laterResp gen.WebhookEndpoint
		_ = json.Unmarshal(laterRec.Body.Bytes(), &laterResp)
		if laterResp.Dispatched == nil || !*laterResp.Dispatched {
			t.Fatalf("distinct provider timestamp minute must dispatch, got %+v", laterResp)
		}
		if len(sharedCmds.All()) != 2 {
			t.Fatalf("expected 2 total commands after distinct event, got %d", len(sharedCmds.All()))
		}
	})

	t.Run("delayed_inbound_email_with_4h_old_received_at_dispatches_not_skipped_late", func(t *testing.T) {
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sharedCmds := &recordingCommands{}
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "r2-1-kms-shared-key-0123456789abcdef",
			"env:MAIL_INBOUND_SECRET": testInboundSecret,
		})
		pod := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)

		oldReceivedAt := fixedNow.Add(-4 * time.Hour).Truncate(time.Second)
		mailBody, _ := json.Marshal(map[string]any{
			"message_id":  "<delayed-mail-4h@vendor.test>",
			"from":        "alerts@vendor.test",
			"to":          []string{"atlas+acme@inbound.hugo.app"},
			"subject":     "Delayed Email Alert",
			"text":        "SMTP queue delayed this message 4 hours.",
			"received_at": oldReceivedAt.Format(time.RFC3339),
		})
		rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload(testInboundSecret, mailBody),
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("delayed inbound email status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp gen.WebhookEndpoint
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Dispatched == nil || !*resp.Dispatched {
			t.Fatalf("delayed inbound email must dispatch, got %+v", resp)
		}
		if resp.Status == nil || *resp.Status != string(fire.StatusDispatched) {
			t.Fatalf("delayed inbound email status=%v, want %q", resp.Status, fire.StatusDispatched)
		}

		cmds := sharedCmds.All()
		if len(cmds) != 1 {
			t.Fatalf("expected 1 routine.fire command enqueued for delayed email, got %d", len(cmds))
		}
		var fireCmd cloud.RoutineFireCommand
		_ = json.Unmarshal(cmds[0].Payload, &fireCmd)
		var ingressPayload ingress.UntrustedIngressPayload
		_ = json.Unmarshal(fireCmd.Payload, &ingressPayload)
		if ingressPayload.ProviderTimestamp == nil || !ingressPayload.ProviderTimestamp.Equal(oldReceivedAt) {
			t.Fatalf("email provider_timestamp=%v, want %s", ingressPayload.ProviderTimestamp, oldReceivedAt.Format(time.RFC3339))
		}

		// inbound_emails DB row still preserves the provider's original received_at.
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		row, err := db.rtnStore.InboundEmails().Get(acmeCtx, *resp.Id)
		if err != nil {
			t.Fatalf("InboundEmails.Get: %v", err)
		}
		if !row.ReceivedAt.UTC().Equal(oldReceivedAt) {
			t.Fatalf("inbound_emails.received_at=%s, want %s", row.ReceivedAt.UTC(), oldReceivedAt)
		}
	})
}

// TestBugbotR2_2_CanceledRequestContextDoesNotLeakDedupeClaims verifies Round 2 Finding 2:
// When a client disconnects or times out mid-flight (canceling r.Context()), both
// releaseDelivery and completeDelivery detach cancellation with context.WithoutCancel
// + bounded timeout so neither Redis nor SQL routine_items leaks an orphaned claim.
func TestBugbotR2_2_CanceledRequestContextDoesNotLeakDedupeClaims(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "r2-2-kms-shared-key-0123456789abcdef")
	t.Setenv("MAIL_INBOUND_SECRET", testInboundSecret)

	t.Run("webhook_midflight_cancel_releases_redis_and_sql_claim_for_retry", func(t *testing.T) {
		redisAddr, _ := startFakeRedisDedupeServer(t, "cancel-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)

		var reqCancel atomic.Pointer[context.CancelFunc]
		var attempt atomic.Int32
		flakyDispatcher := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			n := attempt.Add(1)
			if n == 1 {
				// Simulate HTTP client disconnecting mid-flight before returning error.
				if fn := reqCancel.Load(); fn != nil {
					(*fn)()
				}
				return cloud.DispatchResult{}, context.Canceled
			}
			return cloud.DispatchResult{
				FireID:     fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID),
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, nil
		})

		pod := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: "redis://:cancel-pw@" + redisAddr + "/0",
		}, clk, flakyDispatcher)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		rotRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"client-disconnect-midflight"}`)
		reqCtx, cancel := context.WithCancel(context.Background())
		reqCancel.Store(&cancel)
		defer cancel()

		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/hooks/"+*ep.Id, bytes.NewReader(body)).WithContext(reqCtx)
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("Idempotency-Key", "cancel-webhook-key-1")
		req1.Header.Set(ingress.HeaderSignature, ingress.SignPayload(*ep.Secret, body))
		rec1 := httptest.NewRecorder()
		pod.Router.ServeHTTP(rec1, req1)
		if rec1.Code == http.StatusOK {
			t.Fatalf("first canceled request unexpectedly returned 200: %s", rec1.Body.String())
		}
		if reqCtx.Err() == nil {
			t.Fatalf("expected request context to be canceled during first attempt")
		}

		// Immediate retry MUST succeed (claim was released from both Redis and SQL despite canceled r.Context()!).
		rec2 := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "cancel-webhook-key-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("retry after canceled attempt status=%d body=%s, want 200", rec2.Code, rec2.Body.String())
		}
		var resp2 gen.WebhookEndpoint
		_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
		if resp2.Dispatched == nil || !*resp2.Dispatched || resp2.Duplicate == nil || *resp2.Duplicate {
			t.Fatalf("retry want dispatched=true duplicate=false, got %+v", resp2)
		}
		if attempt.Load() != 2 {
			t.Fatalf("dispatcher attempts=%d, want 2", attempt.Load())
		}
	})

	t.Run("webhook_late_client_cancel_still_completes_delivery_receipt", func(t *testing.T) {
		redisAddr, _ := startFakeRedisDedupeServer(t, "complete-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)

		var reqCancel atomic.Pointer[context.CancelFunc]
		var calls atomic.Int32
		disp := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			calls.Add(1)
			// Dispatch succeeds, then client disconnects just before completeDelivery runs!
			if fn := reqCancel.Load(); fn != nil {
				(*fn)()
			}
			return cloud.DispatchResult{
				FireID:     fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID),
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, nil
		})

		pod := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: "redis://:complete-pw@" + redisAddr + "/0",
		}, clk, disp)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		rotRec := doReq(t, pod.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"late-client-cancel"}`)
		reqCtx, cancel := context.WithCancel(context.Background())
		reqCancel.Store(&cancel)
		defer cancel()

		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/hooks/"+*ep.Id, bytes.NewReader(body)).WithContext(reqCtx)
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("Idempotency-Key", "late-cancel-key-1")
		req1.Header.Set(ingress.HeaderSignature, ingress.SignPayload(*ep.Secret, body))
		rec1 := httptest.NewRecorder()
		pod.Router.ServeHTTP(rec1, req1)

		var r1 gen.WebhookEndpoint
		_ = json.Unmarshal(rec1.Body.Bytes(), &r1)
		if r1.FireId == nil || *r1.FireId == "" {
			t.Fatalf("first response missing fire_id: %+v", r1)
		}

		// Subsequent retry on a brand-new Pod B MUST see the persisted receipt (with original FireID) and NOT re-dispatch!
		podB := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: "redis://:complete-pw@" + redisAddr + "/0",
		}, clk, disp)
		rec2 := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "late-cancel-key-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("podB retry status=%d body=%s", rec2.Code, rec2.Body.String())
		}
		var r2 gen.WebhookEndpoint
		_ = json.Unmarshal(rec2.Body.Bytes(), &r2)
		if r2.Duplicate == nil || !*r2.Duplicate || r2.Dispatched == nil || *r2.Dispatched {
			t.Fatalf("expected duplicate=true dispatched=false, got %+v", r2)
		}
		if r2.FireId == nil || *r2.FireId != *r1.FireId {
			t.Fatalf("persisted receipt fire_id=%v, want %s", r2.FireId, *r1.FireId)
		}
		if calls.Load() != 1 {
			t.Fatalf("dispatcher called %d times, want 1", calls.Load())
		}
	})

	t.Run("email_midflight_cancel_releases_claim_for_retry", func(t *testing.T) {
		redisAddr, _ := startFakeRedisDedupeServer(t, "email-cancel-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)

		var reqCancel atomic.Pointer[context.CancelFunc]
		var attempt atomic.Int32
		flakyDispatcher := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			if attempt.Add(1) == 1 {
				if fn := reqCancel.Load(); fn != nil {
					(*fn)()
				}
				return cloud.DispatchResult{}, context.Canceled
			}
			return cloud.DispatchResult{
				FireID:     fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID),
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, nil
		})

		pod := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: "redis://:email-cancel-pw@" + redisAddr + "/0",
		}, clk, flakyDispatcher)

		mailBody := []byte(`{"message_id":"<cancel-mail-1@vendor.test>","from":"alerts@vendor.test","to":["atlas+acme@inbound.hugo.app"],"subject":"Cancel Email","text":"body"}`)
		reqCtx, cancel := context.WithCancel(context.Background())
		reqCancel.Store(&cancel)
		defer cancel()

		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/inbound-email", bytes.NewReader(mailBody)).WithContext(reqCtx)
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set(ingress.HeaderSignature, ingress.SignPayload(testInboundSecret, mailBody))
		rec1 := httptest.NewRecorder()
		pod.Router.ServeHTTP(rec1, req1)
		if rec1.Code == http.StatusOK {
			t.Fatalf("first canceled email request unexpectedly returned 200")
		}

		rec2 := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload(testInboundSecret, mailBody),
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("email retry status=%d body=%s, want 200", rec2.Code, rec2.Body.String())
		}
		var resp2 gen.WebhookEndpoint
		_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
		if resp2.Dispatched == nil || !*resp2.Dispatched || resp2.Duplicate == nil || *resp2.Duplicate {
			t.Fatalf("email retry want dispatched=true duplicate=false, got %+v", resp2)
		}
	})
}

// TestBugbotR2_3_ResolveAppSecretRejectsUnreplacedGeneratePlaceholders verifies Round 2 Finding 3:
// Unreplaced `__GENERATE*__` sentinels from config/local.env.example MUST be rejected
// across ALL secret resolution paths (a.Secrets, SecretIDs, and os.Getenv fallback),
// and explicit non-ErrNotFound refusals from a.Secrets must fail closed without falling
// through to os.Getenv.
func TestBugbotR2_3_ResolveAppSecretRejectsUnreplacedGeneratePlaceholders(t *testing.T) {
	fixedNow := time.Now().UTC().Truncate(time.Second)
	mailPayload := []byte(`{"message_id":"<placeholder-check@vendor.test>","from":"alerts@vendor.test","to":["atlas+acme@inbound.hugo.app"],"subject":"Placeholder","text":"hello"}`)

	t.Run("real_env_secrets_store_plus_os_getenv_placeholder_fails_closed_401", func(t *testing.T) {
		t.Setenv("HUGO_ENV", "local")
		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("KMS_KEY_DATA", "valid-kms-key-0123456789abcdef0123456789abcdef")
		t.Setenv("MAIL_INBOUND_SECRET", "__GENERATE_HEX32__")

		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		// Real internal/secrets/env.Store returns ports.ErrNotFound for __GENERATE*__.
		realEnvStore := envsecrets.New()

		pod := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, realEnvStore, nil)

		// Signing with literal "__GENERATE_HEX32__" MUST be rejected with 401!
		rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailPayload, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload("__GENERATE_HEX32__", mailPayload),
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("inbound email signed with __GENERATE_HEX32__ status=%d body=%s, want 401", rec.Code, rec.Body.String())
		}
	})

	t.Run("sealer_rejects_generate_placeholders_in_staging_and_fails_readyz", func(t *testing.T) {
		t.Setenv("HUGO_ENV", "staging")
		t.Setenv("HUGO_WEBHOOK_SEALING_KEY", "__GENERATE_HEX32__")
		t.Setenv("WEBHOOK_SEALING_KEY", "__GENERATE_HEX32__")
		t.Setenv("KMS_KEY_DATA", "__GENERATE_HEX32__")
		t.Setenv("SESSION_SIGNING_KEY", "__GENERATE_ED25519__")
		t.Setenv("MAIL_INBOUND_SECRET", "__GENERATE_HEX32__")

		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		realEnvStore := envsecrets.New()

		pod := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "staging"}, clk, realEnvStore, nil)

		readyRec := doReq(t, pod.Router, http.MethodGet, "/readyz", nil, nil)
		if readyRec.Code == http.StatusOK {
			t.Fatalf("staging /readyz returned 200 when all sealer secrets are __GENERATE*__ placeholders: %s", readyRec.Body.String())
		}
		if !strings.Contains(readyRec.Body.String(), "routines.webhook_sealer") {
			t.Fatalf("expected routines.webhook_sealer failing readiness check, got: %s", readyRec.Body.String())
		}
	})

	t.Run("explicit_secrets_store_refusal_does_not_fall_through_to_os_getenv", func(t *testing.T) {
		t.Setenv("HUGO_ENV", "local")
		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("KMS_KEY_DATA", "valid-kms-key-0123456789abcdef0123456789abcdef")
		t.Setenv("MAIL_INBOUND_SECRET", "ambient-os-env-secret-should-not-bypass-refusal")

		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		refusingStore := &refusingSecretsStore{
			refuseRefs: map[string]error{
				"env:MAIL_INBOUND_SECRET": ports.ErrInvalidSecretRef,
			},
			values: map[string]string{
				"env:KMS_KEY_DATA": "valid-kms-key-0123456789abcdef0123456789abcdef",
			},
		}

		pod := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, refusingStore, nil)

		rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailPayload, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload("ambient-os-env-secret-should-not-bypass-refusal", mailPayload),
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("explicit refusal bypassed via os.Getenv! status=%d body=%s, want 401", rec.Code, rec.Body.String())
		}
	})

	t.Run("placeholder_returned_directly_by_secrets_store_is_rejected", func(t *testing.T) {
		t.Setenv("HUGO_ENV", "local")
		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("MAIL_INBOUND_SECRET", "")

		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sec := newStrictSchemedSecrets(map[string]string{
			"env:KMS_KEY_DATA":        "valid-kms-key-0123456789abcdef0123456789abcdef",
			"gsm:mail-inbound-secret": "__GENERATE_HEX32__",
			"env:MAIL_INBOUND_SECRET": "__GENERATE_HEX32__",
		})

		pod := bootWiredCloudPod(t, db, app.Config{
			Role:      app.RoleAPI,
			Env:       "local",
			SecretIDs: map[string]string{"MAIL_INBOUND_SECRET": "mail-inbound-secret"},
		}, clk, sec, nil)

		rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/inbound-email", mailPayload, map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload("__GENERATE_HEX32__", mailPayload),
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("direct placeholder from secrets store accepted! status=%d body=%s, want 401", rec.Code, rec.Body.String())
		}
	})
}

// TestBugbotR2_4_WiredPodsWithDistinctPEMSessionSigningKeysCannotCrossUnseal
// complements the whitebox sealer unit test by proving end-to-end through WireApp
// that two pods configured with distinct PKCS#8 PEM SESSION_SIGNING_KEY values
// (both containing '=' base64 padding before -----END PRIVATE KEY-----) derive
// completely independent sealing keys.
func TestBugbotR2_4_WiredPodsWithDistinctPEMSessionSigningKeysCannotCrossUnseal(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("HUGO_WEBHOOK_SEALING_KEY", "")
	t.Setenv("WEBHOOK_SEALING_KEY", "")
	t.Setenv("KMS_KEY_DATA", "")
	t.Setenv("SESSION_SIGNING_KEY", "")

	genPEM := func() string {
		k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			t.Fatalf("ecdsa.GenerateKey: %v", err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
		}
		s := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		if !strings.Contains(s, "=\n-----END PRIVATE KEY-----") {
			t.Fatalf("expected '=' padding before PEM footer, got:\n%s", s)
		}
		return s
	}

	pemA := genPEM()
	pemB := genPEM()
	fixedNow := time.Now().UTC().Truncate(time.Second)
	db := openSeededCloudDB(t, fixedNow)
	clk := corefakes.NewFakeClock(fixedNow)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	podA := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
		"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		"env:KMS_KEY_DATA":        pemA,
	}), nil)
	podA2 := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
		"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		"env:KMS_KEY_DATA":        pemA,
	}), nil)
	podB := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, newStrictSchemedSecrets(map[string]string{
		"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		"env:KMS_KEY_DATA":        pemB,
	}), nil)

	// Pod A rotates secret under PEM A.
	rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
		"Authorization": "Bearer " + ownerTok,
	})
	if rotRec.Code != http.StatusOK {
		t.Fatalf("podA rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}
	var ep gen.WebhookEndpoint
	_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

	body := []byte(`{"event":"pem-entropy-wired-check"}`)
	sig := ingress.SignPayload(*ep.Secret, body)

	// Pod B (different PEM private key, same PEM footer) MUST NOT unseal Pod A's secret!
	recB := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
		"Content-Type":          "application/json",
		ingress.HeaderSignature: sig,
	})
	if recB.Code != http.StatusUnauthorized {
		t.Fatalf("podB with different PEM key unexpectedly verified podA webhook! status=%d body=%s, want 401", recB.Code, recB.Body.String())
	}

	// Pod A2 (same PEM A) MUST verify cleanly!
	recA2 := doReq(t, podA2.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
		"Content-Type":          "application/json",
		ingress.HeaderSignature: sig,
	})
	if recA2.Code != http.StatusOK {
		t.Fatalf("podA2 with same PEM key failed verification: status=%d body=%s, want 200", recA2.Code, recA2.Body.String())
	}
}

// TestBugbotR2_5_PartialMultiRoutineEmailFailureRetriesMissingRoutineOnly verifies Round 2 Finding 5:
// When an inbound email matches two routines on the same bot and Routine 1 succeeds
// while Routine 2 fails transiently, per-(routine, message) deduplication keeps
// Routine 1 marked complete and releases Routine 2 so the provider's retry skips
// Routine 1 cleanly and executes Routine 2 with zero duplicate runs or email rows.
func TestBugbotR2_5_PartialMultiRoutineEmailFailureRetriesMissingRoutineOnly(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "r2-5-kms-shared-key-0123456789abcdef")
	t.Setenv("MAIL_INBOUND_SECRET", testInboundSecret)

	redisAddr, _ := startFakeRedisDedupeServer(t, "multi-rtn-pw")
	fixedNow := time.Now().UTC().Truncate(time.Second)
	db := openSeededCloudDB(t, fixedNow)
	clk := corefakes.NewFakeClock(fixedNow)

	// Seed a SECOND enabled email-triggered routine on the same bot (acmeBotAtlasID).
	const secondEmailRoutineID = "01J9RTNEMA1L20000000000002"
	const secondEmailTriggerID = "01J9TRGEMA1L20000000000002"
	rtnStore := db.rtnStore
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := rtnStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID:          secondEmailRoutineID,
		AccountID:   acmeAccountID,
		BotID:       acmeBotAtlasID,
		Name:        "Second Email Routine",
		Instruction: "Handle second email routine",
		Enabled:     true,
		Retry:       "none",
		Version:     1,
	}); err != nil {
		t.Fatalf("seed second email routine: %v", err)
	}
	if err := rtnStore.Triggers().Put(acmeCtx, storeroutines.RoutineTrigger{
		ID:        secondEmailTriggerID,
		RoutineID: secondEmailRoutineID,
		AccountID: acmeAccountID,
		Kind:      string(fire.TriggerEmail),
		Spec:      storeroutines.JSONB(`{"from":"@vendor.test"}`),
	}); err != nil {
		t.Fatalf("seed second email trigger: %v", err)
	}

	var (
		mu             sync.Mutex
		dispatchedByID = make(map[string]int)
		failSecondOnce = true
	)
	flakyMultiDisp := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
		mu.Lock()
		defer mu.Unlock()
		// Fail whichever routine runs SECOND on Attempt 1 (order-independent across DB row order).
		if failSecondOnce && len(dispatchedByID) == 1 {
			failSecondOnce = false
			return cloud.DispatchResult{}, ports.ErrProviderUnavailable
		}
		dispatchedByID[req.Routine.ID]++
		return cloud.DispatchResult{
			FireID:     fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID),
			Claimed:    true,
			Dispatched: true,
			Status:     fire.StatusDispatched,
		}, nil
	})

	redisURL := "redis://:multi-rtn-pw@" + redisAddr + "/0"
	podA := bootWiredPodWithCustomDispatcher(t, db, app.Config{
		Role:     app.RoleAPI,
		Env:      "local",
		RedisURL: redisURL,
	}, clk, flakyMultiDisp)

	mailBody := []byte(`{"message_id":"<multi-routine-partial-1@vendor.test>","from":"alerts@vendor.test","to":["atlas+acme@inbound.hugo.app"],"subject":"Multi Routine Partial Failure","text":"hello both routines"}`)
	headers := map[string]string{
		"Content-Type":          "application/json",
		ingress.HeaderSignature: ingress.SignPayload(testInboundSecret, mailBody),
	}

	// Attempt 1 on Pod A: Routine 1 succeeds, Routine 2 fails transiently -> 503.
	rec1 := doReq(t, podA.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, headers)
	if rec1.Code != http.StatusServiceUnavailable {
		t.Fatalf("attempt 1 status=%d body=%s, want 503", rec1.Code, rec1.Body.String())
	}
	mu.Lock()
	if len(dispatchedByID) != 1 {
		mu.Unlock()
		t.Fatalf("after attempt 1 dispatched=%v, want exactly 1 routine succeeded", dispatchedByID)
	}
	mu.Unlock()

	// Attempt 2 on a BRAND-NEW Pod B after +2 minutes: Routine 1 is skipped as duplicate,
	// Routine 2 acquires its released claim and executes cleanly!
	clk.Advance(2 * time.Minute)
	podB := bootWiredPodWithCustomDispatcher(t, db, app.Config{
		Role:     app.RoleAPI,
		Env:      "local",
		RedisURL: redisURL,
	}, clk, flakyMultiDisp)

	rec2 := doReq(t, podB.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, headers)
	if rec2.Code != http.StatusOK {
		t.Fatalf("attempt 2 retry status=%d body=%s, want 200", rec2.Code, rec2.Body.String())
	}
	var resp2 gen.WebhookEndpoint
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.Dispatched == nil || !*resp2.Dispatched || resp2.Duplicate == nil || *resp2.Duplicate {
		t.Fatalf("attempt 2 want dispatched=true duplicate=false, got %+v", resp2)
	}
	if resp2.FireIds == nil || len(*resp2.FireIds) != 2 {
		t.Fatalf("attempt 2 fire_ids=%v, want 2 fire IDs", resp2.FireIds)
	}

	mu.Lock()
	for _, rid := range []string{acmeEmailRoutine, secondEmailRoutineID} {
		if dispatchedByID[rid] != 1 {
			mu.Unlock()
			t.Fatalf("routine %s dispatched %d times after retry, want exactly 1 (full map=%v)", rid, dispatchedByID[rid], dispatchedByID)
		}
	}
	mu.Unlock()

	// Attempt 3 on Pod C after +5 minutes: BOTH routines are now duplicates -> 0 extra dispatches!
	clk.Advance(5 * time.Minute)
	podC := bootWiredPodWithCustomDispatcher(t, db, app.Config{
		Role:     app.RoleAPI,
		Env:      "local",
		RedisURL: redisURL,
	}, clk, flakyMultiDisp)

	rec3 := doReq(t, podC.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, headers)
	if rec3.Code != http.StatusOK {
		t.Fatalf("attempt 3 status=%d body=%s, want 200", rec3.Code, rec3.Body.String())
	}
	var resp3 gen.WebhookEndpoint
	_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
	if resp3.Duplicate == nil || !*resp3.Duplicate || resp3.Dispatched == nil || *resp3.Dispatched {
		t.Fatalf("attempt 3 want duplicate=true dispatched=false, got %+v", resp3)
	}

	mu.Lock()
	for _, rid := range []string{acmeEmailRoutine, secondEmailRoutineID} {
		if dispatchedByID[rid] != 1 {
			mu.Unlock()
			t.Fatalf("routine %s dispatched %d times after full duplicate retry, want 1", rid, dispatchedByID[rid])
		}
	}
	mu.Unlock()

	// Confirm ZERO duplicate inbound_emails rows were created across all 3 attempts.
	mailPage, err := rtnStore.InboundEmails().List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("InboundEmails.List: %v", err)
	}
	if len(mailPage.Items) != 1 {
		t.Fatalf("expected exactly 1 inbound_emails row across partial-failure retry + full retry, got %d", len(mailPage.Items))
	}
}

// TestBugbotR2_6_SQLDeliveryDedupePersistsIngestionClockNotPastTimestamp verifies Round 2 Finding 6:
// sqlDeliveryDedupe.ClaimDelivery always writes actual ingestion wall-clock `nowUTC`
// into `routine_items.seen_at` (never a past provider timestamp), so deliveries with
// old provider timestamps keep their full 24h dedupe TTL instead of expiring immediately.
func TestBugbotR2_6_SQLDeliveryDedupePersistsIngestionClockNotPastTimestamp(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "r2-6-kms-shared-key-0123456789abcdef")

	fixedNow := time.Now().UTC().Truncate(time.Second)
	db := openSeededCloudDB(t, fixedNow)
	clk := corefakes.NewFakeClock(fixedNow)
	sharedCmds := &recordingCommands{}
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	sec := newStrictSchemedSecrets(map[string]string{
		"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		"env:KMS_KEY_DATA":        "r2-6-kms-shared-key-0123456789abcdef",
	})

	// SQL-only dedupe (no Redis URL).
	podA := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)
	rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
		"Authorization": "Bearer " + ownerTok,
	})
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}
	var ep gen.WebhookEndpoint
	_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

	// Send webhook carrying a provider timestamp 23h59m in the past (would have expired
	// in 1 minute under R1!).
	nearTTLProviderTS := fixedNow.Add(-(ingress.DefaultDedupeTTL - time.Minute))
	body := []byte(`{"event":"sql-seen-at-ttl-check"}`)
	headers := map[string]string{
		"Content-Type":          "application/json",
		"Idempotency-Key":       "sql-ttl-past-ts-1",
		ingress.HeaderTimestamp: nearTTLProviderTS.Format(time.RFC3339),
		ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
	}

	rec1 := doReq(t, podA.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first webhook status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if len(sharedCmds.All()) != 1 {
		t.Fatalf("commands after first webhook = %d, want 1", len(sharedCmds.All()))
	}

	// Inspect routine_items.seen_at directly in SQLite to prove ingestion wall clock was stored.
	sqlDB, err := db.core.DB().DB()
	if err != nil {
		t.Fatalf("db.DB().DB(): %v", err)
	}
	var rawSeen string
	if err := sqlDB.QueryRow(
		`SELECT CAST(seen_at AS TEXT) FROM routine_items WHERE item_key LIKE '%sql-ttl-past-ts-1'`,
	).Scan(&rawSeen); err != nil {
		t.Fatalf("query routine_items.seen_at: %v", err)
	}
	persistedSeen, err := time.Parse(time.RFC3339Nano, rawSeen)
	if err != nil {
		t.Fatalf("parse routine_items.seen_at %q: %v", rawSeen, err)
	}
	if persistedSeen.Sub(fixedNow).Abs() > time.Second {
		t.Fatalf("routine_items.seen_at = %s, want ingestion clock %s (NOT past provider timestamp %s)", persistedSeen, fixedNow, nearTTLProviderTS)
	}

	// Advance clock by 2 hours (25h59m past provider timestamp, but only 2h past ingestion!).
	// A fresh restarted Pod B MUST still deduplicate it!
	clk.Advance(2 * time.Hour)
	podB := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)
	rec2 := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
	if rec2.Code != http.StatusOK {
		t.Fatalf("podB +2h retry status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var resp2 gen.WebhookEndpoint
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.Duplicate == nil || !*resp2.Duplicate || resp2.Dispatched == nil || *resp2.Dispatched {
		t.Fatalf("podB +2h retry expired prematurely! want duplicate=true dispatched=false, got %+v", resp2)
	}
	if len(sharedCmds.All()) != 1 {
		t.Fatalf("prematurely expired SQL dedupe dispatched duplicate command: total=%d", len(sharedCmds.All()))
	}

	// Advance clock past the full 24h dedupe TTL from ingestion (+23h more -> +25h total).
	// Claim expires cleanly and can be re-acquired.
	clk.Advance(23 * time.Hour)
	podC := bootWiredCloudPod(t, db, app.Config{Role: app.RoleAPI, Env: "local"}, clk, sec, sharedCmds)
	rec3 := doReq(t, podC.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
	if rec3.Code != http.StatusOK {
		t.Fatalf("podC +25h status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	var resp3 gen.WebhookEndpoint
	_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
	if resp3.Dispatched == nil || !*resp3.Dispatched {
		t.Fatalf("expected claim to expire cleanly after full 24h TTL, got %+v", resp3)
	}
}

// --- Local test helpers for Round 2 ---

func bootWiredPodWithCustomDispatcher(t *testing.T, db *seededCloudDB, cfg app.Config, clk ports.Clock, disp ingress.FireDispatcher) *app.App {
	t.Helper()
	t.Setenv("OTEL_SDK_DISABLED", "true")
	sec := newStrictSchemedSecrets(map[string]string{
		"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		"env:KMS_KEY_DATA":        "r2-custom-disp-kms-key-0123456789abcdef",
		"env:MAIL_INBOUND_SECRET": testInboundSecret,
	})
	memBlobs := corefakes.NewMemoryBlobs(clk)
	pod, err := app.New(context.Background(), cfg,
		app.WithClock(clk),
		app.WithSecrets(sec),
		app.WithTelemetryOptions(
			telemetry.WithLogWriter(io.Discard),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithDisableRetry(),
			telemetry.WithExportTimeout(50*time.Millisecond),
		),
		app.WithRegistrations(
			func(a *app.App) {
				a.Blobs = memBlobs
				a.Repos.Register("core.store", db.core)
				a.Repos.Register("devices.store", db.devStore)
				a.Repos.Register("routines.dispatcher", disp)
			},
			enforcer.WireApp,
			ingress.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	return pod
}

type refusingSecretsStore struct {
	refuseRefs map[string]error
	values     map[string]string
}

func (r *refusingSecretsStore) Get(_ context.Context, ref string) (string, error) {
	if err, ok := r.refuseRefs[ref]; ok {
		return "", err
	}
	if v, ok := r.values[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (r *refusingSecretsStore) Put(_ context.Context, ref, val string) error {
	r.values[ref] = val
	return nil
}

func (r *refusingSecretsStore) Delete(_ context.Context, ref string) error {
	delete(r.values, ref)
	return nil
}

var _ ports.Secrets = (*refusingSecretsStore)(nil)
