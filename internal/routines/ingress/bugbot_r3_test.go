package ingress_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/ingress"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestBugbotR3_1_PostEnqueueFireErrorPreservesDedupeNoDoubleDispatch verifies Round 3 Finding 1:
// When h.dispatcher.Fire returns err != nil AFTER commands.Enqueue has durably
// committed routine.fire (res.Dispatched == true), neither ReceiveWebhook nor
// ReceiveInboundEmail releases the dedupe claim — instead, they seal the
// delivery receipt so retries across UTC minute boundaries and restarts never
// double-dispatch. When !res.Dispatched, the claim is still released for retry.
func TestBugbotR3_1_PostEnqueueFireErrorPreservesDedupeNoDoubleDispatch(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "r3-1-kms-shared-key-0123456789abcdef")
	t.Setenv("MAIL_INBOUND_SECRET", testInboundSecret)

	t.Run("webhook_post_enqueue_error_seals_dedupe_across_minute_and_restart", func(t *testing.T) {
		redisAddr, _ := startFakeRedisDedupeServer(t, "r3-wh-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)

		var calls atomic.Int32
		var wantFireID string
		var mu sync.Mutex
		postEnqueueErrDisp := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			calls.Add(1)
			fid := fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID)
			mu.Lock()
			wantFireID = fid
			mu.Unlock()
			// Simulate commands.Enqueue committed, then runs.Put / publishFiredEvent failed.
			return cloud.DispatchResult{
				FireID:     fid,
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, errors.New("post-enqueue runs.Put transient error")
		})

		redisURL := "redis://:r3-wh-pw@" + redisAddr + "/0"
		podA := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, postEnqueueErrDisp)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		if rotRec.Code != http.StatusOK {
			t.Fatalf("rotate status=%d body=%s", rotRec.Code, rotRec.Body.String())
		}
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"post-enqueue-webhook-err"}`)
		headers := map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "r3-post-enqueue-wh-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		}

		// Attempt 1 fails with 500 AFTER commands.Enqueue succeeded (Dispatched=true).
		rec1 := doReq(t, podA.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if rec1.Code != http.StatusInternalServerError {
			t.Fatalf("attempt 1 status=%d body=%s, want 500", rec1.Code, rec1.Body.String())
		}
		if calls.Load() != 1 {
			t.Fatalf("calls after attempt 1 = %d, want 1", calls.Load())
		}

		// Advance clock across UTC minute boundary (+5m) and boot a brand-new Pod B!
		clk.Advance(5 * time.Minute)
		podB := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, postEnqueueErrDisp)

		rec2 := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, headers)
		if rec2.Code != http.StatusOK {
			t.Fatalf("podB retry status=%d body=%s, want 200 duplicate", rec2.Code, rec2.Body.String())
		}
		var resp2 gen.WebhookEndpoint
		_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
		if resp2.Duplicate == nil || !*resp2.Duplicate || resp2.Dispatched == nil || *resp2.Dispatched {
			t.Fatalf("podB retry want duplicate=true dispatched=false, got %+v", resp2)
		}
		mu.Lock()
		expectedFID := wantFireID
		mu.Unlock()
		if resp2.FireId == nil || *resp2.FireId != expectedFID {
			t.Fatalf("podB retry fire_id=%v, want %s", resp2.FireId, expectedFID)
		}
		if calls.Load() != 1 {
			t.Fatalf("post-enqueue webhook error double-dispatched on retry! calls=%d, want 1", calls.Load())
		}
	})

	t.Run("webhook_post_enqueue_error_with_canceled_context_still_seals_dedupe", func(t *testing.T) {
		redisAddr, _ := startFakeRedisDedupeServer(t, "r3-wh-cancel-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)

		var reqCancel atomic.Pointer[context.CancelFunc]
		var calls atomic.Int32
		disp := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			calls.Add(1)
			if fn := reqCancel.Load(); fn != nil {
				(*fn)()
			}
			return cloud.DispatchResult{
				FireID:     fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID),
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, context.Canceled
		})

		redisURL := "redis://:r3-wh-cancel-pw@" + redisAddr + "/0"
		podA := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, disp)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		rotRec := doReq(t, podA.Router, http.MethodPost, "/api/v1/routines/"+acmeWebhookRoutine+"/webhook:rotate", []byte(`{}`), map[string]string{
			"Authorization": "Bearer " + ownerTok,
		})
		var ep gen.WebhookEndpoint
		_ = json.Unmarshal(rotRec.Body.Bytes(), &ep)

		body := []byte(`{"event":"post-enqueue-cancel"}`)
		reqCtx, cancel := context.WithCancel(context.Background())
		reqCancel.Store(&cancel)
		defer cancel()

		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/hooks/"+*ep.Id, bytes.NewReader(body)).WithContext(reqCtx)
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("Idempotency-Key", "r3-post-enqueue-cancel-1")
		req1.Header.Set(ingress.HeaderSignature, ingress.SignPayload(*ep.Secret, body))
		rec1 := httptest.NewRecorder()
		podA.Router.ServeHTTP(rec1, req1)
		if rec1.Code == http.StatusOK {
			t.Fatalf("attempt 1 unexpectedly returned 200")
		}

		clk.Advance(3 * time.Minute)
		podB := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, disp)
		rec2 := doReq(t, podB.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
			"Content-Type":          "application/json",
			"Idempotency-Key":       "r3-post-enqueue-cancel-1",
			ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("podB retry status=%d body=%s, want 200 duplicate", rec2.Code, rec2.Body.String())
		}
		var resp2 gen.WebhookEndpoint
		_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
		if resp2.Duplicate == nil || !*resp2.Duplicate || resp2.Dispatched == nil || *resp2.Dispatched {
			t.Fatalf("want duplicate=true dispatched=false, got %+v", resp2)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls=%d, want 1", calls.Load())
		}
	})

	t.Run("email_post_enqueue_error_on_routine1_seals_routine1_and_retries_only_routine2", func(t *testing.T) {
		redisAddr, _ := startFakeRedisDedupeServer(t, "r3-email-pw")
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)

		const secondEmailRoutineID = "01J9RTNEMA1L30000000000003"
		const secondEmailTriggerID = "01J9TRGEMA1L30000000000003"
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		if err := db.rtnStore.Routines().Put(acmeCtx, storeroutines.Routine{
			ID:          secondEmailRoutineID,
			AccountID:   acmeAccountID,
			BotID:       acmeBotAtlasID,
			Name:        "Second Email Routine R3",
			Instruction: "Handle second email routine",
			Enabled:     true,
			Retry:       "none",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed second routine: %v", err)
		}
		if err := db.rtnStore.Triggers().Put(acmeCtx, storeroutines.RoutineTrigger{
			ID:        secondEmailTriggerID,
			RoutineID: secondEmailRoutineID,
			AccountID: acmeAccountID,
			Kind:      string(fire.TriggerEmail),
			Spec:      storeroutines.JSONB(`{"from":"@vendor.test"}`),
		}); err != nil {
			t.Fatalf("seed second trigger: %v", err)
		}

		var (
			mu          sync.Mutex
			callsByRtn  = make(map[string]int)
			firstFailed = false
		)
		disp := ingress.FireDispatcherFunc(func(ctx context.Context, req cloud.DispatchRequest) (cloud.DispatchResult, error) {
			mu.Lock()
			defer mu.Unlock()
			callsByRtn[req.Routine.ID]++
			fid := fire.FireID(req.Routine.ID, req.Trigger.ID, req.ScheduledAt, req.EventID)
			if !firstFailed {
				firstFailed = true
				// Routine 1 committed routine.fire (Dispatched=true) then failed post-enqueue!
				return cloud.DispatchResult{
					FireID:     fid,
					Claimed:    true,
					Dispatched: true,
					Status:     fire.StatusDispatched,
				}, errors.New("post-enqueue publishFiredEvent failure")
			}
			return cloud.DispatchResult{
				FireID:     fid,
				Claimed:    true,
				Dispatched: true,
				Status:     fire.StatusDispatched,
			}, nil
		})

		redisURL := "redis://:r3-email-pw@" + redisAddr + "/0"
		podA := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, disp)

		mailBody := []byte(`{"message_id":"<r3-post-enqueue-mail-1@vendor.test>","from":"alerts@vendor.test","to":["atlas+acme@inbound.hugo.app"],"subject":"R3 Post Enqueue","text":"hello"}`)
		headers := map[string]string{
			"Content-Type":          "application/json",
			ingress.HeaderSignature: ingress.SignPayload(testInboundSecret, mailBody),
		}

		// Attempt 1: Routine 1 enqueues then fails post-enqueue -> 500; Routine 1 dedupe MUST stay sealed.
		rec1 := doReq(t, podA.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, headers)
		if rec1.Code != http.StatusInternalServerError {
			t.Fatalf("attempt 1 status=%d body=%s, want 500", rec1.Code, rec1.Body.String())
		}

		// Attempt 2 across UTC minute boundary (+5m) on a fresh Pod B:
		// Routine 1 MUST be skipped as duplicate; Routine 2 MUST execute!
		clk.Advance(5 * time.Minute)
		podB := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, disp)

		rec2 := doReq(t, podB.Router, http.MethodPost, "/api/v1/inbound-email", mailBody, headers)
		if rec2.Code != http.StatusOK {
			t.Fatalf("attempt 2 status=%d body=%s, want 200", rec2.Code, rec2.Body.String())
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
			if callsByRtn[rid] != 1 {
				mu.Unlock()
				t.Fatalf("routine %s called %d times, want exactly 1 (full=%v)", rid, callsByRtn[rid], callsByRtn)
			}
		}
		mu.Unlock()

		// Attempt 3 on Pod C: both routines are now duplicates -> 0 extra calls!
		clk.Advance(5 * time.Minute)
		podC := bootWiredPodWithCustomDispatcher(t, db, app.Config{
			Role:     app.RoleAPI,
			Env:      "local",
			RedisURL: redisURL,
		}, clk, disp)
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
			if callsByRtn[rid] != 1 {
				mu.Unlock()
				t.Fatalf("routine %s called %d times after duplicate retry, want 1", rid, callsByRtn[rid])
			}
		}
		mu.Unlock()
	})
}

// TestBugbotR3_2_UnboundedProviderTimestampNeverBreaksPayloadJSONMarshal verifies Round 3 Finding 2:
// 13-digit Unix millisecond epochs are cleanly converted to UTC timestamps, and
// huge/out-of-range integer timestamps or out-of-range ReceivedAt values (year outside
// [1970, 9999]) are rejected/omitted so json.Marshal of UntrustedIngressPayload never
// fails with HTTP 500.
func TestBugbotR3_2_UnboundedProviderTimestampNeverBreaksPayloadJSONMarshal(t *testing.T) {
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("KMS_KEY_DATA", "r3-2-kms-shared-key-0123456789abcdef")
	t.Setenv("MAIL_INBOUND_SECRET", testInboundSecret)

	t.Run("webhook_13_digit_ms_and_out_of_range_timestamps_marshal_cleanly", func(t *testing.T) {
		fixedNow := time.Now().UTC().Truncate(time.Second)
		db := openSeededCloudDB(t, fixedNow)
		clk := corefakes.NewFakeClock(fixedNow)
		sharedCmds := &recordingCommands{}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		sec := newStrictSchemedSecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_DATA":        "r3-2-kms-shared-key-0123456789abcdef",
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

		cases := []struct {
			name    string
			header  string
			value   string
			wantTS  *time.Time
			idemKey string
		}{
			{
				name:    "13_digit_unix_millis_normalized",
				header:  ingress.HeaderWebhookTimestamp,
				value:   "1734000000123",
				wantTS:  ptrTime(time.UnixMilli(1734000000123).UTC()),
				idemKey: "r3-ts-ms-1",
			},
			{
				name:    "10_digit_unix_seconds_preserved",
				header:  ingress.HeaderTimestamp,
				value:   "1734000000",
				wantTS:  ptrTime(time.Unix(1734000000, 0).UTC()),
				idemKey: "r3-ts-sec-1",
			},
			{
				name:    "huge_18_digit_integer_omitted_no_500",
				header:  ingress.HeaderWebhookTimestamp,
				value:   "999999999999999999",
				wantTS:  nil,
				idemKey: "r3-ts-huge-1",
			},
			{
				name:    "year_10000_seconds_omitted_no_500",
				header:  ingress.HeaderWebhookTimestamp,
				value:   "253402300800",
				wantTS:  nil,
				idemKey: "r3-ts-y10000-1",
			},
			{
				name:    "max_int64_omitted_no_500",
				header:  ingress.HeaderTimestamp,
				value:   "9223372036854775807",
				wantTS:  nil,
				idemKey: "r3-ts-maxint64-1",
			},
			{
				name:    "year_0000_rfc3339_omitted_no_500",
				header:  ingress.HeaderTimestamp,
				value:   "0000-01-01T00:00:00Z",
				wantTS:  nil,
				idemKey: "r3-ts-y0000-1",
			},
		}

		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				body := []byte(`{"case":"` + tc.name + `"}`)
				rec := doReq(t, pod.Router, http.MethodPost, "/api/v1/hooks/"+*ep.Id, body, map[string]string{
					"Content-Type":          "application/json",
					"Idempotency-Key":       tc.idemKey,
					tc.header:               tc.value,
					ingress.HeaderSignature: ingress.SignPayload(*ep.Secret, body),
				})
				if rec.Code != http.StatusOK {
					t.Fatalf("case %s status=%d body=%s, want 200", tc.name, rec.Code, rec.Body.String())
				}
				var resp gen.WebhookEndpoint
				_ = json.Unmarshal(rec.Body.Bytes(), &resp)
				if resp.Dispatched == nil || !*resp.Dispatched {
					t.Fatalf("case %s expected dispatched=true, got %+v", tc.name, resp)
				}

				cmds := sharedCmds.All()
				if len(cmds) != i+1 {
					t.Fatalf("case %s commands=%d, want %d", tc.name, len(cmds), i+1)
				}
				var fireCmd cloud.RoutineFireCommand
				if err := json.Unmarshal(cmds[i].Payload, &fireCmd); err != nil {
					t.Fatalf("unmarshal RoutineFireCommand: %v", err)
				}
				var payload ingress.UntrustedIngressPayload
				if err := json.Unmarshal(fireCmd.Payload, &payload); err != nil {
					t.Fatalf("unmarshal UntrustedIngressPayload: %v", err)
				}
				if tc.wantTS == nil {
					if payload.ProviderTimestamp != nil {
						t.Fatalf("case %s provider_timestamp=%v, want nil", tc.name, payload.ProviderTimestamp)
					}
				} else {
					if payload.ProviderTimestamp == nil || !payload.ProviderTimestamp.Equal(*tc.wantTS) {
						t.Fatalf("case %s provider_timestamp=%v, want %s", tc.name, payload.ProviderTimestamp, tc.wantTS.Format(time.RFC3339Nano))
					}
				}
			})
		}
	})

	t.Run("inbound_email_out_of_range_received_at_and_huge_header_marshal_cleanly", func(t *testing.T) {
		outOfRangeReceivedAt := time.Unix(1734000000000, 0).UTC() // Year 56922 — breaks time.Time.MarshalJSON!
		fx := setupIngressFixture(t, func(o *fixtureOpts) {
			o.mailVerifier = staticMailVerifier{
				mail: ports.InboundMail{
					MessageID:  "<r3-out-of-range-mail@vendor.test>",
					From:       "alerts@vendor.test",
					To:         []string{"atlas@inbound.hugo.app"},
					Subject:    "Out of range timestamp",
					TextBody:   "Should still dispatch cleanly without 500.",
					ReceivedAt: outOfRangeReceivedAt,
				},
			}
		})

		body := []byte(`{"raw":"email"}`)
		rec := doReq(t, fx.router, http.MethodPost, "/api/v1/inbound-email", body, map[string]string{
			"Content-Type":                 "application/json",
			ingress.HeaderWebhookTimestamp: "999999999999999999",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("inbound email with out-of-range ReceivedAt status=%d body=%s, want 200", rec.Code, rec.Body.String())
		}
		var resp gen.WebhookEndpoint
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Dispatched == nil || !*resp.Dispatched {
			t.Fatalf("expected dispatched=true, got %+v", resp)
		}

		cmds := fx.cmds.All()
		if len(cmds) != 1 {
			t.Fatalf("commands=%d, want 1", len(cmds))
		}
		var fireCmd cloud.RoutineFireCommand
		_ = json.Unmarshal(cmds[0].Payload, &fireCmd)
		var payload ingress.UntrustedIngressPayload
		if err := json.Unmarshal(fireCmd.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload.ProviderTimestamp != nil {
			t.Fatalf("expected nil provider_timestamp for out-of-range ReceivedAt, got %v", payload.ProviderTimestamp)
		}

		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		row, err := fx.rtnStore.InboundEmails().Get(acmeCtx, *resp.Id)
		if err != nil {
			t.Fatalf("InboundEmails.Get: %v", err)
		}
		if !row.ReceivedAt.UTC().Equal(fx.clock.Now().UTC()) {
			t.Fatalf("inbound_emails.received_at=%s, want fallback ingestion clock %s", row.ReceivedAt.UTC(), fx.clock.Now().UTC())
		}
	})
}

func ptrTime(ts time.Time) *time.Time {
	return &ts
}

type staticMailVerifier struct {
	mail ports.InboundMail
}

func (s staticMailVerifier) Verify(_ context.Context, _ ports.InboundMailRequest) (ports.InboundMail, error) {
	return s.mail, nil
}
