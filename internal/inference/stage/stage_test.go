package stage_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/inference/stage"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect/conformance"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func testKEKHex(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		t.Fatalf("rand KEK: %v", err)
	}
	return hex.EncodeToString(raw)
}

func newTestStore(t *testing.T, maxBytes int, defaultTTL time.Duration) (*stage.Store, *stage.FakeRedis, *fakeClock, *sdkmetric.ManualReader, *lockedBuf, string) {
	t.Helper()
	clk := newFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	backend := stage.NewFakeRedis(clk)
	kekHex := testKEKHex(t)
	secrets := secretsenv.NewMap(map[string]string{
		"KMS_KEY_DATA": kekHex,
	})
	wrapper, err := stage.NewSecretKMSWrapper(secrets, stage.DefaultKMSKeySecretRef)
	if err != nil {
		t.Fatalf("NewSecretKMSWrapper: %v", err)
	}
	cipher, err := stage.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	var logBuf lockedBuf
	logger := telemetry.NewLogger("hugo-cloud-api", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	store, err := stage.New(stage.Config{
		Backend:     backend,
		Cipher:      cipher,
		Clock:       clk,
		DefaultTTL:  defaultTTL,
		MaxBytes:    maxBytes,
		StageOps:    inst.InferenceStageOps,
		Logger:      logger,
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("stage.New: %v", err)
	}
	return store, backend, clk, reader, &logBuf, kekHex
}

func sampleEntry(selectionID string, payload []byte) modelselect.StagedPrompt {
	return modelselect.StagedPrompt{
		SelectionID:     selectionID,
		BotID:           conformance.AcmeAtlasBotID,
		ConversationID:  "conv-acme-01",
		ActorUserID:     conformance.AcmeOwnerUserID,
		ModeRequested:   modelselect.SelectionModeProfile,
		ProfileID:       "prof-adaptive-neon",
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortHigh,
		PromptPayload:   payload,
		ContentType:     "application/json",
	}
}

func collectStageOpsCounts(t *testing.T, reader *sdkmetric.ManualReader) (map[string]int64, []string) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	counts := make(map[string]int64)
	var attrKeys []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricInferenceStageOps {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("unexpected metric data type %T for %s", m.Data, m.Name)
			}
			for _, dp := range sum.DataPoints {
				var opVal string
				iter := dp.Attributes.Iter()
				for iter.Next() {
					kv := iter.Attribute()
					k := string(kv.Key)
					attrKeys = append(attrKeys, k)
					if k == "op" {
						opVal = kv.Value.AsString()
					}
				}
				counts[opVal] += dp.Value
			}
		}
	}
	return counts, attrKeys
}

func TestAC1_PutEncryptsWithAADAndEnforcesSizeAndTTL(t *testing.T) {
	const maxBytes = 4096
	store, backend, clk, _, logBuf, kekHex := newTestStore(t, maxBytes, 120*time.Second)
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	canaryPrompt := `{"messages":[{"role":"user","text":"CONFIDENTIAL_PROMPT_CANARY_987654321_DO_NOT_PERSIST_IN_PLAIN"}]}`
	entry := sampleEntry("sel-ac1-01", []byte(canaryPrompt))

	exp, err := store.Put(ctx, entry, 120*time.Second)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if want := clk.Now().Add(120 * time.Second); !exp.Equal(want) {
		t.Fatalf("expiresAt = %v, want %v", exp, want)
	}

	// Verify exact Redis key format and zero plaintext leakage in Redis.
	key := stage.StageKey(conformance.AcmeAccountID, "sel-ac1-01")
	if wantKey := "hugo:stage:sel:" + conformance.AcmeAccountID + ":sel-ac1-01"; key != wantKey {
		t.Fatalf("StageKey = %q, want %q", key, wantKey)
	}
	raw, ok := backend.RawValue(key)
	if !ok {
		t.Fatalf("expected key %q in Redis backend, keys=%v", key, backend.Keys())
	}
	for _, forbidden := range []string{
		"CONFIDENTIAL_PROMPT_CANARY_987654321",
		"DO_NOT_PERSIST_IN_PLAIN",
		"conv-acme-01",
		conformance.AcmeOwnerUserID,
		"gemini-4-neon",
		kekHex,
	} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("raw Redis value leaked sensitive/plaintext string %q", forbidden)
		}
	}

	// Storing the same payload again must produce fresh ciphertext (random DEK + random nonce).
	entry2 := sampleEntry("sel-ac1-02", []byte(canaryPrompt))
	if _, err := store.Put(ctx, entry2, 120*time.Second); err != nil {
		t.Fatalf("Put second: %v", err)
	}
	raw2, _ := backend.RawValue(stage.StageKey(conformance.AcmeAccountID, "sel-ac1-02"))
	if raw == raw2 {
		t.Fatal("two Put calls with identical prompt produced identical Redis values (expected fresh DEK/nonce)")
	}

	// Exact maxBytes succeeds; maxBytes+1 fails with ErrStagePayloadTooLarge.
	exact := sampleEntry("sel-ac1-exact", bytes.Repeat([]byte("a"), maxBytes))
	if _, err := store.Put(ctx, exact, 60*time.Second); err != nil {
		t.Fatalf("Put exact maxBytes: %v", err)
	}
	oversized := sampleEntry("sel-ac1-over", bytes.Repeat([]byte("a"), maxBytes+1))
	if _, err := store.Put(ctx, oversized, 60*time.Second); !errors.Is(err, modelselect.ErrStagePayloadTooLarge) {
		t.Fatalf("Put oversized: want ErrStagePayloadTooLarge, got %v", err)
	}

	// TTL clamping: 5s -> 30s, 600s -> 300s, 0 -> default (120s).
	expLow, err := store.Put(ctx, sampleEntry("sel-ttl-low", []byte("hi")), 5*time.Second)
	if err != nil || !expLow.Equal(clk.Now().Add(30*time.Second)) {
		t.Fatalf("low TTL clamp: got (%v, %v), want +30s", expLow, err)
	}
	expHigh, err := store.Put(ctx, sampleEntry("sel-ttl-high", []byte("hi")), 600*time.Second)
	if err != nil || !expHigh.Equal(clk.Now().Add(300*time.Second)) {
		t.Fatalf("high TTL clamp: got (%v, %v), want +300s", expHigh, err)
	}
	expDefault, err := store.Put(ctx, sampleEntry("sel-ttl-def", []byte("hi")), 0)
	if err != nil || !expDefault.Equal(clk.Now().Add(120*time.Second)) {
		t.Fatalf("default TTL: got (%v, %v), want +120s", expDefault, err)
	}

	// Logs must never contain plaintext prompt, raw ciphertext, or KMS key.
	logs := logBuf.String()
	for _, forbidden := range []string{"CONFIDENTIAL_PROMPT_CANARY_987654321", kekHex, raw} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("logs leaked forbidden string %q:\n%s", forbidden, logs)
		}
	}

	// Env config parsing and clamping.
	t.Run("LoadEnvConfig", func(t *testing.T) {
		defCfg, err := stage.LoadEnvConfig(func(string) (string, bool) { return "", false })
		if err != nil || defCfg.DefaultTTL != 120*time.Second || defCfg.MaxBytes != 1<<20 {
			t.Fatalf("defaults mismatch: cfg=%+v err=%v", defCfg, err)
		}

		clampedCfg, err := stage.LoadEnvConfig(func(k string) (string, bool) {
			switch k {
			case stage.EnvStageTTLSeconds:
				return "10", true
			case stage.EnvStageMaxBytes:
				return "2048", true
			default:
				return "", false
			}
		})
		if err != nil || clampedCfg.DefaultTTL != 30*time.Second || clampedCfg.MaxBytes != 2048 {
			t.Fatalf("clamped config mismatch: cfg=%+v err=%v", clampedCfg, err)
		}

		highCfg, err := stage.LoadEnvConfig(func(k string) (string, bool) {
			if k == stage.EnvStageTTLSeconds {
				return "999", true
			}
			return "", false
		})
		if err != nil || highCfg.DefaultTTL != 300*time.Second {
			t.Fatalf("high clamp mismatch: cfg=%+v err=%v", highCfg, err)
		}

		for _, bad := range []string{"0", "-5", "not-a-number"} {
			if _, err := stage.LoadEnvConfig(func(k string) (string, bool) {
				if k == stage.EnvStageTTLSeconds {
					return bad, true
				}
				return "", false
			}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("bad TTL %q: want ErrInvalidInput, got %v", bad, err)
			}
			if _, err := stage.LoadEnvConfig(func(k string) (string, bool) {
				if k == stage.EnvStageMaxBytes {
					return bad, true
				}
				return "", false
			}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("bad MaxBytes %q: want ErrInvalidInput, got %v", bad, err)
			}
		}
	})

	// KMS key wrapper rejects uninitialized placeholders and expands gsm: refs.
	t.Run("SecretKMSWrapperValidation", func(t *testing.T) {
		placeholderSecrets := secretsenv.NewMap(map[string]string{
			"KMS_KEY_DATA": "__GENERATE_HEX32__",
		})
		w, err := stage.NewSecretKMSWrapper(placeholderSecrets, "")
		if err != nil {
			t.Fatalf("NewSecretKMSWrapper: %v", err)
		}
		if _, err := w.WrapDEK(context.Background(), []byte("aad"), make([]byte, 32)); !errors.Is(err, stage.ErrKMSUnavailable) {
			t.Fatalf("placeholder KEK: want ErrKMSUnavailable, got %v", err)
		}

		// Explicit gsm: indirection through ports.Secrets.
		gsmKey := testKEKHex(t)
		indSecrets := secretsenv.NewMap(map[string]string{
			"KMS_KEY_DATA": "gsm:hugo-kms-data",
		})
		if err := indSecrets.Put(context.Background(), "gsm:hugo-kms-data", gsmKey); err != nil {
			t.Fatalf("Put gsm secret: %v", err)
		}
		w2, err := stage.NewSecretKMSWrapper(indSecrets, "")
		if err != nil {
			t.Fatalf("NewSecretKMSWrapper(gsm): %v", err)
		}
		dek := bytes.Repeat([]byte{0x42}, 32)
		wrapped, err := w2.WrapDEK(context.Background(), []byte("aad-1"), dek)
		if err != nil {
			t.Fatalf("WrapDEK(gsm): %v", err)
		}
		unwrapped, err := w2.UnwrapDEK(context.Background(), []byte("aad-1"), wrapped)
		if err != nil || !bytes.Equal(unwrapped, dek) {
			t.Fatalf("UnwrapDEK(gsm) mismatch: err=%v", err)
		}
	})
}

func TestAC2_AtomicSingleUseConsumeAndConcurrency(t *testing.T) {
	store, backend, clk, _, _, _ := newTestStore(t, 1<<20, 120*time.Second)
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	payload := []byte(`{"messages":[{"role":"user","text":"atomic single-use prompt body"}]}`)
	entry := sampleEntry("sel-ac2-single", payload)
	if _, err := store.Put(ctx, entry, 60*time.Second); err != nil {
		t.Fatalf("Put: %v", err)
	}

	req := modelselect.StageConsumeRequest{
		SelectionID:    entry.SelectionID,
		ConversationID: entry.ConversationID,
		ActorUserID:    entry.ActorUserID,
	}

	got, err := store.Consume(ctx, req)
	if err != nil {
		t.Fatalf("first Consume: %v", err)
	}
	if !bytes.Equal(got.PromptPayload, payload) ||
		got.AccountID != conformance.AcmeAccountID ||
		got.BotID != entry.BotID ||
		got.ConversationID != entry.ConversationID ||
		got.ActorUserID != entry.ActorUserID ||
		got.ResolvedTarget != entry.ResolvedTarget ||
		got.ReasoningEffort != entry.ReasoningEffort {
		t.Fatalf("consumed entry mismatch: %+v", got)
	}

	// Active stage key must be gone immediately; consumed tombstone must hold zero prompt content.
	if _, exists := backend.RawValue(stage.StageKey(conformance.AcmeAccountID, entry.SelectionID)); exists {
		t.Fatal("active stage key was not deleted after Consume")
	}
	tomb, exists := backend.RawValue(stage.ConsumedKey(conformance.AcmeAccountID, entry.SelectionID))
	if !exists {
		t.Fatal("expected consumed tombstone to exist for remaining TTL")
	}
	if strings.Contains(tomb, "atomic single-use") || len(tomb) != 64 {
		t.Fatalf("unexpected consumed tombstone value (len=%d): must be 64-char binding hash only", len(tomb))
	}

	// Second consume before TTL expiry returns ErrStageConsumed.
	if _, err := store.Consume(ctx, req); !errors.Is(err, modelselect.ErrStageConsumed) {
		t.Fatalf("second Consume: want ErrStageConsumed, got %v", err)
	}

	// Once TTL elapses, even the consumed tombstone expires -> ErrStageExpired.
	clk.Advance(60 * time.Second)
	if _, err := store.Consume(ctx, req); !errors.Is(err, modelselect.ErrStageExpired) {
		t.Fatalf("Consume after TTL expiry: want ErrStageExpired, got %v", err)
	}

	// High-concurrency race: 32 goroutines racing on the same selection -> strictly 1 winner.
	raceEntry := sampleEntry("sel-ac2-race", payload)
	if _, err := store.Put(ctx, raceEntry, 120*time.Second); err != nil {
		t.Fatalf("Put raceEntry: %v", err)
	}
	raceReq := modelselect.StageConsumeRequest{
		SelectionID:    raceEntry.SelectionID,
		ConversationID: raceEntry.ConversationID,
		ActorUserID:    raceEntry.ActorUserID,
	}

	const racers = 32
	start := make(chan struct{})
	var winners atomic.Int32
	var consumed atomic.Int32
	var unexpected atomic.Int32
	var wg sync.WaitGroup
	wg.Add(racers)
	for range racers {
		go func() {
			defer wg.Done()
			<-start
			res, cErr := store.Consume(ctx, raceReq)
			switch {
			case cErr == nil && bytes.Equal(res.PromptPayload, payload):
				winners.Add(1)
			case errors.Is(cErr, modelselect.ErrStageConsumed):
				consumed.Add(1)
			default:
				unexpected.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if unexpected.Load() != 0 || winners.Load() != 1 || consumed.Load() != racers-1 {
		t.Fatalf("concurrent Consume: winners=%d consumed=%d unexpected=%d (want 1/%d/0)",
			winners.Load(), consumed.Load(), unexpected.Load(), racers-1)
	}
}

func TestAC3_TamperedAADAndMismatchedCallerFailClosedWithoutBurning(t *testing.T) {
	store, backend, _, _, _, kekHex := newTestStore(t, 1<<20, 120*time.Second)
	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)

	payload := []byte(`{"messages":[{"role":"user","text":"TOP_SECRET_ACME_PROMPT_AC3"}]}`)
	entry := sampleEntry("sel-ac3-01", payload)
	if _, err := store.Put(acmeCtx, entry, 120*time.Second); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// 1. Wrong account_id (cross-tenant).
	if got, err := store.Consume(globexCtx, modelselect.StageConsumeRequest{
		SelectionID:    entry.SelectionID,
		ConversationID: entry.ConversationID,
		ActorUserID:    entry.ActorUserID,
	}); !errors.Is(err, modelselect.ErrStageExpired) && !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Consume: want ErrStageExpired/ErrNotFound, got (%+v, %v)", got, err)
	} else if len(got.PromptPayload) != 0 {
		t.Fatal("cross-tenant Consume returned non-empty payload")
	}

	// 2. Same tenant, wrong conversation_id.
	if got, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
		SelectionID:    entry.SelectionID,
		ConversationID: "conv-other-999",
		ActorUserID:    entry.ActorUserID,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("wrong conversation_id Consume: want ErrNotFound, got (%+v, %v)", got, err)
	} else if len(got.PromptPayload) != 0 {
		t.Fatal("wrong conversation_id Consume returned non-empty payload")
	}

	// 3. Same tenant, wrong actor_id.
	if got, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
		SelectionID:    entry.SelectionID,
		ConversationID: entry.ConversationID,
		ActorUserID:    conformance.AcmeMemberUserID,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("wrong actor_id Consume: want ErrNotFound, got (%+v, %v)", got, err)
	} else if len(got.PromptPayload) != 0 {
		t.Fatal("wrong actor_id Consume returned non-empty payload")
	}

	// Legitimate Redis entry MUST still be intact and consumable!
	if _, exists := backend.RawValue(stage.StageKey(conformance.AcmeAccountID, entry.SelectionID)); !exists {
		t.Fatal("mismatched caller probes burned the legitimate caller's Redis key!")
	}
	got, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
		SelectionID:    entry.SelectionID,
		ConversationID: entry.ConversationID,
		ActorUserID:    entry.ActorUserID,
	})
	if err != nil {
		t.Fatalf("legitimate Consume after mismatch probes failed: %v", err)
	}
	if !bytes.Equal(got.PromptPayload, payload) {
		t.Fatalf("legitimate payload mismatch: got %q, want %q", got.PromptPayload, payload)
	}

	// Wrong actor probing an already-consumed selection must get ErrNotFound (never leak ErrStageConsumed).
	if _, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
		SelectionID:    entry.SelectionID,
		ConversationID: entry.ConversationID,
		ActorUserID:    conformance.AcmeMemberUserID,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("wrong actor probing consumed tombstone: want ErrNotFound, got %v", err)
	}

	// 4. Direct AEAD tampered AAD & ciphertext tampering checks.
	t.Run("DirectCipherTamperedAADAndBitFlips", func(t *testing.T) {
		kekBytes, _ := hex.DecodeString(kekHex)
		w, err := stage.NewStaticKMSWrapper(kekBytes)
		if err != nil {
			t.Fatalf("NewStaticKMSWrapper: %v", err)
		}
		c, err := stage.NewEnvelopeCipher(w)
		if err != nil {
			t.Fatalf("NewEnvelopeCipher: %v", err)
		}
		origBinding := stage.StageBinding{
			AccountID:      "acct-a",
			ConversationID: "bc",
			ActorUserID:    "actor-1",
			SelectionID:    "sel-1",
		}
		ct, err := c.Seal(context.Background(), origBinding, []byte("secret-payload"))
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}

		// Tampering any of the 4 AAD components (including boundary-shift attempts) must fail closed.
		tamperedBindings := []stage.StageBinding{
			{AccountID: "acct-b", ConversationID: "bc", ActorUserID: "actor-1", SelectionID: "sel-1"},
			{AccountID: "acct-a", ConversationID: "bd", ActorUserID: "actor-1", SelectionID: "sel-1"},
			{AccountID: "acct-a", ConversationID: "bc", ActorUserID: "actor-2", SelectionID: "sel-1"},
			{AccountID: "acct-a", ConversationID: "bc", ActorUserID: "actor-1", SelectionID: "sel-2"},
			{AccountID: "acct-ab", ConversationID: "c", ActorUserID: "actor-1", SelectionID: "sel-1"}, // boundary shift!
		}
		for i, bad := range tamperedBindings {
			if out, err := c.Open(context.Background(), bad, ct); !errors.Is(err, stage.ErrCipherAuthFailed) || len(out) != 0 {
				t.Fatalf("tampered binding #%d: want ErrCipherAuthFailed, got (%q, %v)", i, out, err)
			}
		}

		// Flipping a bit in wrappedDEK, nonce, or auth tag must fail closed.
		for _, idx := range []int{0, 5, len(ct) - 1} {
			corrupted := append([]byte(nil), ct...)
			corrupted[idx] ^= 0x01
			if out, err := c.Open(context.Background(), origBinding, corrupted); !errors.Is(err, stage.ErrCipherAuthFailed) || len(out) != 0 {
				t.Fatalf("bit-flip at byte %d: want ErrCipherAuthFailed, got (%q, %v)", idx, out, err)
			}
		}
	})

	// 5. Redis ciphertext transplant attack: attacker copies acme's valid ciphertext
	// under attacker's own binding tag prefix -> AEAD AAD check MUST reject!
	t.Run("RedisCiphertextTransplantRejectedByAAD", func(t *testing.T) {
		victimEntry := sampleEntry("sel-victim", payload)
		if _, err := store.Put(acmeCtx, victimEntry, 120*time.Second); err != nil {
			t.Fatalf("Put victim: %v", err)
		}
		rawVictim, ok := backend.RawValue(stage.StageKey(conformance.AcmeAccountID, "sel-victim"))
		if !ok {
			t.Fatal("missing victim key")
		}
		parts := strings.SplitN(rawVictim, ":", 3)
		if len(parts) != 3 {
			t.Fatalf("unexpected raw format: %q", rawVictim)
		}
		victimB64 := parts[2]

		attackerBinding := stage.StageBinding{
			AccountID:      conformance.AcmeAccountID,
			ConversationID: victimEntry.ConversationID,
			ActorUserID:    conformance.AcmeMemberUserID,
			SelectionID:    "sel-transplanted",
		}
		transplanted := "v1:" + attackerBinding.BindingTag() + ":" + victimB64
		backend.SetRaw(stage.StageKey(conformance.AcmeAccountID, "sel-transplanted"), transplanted, 120*time.Second)

		if got, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    "sel-transplanted",
			ConversationID: victimEntry.ConversationID,
			ActorUserID:    conformance.AcmeMemberUserID,
		}); !errors.Is(err, ports.ErrNotFound) || len(got.PromptPayload) != 0 {
			t.Fatalf("transplanted ciphertext Consume: want ErrNotFound with empty payload, got (%+v, %v)", got, err)
		}

		// Corrupted base64 ciphertext under matching prefix also fails closed cleanly.
		corruptB64 := "v1:" + attackerBinding.BindingTag() + ":" + base64.StdEncoding.EncodeToString([]byte("not-a-valid-envelope"))
		backend.SetRaw(stage.StageKey(conformance.AcmeAccountID, "sel-transplanted"), corruptB64, 120*time.Second)
		if _, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    "sel-transplanted",
			ConversationID: victimEntry.ConversationID,
			ActorUserID:    conformance.AcmeMemberUserID,
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("corrupted envelope Consume: want ErrNotFound, got %v", err)
		}
	})
}

func TestAC4_EvictTelemetryAndConformanceSuite(t *testing.T) {
	t.Run("EvictAndTelemetryCountersWithZeroIDAttrs", func(t *testing.T) {
		store, backend, clk, reader, _, _ := newTestStore(t, 1<<20, 120*time.Second)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)

		// Put 3 entries: one to consume, one to evict, one to expire.
		eConsume := sampleEntry("sel-m-consume", []byte(`{"text":"one"}`))
		eEvict := sampleEntry("sel-m-evict", []byte(`{"text":"two"}`))
		eExpire := sampleEntry("sel-m-expire", []byte(`{"text":"three"}`))
		for _, e := range []modelselect.StagedPrompt{eConsume, eEvict, eExpire} {
			if _, err := store.Put(acmeCtx, e, 60*time.Second); err != nil {
				t.Fatalf("Put %s: %v", e.SelectionID, err)
			}
		}

		// Mismatch probe -> op=miss without burning eConsume.
		if _, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    eConsume.SelectionID,
			ConversationID: eConsume.ConversationID,
			ActorUserID:    conformance.AcmeMemberUserID,
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("mismatch Consume: want ErrNotFound, got %v", err)
		}

		// Valid consume -> op=consume.
		if _, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    eConsume.SelectionID,
			ConversationID: eConsume.ConversationID,
			ActorUserID:    eConsume.ActorUserID,
		}); err != nil {
			t.Fatalf("valid Consume: %v", err)
		}

		// Cross-tenant evict does not remove acme's eEvict.
		if err := store.Evict(globexCtx, eEvict.SelectionID); err != nil {
			t.Fatalf("cross-tenant Evict: %v", err)
		}
		if _, ok := backend.RawValue(stage.StageKey(conformance.AcmeAccountID, eEvict.SelectionID)); !ok {
			t.Fatal("cross-tenant Evict deleted acme's key!")
		}

		// Legitimate evict deletes key immediately and increments op=evict.
		if err := store.Evict(acmeCtx, eEvict.SelectionID); err != nil {
			t.Fatalf("Evict: %v", err)
		}
		if _, ok := backend.RawValue(stage.StageKey(conformance.AcmeAccountID, eEvict.SelectionID)); ok {
			t.Fatal("Evict did not delete key immediately")
		}

		// Advance clock to expire eExpire -> op=expired.
		clk.Advance(61 * time.Second)
		if _, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    eExpire.SelectionID,
			ConversationID: eExpire.ConversationID,
			ActorUserID:    eExpire.ActorUserID,
		}); !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("expired Consume: want ErrStageExpired, got %v", err)
		}

		counts, attrKeys := collectStageOpsCounts(t, reader)
		wantCounts := map[string]int64{
			"put":     3,
			"consume": 1,
			"evict":   2, // 1 globex + 1 acme
			"expired": 1,
			"miss":    1,
		}
		for op, want := range wantCounts {
			if counts[op] != want {
				t.Errorf("hugo.inference.stage.ops{op=%s} = %d, want %d (all=%v)", op, counts[op], want, counts)
			}
		}
		for _, k := range attrKeys {
			if k != "op" {
				t.Errorf("unexpected metric attribute %q on hugo.inference.stage.ops (only 'op' allowed)", k)
			}
			if telemetry.IsForbiddenMetricAttrKey(k) {
				t.Errorf("forbidden ID metric attribute %q emitted", k)
			}
		}
	})

	t.Run("ConformanceSuite", func(t *testing.T) {
		conformance.RunStagedPromptStoreSuite(t, func(t *testing.T) conformance.StagedPromptStoreFixture {
			const maxBytes = 8192
			store, _, clk, _, _, _ := newTestStore(t, maxBytes, 120*time.Second)
			return conformance.StagedPromptStoreFixture{
				Store:    store,
				Advance:  clk.Advance,
				MaxBytes: maxBytes,
			}
		})
	})

	t.Run("ExistsReflectsPutEvictConsumeExpiryAndTenantIsolation", func(t *testing.T) {
		store, _, clk, _, _, _ := newTestStore(t, 8192, 60*time.Second)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)

		ok, err := store.Exists(acmeCtx, "sel-missing")
		if err != nil || ok {
			t.Fatalf("Exists(missing) = (%v, %v), want (false, nil)", ok, err)
		}

		e1 := sampleEntry("sel-exists-1", []byte(`{"p":1}`))
		if _, err := store.Put(acmeCtx, e1, 60*time.Second); err != nil {
			t.Fatalf("Put(e1): %v", err)
		}
		ok, err = store.Exists(acmeCtx, e1.SelectionID)
		if err != nil || !ok {
			t.Fatalf("Exists(active) = (%v, %v), want (true, nil)", ok, err)
		}
		// Cross-tenant check must return false without leaking presence.
		ok, err = store.Exists(globexCtx, e1.SelectionID)
		if err != nil || ok {
			t.Fatalf("Exists(cross-tenant) = (%v, %v), want (false, nil)", ok, err)
		}

		// Evict flips Exists to false immediately.
		if err := store.Evict(acmeCtx, e1.SelectionID); err != nil {
			t.Fatalf("Evict: %v", err)
		}
		ok, err = store.Exists(acmeCtx, e1.SelectionID)
		if err != nil || ok {
			t.Fatalf("Exists(after Evict) = (%v, %v), want (false, nil)", ok, err)
		}

		// Expiry flips Exists to false.
		e2 := sampleEntry("sel-exists-2", []byte(`{"p":2}`))
		if _, err := store.Put(acmeCtx, e2, 60*time.Second); err != nil {
			t.Fatalf("Put(e2): %v", err)
		}
		clk.Advance(61 * time.Second)
		ok, err = store.Exists(acmeCtx, e2.SelectionID)
		if err != nil || ok {
			t.Fatalf("Exists(after expiry) = (%v, %v), want (false, nil)", ok, err)
		}

		// Consume flips Exists to false.
		e3 := sampleEntry("sel-exists-3", []byte(`{"p":3}`))
		if _, err := store.Put(acmeCtx, e3, 60*time.Second); err != nil {
			t.Fatalf("Put(e3): %v", err)
		}
		if _, err := store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    e3.SelectionID,
			ConversationID: e3.ConversationID,
			ActorUserID:    e3.ActorUserID,
		}); err != nil {
			t.Fatalf("Consume(e3): %v", err)
		}
		ok, err = store.Exists(acmeCtx, e3.SelectionID)
		if err != nil || ok {
			t.Fatalf("Exists(after Consume) = (%v, %v), want (false, nil)", ok, err)
		}
	})
}
