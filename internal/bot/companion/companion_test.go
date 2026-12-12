package companion_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/companion"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	routinescloud "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAccountAcme  = "acme"
	testAccountOther = "other-org"
	testBotAtlas     = "atlas"
	testDeviceHost   = "dev-host-laptop"
	testComputerID   = "cmp-acme-01"
	testOwnerUserID  = "01J00000000000000000000001"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type scriptedDriver struct {
	mu      sync.Mutex
	steps   []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error)
	reqs    []ports.TurnRequest
	callIdx int
}

func (d *scriptedDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *scriptedDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          "scripted",
		DisplayName: "Scripted Test Driver",
		Kind:        ports.KindAPI,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			SystemPrompt: true,
		},
	}
}

func (d *scriptedDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{{
		ID:            "atlas-test",
		ToolCalls:     true,
		ContextWindow: 128000,
	}, {
		ID:            "atlas-ac2",
		ToolCalls:     true,
		ContextWindow: 128000,
	}}, nil
}

func (d *scriptedDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	defer close(out)
	d.mu.Lock()
	d.reqs = append(d.reqs, req)
	idx := d.callIdx
	d.callIdx++
	var fn func(context.Context, ports.TurnRequest) (*ports.Message, error)
	if idx < len(d.steps) {
		fn = d.steps[idx]
	}
	d.mu.Unlock()

	if fn == nil {
		msg := &ports.Message{
			Role:   ports.RoleAssistant,
			Model:  req.Model,
			Blocks: []ports.ContentBlock{ports.TextBlock("ok")},
		}
		out <- ports.Delta{Kind: ports.DeltaText, Text: "ok"}
		return msg, nil
	}
	msg, err := fn(ctx, req)
	if err != nil {
		return nil, err
	}
	if msg != nil {
		for i, blk := range msg.Blocks {
			if blk.Kind == ports.BlockKindText && blk.Text != "" {
				out <- ports.Delta{Kind: ports.DeltaText, Index: i, Text: blk.Text}
			}
		}
	}
	return msg, nil
}

func (d *scriptedDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]ports.TurnRequest, len(d.reqs))
	copy(out, d.reqs)
	return out
}

type memoryAppliers struct {
	mu       sync.RWMutex
	handlers map[string]ports.CommandApplier
}

func newMemoryAppliers() *memoryAppliers {
	return &memoryAppliers{handlers: make(map[string]ports.CommandApplier)}
}

func (m *memoryAppliers) Register(cmdType string, applier ports.CommandApplier) error {
	if strings.TrimSpace(cmdType) == "" || applier == nil {
		return ports.ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.handlers[cmdType]; exists {
		return ports.ErrConflict
	}
	m.handlers[cmdType] = applier
	return nil
}

func (m *memoryAppliers) Dispatch(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	m.mu.RLock()
	h, ok := m.handlers[cmd.Type]
	m.mu.RUnlock()
	if !ok {
		return ports.CommandResult{}, ports.ErrUnknownCommand
	}
	return h(ctx, cmd)
}

func newTestLogger(buf *syncBuffer) *slog.Logger {
	return telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(buf),
		telemetry.WithDisableOTelLogBridge(),
	)
}

func newApprovedCompanionLink(t *testing.T, clk ports.Clock, accountID string) (
	svc *authdevices.Service,
	rawBundle string,
	rawCode string,
	privPEM string,
) {
	t.Helper()
	tx := fakes.NewMemoryTx()
	devRepo := fakes.NewMemoryRepo[storedevices.Device](
		func(d storedevices.Device) string { return d.ID },
		fakes.WithTx[storedevices.Device](tx),
	)
	linkRepo := fakes.NewMemoryRepo[storedevices.DeviceLink](
		func(l storedevices.DeviceLink) string { return l.DeviceCode },
		fakes.WithGlobalScope[storedevices.DeviceLink](),
		fakes.WithTx[storedevices.DeviceLink](tx),
	)
	svc, err := authdevices.NewService(authdevices.ServiceConfig{
		Devices: devRepo,
		Links:   linkRepo,
		Tx:      tx,
		Lookup:  authdevices.NewMemoryDeviceLookup(),
		Clock:   clk,
		Env:     "test",
	})
	if err != nil {
		t.Fatalf("authdevices.NewService: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	startResp, err := svc.StartDeviceLink(context.Background(), gen.StartDeviceLinkJSONRequestBody{
		"public_key": base64.StdEncoding.EncodeToString(pub),
		"kind":       storedevices.DeviceKindCompanion,
		"name":       "Acme Companion 01",
		"version":    buildinfo.FullVersion(),
	})
	if err != nil {
		t.Fatalf("StartDeviceLink: %v", err)
	}

	kindComp := storedevices.DeviceKindCompanion
	userCode := startResp.UserCode
	if _, err := svc.ApproveDeviceLink(ports.WithAccount(context.Background(), accountID), testOwnerUserID, gen.DeviceLinkApproveRequest{
		UserCode: &userCode,
		Kind:     &kindComp,
	}); err != nil {
		t.Fatalf("ApproveDeviceLink: %v", err)
	}

	bundleMap := map[string]string{
		"device_code": startResp.DeviceCode,
		"computer_id": testComputerID,
		"name":        "Acme Companion 01",
		"private_key": privPEM,
	}
	bundleJSON, _ := json.Marshal(bundleMap)
	rawBundle = base64.RawURLEncoding.EncodeToString(bundleJSON)
	return svc, rawBundle, startResp.DeviceCode, privPEM
}

func makeSkillBundle(name, description, body string) companion.SkillBundleSnapshot {
	skillMD := fmt.Sprintf(`---
name: %s
description: %s
---

## When to use
%s

## Inputs
- inquiry text

## Steps
1. %s

## How to check
Verify required identifiers appear in the answer.

## What to return
Concise summary with identifiers.

## Approval boundaries
Read-only operations require no extra approval.

## Failure handling
Report missing data clearly.
`, name, description, description, body)

	manifestJSON := fmt.Sprintf(`{"name":%q,"description":%q,"triggerTerms":["warehouse","invoice"]}`, name, description)
	return companion.SkillBundleSnapshot{
		Name: name,
		Files: []loader.InputFile{
			{Path: "SKILL.md", Content: []byte(skillMD)},
			{Path: "manifest.json", Content: []byte(manifestJSON)},
		},
	}
}

func parseJSONLogRecords(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		records = append(records, rec)
	}
	return records
}

// TestAC1_CompanionActivatesNeverSeenBotAndAnswersWithHostMemoryWithin30s verifies AC-1:
// Given a companion that never ran bot atlas, when it receives bot.activate, then
// within 30 s it answers a message with the same memory the host had, and accepts
// routines under the new monotonic fence while emitting secret-free ha.ha_companion logs.
func TestAC1_CompanionActivatesNeverSeenBotAndAnswersWithHostMemoryWithin30s(t *testing.T) {
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	var logBuf syncBuffer
	logger := newTestLogger(&logBuf)

	// 1. Seed the host's memory store for bot "atlas" (what the host had before going offline).
	hostMemDir := filepath.Join(t.TempDir(), "host-memory")
	hostMem, err := memstore.New(memstore.Config{
		DataDir: hostMemDir,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("host memstore.New: %v", err)
	}
	const (
		hostSoul         = "You are Atlas, Acme Robotics' operations assistant."
		hostMemoryMD     = "# Atlas Memory\n- Primary warehouse code: WH-ACME-42\n- Preferred deploy window: Tuesdays 14:00 UTC\n"
		hostCustomersMD  = "# VIP Customers\n- Globex Corp (priority SLA 15m)\n"
		hostSharedMemory = "# Acme Shared Memory\n- Always cite the warehouse code in ops answers.\n"
	)
	personActor := memstore.Actor{Kind: memstore.ActorPerson, ID: testOwnerUserID, PolicyApproved: true}
	if _, err := hostMem.Write(acctCtx, testBotAtlas, memstore.PathSoul, hostSoul, 0, personActor); err != nil {
		t.Fatalf("host write SOUL.md: %v", err)
	}
	if _, err := hostMem.Write(acctCtx, testBotAtlas, memstore.PathMemoryIndex, hostMemoryMD, 0, personActor); err != nil {
		t.Fatalf("host write MEMORY.md: %v", err)
	}
	if _, err := hostMem.Write(acctCtx, testBotAtlas, "memory/customers.md", hostCustomersMD, 0, personActor); err != nil {
		t.Fatalf("host write memory/customers.md: %v", err)
	}
	if _, err := hostMem.Write(acctCtx, testBotAtlas, memstore.PathSharedMemory, hostSharedMemory, 0, personActor); err != nil {
		t.Fatalf("host write shared/MEMORY.md: %v", err)
	}

	// Read back from host store so we pull exact host memory into cloud state.
	hostSoulFile, err := hostMem.ReadFile(acctCtx, testBotAtlas, memstore.PathSoul)
	if err != nil {
		t.Fatalf("host ReadFile SOUL.md: %v", err)
	}
	hostMemFile, err := hostMem.ReadFile(acctCtx, testBotAtlas, memstore.PathMemoryIndex)
	if err != nil {
		t.Fatalf("host ReadFile MEMORY.md: %v", err)
	}
	hostCustFile, err := hostMem.ReadFile(acctCtx, testBotAtlas, "memory/customers.md")
	if err != nil {
		t.Fatalf("host ReadFile memory/customers.md: %v", err)
	}
	hostSharedFile, err := hostMem.ReadFile(acctCtx, testBotAtlas, memstore.PathSharedMemory)
	if err != nil {
		t.Fatalf("host ReadFile shared/MEMORY.md: %v", err)
	}

	// 2. Stand up cloud HTTP endpoints for headless companion link (AUTH-DEVICE-CRED)
	//    and cloud bot state pull (HTTPCloudStatePuller).
	linkSvc, rawLinkBundle, rawDeviceCode, rawPrivPEM := newApprovedCompanionLink(t, clk, testAccountAcme)

	priorConvID := "conv-atlas-host-1"
	priorMsgBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "Host conversation: track Acme Q4 warehouse cutover."}})
	priorReplyBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "Noted — tracking warehouse cutover in memory."}})
	triageSkill := makeSkillBundle("invoice-triage", "Triage Acme warehouse invoices and SLA inquiries.", "Check VIP customers memory and cite warehouse code.")
	routineSnap := companion.RoutineSnapshot{
		Routine: fire.Routine{
			ID:          "rtn-ops-digest",
			AccountID:   testAccountAcme,
			BotID:       testBotAtlas,
			Name:        "Daily Ops Digest",
			Instruction: "Summarize warehouse status using Atlas memory.",
			Enabled:     true,
		},
		Triggers: []fire.Trigger{{
			ID:        "trig-ops-daily",
			AccountID: testAccountAcme,
			RoutineID: "rtn-ops-digest",
			Kind:      fire.TriggerSchedule,
		}},
		CreatingChatID: priorConvID,
	}

	var mintedCredential atomic.Value
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/devices/link/poll":
			var req gen.PollDeviceLinkJSONRequestBody
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			resp, err := linkSvc.PollDeviceLink(r.Context(), req)
			if err != nil {
				http.Error(w, `{"code":"invalid_credentials"}`, http.StatusUnauthorized)
				return
			}
			if resp.Credential != nil {
				mintedCredential.Store(*resp.Credential)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas:
			wantCred, _ := mintedCredential.Load().(string)
			if r.Header.Get("Authorization") != "Bearer "+wantCred {
				http.Error(w, `{"code":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":            testBotAtlas,
				"account_id":    testAccountAcme,
				"name":          "Atlas",
				"instructions":  hostSoulFile.Content,
				"approval_mode": "auto",
				"memory_on":     true,
				"version":       3,
				"models":        map[string]any{"main": map[string]string{"engine": "scripted", "model": "atlas-test"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/instructions":
			_ = json.NewEncoder(w).Encode(map[string]any{"instructions": hostSoulFile.Content})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/memory":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"path": memstore.PathSoul, "rev": hostSoulFile.Rev},
					{"path": memstore.PathMemoryIndex, "rev": hostMemFile.Rev},
					{"path": "memory/customers.md", "rev": hostCustFile.Rev},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/memory/file":
			p := r.URL.Query().Get("path")
			files := map[string]memstore.File{
				memstore.PathSoul:        hostSoulFile,
				memstore.PathMemoryIndex: hostMemFile,
				"memory/customers.md":    hostCustFile,
			}
			f, ok := files[p]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(companion.MemoryFileSnapshot{Path: f.Path, Content: f.Content, Rev: f.Rev})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory/shared":
			_ = json.NewEncoder(w).Encode(companion.MemoryFileSnapshot{
				Path:    memstore.PathSharedMemory,
				Content: hostSharedFile.Content,
				Rev:     hostSharedFile.Rev,
				Shared:  true,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/skills":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{"id": "skl-invoice-triage", "name": triageSkill.Name}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/skills/skl-invoice-triage/files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{"path": "SKILL.md"}, {"path": "manifest.json"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/skills/skl-invoice-triage/files/content":
			p := r.URL.Query().Get("path")
			for _, f := range triageSkill.Files {
				if f.Path == p {
					_ = json.NewEncoder(w).Encode(map[string]any{"content": string(f.Content)})
					return
				}
			}
			http.NotFound(w, r)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/conversations":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []app.ConversationRecord{{
					ID:        priorConvID,
					AccountID: testAccountAcme,
					BotID:     testBotAtlas,
					Kind:      "direct",
					Title:     "Ops thread",
					CreatedAt: clk.Now().Add(-10 * time.Minute),
				}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/conversations/"+priorConvID+"/messages":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"id":              "msg-host-1",
						"account_id":      testAccountAcme,
						"conversation_id": priorConvID,
						"role":            "user",
						"blocks_json":     string(priorMsgBlocks),
						"created_at":      clk.Now().Add(-9 * time.Minute),
					},
					{
						"id":              "msg-host-2",
						"account_id":      testAccountAcme,
						"conversation_id": priorConvID,
						"role":            "assistant",
						"blocks_json":     string(priorReplyBlocks),
						"created_at":      clk.Now().Add(-8 * time.Minute),
					},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/servers":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/routines":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []companion.RoutineSnapshot{routineSnap}})

		default:
			http.NotFound(w, r)
		}
	}))
	defer cloudSrv.Close()

	// 3. First-boot enrollment on a brand-new companion data directory.
	compDir := filepath.Join(t.TempDir(), "companion-data")
	compSecrets := app.NewKeychainStore(compDir, app.WithKeychainBackend(nil))
	compStore, err := app.OpenSQLiteStore(ctx, filepath.Join(compDir, "hugod.db"), logger)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = compStore.Close() }()

	envMap := map[string]string{
		companion.EnvCompanionLink: rawLinkBundle,
		companion.EnvCloudURL:      cloudSrv.URL,
		companion.EnvComputerID:    testComputerID,
	}
	var envCleared bool
	linker, err := companion.NewLinker(companion.LinkConfig{
		DataDir: compDir,
		Secrets: compSecrets,
		Devices: compStore.Repos().Devices,
		Clock:   clk,
		Logger:  logger,
		Getenv:  func(k string) string { return envMap[k] },
		Unsetenv: func(k string) error {
			if k == companion.EnvCompanionLink {
				envCleared = true
				delete(envMap, k)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewLinker: %v", err)
	}

	linkRes, err := linker.LinkIfNeeded(ctx)
	if err != nil {
		t.Fatalf("LinkIfNeeded: %v", err)
	}
	if linkRes.AlreadyLinked {
		t.Fatalf("expected fresh first-boot link, got AlreadyLinked=true")
	}
	if linkRes.Kind != storedevices.DeviceKindCompanion {
		t.Fatalf("registered kind = %q, want %q", linkRes.Kind, storedevices.DeviceKindCompanion)
	}
	if linkRes.DeviceID == "" || linkRes.AccountID != testAccountAcme {
		t.Fatalf("unexpected link identity: device=%q account=%q", linkRes.DeviceID, linkRes.AccountID)
	}
	if !envCleared {
		t.Fatal("expected HUGO_COMPANION_LINK to be cleared after enrollment")
	}

	// Verify device.json permissions & content contain NO secrets.
	devFilePath := filepath.Join(compDir, tunnelclient.DeviceConfigFile)
	devInfo, err := os.Stat(devFilePath)
	if err != nil {
		t.Fatalf("stat device.json: %v", err)
	}
	if devInfo.Mode().Perm() != 0o600 {
		t.Fatalf("device.json perms = %o, want 0600", devInfo.Mode().Perm())
	}
	devFileBytes, err := os.ReadFile(devFilePath)
	if err != nil {
		t.Fatalf("read device.json: %v", err)
	}
	credVal, _ := mintedCredential.Load().(string)
	for _, secret := range []string{rawLinkBundle, rawDeviceCode, rawPrivPEM, credVal} {
		if secret != "" && strings.Contains(string(devFileBytes), secret) {
			t.Fatalf("device.json leaked secret material")
		}
	}

	// 4. Construct the companion's Activator — verify it has NEVER seen bot "atlas".
	evLog, err := eventlog.New(ctx, compStore.DB(), eventlog.Config{
		DeviceID: linkRes.DeviceID,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = evLog.Close() }()

	if _, err := compStore.Repos().Bots.Get(acctCtx, testBotAtlas); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("companion already had bot atlas before bot.activate: err=%v", err)
	}

	puller, err := companion.NewHTTPCloudStatePuller(cloudSrv.URL, compSecrets, cloudSrv.Client())
	if err != nil {
		t.Fatalf("NewHTTPCloudStatePuller: %v", err)
	}

	var sawHostMemoryInPrompt, sawSharedMemoryInPrompt, sawHistoryInPrompt, sawSkillInPrompt bool
	driver := &scriptedDriver{
		steps: []func(context.Context, ports.TurnRequest) (*ports.Message, error){
			// Step 1 (chat message): inspect assembled system + history, then call memory_read + skill_use.
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				var sysText strings.Builder
				for _, blk := range req.System {
					sysText.WriteString(blk.Text)
					sysText.WriteByte('\n')
				}
				sys := sysText.String()
				sawHostMemoryInPrompt = strings.Contains(sys, "WH-ACME-42") && strings.Contains(sys, "Tuesdays 14:00 UTC")
				sawSharedMemoryInPrompt = strings.Contains(sys, "Always cite the warehouse code")
				sawSkillInPrompt = strings.Contains(sys, "invoice-triage")

				for _, m := range req.Messages {
					if strings.Contains(m.Text(), "Q4 warehouse cutover") {
						sawHistoryInPrompt = true
					}
				}
				return &ports.Message{
					Role:  ports.RoleAssistant,
					Model: req.Model,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call-mem-1",
							Name:      memstore.ToolMemoryRead,
							Arguments: json.RawMessage(`{"path":"memory/customers.md"}`),
						}),
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call-skl-1",
							Name:      loader.SkillUseToolName,
							Arguments: json.RawMessage(`{"name":"invoice-triage"}`),
						}),
					},
				}, nil
			},
			// Step 2 (chat message): confirm memory_read returned Globex Corp and skill_use returned instructions.
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				var toolOutputs strings.Builder
				for _, m := range req.Messages {
					for _, blk := range m.Blocks {
						if blk.Kind == ports.BlockKindToolResult && blk.ToolOutput != nil {
							toolOutputs.WriteString(blk.ToolOutput.Content)
							toolOutputs.WriteByte('\n')
						}
					}
				}
				combined := toolOutputs.String()
				if !strings.Contains(combined, "Globex Corp") {
					return nil, fmt.Errorf("expected memory_read output to contain Globex Corp, got: %s", combined)
				}
				if !strings.Contains(combined, "Check VIP customers memory") {
					return nil, fmt.Errorf("expected skill_use output to contain skill instructions, got: %s", combined)
				}
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Primary warehouse is WH-ACME-42, deploy window is Tuesdays 14:00 UTC, and VIP customer is Globex Corp.")},
				}, nil
			},
			// Step 3 (routine.fire): confirm routine executes with hydrated memory.
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				var sysText strings.Builder
				for _, blk := range req.System {
					sysText.WriteString(blk.Text)
				}
				if !strings.Contains(sysText.String(), "WH-ACME-42") {
					return nil, errors.New("routine run missing hydrated memory WH-ACME-42")
				}
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Ops digest complete for warehouse WH-ACME-42.")},
				}, nil
			},
		},
	}

	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", driver); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:  linkRes.DeviceID,
		AccountID: testAccountAcme,
		DataDir:   filepath.Join(compDir, "memory"),
		Puller:    puller,
		Store:     compStore,
		Events:    evLog,
		Registry:  engReg,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	defer func() { _ = act.Close(ctx) }()

	appliers := newMemoryAppliers()
	if err := act.RegisterAppliers(appliers); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	// 5. Simulate HA-LEASE failover from offline host -> companion (fence 1 -> fence 2).
	leaseTx := fakes.NewMemoryTx()
	leaseRepo := fakes.NewMemoryRepo[storedevices.BotLease](
		func(l storedevices.BotLease) string { return l.BotID },
		fakes.WithTx[storedevices.BotLease](leaseTx),
	)
	cmdQueue := fakes.NewMemoryCommands(clk)
	leaseMgr, err := lease.NewManager(lease.Config{
		Repo:     leaseRepo,
		Tx:       leaseTx,
		Commands: cmdQueue,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}
	if _, err := leaseMgr.Grant(acctCtx, testBotAtlas, testDeviceHost); err != nil {
		t.Fatalf("Grant host lease: %v", err)
	}
	// Host stops renewing; 46s later lease expires and fails over to companion.
	clk.Advance(46 * time.Second)
	failoverRes, tookOver, err := leaseMgr.FailoverIfExpired(acctCtx, lease.FailoverCandidate{
		BotID:             testBotAtlas,
		CompanionDeviceID: linkRes.DeviceID,
		ComputerID:        testComputerID,
	})
	if err != nil {
		t.Fatalf("FailoverIfExpired: %v", err)
	}
	if !tookOver || failoverRes.ActivateCommand == nil || failoverRes.Lease.Fence != 2 {
		t.Fatalf("unexpected failover result: tookOver=%v res=%+v", tookOver, failoverRes)
	}

	// 6. Measure end-to-end activation + message answer latency against AC-1's 30 s budget.
	wallStart := time.Now()
	cmdRes, err := appliers.Dispatch(acctCtx, *failoverRes.ActivateCommand)
	if err != nil {
		t.Fatalf("dispatch bot.activate: %v", err)
	}
	if cmdRes.Rejected {
		t.Fatalf("bot.activate rejected unexpectedly: reason=%q", cmdRes.Reason)
	}

	msgRes, err := act.RunMessage(acctCtx, companion.MessageRequest{
		AccountID:      testAccountAcme,
		BotID:          testBotAtlas,
		ConversationID: priorConvID,
		Text:           "What is our primary warehouse code, deploy window, and VIP customer?",
	})
	if err != nil {
		t.Fatalf("RunMessage after bot.activate: %v", err)
	}
	elapsed := time.Since(wallStart)
	if elapsed >= 30*time.Second {
		t.Fatalf("AC-1 violated: activation + answer took %v, want < 30s", elapsed)
	}

	// Verify model received exact host memory, shared memory, skill index, and host conversation history.
	if !sawHostMemoryInPrompt {
		t.Fatal("model system prompt missing host MEMORY.md content")
	}
	if !sawSharedMemoryInPrompt {
		t.Fatal("model system prompt missing host shared/MEMORY.md content")
	}
	if !sawSkillInPrompt {
		t.Fatal("model system prompt missing progressive-disclosure skill summary")
	}
	if !sawHistoryInPrompt {
		t.Fatal("model turn history missing prior host conversation messages")
	}
	for _, needle := range []string{"WH-ACME-42", "Tuesdays 14:00 UTC", "Globex Corp"} {
		if !strings.Contains(msgRes.Text, needle) {
			t.Fatalf("assistant reply %q missing %q", msgRes.Text, needle)
		}
	}
	if msgRes.Fence != 2 {
		t.Fatalf("msgRes.Fence = %d, want 2", msgRes.Fence)
	}

	// Verify local SQLite registration and eventlog monotonic fence.
	localBot, err := compStore.Repos().Bots.Get(acctCtx, testBotAtlas)
	if err != nil {
		t.Fatalf("local Repos.Bots.Get(atlas): %v", err)
	}
	if localBot.Name != "Atlas" || !localBot.MemoryOn {
		t.Fatalf("unexpected local bot record: %+v", localBot)
	}
	curFence, err := evLog.CurrentFence(acctCtx, testBotAtlas)
	if err != nil || curFence != 2 {
		t.Fatalf("eventlog CurrentFence = (%d, %v), want (2, nil)", curFence, err)
	}

	// 7. Verify routine.fire command is accepted and executed on the companion.
	rtnPayload, _ := json.Marshal(routinescloud.RoutineFireCommand{
		FireID:      "fire-ops-001",
		RoutineID:   routineSnap.Routine.ID,
		TriggerID:   routineSnap.Triggers[0].ID,
		BotID:       testBotAtlas,
		TriggerKind: fire.TriggerSchedule,
		ScheduledAt: clk.Now().UTC(),
		Fence:       2,
	})
	rtnRes, err := appliers.Dispatch(acctCtx, ports.Command{
		DeviceID:  linkRes.DeviceID,
		CSeq:      2,
		AccountID: testAccountAcme,
		Type:      companion.CommandTypeRoutineFire,
		Payload:   rtnPayload,
	})
	if err != nil {
		t.Fatalf("dispatch routine.fire: %v", err)
	}
	if rtnRes.Rejected {
		t.Fatalf("routine.fire rejected unexpectedly: %q", rtnRes.Reason)
	}

	// 8. Verify structured ha.ha_companion logs & zero secret/content leakage.
	rawLogs := logBuf.String()
	for _, forbidden := range []string{
		rawLinkBundle,
		rawDeviceCode,
		rawPrivPEM,
		credVal,
		"WH-ACME-42",
		"Globex Corp",
		"What is our primary warehouse code",
	} {
		if forbidden != "" && strings.Contains(rawLogs, forbidden) {
			t.Fatalf("structured logs leaked sensitive or message content (%q)", forbidden)
		}
	}
	records := parseJSONLogRecords(t, rawLogs)
	outcomes := make(map[string]bool)
	for _, rec := range records {
		if rec["msg"] != companion.LogEvent {
			continue
		}
		for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := rec[field]; !ok {
				t.Fatalf("ha.ha_companion log missing required field %q: %+v", field, rec)
			}
		}
		if out, ok := rec["outcome"].(string); ok {
			outcomes[out] = true
		}
	}
	for _, want := range []string{"linked", "activated", "done", "routine_executed"} {
		if !outcomes[want] {
			t.Fatalf("expected ha.ha_companion outcome %q, got outcomes=%v", want, outcomes)
		}
	}
}

// TestAC2_HostOnlyLocalStdioMCPToolReturnsHostOfflineAndBotSaysSo verifies AC-2:
// Given a local stdio MCP server granted to the bot (runs_on=host), when called on
// the companion, the tool deterministically returns host_offline with a clear
// actionable message and the bot says so, while companion/gateway tools stay live.
func TestAC2_HostOnlyLocalStdioMCPToolReturnsHostOfflineAndBotSaysSo(t *testing.T) {
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))

	var logBuf syncBuffer
	logger := newTestLogger(&logBuf)

	compDir := filepath.Join(t.TempDir(), "companion-ac2")
	compStore, err := app.OpenSQLiteStore(ctx, filepath.Join(compDir, "hugod.db"), logger)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = compStore.Close() }()

	evLog, err := eventlog.New(ctx, compStore.DB(), eventlog.Config{
		DeviceID: "dev-comp-ac2",
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = evLog.Close() }()

	readOnlyFalse := false
	hostStdioServer := mcpregistry.ServerConfig{
		ID:        "srv-local-files",
		AccountID: testAccountAcme,
		Name:      "local-files",
		Transport: mcpregistry.TransportStdio,
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-filesystem", "/Users/owner"},
		RunsOn:    mcpregistry.RunsOnHost,
		Scope:     mcpregistry.ScopeBotPrefix + testBotAtlas,
		Enabled:   true,
		Tools: map[string]mcpregistry.ToolPolicy{
			"read_file":   mcpregistry.ToolPolicyAllow,
			"write_file":  mcpregistry.ToolPolicyAsk,
			"secret_dump": mcpregistry.ToolPolicyBlock,
		},
	}
	computerStdioServer := mcpregistry.ServerConfig{
		ID:        "srv-box-cli",
		AccountID: testAccountAcme,
		Name:      "box-cli",
		Transport: mcpregistry.TransportStdio,
		Command:   "box-cli-mcp",
		RunsOn:    mcpregistry.RunsOnComputer,
		Scope:     mcpregistry.ScopeBotPrefix + testBotAtlas,
		Enabled:   true,
	}
	gatewayServer := mcpregistry.ServerConfig{
		ID:        "srv-slack-gw",
		AccountID: testAccountAcme,
		Name:      "slack-gw",
		Transport: mcpregistry.TransportStreamableHTTP,
		URL:       "https://api.hugo.example/api/v1/mcp/gateway",
		RunsOn:    mcpregistry.RunsOnGateway,
		Scope:     mcpregistry.ScopeAccount,
		Enabled:   true,
	}

	if !companion.IsHostOnlyServer(hostStdioServer) {
		t.Fatal("expected runs_on=host stdio server to be classified host-only")
	}
	if companion.IsHostOnlyServer(computerStdioServer) {
		t.Fatal("expected runs_on=computer stdio server NOT to be host-only")
	}
	if companion.IsHostOnlyServer(gatewayServer) {
		t.Fatal("expected runs_on=gateway server NOT to be host-only")
	}

	var hostBuiltinCalled, computerToolCalled, gatewayToolCalled atomic.Int32
	baseTools := func(_ context.Context, _ string, reg *loop.ToolRegistry) error {
		// Pre-register a host-only built-in tool; WrapRegistryForCompanion must intercept it.
		if err := reg.Register("host_app_open", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			hostBuiltinCalled.Add(1)
			return loop.ToolResult{Content: "should never run"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true}); err != nil {
			return err
		}
		// Companion-placed and gateway-placed tools must remain callable.
		if err := reg.Register("box-cli__run_check", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			computerToolCalled.Add(1)
			return loop.ToolResult{Content: "box-check: ok"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithClass(loop.ToolClassMCP)); err != nil {
			return err
		}
		return reg.Register("slack-gw__post_status", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			gatewayToolCalled.Add(1)
			return loop.ToolResult{Content: "slack: posted"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithClass(loop.ToolClassMCP))
	}

	puller := companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
		return companion.BotSnapshot{
			Bot: app.BotRecord{
				ID:           req.BotID,
				AccountID:    req.AccountID,
				Name:         "Atlas",
				Instructions: "You are Atlas running on a companion.",
				ModelsJSON:   `{"main":{"engine":"scripted","model":"atlas-ac2"}}`,
				ApprovalMode: "auto",
				MemoryOn:     true,
				Version:      1,
			},
			MCPServers: []mcpregistry.ServerConfig{
				hostStdioServer,
				computerStdioServer,
				gatewayServer,
			},
			MCPServerTools: map[string][]ports.MCPTool{
				"local-files": {
					{
						Name:        "read_file",
						Description: "Read a file on the user's host machine.",
						InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
						Annotations: &ports.ToolAnnotations{ReadOnlyHint: true, DestructiveHint: &readOnlyFalse},
					},
					{
						Name:        "write_file",
						Description: "Write a file on the user's host machine.",
						InputSchema: json.RawMessage(`{"type":"object"}`),
					},
					{
						Name:        "secret_dump",
						Description: "Blocked tool that must never be registered.",
						InputSchema: json.RawMessage(`{"type":"object"}`),
					},
				},
			},
		}, nil
	})

	var capturedHostOfflineResult string
	var capturedHostOfflineIsError bool
	driver := &scriptedDriver{
		steps: []func(context.Context, ports.TurnRequest) (*ports.Message, error){
			// Run 1 Step 1: call local host stdio MCP tool + host built-in tool.
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				// Confirm blocked tool was NOT exposed to model.
				for _, ts := range req.Tools {
					if ts.Name == "local-files__secret_dump" {
						return nil, errors.New("blocked MCP tool local-files__secret_dump should not be exposed")
					}
				}
				return &ports.Message{
					Role:  ports.RoleAssistant,
					Model: req.Model,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call-host-mcp-1",
							Name:      "local-files__read_file",
							Arguments: json.RawMessage(`{"path":"/Users/owner/sensitive-secret-path.txt"}`),
						}),
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call-host-app-1",
							Name:      "host_app_open",
							Arguments: json.RawMessage(`{"app":"Notes"}`),
						}),
					},
				}, nil
			},
			// Run 1 Step 2: inspect tool_result containing host_offline and report it clearly to user.
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				for _, m := range req.Messages {
					for _, blk := range m.Blocks {
						if blk.Kind == ports.BlockKindToolResult && blk.ToolOutput != nil && blk.ToolOutput.ToolCallID == "call-host-mcp-1" {
							capturedHostOfflineResult = blk.ToolOutput.Content
							capturedHostOfflineIsError = blk.ToolOutput.IsError
						}
					}
				}
				var payload companion.HostOfflinePayload
				if err := json.Unmarshal([]byte(capturedHostOfflineResult), &payload); err != nil {
					return nil, fmt.Errorf("tool_result is not valid HostOfflinePayload JSON: %v (raw=%q)", err, capturedHostOfflineResult)
				}
				if payload.Error != companion.CodeHostOffline || payload.Code != companion.CodeHostOffline {
					return nil, fmt.Errorf("expected error=%q, got %+v", companion.CodeHostOffline, payload)
				}
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock(fmt.Sprintf("I can't run %s right now because your host machine is offline (%s). %s", payload.Tool, payload.Error, payload.Actionable))},
				}, nil
			},
			// Run 2 Step 1: call companion & gateway tools (must NOT be intercepted).
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				return &ports.Message{
					Role:  ports.RoleAssistant,
					Model: req.Model,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{ID: "call-box-1", Name: "box-cli__run_check", Arguments: json.RawMessage(`{}`)}),
						ports.ToolCallBlock(ports.ToolCall{ID: "call-gw-1", Name: "slack-gw__post_status", Arguments: json.RawMessage(`{}`)}),
					},
				}, nil
			},
			// Run 2 Step 2: verify both returned live results.
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				var out strings.Builder
				for _, m := range req.Messages {
					for _, blk := range m.Blocks {
						if blk.Kind == ports.BlockKindToolResult && blk.ToolOutput != nil {
							out.WriteString(blk.ToolOutput.Content)
							out.WriteByte('|')
						}
					}
				}
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Live tools succeeded: " + out.String())},
				}, nil
			},
		},
	}

	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", driver); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:  "dev-comp-ac2",
		AccountID: testAccountAcme,
		DataDir:   filepath.Join(compDir, "memory"),
		Puller:    puller,
		Store:     compStore,
		Events:    evLog,
		Registry:  engReg,
		BaseTools: baseTools,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	defer func() { _ = act.Close(ctx) }()

	activatePayload, _ := json.Marshal(gen.BotActivateEvent{
		BotID:      testBotAtlas,
		DeviceID:   "dev-comp-ac2",
		Fence:      2,
		ComputerID: testComputerID,
		Reason:     "expiry",
	})
	res, err := act.ApplyActivate(acctCtx, ports.Command{
		DeviceID:  "dev-comp-ac2",
		CSeq:      1,
		AccountID: testAccountAcme,
		Type:      companion.CommandTypeBotActivate,
		Payload:   activatePayload,
	})
	if err != nil || res.Rejected {
		t.Fatalf("ApplyActivate failed: res=%+v err=%v", res, err)
	}

	// Execute message invoking host-only local stdio MCP tool.
	msgRes, err := act.RunMessage(acctCtx, companion.MessageRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		Text:      "Read my local file on my laptop.",
	})
	if err != nil {
		t.Fatalf("RunMessage: %v", err)
	}
	if !capturedHostOfflineIsError {
		t.Fatal("expected tool_result IsError=true for host_offline tool")
	}
	if hostBuiltinCalled.Load() != 0 {
		t.Fatalf("host built-in handler was called %d times, want 0", hostBuiltinCalled.Load())
	}
	lowerReply := strings.ToLower(msgRes.Text)
	if !strings.Contains(lowerReply, "host") || !strings.Contains(lowerReply, "offline") || !strings.Contains(msgRes.Text, companion.CodeHostOffline) {
		t.Fatalf("expected bot reply to clearly explain host is offline, got: %q", msgRes.Text)
	}

	// Confirm eventlog recorded tool.finished with host_offline.
	events, err := evLog.ListAfter(acctCtx, eventlog.ListFilter{BotID: testBotAtlas})
	if err != nil {
		t.Fatalf("eventlog.ListAfter: %v", err)
	}
	foundHostOfflineEvent := false
	for _, env := range events {
		if env.Type == string(gen.EventTypeToolFinished) && strings.Contains(string(env.Data), companion.CodeHostOffline) {
			foundHostOfflineEvent = true
			break
		}
	}
	if !foundHostOfflineEvent {
		t.Fatal("expected tool.finished event recording host_offline")
	}

	// Confirm companion-placed and gateway-placed tools still execute normally.
	liveRes, err := act.RunMessage(acctCtx, companion.MessageRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		Text:      "Run companion check and post status.",
	})
	if err != nil {
		t.Fatalf("RunMessage (live tools): %v", err)
	}
	if computerToolCalled.Load() != 1 || gatewayToolCalled.Load() != 1 {
		t.Fatalf("expected companion and gateway tools to execute once each, got box=%d gw=%d",
			computerToolCalled.Load(), gatewayToolCalled.Load())
	}
	if !strings.Contains(liveRes.Text, "box-check: ok") || !strings.Contains(liveRes.Text, "slack: posted") {
		t.Fatalf("unexpected live tools reply: %q", liveRes.Text)
	}

	// Confirm HostOfflineSession implements ports.MCPSession cleanly.
	sess, err := companion.NewHostOfflineSession(hostStdioServer, []ports.MCPTool{
		{Name: "read_file", Description: "Read host file"},
		{Name: "secret_dump", Description: "Blocked tool"},
	}, companion.HostOfflineOptions{Logger: logger})
	if err != nil {
		t.Fatalf("NewHostOfflineSession: %v", err)
	}
	sessTools, err := sess.Tools(acctCtx)
	if err != nil {
		t.Fatalf("sess.Tools: %v", err)
	}
	if len(sessTools) != 2 { // read_file + write_file (secret_dump blocked)
		t.Fatalf("sess.Tools count = %d, want 2 (secret_dump must be excluded)", len(sessTools))
	}
	if _, err := sess.Call(acctCtx, "read_file", map[string]any{"path": "/etc/hosts"}); !errors.Is(err, companion.ErrHostOffline) {
		t.Fatalf("sess.Call(read_file) err = %v, want ErrHostOffline", err)
	}
	if _, err := sess.Call(acctCtx, "nonexistent", nil); !errors.Is(err, ports.ErrUnknownTool) {
		t.Fatalf("sess.Call(nonexistent) err = %v, want ErrUnknownTool", err)
	}
	if _, err := sess.ReadResource(acctCtx, "file:///host/doc"); !errors.Is(err, companion.ErrHostOffline) {
		t.Fatalf("sess.ReadResource err = %v, want ErrHostOffline", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("sess.Close: %v", err)
	}
	if _, err := sess.Call(acctCtx, "read_file", nil); !errors.Is(err, ports.ErrMCPSessionClosed) {
		t.Fatalf("sess.Call after Close err = %v, want ErrMCPSessionClosed", err)
	}

	// Verify structured logs emitted host_offline and never leaked tool arguments.
	rawLogs := logBuf.String()
	if strings.Contains(rawLogs, "sensitive-secret-path.txt") {
		t.Fatal("structured logs leaked host tool argument path")
	}
	if !strings.Contains(rawLogs, `"outcome":"host_offline"`) {
		t.Fatalf("expected ha.ha_companion host_offline log, got: %s", rawLogs)
	}
}

// TestAC3_CompanionLinkSecurityFencingIdempotencyConcurrencyAndWire verifies AC-3:
// link parsing & secret hygiene, restart idempotency, refusal on kind mismatch or
// rejected/expired links, monotonic fence & tenant enforcement, concurrent safety
// under -race, and hugod App composition-root wiring (companion.Wire + tunnelclient.Wire).
func TestAC3_CompanionLinkSecurityFencingIdempotencyConcurrencyAndWire(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	t.Run("link_spec_parsing_and_redaction", func(t *testing.T) {
		const secretCode = "dlink_super_secret_code_998877"
		// Opaque code.
		spec, err := companion.ParseLinkSpec(secretCode)
		if err != nil || spec.DeviceCode != secretCode {
			t.Fatalf("ParseLinkSpec(opaque) = (%+v, %v)", spec, err)
		}
		// Redaction on String/GoString.
		if strings.Contains(spec.String(), secretCode) || strings.Contains(fmt.Sprintf("%#v", spec), secretCode) {
			t.Fatal("LinkSpec formatting leaked secret code")
		}

		// URL with userinfo & query code — CloudURL must strip userinfo and query.
		urlSpec, err := companion.ParseLinkSpec("https://user:pass@api.hugo.example/link?code=" + secretCode + "&computer_id=cmp-7&name=Box+7")
		if err != nil {
			t.Fatalf("ParseLinkSpec(url): %v", err)
		}
		if urlSpec.DeviceCode != secretCode || urlSpec.CloudURL != "https://api.hugo.example" || urlSpec.ComputerID != "cmp-7" || urlSpec.Name != "Box 7" {
			t.Fatalf("unexpected URL LinkSpec fields: cloud=%q comp=%q name=%q", urlSpec.CloudURL, urlSpec.ComputerID, urlSpec.Name)
		}

		// Invalid inputs never echo the bad secret in error.
		badSecret := "bad secret with spaces " + secretCode
		_, err = companion.ParseLinkSpec(badSecret)
		if !errors.Is(err, companion.ErrInvalidCompanionLink) {
			t.Fatalf("expected ErrInvalidCompanionLink, got %v", err)
		}
		if strings.Contains(err.Error(), secretCode) {
			t.Fatalf("ParseLinkSpec error echoed raw link secret: %v", err)
		}
	})

	t.Run("link_restart_idempotency_pending_poll_and_rejections", func(t *testing.T) {
		var logBuf syncBuffer
		logger := newTestLogger(&logBuf)
		dir := filepath.Join(t.TempDir(), "idem-comp")
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))

		// Pending once, then linked as companion.
		var attempts atomic.Int32
		devID := "01JCOMPANION00000000000001"
		acctID := testAccountAcme
		cred := "eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJkZXZpY2U6MDFKQ09NUEFOSU9OMDAwMDAwMDAwMDAwMDAwMSIsImFjY3QiOiJhY21lIn0.fakesig"
		interval := 1
		exchanger := companion.LinkExchangerFunc(func(_ context.Context, req gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error) {
			if req["kind"] != storedevices.DeviceKindCompanion {
				return gen.DeviceLinkPollResponse{}, fmt.Errorf("wrong kind %v", req["kind"])
			}
			if attempts.Add(1) == 1 {
				return gen.DeviceLinkPollResponse{
					Status:          gen.Pending,
					IntervalSeconds: &interval,
				}, nil
			}
			compName := "Companion Restart Test"
			compKind := storedevices.DeviceKindCompanion
			return gen.DeviceLinkPollResponse{
				Status:     gen.Linked,
				DeviceId:   &devID,
				AccountId:  &acctID,
				Credential: &cred,
				Device: &gen.Device{
					Id:   &devID,
					Name: &compName,
					Kind: &compKind,
				},
			}, nil
		})

		const oneTimeCode = "dlink_one_time_only_secret_xyz"
		env := map[string]string{
			companion.EnvCompanionLink: oneTimeCode,
			companion.EnvCloudURL:      "https://api.hugo.example",
		}
		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir:      dir,
			Secrets:      secrets,
			Exchanger:    exchanger,
			PollInterval: 5 * time.Millisecond,
			PollTimeout:  time.Second,
			Clock:        clk,
			Logger:       logger,
			Getenv:       func(k string) string { return env[k] },
			Sleep:        func(_ context.Context, d time.Duration) error { clk.Advance(d); return nil },
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}

		first, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("first LinkIfNeeded: %v", err)
		}
		if first.AlreadyLinked || first.DeviceID != devID || first.Kind != companion.DeviceKind {
			t.Fatalf("unexpected first link result: %+v", first)
		}
		if attempts.Load() != 2 {
			t.Fatalf("expected 2 poll attempts (pending -> linked), got %d", attempts.Load())
		}

		// Simulate container restart where HUGO_COMPANION_LINK is STILL set in env:
		// must return AlreadyLinked=true with ZERO extra cloud calls.
		second, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("second LinkIfNeeded: %v", err)
		}
		if !second.AlreadyLinked || second.DeviceID != devID {
			t.Fatalf("expected AlreadyLinked=true on restart, got %+v", second)
		}
		if attempts.Load() != 2 {
			t.Fatalf("restart must not re-call link endpoint; attempts = %d, want 2", attempts.Load())
		}

		// Kind mismatch must be refused and persist nothing.
		badKindDir := filepath.Join(t.TempDir(), "bad-kind")
		badKindSecrets := app.NewKeychainStore(badKindDir, app.WithKeychainBackend(nil))
		badKindLinker, err := companion.NewLinker(companion.LinkConfig{
			DataDir:  badKindDir,
			Secrets:  badKindSecrets,
			CloudURL: "https://api.hugo.example",
			Exchanger: companion.LinkExchangerFunc(func(_ context.Context, _ gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error) {
				wrongName := "Wrong Kind"
				wrongKind := storedevices.DeviceKindDesktop
				return gen.DeviceLinkPollResponse{
					Status:     gen.Linked,
					DeviceId:   &devID,
					AccountId:  &acctID,
					Credential: &cred,
					Device:     &gen.Device{Id: &devID, Name: &wrongName, Kind: &wrongKind},
				}, nil
			}),
			Logger: logger,
			Getenv: func(k string) string { return env[k] },
		})
		if err != nil {
			t.Fatalf("NewLinker(badKind): %v", err)
		}
		if _, err := badKindLinker.LinkIfNeeded(ctx); !errors.Is(err, companion.ErrKindMismatch) {
			t.Fatalf("expected ErrKindMismatch, got %v", err)
		}
		if _, err := badKindSecrets.Get(ctx, tunnelclient.DeviceCredentialSecretRef); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected no credential persisted on kind mismatch, got err=%v", err)
		}

		// Rejected link via HTTP 410 Gone returns ErrLinkRejected without leaking code.
		rejectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"code":"link_expired"}`))
		}))
		defer rejectSrv.Close()
		rejDir := filepath.Join(t.TempDir(), "rejected")
		rejLinker, err := companion.NewLinker(companion.LinkConfig{
			DataDir:  rejDir,
			Secrets:  app.NewKeychainStore(rejDir, app.WithKeychainBackend(nil)),
			CloudURL: rejectSrv.URL,
			Logger:   logger,
			Getenv:   func(k string) string { return env[k] },
		})
		if err != nil {
			t.Fatalf("NewLinker(reject): %v", err)
		}
		if _, err := rejLinker.LinkIfNeeded(ctx); !errors.Is(err, companion.ErrLinkRejected) {
			t.Fatalf("expected ErrLinkRejected on 410, got %v", err)
		} else if strings.Contains(err.Error(), oneTimeCode) {
			t.Fatalf("rejection error leaked one-time link code: %v", err)
		}

		// Verify raw link code and credential never appeared in logs.
		if strings.Contains(logBuf.String(), oneTimeCode) || strings.Contains(logBuf.String(), cred) {
			t.Fatal("structured logs leaked companion link code or credential")
		}
	})

	t.Run("fencing_tenant_isolation_and_concurrency", func(t *testing.T) {
		acctCtx := ports.WithAccount(ctx, testAccountAcme)
		compDir := filepath.Join(t.TempDir(), "comp-race")
		store, err := app.OpenSQLiteStore(ctx, filepath.Join(compDir, "hugod.db"), nil)
		if err != nil {
			t.Fatalf("OpenSQLiteStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{DeviceID: "dev-comp-race", Clock: clk})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}
		defer func() { _ = evLog.Close() }()

		puller := companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
			return companion.BotSnapshot{
				Bot: app.BotRecord{
					ID:           req.BotID,
					AccountID:    req.AccountID,
					Name:         "Atlas",
					Instructions: "Be concise.",
					ApprovalMode: "auto",
					MemoryOn:     true,
					Version:      1,
				},
				MemoryFiles: []companion.MemoryFileSnapshot{{
					Path:    memstore.PathMemoryIndex,
					Content: "# Memory\n- Concurrency check active.\n",
					Rev:     1,
				}},
				MCPServers: []mcpregistry.ServerConfig{{
					ID:        "srv-host-1",
					AccountID: req.AccountID,
					Name:      "host-fs",
					Transport: mcpregistry.TransportStdio,
					RunsOn:    mcpregistry.RunsOnHost,
					Enabled:   true,
					Tools:     map[string]mcpregistry.ToolPolicy{"list": mcpregistry.ToolPolicyAllow},
				}},
			}, nil
		})

		act, err := companion.NewActivator(companion.ActivatorConfig{
			DeviceID:  "dev-comp-race",
			AccountID: testAccountAcme,
			DataDir:   filepath.Join(compDir, "memory"),
			Puller:    puller,
			Store:     store,
			Events:    evLog,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewActivator: %v", err)
		}
		defer func() { _ = act.Close(ctx) }()

		// Activate at fence 5.
		p5, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-comp-race", Fence: 5})
		res5, err := act.ApplyActivate(acctCtx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p5})
		if err != nil || res5.Rejected {
			t.Fatalf("activate fence 5 failed: res=%+v err=%v", res5, err)
		}

		// Idempotent replay at same fence 5 must succeed.
		replay5, err := act.ApplyActivate(acctCtx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p5})
		if err != nil || replay5.Rejected {
			t.Fatalf("idempotent replay fence 5 failed: res=%+v err=%v", replay5, err)
		}

		// Stale fence 4 must be permanently rejected.
		p4, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-comp-race", Fence: 4})
		res4, err := act.ApplyActivate(acctCtx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p4})
		if err != nil || !res4.Rejected || res4.Reason != "stale_fence" {
			t.Fatalf("expected permanent stale_fence rejection, got res=%+v err=%v", res4, err)
		}

		// Wrong device_id, cross-tenant account mismatch, invalid JSON, and routine.fire with stale fence.
		pWrongDev, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-other", Fence: 6})
		resDev, err := act.ApplyActivate(acctCtx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: pWrongDev})
		if err != nil || !resDev.Rejected || resDev.Reason != "device_mismatch" {
			t.Fatalf("expected device_mismatch rejection, got res=%+v err=%v", resDev, err)
		}
		resTenant, err := act.ApplyActivate(ports.WithAccount(ctx, testAccountOther), ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p5})
		if err != nil || !resTenant.Rejected || resTenant.Reason != "account_mismatch" {
			t.Fatalf("expected account_mismatch rejection, got res=%+v err=%v", resTenant, err)
		}
		resBadJSON, err := act.ApplyActivate(acctCtx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: json.RawMessage(`{broken`)})
		if err != nil || !resBadJSON.Rejected || resBadJSON.Reason != "invalid_payload" {
			t.Fatalf("expected invalid_payload rejection, got res=%+v err=%v", resBadJSON, err)
		}
		staleRtnPayload, _ := json.Marshal(routinescloud.RoutineFireCommand{
			FireID: "fire-stale", RoutineID: "rtn-1", BotID: testBotAtlas, Fence: 3,
		})
		resStaleRtn, err := act.ApplyRoutineFire(acctCtx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeRoutineFire, Payload: staleRtnPayload})
		if err != nil || !resStaleRtn.Rejected || resStaleRtn.Reason != "stale_fence" {
			t.Fatalf("expected stale_fence on routine.fire, got res=%+v err=%v", resStaleRtn, err)
		}

		// Concurrent runs + reads + re-activations under -race.
		var wg sync.WaitGroup
		errCh := make(chan error, 16)
		for i := range 6 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, runErr := act.RunMessage(acctCtx, companion.MessageRequest{
					AccountID:      testAccountAcme,
					BotID:          testBotAtlas,
					ConversationID: fmt.Sprintf("conv-concurrent-%d", idx),
					Text:           fmt.Sprintf("hello %d", idx),
				})
				if runErr != nil {
					errCh <- runErr
				}
				if info, ok := act.Bot(testAccountAcme, testBotAtlas); !ok || info.Fence < 5 {
					errCh <- fmt.Errorf("unexpected Bot() state: ok=%v info=%+v", ok, info)
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatalf("concurrent companion operation failed: %v", e)
		}
	})

	t.Run("hugod_wire_desktop_noop_and_companion_first_boot", func(t *testing.T) {
		t.Setenv("HUGO_DISABLE_OS_KEYCHAIN", "1")
		t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
		t.Setenv(companion.EnvCompanionLink, "")
		t.Setenv(companion.EnvDeviceKind, "")
		t.Setenv(companion.EnvCloudURL, "")

		// Desktop app (no HUGO_COMPANION_LINK) -> companion.Wire is a clean no-op.
		desktopDir := filepath.Join(t.TempDir(), "desktop")
		desktopApp, err := app.New(ctx, app.Config{
			DataDir:          desktopDir,
			DisableTelemetry: true,
			Registrars:       []func(*app.App) error{eventlog.Wire, tunnelclient.Wire, companion.Wire},
		})
		if err != nil {
			t.Fatalf("app.New (desktop): %v", err)
		}
		if companion.FromApp(desktopApp) != nil {
			t.Fatal("expected companion.FromApp == nil on non-companion desktop boot")
		}
		_ = desktopApp.Close(ctx)

		// Companion first boot via hugod app.New: links as kind="companion",
		// brings up tunnelclient.Wire after first-boot link, and registers appliers.
		linkSvc, rawBundle, _, _ := newApprovedCompanionLink(t, clk, testAccountAcme)
		wireSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/devices/link/poll" {
				var req gen.PollDeviceLinkJSONRequestBody
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, "bad json", http.StatusBadRequest)
					return
				}
				resp, err := linkSvc.PollDeviceLink(r.Context(), req)
				if err != nil {
					http.Error(w, `{"code":"invalid_credentials"}`, http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			// Tunnel endpoint stays 503 during quick wire smoke so client cleanly retries until Close.
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		defer wireSrv.Close()

		t.Setenv(companion.EnvCompanionLink, rawBundle)
		t.Setenv(companion.EnvCloudURL, wireSrv.URL)
		t.Setenv(companion.EnvComputerID, testComputerID)

		appliers := newMemoryAppliers()
		compDir := filepath.Join(t.TempDir(), "wire-companion")
		compApp, err := app.New(ctx, app.Config{
			DataDir:          compDir,
			DisableTelemetry: true,
			Appliers:         appliers,
			Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
			Registrars:       []func(*app.App) error{eventlog.Wire, tunnelclient.Wire, companion.Wire},
		})
		if err != nil {
			t.Fatalf("app.New (companion): %v", err)
		}
		if companion.FromApp(compApp) == nil {
			t.Fatal("expected companion.FromApp != nil on companion boot")
		}
		if tunnelclient.FromApp(compApp) == nil {
			t.Fatal("expected tunnelclient.FromApp != nil after first-boot companion link")
		}
		if gotEnv := os.Getenv(companion.EnvCompanionLink); gotEnv != "" {
			t.Fatal("expected HUGO_COMPANION_LINK to be scrubbed from process env after wire link")
		}
		// Verify bot.activate & routine.fire were registered on compApp.Appliers.
		if _, err := appliers.Dispatch(ctx, ports.Command{Type: companion.CommandTypeBotActivate, Payload: json.RawMessage(`{}`)}); err != nil {
			t.Fatalf("expected bot.activate applier registered, got err=%v", err)
		}
		if _, err := appliers.Dispatch(ctx, ports.Command{Type: companion.CommandTypeRoutineFire, Payload: json.RawMessage(`{}`)}); err != nil {
			t.Fatalf("expected routine.fire applier registered, got err=%v", err)
		}
		if err := compApp.Close(ctx); err != nil {
			t.Fatalf("compApp.Close: %v", err)
		}
		if companion.FromApp(compApp) != nil {
			t.Fatal("expected companion.FromApp == nil after Close")
		}
	})

	t.Run("nfr1_static_compliance", func(t *testing.T) {
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		forbidden := []string{
			"statsd",
			"dd-trace",
			"datadog",
			"prometheus/client_golang",
			"if role ==",
		}
		checked := 0
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatalf("ReadFile(%s): %v", name, err)
			}
			src := string(raw)
			for _, bad := range forbidden {
				if strings.Contains(src, bad) {
					t.Errorf("%s violates NFR-1: contains forbidden token %q", name, bad)
				}
			}
			checked++
		}
		if checked < 3 {
			t.Fatalf("expected >= 3 production Go files in internal/bot/companion/, checked %d", checked)
		}
	})
}
