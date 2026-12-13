package companion_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/companion"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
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
	}, {
		ID:            "r1a1",
		ToolCalls:     true,
		ContextWindow: 128000,
	}, {
		ID:            "grok-check",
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
			rtnID := routineSnap.Routine.ID
			rtnBotID := routineSnap.Routine.BotID
			rtnName := routineSnap.Routine.Name
			rtnInstr := routineSnap.Routine.Instruction
			rtnEnabled := routineSnap.Routine.Enabled
			var resp gen.ListRoutines200JSONResponse
			resp.Body.Items = []gen.Routine{{
				Id:          &rtnID,
				BotId:       &rtnBotID,
				Name:        &rtnName,
				Instruction: &rtnInstr,
				Enabled:     &rtnEnabled,
			}}
			_ = json.NewEncoder(w).Encode(resp.Body)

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
					Status:          gen.DeviceLinkPollResponseStatusPending,
					IntervalSeconds: &interval,
				}, nil
			}
			compName := "Companion Restart Test"
			compKind := storedevices.DeviceKindCompanion
			return gen.DeviceLinkPollResponse{
				Status:     gen.DeviceLinkPollResponseStatusLinked,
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

		_, testPriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
		testPrivDER, err := x509.MarshalPKCS8PrivateKey(testPriv)
		if err != nil {
			t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
		}
		testPrivPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: testPrivDER}))

		const oneTimeCode = "dlink_one_time_only_secret_xyz"
		env := map[string]string{
			companion.EnvCompanionLink:       oneTimeCode,
			companion.EnvCompanionPrivateKey: testPrivPEM,
			companion.EnvCloudURL:            "https://api.hugo.example",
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
					Status:     gen.DeviceLinkPollResponseStatusLinked,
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

// TestR1a_1_HostOfflineStubsPassPolicyAndKeepAuditWithoutMutatingAnnotations
// verifies R1a Finding #1 & Caution #5: non-read-only host_offline stubs
// (write_file, delete_file, host_shell, send_email) clone ToolAnnotations
// without mutating caller pointers, pass both companionDefaultPolicy and the
// real policy/engine.Engine in PolicyModeAsk without prompting/denying, write
// the mandatory pre-dispatch audit row, and still enforce real policy on
// non-stub tools.
func TestR1a_1_HostOfflineStubsPassPolicyAndKeepAuditWithoutMutatingAnnotations(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))

	// Original shared pointer must NOT be mutated by host_offline stub wrapping.
	destructive := true
	openWorld := true
	sharedWriteAnn := &ports.ToolAnnotations{
		Title:           "Write Host File",
		ReadOnlyHint:    false,
		DestructiveHint: &destructive,
		OpenWorldHint:   &openWorld,
	}

	reg := loop.NewToolRegistry()
	if err := reg.Register("host_shell", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		t.Error("host_shell real handler must never run on companion")
		return loop.ToolResult{}, nil
	}, sharedWriteAnn, loop.WithActionKind(ports.ActionKindExec)); err != nil {
		t.Fatalf("Register host_shell: %v", err)
	}

	wrapped, err := companion.WrapRegistryForCompanion(reg, companion.HostOfflineOptions{
		Servers: []mcpregistry.ServerConfig{{
			ID:        "srv-host-fs",
			AccountID: testAccountAcme,
			Name:      "local-files",
			Transport: mcpregistry.TransportStdio,
			RunsOn:    mcpregistry.RunsOnHost,
			Enabled:   true,
			Tools: map[string]mcpregistry.ToolPolicy{
				"write_file":  mcpregistry.ToolPolicyAsk,
				"delete_file": mcpregistry.ToolPolicyAsk,
			},
		}},
		ServerTools: map[string][]ports.MCPTool{
			"local-files": {
				{Name: "write_file", Description: "Write local file", Annotations: sharedWriteAnn},
				{Name: "delete_file", Description: "Delete local file", Annotations: sharedWriteAnn},
			},
		},
		Tools: []companion.HostOnlyToolSpec{{
			Name:        "send_email",
			ServerName:  "local-mail",
			ActionKind:  ports.ActionKindSend,
			Annotations: sharedWriteAnn,
		}},
		IncludeDefaultBuiltins: true,
	})
	if err != nil {
		t.Fatalf("WrapRegistryForCompanion: %v", err)
	}

	// Verify original caller pointer was NOT mutated.
	if sharedWriteAnn.ReadOnlyHint {
		t.Fatal("WrapRegistryForCompanion mutated caller's shared ToolAnnotations.ReadOnlyHint")
	}
	if sharedWriteAnn.DestructiveHint == nil || !*sharedWriteAnn.DestructiveHint {
		t.Fatal("WrapRegistryForCompanion mutated caller's shared ToolAnnotations.DestructiveHint")
	}

	// Verify registered stubs carry cloned ReadOnlyHint=true & ActionKindRead.
	for _, toolName := range []string{"host_shell", "local-files__write_file", "local-files__delete_file", "local-mail__send_email"} {
		rt, ok := reg.Lookup(toolName)
		if !ok {
			t.Fatalf("expected wrapped tool %q in registry", toolName)
		}
		if rt.Annotations == nil || !rt.Annotations.ReadOnlyHint {
			t.Fatalf("stub %q missing ReadOnlyHint=true: %+v", toolName, rt.Annotations)
		}
		if rt.Annotations == sharedWriteAnn {
			t.Fatalf("stub %q aliased caller's ToolAnnotations pointer", toolName)
		}
		if rt.ActionKind != ports.ActionKindRead {
			t.Fatalf("stub %q ActionKind = %q, want %q", toolName, rt.ActionKind, ports.ActionKindRead)
		}
	}

	// Run through a REAL internal/policy/engine.Engine in PolicyModeAsk + Activator
	// calling all four destructive/exec/send host_offline stubs, verifying ZERO
	// approval prompts/denials AND mandatory pre-dispatch audit rows written!
	realPolicy := policyengine.New()
	auditRec := loop.NewMemoryAuditRecorder()
	compDir := filepath.Join(t.TempDir(), "r1a-1")
	store, err := app.OpenSQLiteStore(ctx, filepath.Join(compDir, "hugod.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()
	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{DeviceID: "dev-r1a1", Clock: clk})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	defer func() { _ = evLog.Close() }()

	var toolOutputs []string
	stubCalls := []ports.ToolCall{
		{ID: "c1", Name: "local-files__write_file", Arguments: json.RawMessage(`{"path":"/tmp/x"}`)},
		{ID: "c2", Name: "local-files__delete_file", Arguments: json.RawMessage(`{"path":"/tmp/x"}`)},
		{ID: "c3", Name: "host_shell", Arguments: json.RawMessage(`{"cmd":"ls"}`)},
		{ID: "c4", Name: "local-mail__send_email", Arguments: json.RawMessage(`{"to":"ops@acme.test"}`)},
	}
	drv := &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				blocks := make([]ports.ContentBlock, 0, len(stubCalls))
				for _, tc := range stubCalls {
					blocks = append(blocks, ports.ToolCallBlock(tc))
				}
				return &ports.Message{Role: ports.RoleAssistant, Model: req.Model, Blocks: blocks}, nil
			},
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				for _, m := range req.Messages {
					for _, b := range m.Blocks {
						if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil {
							toolOutputs = append(toolOutputs, b.ToolOutput.Content)
						}
					}
				}
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Host is offline for all four tools.")},
				}, nil
			},
		},
	}
	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:  "dev-r1a1",
		AccountID: testAccountAcme,
		DataDir:   filepath.Join(compDir, "memory"),
		Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
			return companion.BotSnapshot{
				Bot: app.BotRecord{
					ID:           req.BotID,
					AccountID:    req.AccountID,
					Name:         "Atlas",
					Instructions: "Strict ask mode bot.",
					ApprovalMode: "ask",
					MemoryOn:     true,
					ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
					Version:      1,
				},
				MCPServers: []mcpregistry.ServerConfig{{
					ID:        "srv-host-fs",
					AccountID: req.AccountID,
					Name:      "local-files",
					Transport: mcpregistry.TransportStdio,
					RunsOn:    mcpregistry.RunsOnHost,
					Enabled:   true,
					Tools: map[string]mcpregistry.ToolPolicy{
						"write_file":  mcpregistry.ToolPolicyAsk,
						"delete_file": mcpregistry.ToolPolicyAsk,
					},
				}},
				MCPServerTools: map[string][]ports.MCPTool{
					"local-files": {
						{Name: "write_file", Description: "Write", Annotations: sharedWriteAnn},
						{Name: "delete_file", Description: "Delete", Annotations: sharedWriteAnn},
					},
				},
				HostOnlyTools: []companion.HostOnlyToolSpec{{
					Name:        "send_email",
					ServerName:  "local-mail",
					ActionKind:  ports.ActionKindSend,
					Annotations: sharedWriteAnn,
				}},
			}, nil
		}),
		Store:    store,
		Events:   evLog,
		Registry: engReg,
		Policy:   realPolicy,
		Audit:    auditRec,
		Clock:    clk,
		BaseTools: func(_ context.Context, _ string, r *loop.ToolRegistry) error {
			return r.Register("host_shell", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
				t.Error("host_shell real handler must never run on companion")
				return loop.ToolResult{}, nil
			}, sharedWriteAnn, loop.WithActionKind(ports.ActionKindExec))
		},
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	defer func() { _ = act.Close(ctx) }()

	p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r1a1", Fence: 1})
	if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
		t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
	}

	msgRes, err := act.RunMessage(ctx, companion.MessageRequest{
		AccountID:      testAccountAcme,
		BotID:          testBotAtlas,
		ConversationID: "conv-r1a1",
		Text:           "Try destructive host tools.",
	})
	if err != nil {
		t.Fatalf("RunMessage under PolicyModeAsk failed (stub blocked by policy gate?): %v", err)
	}
	if !strings.Contains(msgRes.Text, "Host is offline") {
		t.Fatalf("unexpected reply: %q", msgRes.Text)
	}
	if len(toolOutputs) < 4 {
		t.Fatalf("expected 4 host_offline tool outputs, got %d: %v", len(toolOutputs), toolOutputs)
	}
	for _, out := range toolOutputs {
		if !strings.Contains(out, companion.CodeHostOffline) {
			t.Fatalf("expected host_offline output, got %q", out)
		}
	}

	// Verify mandatory pre-dispatch audit rows were recorded for every stub call.
	entries := auditRec.Entries()
	if len(entries) < 4 {
		t.Fatalf("expected >=4 pre-dispatch audit entries for host_offline stubs, got %d", len(entries))
	}

	// Verify non-stub destructive tool STILL goes through inner realPolicy -> PolicyOutcomeAsk!
	wrappedPol := companion.NewHostOfflinePolicy(realPolicy, wrapped)
	dec, decErr := wrappedPol.Decide(ctx, ports.PolicyRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		Mode:      ports.PolicyModeAsk,
		Call:      ports.ToolCall{ID: "non-stub", Name: "companion_delete_file", Arguments: json.RawMessage(`{}`)},
		Kind:      ports.ActionKindDelete,
	})
	if decErr != nil {
		t.Fatalf("wrappedPol.Decide(non-stub): %v", decErr)
	}
	if dec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("expected non-stub delete tool to trigger PolicyOutcomeAsk, got %q", dec.Outcome)
	}
}

// TestR1a_2_WireConnectsActivatorToLocalAPISendMessageAndXAIRegistry verifies
// R1a Finding #2 & Caution #8: companion.Wire requires persistent eventlog,
// wires xai.RegistryFromApp(a) into Activator, and connects localapi's
// POST /api/v1/conversations/{conversationId}/messages + CancelRun routes to
// the activated companion bot runtime end-to-end.
func TestR1a_2_WireConnectsActivatorToLocalAPISendMessageAndXAIRegistry(t *testing.T) {
	t.Setenv("HUGO_DISABLE_OS_KEYCHAIN", "1")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv(companion.EnvDeviceKind, companion.DeviceKind)
	t.Setenv(companion.EnvCompanionLink, "")
	t.Setenv(companion.EnvCloudURL, "")

	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

	// Caution #8: companion.Wire MUST fail closed if eventlog.Wire was not registered.
	noEvDir := filepath.Join(t.TempDir(), "no-eventlog")
	_, err := app.New(ctx, app.Config{
		DataDir:          noEvDir,
		DisableTelemetry: true,
		Registrars:       []func(*app.App) error{companion.Wire},
	})
	if err == nil {
		t.Fatal("expected companion.Wire to fail when eventlog.FromApp(a) is nil")
	}

	// Stand up cloud endpoints for linking + bot pull.
	linkSvc, rawBundle, _, _ := newApprovedCompanionLink(t, clk, testAccountAcme)
	var mintedCred atomic.Value
	convID := "conv-wired-e2e-1"
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/devices/link/poll":
			var req gen.PollDeviceLinkJSONRequestBody
			_ = json.NewDecoder(r.Body).Decode(&req)
			resp, pErr := linkSvc.PollDeviceLink(r.Context(), req)
			if pErr != nil {
				http.Error(w, `{"code":"invalid_credentials"}`, http.StatusUnauthorized)
				return
			}
			if resp.Credential != nil {
				mintedCred.Store(*resp.Credential)
			}
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas:
			id := testBotAtlas
			name := "Atlas Wired"
			instr := "Wired companion instructions."
			mode := "auto"
			memOn := true
			ver := int64(2)
			_ = json.NewEncoder(w).Encode(gen.Bot{
				Id:           &id,
				Name:         &name,
				Instructions: &instr,
				ApprovalMode: &mode,
				MemoryOn:     &memOn,
				Version:      &ver,
				Models:       map[string]any{"main": map[string]string{"engine": "wired-xai-check", "model": "grok-check"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/instructions":
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/memory":
			var resp gen.ListMemoryFiles200JSONResponse
			resp.Body.Items = []gen.MemoryFile{{Path: memstore.PathMemoryIndex, Rev: 1}}
			_ = json.NewEncoder(w).Encode(resp.Body)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/memory/file":
			_ = json.NewEncoder(w).Encode(gen.MemoryFile{
				Path:    memstore.PathMemoryIndex,
				Content: "# Memory\n- Companion HTTP SendMessage fact: blue-falcon-99.\n",
				Rev:     1,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/memory/shared":
			http.NotFound(w, r)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/skills":
			_ = json.NewEncoder(w).Encode(gen.ListSkills200JSONResponse{}.Body)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/conversations":
			botID := testBotAtlas
			kind := "direct"
			title := "Wired chat"
			ts := clk.Now().Add(-time.Minute)
			var resp gen.ListConversations200JSONResponse
			resp.Body.Items = []gen.Conversation{{Id: &convID, BotId: &botID, Kind: &kind, Title: &title, CreatedAt: &ts}}
			_ = json.NewEncoder(w).Encode(resp.Body)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/conversations/"+convID+"/messages":
			_ = json.NewEncoder(w).Encode(gen.ListMessages200JSONResponse{}.Body)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/mcp/servers":
			_ = json.NewEncoder(w).Encode(gen.ListMcpServers200JSONResponse{}.Body)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/routines":
			_ = json.NewEncoder(w).Encode(gen.ListRoutines200JSONResponse{}.Body)

		default:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	}))
	defer cloudSrv.Close()

	t.Setenv(companion.EnvCompanionLink, rawBundle)
	t.Setenv(companion.EnvCloudURL, cloudSrv.URL)

	appliers := newMemoryAppliers()
	compDir := filepath.Join(t.TempDir(), "wire-e2e")
	compApp, err := app.New(ctx, app.Config{
		DataDir:          compDir,
		DisableTelemetry: true,
		Appliers:         appliers,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars: []func(*app.App) error{
			eventlog.Wire,
			localapi.Wire,
			xai.Wire,
			tunnelclient.Wire,
			companion.Wire,
		},
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer func() { _ = compApp.Close(ctx) }()

	act := companion.FromApp(compApp)
	if act == nil {
		t.Fatal("expected companion.FromApp != nil")
	}
	xaiReg := xai.RegistryFromApp(compApp)
	if xaiReg == nil {
		t.Fatal("expected xai.RegistryFromApp != nil")
	}
	if act.Registry() != xaiReg {
		t.Fatal("expected Activator.Registry() to be xai.RegistryFromApp(a)")
	}

	// Register a scripted driver directly on xai.RegistryFromApp(a) to prove
	// HTTP SendMessage executes through Activator + xai.RegistryFromApp(a) + hydrated memory.
	var sawHydratedMemory atomic.Bool
	if err := xaiReg.RegisterDriver("wired-xai-check", &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				for _, blk := range req.System {
					if strings.Contains(blk.Text, "blue-falcon-99") {
						sawHydratedMemory.Store(true)
					}
				}
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Confirmed blue-falcon-99 via companion activator.")},
				}, nil
			},
		},
	}); err != nil {
		t.Fatalf("xaiReg.RegisterDriver: %v", err)
	}

	// Activate bot atlas at fence 7.
	actPayload, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, Fence: 7})
	actRes, err := appliers.Dispatch(ports.WithAccount(ctx, testAccountAcme), ports.Command{
		AccountID: testAccountAcme,
		Type:      companion.CommandTypeBotActivate,
		Payload:   actPayload,
	})
	if err != nil || actRes.Rejected {
		t.Fatalf("bot.activate dispatch failed: res=%+v err=%v", actRes, err)
	}

	// Send a real HTTP POST /api/v1/conversations/{conversationId}/messages through compApp.Router().
	req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convID+"/messages", strings.NewReader(`{"text":"Recall codename"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(app.HeaderInstallToken, compApp.InstallToken())
	req.Header.Set("X-Hugo-Account", testAccountAcme)
	rec := httptest.NewRecorder()
	compApp.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST sendMessage status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	runID := rec.Header().Get(localapi.HeaderRunID)
	msgID := rec.Header().Get(localapi.HeaderMessageID)
	if runID == "" || msgID == "" {
		t.Fatalf("missing run/message headers: runID=%q msgID=%q", runID, msgID)
	}

	// Poll GET /api/v1/runs/{runId} until done.
	deadline := time.Now().Add(5 * time.Second)
	var finalRun gen.Run
	for time.Now().Before(deadline) {
		getReq := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runID, nil)
		getReq.Header.Set(app.HeaderInstallToken, compApp.InstallToken())
		getReq.Header.Set("X-Hugo-Account", testAccountAcme)
		getRec := httptest.NewRecorder()
		compApp.Router().ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK {
			t.Fatalf("GET run status = %d; body=%s", getRec.Code, getRec.Body.String())
		}
		if err := json.Unmarshal(getRec.Body.Bytes(), &finalRun); err != nil {
			t.Fatalf("decode run: %v", err)
		}
		if finalRun.Status != nil && *finalRun.Status == string(loop.StatusDone) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if finalRun.Status == nil || *finalRun.Status != string(loop.StatusDone) {
		t.Fatalf("expected run status done, got %+v", finalRun)
	}
	if finalRun.Fence == nil || *finalRun.Fence != 7 {
		t.Fatalf("expected run fence 7, got %v", finalRun.Fence)
	}
	if !sawHydratedMemory.Load() {
		t.Fatal("expected HTTP SendMessage to execute through Activator with hydrated MEMORY.md and xai.RegistryFromApp")
	}

	// Verify assistant reply was persisted in SQLite.
	msgs, err := compApp.Repos.Messages.List(ports.WithAccount(ctx, testAccountAcme), ports.ListOpts{
		Limit:  20,
		Filter: map[string]string{"conversation_id": convID},
	})
	if err != nil {
		t.Fatalf("Messages.List: %v", err)
	}
	var foundAssistant bool
	for _, m := range msgs.Items {
		if m.Role == "assistant" && strings.Contains(m.BlocksJSON, "Confirmed blue-falcon-99") {
			foundAssistant = true
		}
	}
	if !foundAssistant {
		t.Fatalf("expected persisted assistant message from companion run, got %+v", msgs.Items)
	}

	// Verify GET /api/v1/conversations/{conversationId}/messages still routes to
	// localapi (POST override on the same path must not shadow GET).
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+convID+"/messages", nil)
	listReq.Header.Set(app.HeaderInstallToken, compApp.InstallToken())
	listReq.Header.Set("X-Hugo-Account", testAccountAcme)
	listRec := httptest.NewRecorder()
	compApp.Router().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET listMessages status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
	}

	// Verify POST /api/v1/runs/{runId}/cancel returns 409 Conflict for a completed run.
	cancelDoneReq := httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+runID+"/cancel", strings.NewReader(`{"reason":"too_late"}`))
	cancelDoneReq.Header.Set("Content-Type", "application/json")
	cancelDoneReq.Header.Set(app.HeaderInstallToken, compApp.InstallToken())
	cancelDoneReq.Header.Set("X-Hugo-Account", testAccountAcme)
	cancelDoneRec := httptest.NewRecorder()
	compApp.Router().ServeHTTP(cancelDoneRec, cancelDoneReq)
	if cancelDoneRec.Code != http.StatusConflict {
		t.Fatalf("POST cancel on completed run status = %d, want 409; body=%s", cancelDoneRec.Code, cancelDoneRec.Body.String())
	}
}

// TestR1a_3_HTTPCloudStatePullerFailsClosedWithoutHalfHydratedState verifies
// R1a Finding #3 & Caution #6: non-404 errors (500/403/invalid JSON) on ANY
// resource after /bots/{botId} fail closed and leave ZERO local SQLite or
// memstore mutations, while legitimate 404 empty collections succeed.
func TestR1a_3_HTTPCloudStatePullerFailsClosedWithoutHalfHydratedState(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 15, 0, 0, time.UTC))

	failingEndpoints := []struct {
		name     string
		failPath string
		status   int
		body     string
	}{
		{"instructions_500", "/api/v1/bots/" + testBotAtlas + "/instructions", http.StatusInternalServerError, `{"code":"internal"}`},
		{"memory_list_503", "/api/v1/bots/" + testBotAtlas + "/memory", http.StatusServiceUnavailable, `{"code":"unavailable"}`},
		{"memory_file_404_listed", "/api/v1/bots/" + testBotAtlas + "/memory/file", http.StatusNotFound, `{"code":"not_found"}`},
		{"shared_memory_403", "/api/v1/memory/shared", http.StatusForbidden, `{"code":"forbidden"}`},
		{"skills_500", "/api/v1/skills", http.StatusInternalServerError, `{"code":"internal"}`},
		{"skill_files_500", "/api/v1/skills/skl-1/files", http.StatusInternalServerError, `{"code":"internal"}`},
		{"skill_content_500", "/api/v1/skills/skl-1/files/content", http.StatusInternalServerError, `{"code":"internal"}`},
		{"conversations_403", "/api/v1/bots/" + testBotAtlas + "/conversations", http.StatusForbidden, `{"code":"forbidden"}`},
		{"messages_bad_json", "/api/v1/conversations/conv-1/messages", http.StatusOK, `{not-json`},
		{"mcp_servers_500", "/api/v1/mcp/servers", http.StatusInternalServerError, `{"code":"internal"}`},
		{"mcp_tools_500", "/api/v1/mcp/servers/srv-1/tools", http.StatusInternalServerError, `{"code":"internal"}`},
		{"routines_500", "/api/v1/bots/" + testBotAtlas + "/routines", http.StatusInternalServerError, `{"code":"internal"}`},
	}

	for _, tc := range failingEndpoints {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.failPath {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				switch r.URL.Path {
				case "/api/v1/bots/" + testBotAtlas:
					id := testBotAtlas
					name := "Atlas"
					_ = json.NewEncoder(w).Encode(gen.Bot{Id: &id, Name: &name})
				case "/api/v1/bots/" + testBotAtlas + "/instructions":
					http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				case "/api/v1/bots/" + testBotAtlas + "/memory":
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.MemoryFile{{Path: memstore.PathMemoryIndex}}})
				case "/api/v1/bots/" + testBotAtlas + "/memory/file":
					_ = json.NewEncoder(w).Encode(gen.MemoryFile{Path: memstore.PathMemoryIndex, Content: "# ok\n"})
				case "/api/v1/memory/shared":
					http.NotFound(w, r)
				case "/api/v1/skills":
					id := "skl-1"
					name := "ops-skill"
					en := true
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.Skill{{Id: &id, Name: &name, Enabled: &en}}})
				case "/api/v1/skills/skl-1/files":
					p := "SKILL.md"
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.SkillFile{{Path: &p}}})
				case "/api/v1/skills/skl-1/files/content":
					c := "---\nname: ops-skill\ndescription: Ops\n---\nBody\n"
					_ = json.NewEncoder(w).Encode(gen.SkillFileContent{Content: &c})
				case "/api/v1/bots/" + testBotAtlas + "/conversations":
					id := "conv-1"
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.Conversation{{Id: &id}}})
				case "/api/v1/conversations/conv-1/messages":
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.Conversation{}})
				case "/api/v1/mcp/servers":
					id := "srv-1"
					name := "host-fs"
					en := true
					runsOn := "host"
					tr := "stdio"
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.McpServer{{Id: &id, Name: &name, Enabled: &en, RunsOn: &runsOn, Transport: &tr}}})
				case "/api/v1/mcp/servers/srv-1/tools":
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []ports.MCPTool{}})
				case "/api/v1/bots/" + testBotAtlas + "/routines":
					_ = json.NewEncoder(w).Encode(map[string]any{"items": []gen.Routine{}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			dir := filepath.Join(t.TempDir(), "failclosed")
			secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
			_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, "cred-token")
			store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
			if err != nil {
				t.Fatalf("OpenSQLiteStore: %v", err)
			}
			defer func() { _ = store.Close() }()

			puller, err := companion.NewHTTPCloudStatePuller(srv.URL, secrets, srv.Client())
			if err != nil {
				t.Fatalf("NewHTTPCloudStatePuller: %v", err)
			}
			act, err := companion.NewActivator(companion.ActivatorConfig{
				DeviceID:  "dev-fc",
				AccountID: testAccountAcme,
				DataDir:   filepath.Join(dir, "memory"),
				Puller:    puller,
				Store:     store,
				Clock:     clk,
			})
			if err != nil {
				t.Fatalf("NewActivator: %v", err)
			}
			defer func() { _ = act.Close(ctx) }()

			payload, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-fc", Fence: 1})
			if _, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: payload}); err == nil {
				t.Fatalf("expected fail-closed error when %s returned %d", tc.failPath, tc.status)
			}
			// Verify zero local SQLite or memory mutations occurred.
			if _, err := store.Repos().Bots.Get(ctx, testBotAtlas); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("expected no bot row persisted after failed pull, got err=%v", err)
			}
			if _, ok := act.Bot(testAccountAcme, testBotAtlas); ok {
				t.Fatal("expected bot not activated after failed pull")
			}
		})
	}

	// Legitimate 404 empty collections + 405 GET /instructions MUST succeed.
	t.Run("legitimate_404_empty_collections_succeed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/bots/"+testBotAtlas {
				id := testBotAtlas
				name := "Atlas Minimal"
				_ = json.NewEncoder(w).Encode(gen.Bot{Id: &id, Name: &name})
				return
			}
			if r.URL.Path == "/api/v1/bots/"+testBotAtlas+"/instructions" {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()

		dir := filepath.Join(t.TempDir(), "empty404")
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
		_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, "cred-token")
		puller, err := companion.NewHTTPCloudStatePuller(srv.URL, secrets, srv.Client())
		if err != nil {
			t.Fatalf("NewHTTPCloudStatePuller: %v", err)
		}
		snap, err := puller.PullBotState(ctx, companion.PullRequest{AccountID: testAccountAcme, BotID: testBotAtlas})
		if err != nil {
			t.Fatalf("expected 404 empty collections to succeed, got %v", err)
		}
		if snap.Bot.Name != "Atlas Minimal" {
			t.Fatalf("unexpected bot name: %q", snap.Bot.Name)
		}
	})
}

// TestR1a_4_HTTPCloudStatePullerSkipsDisabledSkillsDecodesBase64ExecutablePinRevAndSHA256
// verifies R1a Finding #4 & Caution #6: disabled skills are skipped, revision is
// pinned on file list + content fetches, base64 encoding is decoded, executable
// mode bits (0755 vs 0644) are preserved, and SHA-256 / base64 / revision
// mismatches fail closed.
func TestR1a_4_HTTPCloudStatePullerSkipsDisabledSkillsDecodesBase64ExecutablePinRevAndSHA256(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	skillMD := "---\nname: deploy-helper\ndescription: Helper with executable script.\n---\nRun scripts/run.sh.\n"
	scriptRaw := []byte("#!/bin/sh\necho deploy-ok\n")
	scriptB64 := base64.StdEncoding.EncodeToString(scriptRaw)

	sumMD := sha256.Sum256([]byte(skillMD))
	shaMD := hex.EncodeToString(sumMD[:])
	sumScript := sha256.Sum256(scriptRaw)
	shaScript := hex.EncodeToString(sumScript[:])

	var disabledFetched atomic.Bool
	var sawFilesRev, sawContentRev atomic.Bool

	newServer := func(tamperSHA, tamperB64, tamperRev bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/bots/" + testBotAtlas:
				id := testBotAtlas
				name := "Atlas"
				_ = json.NewEncoder(w).Encode(gen.Bot{Id: &id, Name: &name})
			case "/api/v1/skills":
				enID, enName, enFlag, enRev := "skl-en", "deploy-helper", true, 3
				disID, disName, disFlag, disRev := "skl-dis", "disabled-skill", false, 1
				var resp gen.ListSkills200JSONResponse
				resp.Body.Items = []gen.Skill{
					{Id: &disID, Name: &disName, Enabled: &disFlag, Revision: &disRev},
					{Id: &enID, Name: &enName, Enabled: &enFlag, Revision: &enRev},
				}
				_ = json.NewEncoder(w).Encode(resp.Body)
			case "/api/v1/skills/skl-dis/files":
				disabledFetched.Store(true)
				http.Error(w, "should never fetch disabled skill", http.StatusInternalServerError)
			case "/api/v1/skills/skl-en/files":
				if r.URL.Query().Get("revision") == "3" {
					sawFilesRev.Store(true)
				}
				p1, exec1 := "SKILL.md", false
				p2, exec2 := "scripts/run.sh", true
				var resp gen.ListSkillFiles200JSONResponse
				resp.Body.Items = []gen.SkillFile{
					{Path: &p1, Executable: &exec1, Sha256: &shaMD},
					{Path: &p2, Executable: &exec2, Sha256: &shaScript},
				}
				_ = json.NewEncoder(w).Encode(resp.Body)
			case "/api/v1/skills/skl-en/files/content":
				if r.URL.Query().Get("revision") == "3" {
					sawContentRev.Store(true)
				}
				p := r.URL.Query().Get("path")
				rev := 3
				if tamperRev {
					rev = 4
				}
				if p == "SKILL.md" {
					enc := gen.SkillFileContentEncodingUtf8
					execFlag := false
					_ = json.NewEncoder(w).Encode(gen.SkillFileContent{
						Path:       &p,
						Revision:   &rev,
						Encoding:   &enc,
						Executable: &execFlag,
						Sha256:     &shaMD,
						Content:    &skillMD,
					})
					return
				}
				if p == "scripts/run.sh" {
					enc := gen.SkillFileContentEncodingBase64
					execFlag := true
					body := scriptB64
					if tamperB64 {
						body = "!!!not-valid-base64!!!"
					}
					sha := shaScript
					if tamperSHA {
						sha = strings.Repeat("0", 64)
					}
					_ = json.NewEncoder(w).Encode(gen.SkillFileContent{
						Path:       &p,
						Revision:   &rev,
						Encoding:   &enc,
						Executable: &execFlag,
						Sha256:     &sha,
						Content:    &body,
					})
					return
				}
				http.NotFound(w, r)
			default:
				http.NotFound(w, r)
			}
		}))
	}

	srv := newServer(false, false, false)
	defer srv.Close()

	dir := filepath.Join(t.TempDir(), "r1a4")
	secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
	_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, "cred-token")

	puller, err := companion.NewHTTPCloudStatePuller(srv.URL, secrets, srv.Client())
	if err != nil {
		t.Fatalf("NewHTTPCloudStatePuller: %v", err)
	}
	snap, err := puller.PullBotState(ctx, companion.PullRequest{AccountID: testAccountAcme, BotID: testBotAtlas})
	if err != nil {
		t.Fatalf("PullBotState: %v", err)
	}
	if disabledFetched.Load() {
		t.Fatal("disabled skill files endpoint must not be fetched")
	}
	if !sawFilesRev.Load() || !sawContentRev.Load() {
		t.Fatalf("expected revision=3 pinned on both files (%v) and content (%v)", sawFilesRev.Load(), sawContentRev.Load())
	}
	if len(snap.Skills) != 1 || snap.Skills[0].Name != "deploy-helper" {
		t.Fatalf("expected exactly 1 enabled skill deploy-helper, got %+v", snap.Skills)
	}
	filesByPath := map[string]loader.InputFile{}
	for _, f := range snap.Skills[0].Files {
		filesByPath[f.Path] = f
	}
	mdFile := filesByPath["SKILL.md"]
	if mdFile.Mode != 0o644 || string(mdFile.Content) != skillMD {
		t.Fatalf("SKILL.md mismatch: mode=%o content=%q", mdFile.Mode, string(mdFile.Content))
	}
	shFile := filesByPath["scripts/run.sh"]
	if shFile.Mode != 0o755 || !bytes.Equal(shFile.Content, scriptRaw) {
		t.Fatalf("scripts/run.sh mismatch: mode=%o content=%q", shFile.Mode, string(shFile.Content))
	}

	// Verify sha256 mismatch, invalid base64, and revision drift all fail closed.
	for name, args := range map[string][3]bool{
		"sha256_mismatch": {true, false, false},
		"invalid_base64":  {false, true, false},
		"revision_drift":  {false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			badSrv := newServer(args[0], args[1], args[2])
			defer badSrv.Close()
			bp, _ := companion.NewHTTPCloudStatePuller(badSrv.URL, secrets, badSrv.Client())
			if _, err := bp.PullBotState(ctx, companion.PullRequest{AccountID: testAccountAcme, BotID: testBotAtlas}); err == nil {
				t.Fatalf("expected %s to fail closed", name)
			}
		})
	}
}

// TestR1a_5_HTTPCloudStatePullerOpenAPICompatibleRoutinesMessagesAndPagination
// verifies R1a Finding #5 & Caution #6: flat gen.Routine list, OpenAPI
// listMessages ([]gen.Conversation with kind/parent_id/title), and multi-page
// next_cursor pagination for MCP servers & routines.
func TestR1a_5_HTTPCloudStatePullerOpenAPICompatibleRoutinesMessagesAndPagination(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	ts := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	convID := "conv-openapi-1"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bots/" + testBotAtlas:
			id := testBotAtlas
			name := "Atlas"
			_ = json.NewEncoder(w).Encode(gen.Bot{Id: &id, Name: &name})
		case "/api/v1/bots/" + testBotAtlas + "/conversations":
			botID := testBotAtlas
			var resp gen.ListConversations200JSONResponse
			resp.Body.Items = []gen.Conversation{{Id: &convID, BotId: &botID, CreatedAt: &ts}}
			_ = json.NewEncoder(w).Encode(resp.Body)
		case "/api/v1/conversations/" + convID + "/messages":
			// Strict OpenAPI ListMessages200JSONResponse shape: []gen.Conversation
			// where Id=msgID, Kind=role, ParentId=conversationID, Title=text.
			m1ID, m1Kind, m1Text := "msg-oa-1", "user", "Check Q4 invoice."
			m2ID, m2Kind, m2Text := "msg-oa-2", "assistant", "Invoice INV-42 verified."
			var resp gen.ListMessages200JSONResponse
			resp.Body.Items = []gen.Conversation{
				{Id: &m1ID, Kind: &m1Kind, ParentId: &convID, Title: &m1Text, CreatedAt: &ts},
				{Id: &m2ID, Kind: &m2Kind, ParentId: &convID, Title: &m2Text, CreatedAt: &ts},
			}
			_ = json.NewEncoder(w).Encode(resp.Body)
		case "/api/v1/mcp/servers":
			cursor := r.URL.Query().Get("cursor")
			en := true
			tr := "stdio"
			runsOn := "host"
			var resp gen.ListMcpServers200JSONResponse
			if cursor == "" {
				id1, n1, next := "srv-p1", "host-page-1", "cur-page-2"
				resp.Body.Items = []gen.McpServer{{Id: &id1, Name: &n1, Enabled: &en, Transport: &tr, RunsOn: &runsOn}}
				resp.Body.NextCursor = &next
			} else if cursor == "cur-page-2" {
				id2, n2 := "srv-p2", "host-page-2"
				resp.Body.Items = []gen.McpServer{{Id: &id2, Name: &n2, Enabled: &en, Transport: &tr, RunsOn: &runsOn}}
			}
			_ = json.NewEncoder(w).Encode(resp.Body)
		case "/api/v1/bots/" + testBotAtlas + "/routines":
			rID, rBot, rName, rInstr, rRetry := "rtn-flat-1", testBotAtlas, "Morning Check", "Summarize alerts.", "exponential"
			rEn, rRem := true, true
			rVer := int64(4)
			var resp gen.ListRoutines200JSONResponse
			resp.Body.Items = []gen.Routine{{
				Id:            &rID,
				BotId:         &rBot,
				Name:          &rName,
				Instruction:   &rInstr,
				Enabled:       &rEn,
				RememberItems: &rRem,
				Retry:         &rRetry,
				Version:       &rVer,
				Model:         map[string]any{"engine": "xai", "model": "grok-4"},
			}}
			_ = json.NewEncoder(w).Encode(resp.Body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := filepath.Join(t.TempDir(), "r1a5")
	secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
	_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, "cred-token")

	puller, err := companion.NewHTTPCloudStatePuller(srv.URL, secrets, srv.Client())
	if err != nil {
		t.Fatalf("NewHTTPCloudStatePuller: %v", err)
	}
	snap, err := puller.PullBotState(ctx, companion.PullRequest{AccountID: testAccountAcme, BotID: testBotAtlas})
	if err != nil {
		t.Fatalf("PullBotState: %v", err)
	}

	// Verify OpenAPI listMessages decoding.
	if len(snap.Messages) != 2 {
		t.Fatalf("expected 2 OpenAPI messages, got %d", len(snap.Messages))
	}
	if snap.Messages[0].ID != "msg-oa-1" || snap.Messages[0].Role != "user" || snap.Messages[0].ConversationID != convID || !strings.Contains(snap.Messages[0].BlocksJSON, "Check Q4 invoice.") {
		t.Fatalf("unexpected message[0]: %+v", snap.Messages[0])
	}
	if snap.Messages[1].ID != "msg-oa-2" || snap.Messages[1].Role != "assistant" || !strings.Contains(snap.Messages[1].BlocksJSON, "INV-42 verified.") {
		t.Fatalf("unexpected message[1]: %+v", snap.Messages[1])
	}

	// Verify 2-page MCP server pagination.
	if len(snap.MCPServers) != 2 || snap.MCPServers[0].Name != "host-page-1" || snap.MCPServers[1].Name != "host-page-2" {
		t.Fatalf("expected 2 paginated MCP servers, got %+v", snap.MCPServers)
	}

	// Verify flat gen.Routine decoding.
	if len(snap.Routines) != 1 {
		t.Fatalf("expected 1 flat routine, got %d", len(snap.Routines))
	}
	gotR := snap.Routines[0].Routine
	if gotR.ID != "rtn-flat-1" || gotR.Name != "Morning Check" || gotR.Instruction != "Summarize alerts." || !gotR.Enabled || !gotR.RememberItems || gotR.Version != 4 || !strings.Contains(string(gotR.Model), "grok-4") {
		t.Fatalf("unexpected decoded routine: %+v", gotR)
	}
}

// TestR1b_6_OpaqueLinkWithoutCloudURLDefersCleanlyWithoutCrashingHugod verifies
// R1b Finding #6 & Caution #1: when HUGO_COMPANION_LINK is an opaque test stub
// (as in tests/infra/computer_image_test.sh) with HUGO_CLOUD_URL unset, hugod
// boots cleanly within <1s, serves /healthz 200 OK, emits zero WARN/ERROR log
// lines, and never leaks the secret link code.
func TestR1b_6_OpaqueLinkWithoutCloudURLDefersCleanlyWithoutCrashingHugod(t *testing.T) {
	const secretStub = "comp_link_ac3_secret_do_not_log_445566"

	t.Setenv("HUGO_DISABLE_OS_KEYCHAIN", "1")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv(companion.EnvCompanionLink, secretStub)
	t.Setenv(companion.EnvCloudURL, "")
	t.Setenv(companion.EnvAPIURL, "")
	t.Setenv(companion.EnvAPIBaseURL, "")
	t.Setenv(companion.EnvTunnelURL, "")
	t.Setenv(companion.EnvDeviceKind, "")

	ctx := context.Background()
	var logBuf syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// 1. Direct LinkIfNeeded returns ErrCloudURLNotConfigured (wrapping ErrNotConfigured).
	dir := filepath.Join(t.TempDir(), "direct-defer")
	linker, err := companion.NewLinker(companion.LinkConfig{
		DataDir: dir,
		Secrets: app.NewKeychainStore(dir, app.WithKeychainBackend(nil)),
		Logger:  logger,
		Getenv: func(k string) string {
			if k == companion.EnvCompanionLink {
				return secretStub
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("NewLinker: %v", err)
	}
	if _, err := linker.LinkIfNeeded(ctx); !errors.Is(err, companion.ErrNotConfigured) || !errors.Is(err, companion.ErrCloudURLNotConfigured) {
		t.Fatalf("expected ErrCloudURLNotConfigured wrapping ErrNotConfigured, got %v", err)
	}

	// 2. Full app.New with companion.Wire defers cleanly (<2s in companion.Wire,
	//    <10s total cold app.New including SQLite migrations under -race), serves
	//    /healthz 200 OK, emits zero WARN/ERROR logs, and never logs secretStub.
	logBuf.buf.Reset()
	wireDir := filepath.Join(t.TempDir(), "wire-defer")
	var companionWireElapsed time.Duration
	timedCompanionWire := func(a *app.App) error {
		t0 := time.Now()
		err := companion.Wire(a)
		companionWireElapsed = time.Since(t0)
		return err
	}
	start := time.Now()
	a, err := app.New(ctx, app.Config{
		DataDir:          wireDir,
		DisableTelemetry: true,
		Logger:           logger,
		Registrars:       []func(*app.App) error{eventlog.Wire, localapi.Wire, xai.Wire, tunnelclient.Wire, timedCompanionWire},
	})
	if err != nil {
		t.Fatalf("app.New crashed on opaque HUGO_COMPANION_LINK without HUGO_CLOUD_URL: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	if companionWireElapsed > 2*time.Second {
		t.Fatalf("companion.Wire took %v (>2s healthcheck budget)", companionWireElapsed)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("companion boot took %v (>10s cold boot budget)", elapsed)
	}

	hzReq := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	hzRec := httptest.NewRecorder()
	a.Router().ServeHTTP(hzRec, hzReq)
	if hzRec.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200", hzRec.Code)
	}

	logs := logBuf.String()
	if strings.Contains(logs, secretStub) {
		t.Fatal("companion startup logs leaked HUGO_COMPANION_LINK secret value")
	}
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec struct {
			Level string `json:"level"`
			Msg   string `json:"msg"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil {
			if rec.Level == "WARN" || rec.Level == "ERROR" {
				t.Fatalf("unexpected %s log line during opaque-link boot: %s", rec.Level, line)
			}
		}
	}

	// 3. Even if HUGO_CLOUD_URL is set alongside an unredeemable bare test stub
	//    (no private_key), Wire defers cleanly without crashing or polling.
	t.Setenv(companion.EnvCompanionLink, "comp_link_test_stub_no_key")
	t.Setenv(companion.EnvCloudURL, "https://hugo.localtest.me")
	wireDir2 := filepath.Join(t.TempDir(), "wire-stub-with-url")
	var companionWireElapsed2 time.Duration
	timedCompanionWire2 := func(a *app.App) error {
		t0 := time.Now()
		err := companion.Wire(a)
		companionWireElapsed2 = time.Since(t0)
		return err
	}
	start2 := time.Now()
	a2, err := app.New(ctx, app.Config{
		DataDir:          wireDir2,
		DisableTelemetry: true,
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Registrars:       []func(*app.App) error{eventlog.Wire, localapi.Wire, xai.Wire, tunnelclient.Wire, timedCompanionWire2},
	})
	if err != nil {
		t.Fatalf("app.New crashed on bare stub with HUGO_CLOUD_URL set: %v", err)
	}
	defer func() { _ = a2.Close(ctx) }()
	if companionWireElapsed2 > 2*time.Second {
		t.Fatalf("companion.Wire with bare stub took %v (>2s budget)", companionWireElapsed2)
	}
	if elapsed := time.Since(start2); elapsed > 10*time.Second {
		t.Fatalf("companion boot with bare stub took %v (>10s cold boot budget)", elapsed)
	}
}

// TestR1b_7_EndToEndDevicesServiceEnrollmentJSONURLAndEnvKeyAndMissingKeyFailClosed
// verifies R1b Finding #7 & Caution #3 against a REAL internal/auth/devices.Service:
// JSON bundle, URL with private_key query param, and opaque code + env key all
// complete enrollment and mint verifiable EdDSA device credentials, while a
// link missing private_key fails closed with ErrMissingPrivateKey.
func TestR1b_7_EndToEndDevicesServiceEnrollmentJSONURLAndEnvKeyAndMissingKeyFailClosed(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC))

	makeDeviceSrv := func(t *testing.T) (ed25519.PublicKey, *httptest.Server, string, ed25519.PrivateKey) {
		t.Helper()
		svc, _, rawCode, privPEM := newApprovedCompanionLink(t, clk, testAccountAcme)
		priv, err := tunnelclient.ParsePrivateKey(privPEM)
		if err != nil {
			t.Fatalf("ParsePrivateKey: %v", err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/api/v1/devices/link/poll" {
				http.NotFound(w, r)
				return
			}
			var req gen.PollDeviceLinkJSONRequestBody
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			resp, pErr := svc.PollDeviceLink(r.Context(), req)
			if pErr != nil {
				http.Error(w, `{"code":"invalid_credentials"}`, http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		}))
		t.Cleanup(srv.Close)
		return svc.SigningPublicKey(), srv, rawCode, priv
	}

	t.Run("url_with_private_key_succeeds_end_to_end", func(t *testing.T) {
		signingPub, srv, rawCode, priv := makeDeviceSrv(t)
		seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
		linkURL := fmt.Sprintf("%s/api/v1/devices/link/poll?code=%s&private_key=%s&computer_id=cmp-url-1&name=URL+Box",
			srv.URL, url.QueryEscape(rawCode), url.QueryEscape(seedB64))

		dir := filepath.Join(t.TempDir(), "url-e2e")
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
		env := map[string]string{companion.EnvCompanionLink: linkURL}
		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir: dir,
			Secrets: secrets,
			Clock:   clk,
			Getenv:  func(k string) string { return env[k] },
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}
		res, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("LinkIfNeeded(URL): %v", err)
		}
		if res.DeviceID == "" || res.AccountID != testAccountAcme || res.Kind != companion.DeviceKind || res.ComputerID != "cmp-url-1" {
			t.Fatalf("unexpected LinkResult: %+v", res)
		}
		if strings.Contains(res.CloudURL, rawCode) || strings.Contains(res.CloudURL, seedB64) {
			t.Fatalf("CloudURL leaked secret query params: %q", res.CloudURL)
		}
		cred, err := secrets.Get(ctx, tunnelclient.DeviceCredentialSecretRef)
		if err != nil {
			t.Fatalf("Secrets.Get credential: %v", err)
		}
		if _, err := authdevices.VerifyDeviceCredential(signingPub, cred, clk.Now()); err != nil {
			t.Fatalf("real devices.VerifyDeviceCredential rejected minted companion JWT: %v", err)
		}
	})

	t.Run("opaque_code_plus_env_private_key_succeeds_and_scrubs_both", func(t *testing.T) {
		signingPub, srv, rawCode, priv := makeDeviceSrv(t)
		seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())

		dir := filepath.Join(t.TempDir(), "envkey-e2e")
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
		env := map[string]string{
			companion.EnvCompanionLink:       rawCode,
			companion.EnvCompanionPrivateKey: seedB64,
			companion.EnvCloudURL:            srv.URL,
		}
		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir:  dir,
			Secrets:  secrets,
			Clock:    clk,
			Getenv:   func(k string) string { return env[k] },
			Unsetenv: func(k string) error { delete(env, k); return nil },
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}
		res, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("LinkIfNeeded(env key): %v", err)
		}
		if res.DeviceID == "" || res.Kind != companion.DeviceKind {
			t.Fatalf("unexpected LinkResult: %+v", res)
		}
		if env[companion.EnvCompanionLink] != "" || env[companion.EnvCompanionPrivateKey] != "" {
			t.Fatalf("expected both env secrets scrubbed, got %v", env)
		}
		cred, _ := secrets.Get(ctx, tunnelclient.DeviceCredentialSecretRef)
		if _, err := authdevices.VerifyDeviceCredential(signingPub, cred, clk.Now()); err != nil {
			t.Fatalf("VerifyDeviceCredential rejected minted JWT: %v", err)
		}
	})

	t.Run("missing_private_key_fails_closed_without_calling_cloud", func(t *testing.T) {
		var cloudCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			cloudCalls.Add(1)
			http.Error(w, "should not be called", http.StatusUnauthorized)
		}))
		defer srv.Close()

		for name, raw := range map[string]string{
			"url_without_key":  srv.URL + "/link?code=dlink_no_key_1234",
			"json_without_key": fmt.Sprintf(`{"device_code":"dlink_no_key_1234","cloud_url":%q}`, srv.URL),
			"opaque_with_url":  "dlink_no_key_1234",
		} {
			t.Run(name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), name)
				env := map[string]string{
					companion.EnvCompanionLink: raw,
					companion.EnvCloudURL:      srv.URL,
				}
				linker, err := companion.NewLinker(companion.LinkConfig{
					DataDir: dir,
					Secrets: app.NewKeychainStore(dir, app.WithKeychainBackend(nil)),
					Getenv:  func(k string) string { return env[k] },
				})
				if err != nil {
					t.Fatalf("NewLinker: %v", err)
				}
				_, err = linker.LinkIfNeeded(ctx)
				if !errors.Is(err, companion.ErrInvalidCompanionLink) || !errors.Is(err, companion.ErrMissingPrivateKey) {
					t.Fatalf("expected ErrMissingPrivateKey wrapping ErrInvalidCompanionLink, got %v", err)
				}
			})
		}
		if cloudCalls.Load() != 0 {
			t.Fatalf("expected 0 cloud poll calls when private_key is missing, got %d", cloudCalls.Load())
		}
	})
}

// TestR1b_8_HTTPLinkExchangerAndPullerLocaltestMeTLS verifies R1b Finding #8 &
// Caution #7: default HTTP clients trust self-signed local dev TLS certificates
// on localhost/127.0.0.1/*.localtest.me outside production, and enforce strict
// TLS verification in production.
func TestR1b_8_HTTPLinkExchangerAndPullerLocaltestMeTLS(t *testing.T) {
	ctx := context.Background()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/devices/link/poll" {
			devID, acctID, cred := "dev-tls-1", testAccountAcme, "jwt-tls"
			_ = json.NewEncoder(w).Encode(gen.DeviceLinkPollResponse{
				Status:     gen.DeviceLinkPollResponseStatusLinked,
				DeviceId:   &devID,
				AccountId:  &acctID,
				Credential: &cred,
			})
			return
		}
		if r.URL.Path == "/api/v1/bots/"+testBotAtlas {
			id, name := testBotAtlas, "TLS Bot"
			_ = json.NewEncoder(w).Encode(gen.Bot{Id: &id, Name: &name})
			return
		}
		http.NotFound(w, r)
	}))
	defer tlsSrv.Close()

	// 1. Local env: nil httpClient succeeds against self-signed loopback TLS cert!
	exLocal, err := companion.NewHTTPLinkExchangerWithEnv(tlsSrv.URL, "local", nil)
	if err != nil {
		t.Fatalf("NewHTTPLinkExchangerWithEnv(local): %v", err)
	}
	resp, err := exLocal.Exchange(ctx, gen.PollDeviceLinkJSONRequestBody{"device_code": "dc-1"})
	if err != nil || resp.Status != gen.DeviceLinkPollResponseStatusLinked {
		t.Fatalf("local self-signed TLS link poll failed: resp=%+v err=%v", resp, err)
	}

	dir := filepath.Join(t.TempDir(), "tls-pull")
	secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
	_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, "jwt-tls")
	pullLocal, err := companion.NewHTTPCloudStatePullerWithEnv(tlsSrv.URL, "local", secrets, nil)
	if err != nil {
		t.Fatalf("NewHTTPCloudStatePullerWithEnv(local): %v", err)
	}
	snap, err := pullLocal.PullBotState(ctx, companion.PullRequest{AccountID: testAccountAcme, BotID: testBotAtlas})
	if err != nil || snap.Bot.Name != "TLS Bot" {
		t.Fatalf("local self-signed TLS cloud pull failed: snap=%+v err=%v", snap, err)
	}

	// 2. Prod env: nil httpClient MUST reject self-signed TLS cert!
	exProd, err := companion.NewHTTPLinkExchangerWithEnv(tlsSrv.URL, "prod", nil)
	if err != nil {
		t.Fatalf("NewHTTPLinkExchangerWithEnv(prod): %v", err)
	}
	if _, err := exProd.Exchange(ctx, gen.PollDeviceLinkJSONRequestBody{"device_code": "dc-1"}); err == nil {
		t.Fatal("expected prod HTTPLinkExchanger to reject self-signed TLS certificate")
	}
	pullProd, err := companion.NewHTTPCloudStatePullerWithEnv(tlsSrv.URL, "prod", secrets, nil)
	if err != nil {
		t.Fatalf("NewHTTPCloudStatePullerWithEnv(prod): %v", err)
	}
	if _, err := pullProd.PullBotState(ctx, companion.PullRequest{AccountID: testAccountAcme, BotID: testBotAtlas}); err == nil {
		t.Fatal("expected prod HTTPCloudStatePuller to reject self-signed TLS certificate")
	}
}

// TestR1b_9_LoadExistingLinkRecoveryWithoutDeviceJSONAndKindValidation verifies
// R1b Finding #9 & Caution #4: when device.json is absent (or DataDir == ""),
// LinkIfNeeded recovers idempotently from Secrets JWT claims (verifying
// pk_sha256) and backfills device.json, while rejecting non-companion or empty
// Kind in device.json and normalizing "cli" -> "companion".
func TestR1b_9_LoadExistingLinkRecoveryWithoutDeviceJSONAndKindValidation(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC))

	// Mint a REAL device credential via internal/auth/devices.Service.
	svc, _, rawCode, privPEM := newApprovedCompanionLink(t, clk, testAccountAcme)
	priv, err := tunnelclient.ParsePrivateKey(privPEM)
	if err != nil {
		t.Fatalf("ParsePrivateKey: %v", err)
	}
	proof, err := authdevices.SignPollProof(priv, rawCode)
	if err != nil {
		t.Fatalf("SignPollProof: %v", err)
	}
	pollResp, err := svc.PollDeviceLink(ctx, gen.PollDeviceLinkJSONRequestBody{
		"device_code": rawCode,
		"signature":   proof,
		"kind":        companion.DeviceKind,
	})
	if err != nil || pollResp.Status != gen.DeviceLinkPollResponseStatusLinked || pollResp.Credential == nil || pollResp.DeviceId == nil {
		t.Fatalf("PollDeviceLink setup failed: resp=%+v err=%v", pollResp, err)
	}
	realDevID := *pollResp.DeviceId
	realCred := *pollResp.Credential

	// 1. device.json missing on disk -> recovers from Secrets JWT claims + verifies pk_sha256 + backfills device.json!
	t.Run("recovers_without_device_json_and_backfills", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing-device-json")
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
		_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM)
		_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, realCred)

		var exchangeCalls atomic.Int32
		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir: dir,
			Secrets: secrets,
			Exchanger: companion.LinkExchangerFunc(func(_ context.Context, _ gen.PollDeviceLinkJSONRequestBody) (gen.DeviceLinkPollResponse, error) {
				exchangeCalls.Add(1)
				return gen.DeviceLinkPollResponse{}, errors.New("must not re-redeem consumed link")
			}),
			Getenv: func(k string) string {
				if k == companion.EnvCompanionLink {
					return "consumed_code"
				}
				return ""
			},
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}
		res, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("LinkIfNeeded recovery failed: %v", err)
		}
		if !res.AlreadyLinked || res.DeviceID != realDevID || res.AccountID != testAccountAcme || res.Kind != companion.DeviceKind {
			t.Fatalf("unexpected recovered LinkResult: %+v", res)
		}
		if exchangeCalls.Load() != 0 {
			t.Fatalf("expected 0 exchanger calls during recovery, got %d", exchangeCalls.Load())
		}
		// Verify device.json was backfilled on disk with 0600 permissions.
		fi, statErr := os.Stat(filepath.Join(dir, tunnelclient.DeviceConfigFile))
		if statErr != nil {
			t.Fatalf("expected backfilled device.json: %v", statErr)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("backfilled device.json mode = %o, want 0600", fi.Mode().Perm())
		}
	})

	// 2. Empty DataDir still recovers idempotently from Secrets!
	t.Run("recovers_with_empty_datadir", func(t *testing.T) {
		secDir := filepath.Join(t.TempDir(), "empty-datadir-secrets")
		secrets := app.NewKeychainStore(secDir, app.WithKeychainBackend(nil))
		_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM)
		_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, realCred)

		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir: "",
			Secrets: secrets,
			Getenv:  func(string) string { return "" },
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}
		res, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("LinkIfNeeded(empty DataDir): %v", err)
		}
		if !res.AlreadyLinked || res.DeviceID != realDevID || res.AccountID != testAccountAcme {
			t.Fatalf("unexpected recovered LinkResult: %+v", res)
		}
	})

	// 3. Mismatched private key (pk_sha256 mismatch) does NOT falsely recover.
	t.Run("pk_sha256_mismatch_does_not_recover", func(t *testing.T) {
		_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
		otherDER, _ := x509.MarshalPKCS8PrivateKey(otherPriv)
		otherPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: otherDER}))

		dir := filepath.Join(t.TempDir(), "pk-mismatch")
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
		_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, otherPEM)
		_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, realCred)

		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir: dir,
			Secrets: secrets,
			Getenv:  func(string) string { return "" },
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}
		if _, err := linker.LinkIfNeeded(ctx); !errors.Is(err, companion.ErrNotConfigured) {
			t.Fatalf("expected ErrNotConfigured when pk_sha256 mismatches and no link env, got %v", err)
		}
	})

	// 4. device.json with non-companion ("desktop") or empty Kind rejects with ErrKindMismatch;
	//    legacy "cli" Kind normalizes to "companion".
	for _, tc := range []struct {
		name     string
		kind     string
		wantErr  error
		wantKind string
	}{
		{"desktop_rejected", "desktop", companion.ErrKindMismatch, ""},
		{"empty_kind_rejected", "", companion.ErrKindMismatch, ""},
		{"cli_normalized_to_companion", "cli", nil, companion.DeviceKind},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.name)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
			secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
			_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM)
			_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, realCred)
			metaBytes, _ := json.Marshal(map[string]string{
				"device_id":  realDevID,
				"account_id": testAccountAcme,
				"cloud_url":  "https://hugo.localtest.me",
				"kind":       tc.kind,
			})
			if err := os.WriteFile(filepath.Join(dir, tunnelclient.DeviceConfigFile), metaBytes, 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			linker, err := companion.NewLinker(companion.LinkConfig{
				DataDir: dir,
				Secrets: secrets,
				Getenv:  func(string) string { return "" },
			})
			if err != nil {
				t.Fatalf("NewLinker: %v", err)
			}
			res, err := linker.LinkIfNeeded(ctx)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected %v, got res=%+v err=%v", tc.wantErr, res, err)
				}
				return
			}
			if err != nil || !res.AlreadyLinked || res.Kind != tc.wantKind {
				t.Fatalf("expected AlreadyLinked with kind=%q, got res=%+v err=%v", tc.wantKind, res, err)
			}
		})
	}
}

// TestR1b_10_PollUntilLinkedHonorsServerBackoffAnd429RetryAfter verifies R1b
// Finding #10: server IntervalSeconds > PollInterval increases sleep duration
// (capped by remaining PollTimeout) and HTTP 429 Retry-After triggers backoff
// retry instead of aborting immediately.
func TestR1b_10_PollUntilLinkedHonorsServerBackoffAnd429RetryAfter(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 19, 30, 0, 0, time.UTC))

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			// Server requests 5s poll interval (larger than 1s default PollInterval).
			interval := 5
			_ = json.NewEncoder(w).Encode(gen.DeviceLinkPollResponse{
				Status:          gen.DeviceLinkPollResponseStatusPending,
				IntervalSeconds: &interval,
			})
		case 2:
			// Server returns 429 Too Many Requests with Retry-After: 3.
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"RATE_LIMITED"}`))
		default:
			devID, acctID, cred, kind := "dev-backoff-1", testAccountAcme, "jwt-backoff", companion.DeviceKind
			_ = json.NewEncoder(w).Encode(gen.DeviceLinkPollResponse{
				Status:     gen.DeviceLinkPollResponseStatusLinked,
				DeviceId:   &devID,
				AccountId:  &acctID,
				Credential: &cred,
				Device:     &gen.Device{Id: &devID, Kind: &kind},
			})
		}
	}))
	defer srv.Close()

	var sleeps []time.Duration
	dir := filepath.Join(t.TempDir(), "r1b10")
	env := map[string]string{
		companion.EnvCompanionLink:       "dlink_backoff_code_99",
		companion.EnvCompanionPrivateKey: seedB64,
		companion.EnvCloudURL:            srv.URL,
	}
	linker, err := companion.NewLinker(companion.LinkConfig{
		DataDir:      dir,
		Secrets:      app.NewKeychainStore(dir, app.WithKeychainBackend(nil)),
		PollInterval: 1 * time.Second,
		PollTimeout:  30 * time.Second,
		Clock:        clk,
		Getenv:       func(k string) string { return env[k] },
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			clk.Advance(d)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewLinker: %v", err)
	}
	res, err := linker.LinkIfNeeded(ctx)
	if err != nil {
		t.Fatalf("LinkIfNeeded: %v", err)
	}
	if res.DeviceID != "dev-backoff-1" {
		t.Fatalf("unexpected LinkResult: %+v", res)
	}
	if len(sleeps) != 2 {
		t.Fatalf("expected 2 backoff sleeps (5s pending + 3s 429), got %v", sleeps)
	}
	if sleeps[0] != 5*time.Second {
		t.Fatalf("sleep[0] = %v, want 5s (server IntervalSeconds must NOT be ignored)", sleeps[0])
	}
	if sleeps[1] != 3*time.Second {
		t.Fatalf("sleep[1] = %v, want 3s (429 Retry-After must back off and retry)", sleeps[1])
	}
}

// TestR2_1_LoadExistingLinkCloudURLPrecedenceAndSplitOriginIssuerNormalization
// verifies Bugbot Round 2 Finding #1 (HIGH):
//   - In loadExistingLink recovery (missing device.json or empty cloud_url),
//     explicit LinkConfig.CloudURL, HUGO_CLOUD_URL, HUGO_API_URL,
//     HUGO_API_BASE_URL, and HUGO_TUNNEL_URL MUST take precedence over JWT
//     claims.Issuer so a web-origin issuer never poisons device.json.
//   - When no explicit endpoint is set, split-origin web issuers
//     (https://app.<zone>) normalize to https://api.<zone> matching
//     tunnelclient.ResolveIssuerTunnelURL, while single-origin hosts
//     (https://hugo.localtest.me, loopback) stay intact.
func TestR2_1_LoadExistingLinkCloudURLPrecedenceAndSplitOriginIssuerNormalization(t *testing.T) {
	ctx := context.Background()

	makeCredForIssuer := func(t *testing.T, priv ed25519.PrivateKey, deviceID, issuer string) string {
		t.Helper()
		pub := priv.Public().(ed25519.PublicKey)
		pkSum := sha256.Sum256(pub)
		hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"JWT"}`))
		payloadMap := map[string]any{
			"iss":       issuer,
			"sub":       "device:" + deviceID,
			"aud":       "hugo-device",
			"acct":      testAccountAcme,
			"pk_sha256": hex.EncodeToString(pkSum[:]),
			"kind":      companion.DeviceKind,
		}
		payloadBytes, err := json.Marshal(payloadMap)
		if err != nil {
			t.Fatalf("marshal jwt payload: %v", err)
		}
		pld := base64.RawURLEncoding.EncodeToString(payloadBytes)
		sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
		return hdr + "." + pld + "." + sig
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	t.Run("explicit_cfg_and_env_override_claims_issuer_and_persist_clean_device_json", func(t *testing.T) {
		cred := makeCredForIssuer(t, priv, "dev-r2-prec", "https://app.hugo.example")

		cases := []struct {
			name     string
			cfgCloud string
			cfgTun   string
			env      map[string]string
			want     string
		}{
			{
				name:     "cfg_cloud_url",
				cfgCloud: "https://api.cfg.example",
				env:      map[string]string{companion.EnvCloudURL: "https://api.env.example"},
				want:     "https://api.cfg.example",
			},
			{
				name: "env_cloud_url",
				env:  map[string]string{companion.EnvCloudURL: "https://api.env-cloud.example"},
				want: "https://api.env-cloud.example",
			},
			{
				name: "env_api_url",
				env:  map[string]string{companion.EnvAPIURL: "https://api.env-api.example"},
				want: "https://api.env-api.example",
			},
			{
				name: "env_api_base_url",
				env:  map[string]string{companion.EnvAPIBaseURL: "https://api.env-base.example"},
				want: "https://api.env-base.example",
			},
			{
				name: "env_tunnel_url",
				env:  map[string]string{companion.EnvTunnelURL: "wss://api.env-tun.example/api/v1/tunnel"},
				want: "https://api.env-tun.example",
			},
			{
				name:   "cfg_tunnel_url",
				cfgTun: "wss://api.cfg-tun.example/hugo/api/v1/tunnel",
				want:   "https://api.cfg-tun.example/hugo",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), tc.name)
				secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
				_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM)
				_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, cred)

				linker, err := companion.NewLinker(companion.LinkConfig{
					DataDir:   dir,
					Secrets:   secrets,
					CloudURL:  tc.cfgCloud,
					TunnelURL: tc.cfgTun,
					Getenv:    func(k string) string { return tc.env[k] },
				})
				if err != nil {
					t.Fatalf("NewLinker: %v", err)
				}
				res, err := linker.LinkIfNeeded(ctx)
				if err != nil {
					t.Fatalf("LinkIfNeeded: %v", err)
				}
				if !res.AlreadyLinked || res.CloudURL != tc.want {
					t.Fatalf("CloudURL = %q (alreadyLinked=%v), want %q", res.CloudURL, res.AlreadyLinked, tc.want)
				}

				rawFile, err := os.ReadFile(filepath.Join(dir, tunnelclient.DeviceConfigFile))
				if err != nil {
					t.Fatalf("expected backfilled device.json: %v", err)
				}
				var persisted struct {
					CloudURL string `json:"cloud_url"`
				}
				if err := json.Unmarshal(rawFile, &persisted); err != nil {
					t.Fatalf("decode backfilled device.json: %v", err)
				}
				if persisted.CloudURL != tc.want {
					t.Fatalf("persisted device.json cloud_url = %q, want %q", persisted.CloudURL, tc.want)
				}
			})
		}
	})

	t.Run("issuer_fallback_normalizes_split_origin_and_preserves_single_origin", func(t *testing.T) {
		cases := []struct {
			name   string
			issuer string
			want   string
		}{
			{
				name:   "split_origin_app_to_api",
				issuer: "https://app.hugo.example",
				want:   "https://api.hugo.example",
			},
			{
				name:   "split_origin_with_subpath",
				issuer: "https://app.dev.hugo.example.com/hugo",
				want:   "https://api.dev.hugo.example.com/hugo",
			},
			{
				name:   "single_origin_localtest_me_intact",
				issuer: "https://hugo.localtest.me",
				want:   "https://hugo.localtest.me",
			},
			{
				name:   "loopback_intact",
				issuer: "https://127.0.0.1:8443",
				want:   "https://127.0.0.1:8443",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), tc.name)
				secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
				_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM)
				_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, makeCredForIssuer(t, priv, "dev-r2-iss", tc.issuer))

				linker, err := companion.NewLinker(companion.LinkConfig{
					DataDir: dir,
					Secrets: secrets,
					Getenv:  func(string) string { return "" },
				})
				if err != nil {
					t.Fatalf("NewLinker: %v", err)
				}
				res, err := linker.LinkIfNeeded(ctx)
				if err != nil {
					t.Fatalf("LinkIfNeeded: %v", err)
				}
				if !res.AlreadyLinked || res.CloudURL != tc.want {
					t.Fatalf("issuer %q -> CloudURL = %q, want %q", tc.issuer, res.CloudURL, tc.want)
				}
				rawFile, err := os.ReadFile(filepath.Join(dir, tunnelclient.DeviceConfigFile))
				if err != nil {
					t.Fatalf("read backfilled device.json: %v", err)
				}
				var persisted struct {
					CloudURL string `json:"cloud_url"`
				}
				if err := json.Unmarshal(rawFile, &persisted); err != nil {
					t.Fatalf("unmarshal device.json: %v", err)
				}
				if persisted.CloudURL != tc.want {
					t.Fatalf("persisted cloud_url = %q, want %q", persisted.CloudURL, tc.want)
				}
			})
		}
	})

	t.Run("existing_device_json_empty_cloud_url_honors_explicit_env_over_issuer", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "existing-empty-cloud")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, tunnelclient.DeviceConfigFile), []byte(`{"device_id":"dev-r2-empty","account_id":"acme","kind":"companion"}`), 0o600); err != nil {
			t.Fatalf("write device.json: %v", err)
		}
		secrets := app.NewKeychainStore(dir, app.WithKeychainBackend(nil))
		_ = secrets.Put(ctx, tunnelclient.DevicePrivateKeySecretRef, privPEM)
		_ = secrets.Put(ctx, tunnelclient.DeviceCredentialSecretRef, makeCredForIssuer(t, priv, "dev-r2-empty", "https://app.hugo.example"))

		linker, err := companion.NewLinker(companion.LinkConfig{
			DataDir: dir,
			Secrets: secrets,
			Getenv: func(k string) string {
				if k == companion.EnvCloudURL {
					return "https://api.override.example"
				}
				return ""
			},
		})
		if err != nil {
			t.Fatalf("NewLinker: %v", err)
		}
		res, err := linker.LinkIfNeeded(ctx)
		if err != nil {
			t.Fatalf("LinkIfNeeded: %v", err)
		}
		if res.CloudURL != "https://api.override.example" {
			t.Fatalf("CloudURL = %q, want https://api.override.example", res.CloudURL)
		}
	})
}

type observingEventSink struct {
	inner    loop.EventSink
	onAppend func(ctx context.Context, req eventlog.AppendRequest)
}

func (o *observingEventSink) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	if o.onAppend != nil {
		o.onAppend(ctx, req)
	}
	return o.inner.Append(ctx, req)
}

// TestR2_2_SynchronousPreSSEPersistenceMatchingMessageIDsRunningStatusAndUsage
// verifies Bugbot Round 2 Finding #2 (MEDIUM):
//   - run.started transitions SQLite Runs.Status to "running" BEFORE publishing;
//   - Every assistant message.created (both intermediate tool-call turns and
//     final answer turns) is persisted in SQLite using the EXACT ev.ID BEFORE
//     publishing (zero mismatched/duplicate ULIDs);
//   - Terminal run.finished commits Status="done", EndedAt, and UsageJSON BEFORE
//     publishing, so an SSE consumer calling GetRun / ListMessages immediately
//     on the terminal frame observes complete, consistent SQLite state.
func TestR2_2_SynchronousPreSSEPersistenceMatchingMessageIDsRunningStatusAndUsage(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC))

	dir := filepath.Join(t.TempDir(), "r2-2")
	store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}

	const convID = "conv-r2-2"
	var (
		obsMu             sync.Mutex
		sawRunningOnStart bool
		seenAssistantIDs  []string
		terminalRunSnap   app.RunRecord
		terminalMsgsSnap  []app.MessageRecord
		terminalObserved  bool
		obsErrs           []string
	)
	doneNotified := make(chan struct{}, 1)

	spySink := &observingEventSink{
		inner: evLog,
		onAppend: func(evCtx context.Context, req eventlog.AppendRequest) {
			obsMu.Lock()
			defer obsMu.Unlock()
			switch ev := req.Event.(type) {
			case gen.RunStartedEvent:
				rec, gErr := store.Repos().Runs.Get(evCtx, ev.RunID)
				if gErr != nil {
					obsErrs = append(obsErrs, fmt.Sprintf("run.started GetRun: %v", gErr))
					return
				}
				if rec.Status == string(loop.StatusRunning) {
					sawRunningOnStart = true
				} else {
					obsErrs = append(obsErrs, fmt.Sprintf("run.started status=%q, want running", rec.Status))
				}
			case gen.MessageCreatedEvent:
				if ev.Role != string(ports.RoleAssistant) {
					return
				}
				rec, gErr := store.Repos().Messages.Get(evCtx, ev.ID)
				if gErr != nil {
					obsErrs = append(obsErrs, fmt.Sprintf("message.created Get(%s): %v", ev.ID, gErr))
					return
				}
				if rec.ID != ev.ID {
					obsErrs = append(obsErrs, fmt.Sprintf("message ID mismatch: stored=%q event=%q", rec.ID, ev.ID))
				}
				seenAssistantIDs = append(seenAssistantIDs, ev.ID)
			case gen.RunFinishedEvent:
				rec, gErr := store.Repos().Runs.Get(evCtx, ev.RunID)
				if gErr != nil {
					obsErrs = append(obsErrs, fmt.Sprintf("run.finished GetRun: %v", gErr))
					return
				}
				page, lErr := store.Repos().Messages.List(evCtx, ports.ListOpts{
					Limit:  50,
					Filter: map[string]string{"conversation_id": convID},
				})
				if lErr != nil {
					obsErrs = append(obsErrs, fmt.Sprintf("run.finished ListMessages: %v", lErr))
					return
				}
				terminalRunSnap = rec
				terminalMsgsSnap = append([]app.MessageRecord(nil), page.Items...)
				terminalObserved = true
				select {
				case doneNotified <- struct{}{}:
				default:
				}
			}
		},
	}

	drv := &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				return &ports.Message{
					Role:  ports.RoleAssistant,
					Model: req.Model,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "tc-r2-1",
							Name:      "box__ping",
							Arguments: json.RawMessage(`{}`),
						}),
					},
					Usage: ports.TokenUsage{InputTokens: 40, OutputTokens: 15, TotalTokens: 55},
				}, nil
			},
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Pong received and verified.")},
					Usage:  ports.TokenUsage{InputTokens: 60, OutputTokens: 25, TotalTokens: 85},
				}, nil
			},
		},
	}
	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:  "dev-r2-2",
		AccountID: testAccountAcme,
		DataDir:   filepath.Join(dir, "memory"),
		Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
			return companion.BotSnapshot{
				Bot: app.BotRecord{
					ID:           req.BotID,
					AccountID:    req.AccountID,
					Name:         "Atlas",
					Instructions: "Run ping tool then reply.",
					ApprovalMode: "full",
					MemoryOn:     true,
					ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
					Version:      1,
				},
				Conversations: []app.ConversationRecord{{
					ID:        convID,
					AccountID: req.AccountID,
					BotID:     req.BotID,
					Kind:      "direct",
					Title:     "Sync check",
				}},
			}, nil
		}),
		Store:     store,
		Events:    evLog,
		EventSink: spySink,
		Registry:  engReg,
		Clock:     clk,
		BaseTools: func(_ context.Context, _ string, r *loop.ToolRegistry) error {
			return r.Register("box__ping", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
				return loop.ToolResult{Content: "pong"}, nil
			}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithActionKind(ports.ActionKindRead))
		},
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	defer func() { _ = act.Close(ctx) }()

	p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r2-2", Fence: 3})
	if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
		t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
	}

	convRec, err := store.Repos().Conversations.Get(ctx, convID)
	if err != nil {
		t.Fatalf("Conversations.Get: %v", err)
	}
	runID, userMsgID, err := act.EnqueueConversationMessage(ctx, testAccountAcme, convRec, []gen.EventMessageBlock{{Kind: "text", Text: "Ping"}}, "user", "")
	if err != nil {
		t.Fatalf("EnqueueConversationMessage: %v", err)
	}

	select {
	case <-doneNotified:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RunFinishedEvent")
	}

	// Drain background goroutine so we also assert post-Wait fallback does NOT
	// insert any extra/mismatched assistant message row.
	if err := act.Close(ctx); err != nil {
		t.Fatalf("act.Close: %v", err)
	}

	obsMu.Lock()
	defer obsMu.Unlock()
	if len(obsErrs) > 0 {
		t.Fatalf("pre-publish persistence violations: %v", obsErrs)
	}
	if !sawRunningOnStart {
		t.Fatal("expected SQLite Runs.Status == running BEFORE RunStartedEvent was published")
	}
	if !terminalObserved {
		t.Fatal("expected RunFinishedEvent to be observed")
	}
	if terminalRunSnap.Status != string(loop.StatusDone) {
		t.Fatalf("on RunFinishedEvent, SQLite Status = %q, want done", terminalRunSnap.Status)
	}
	if terminalRunSnap.EndedAt == nil {
		t.Fatal("on RunFinishedEvent, SQLite EndedAt was nil")
	}
	var usage ports.TokenUsage
	if err := json.Unmarshal([]byte(terminalRunSnap.UsageJSON), &usage); err != nil {
		t.Fatalf("on RunFinishedEvent, SQLite UsageJSON = %q failed decode: %v", terminalRunSnap.UsageJSON, err)
	}
	if usage.InputTokens != 100 || usage.OutputTokens != 40 || usage.TotalTokens != 140 {
		t.Fatalf("SQLite Usage = %+v, want in=100 out=40 total=140", usage)
	}
	if len(seenAssistantIDs) != 2 {
		t.Fatalf("expected 2 assistant MessageCreatedEvents (tool-call + final), got %v", seenAssistantIDs)
	}
	if seenAssistantIDs[0] != runID+"-msg-1" || seenAssistantIDs[1] != runID+"-msg-2" {
		t.Fatalf("unexpected assistant message IDs: %v", seenAssistantIDs)
	}

	// Verify final SQLite message list (both at terminal SSE instant and after Close)
	// has EXACTLY 1 user message + 2 assistant messages with matching IDs and ZERO duplicates.
	finalPage, err := store.Repos().Messages.List(ctx, ports.ListOpts{
		Limit:  50,
		Filter: map[string]string{"conversation_id": convID},
	})
	if err != nil {
		t.Fatalf("final Messages.List: %v", err)
	}
	for label, snap := range map[string][]app.MessageRecord{
		"at_terminal_sse": terminalMsgsSnap,
		"after_close":     finalPage.Items,
	} {
		if len(snap) != 3 {
			t.Fatalf("%s: expected 3 messages (1 user + 2 assistant), got %d: %+v", label, len(snap), snap)
		}
		gotIDs := map[string]string{}
		for _, m := range snap {
			gotIDs[m.ID] = m.Role
		}
		if gotIDs[userMsgID] != "user" || gotIDs[runID+"-msg-1"] != "assistant" || gotIDs[runID+"-msg-2"] != "assistant" {
			t.Fatalf("%s: message IDs mismatch (duplicate/re-generated ULID?): %v", label, gotIDs)
		}
	}
}

// TestR2_3_SlowUnwindingCancelTrackedRunEmitsRunCancelledOnceWithoutClobber
// verifies Bugbot Round 2 Finding #3 (MEDIUM): when CancelTrackedRun times out
// waiting for a slow-unwinding run and marks the run cancelled + emits
// RunCancelledEvent once, the eventual runner unwind (whether returning a late
// assistant message + RunFinishedEvent OR a late RunCancelledEvent) MUST NOT
// emit a second terminal event, MUST NOT clobber SQLite Runs.Status, and MUST
// NOT persist post-cancel late assistant messages.
func TestR2_3_SlowUnwindingCancelTrackedRunEmitsRunCancelledOnceWithoutClobber(t *testing.T) {
	cases := []struct {
		name              string
		driverReturnsDone bool // true: ignores ctx and returns final msg -> Runner tries RunFinishedEvent; false: returns ctx.Err() -> Runner tries RunCancelledEvent
	}{
		{name: "slow_driver_returns_late_done_after_cancel_timeout", driverReturnsDone: true},
		{name: "slow_driver_returns_late_cancel_after_cancel_timeout", driverReturnsDone: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ports.WithAccount(context.Background(), testAccountAcme)
			clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 20, 30, 0, 0, time.UTC))

			dir := filepath.Join(t.TempDir(), tc.name)
			store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
			if err != nil {
				t.Fatalf("OpenSQLiteStore: %v", err)
			}
			defer func() { _ = store.Close() }()

			evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{
				Clock: clk,
			})
			if err != nil {
				t.Fatalf("eventlog.New: %v", err)
			}

			const convID = "conv-r2-3"
			inFlight := make(chan struct{})
			releaseDriver := make(chan struct{})

			drv := &scriptedDriver{
				steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
					func(stepCtx context.Context, req ports.TurnRequest) (*ports.Message, error) {
						close(inFlight)
						// Intentionally block past CancelWaitTimeout even after stepCtx cancels.
						<-releaseDriver
						if tc.driverReturnsDone {
							return &ports.Message{
								Role:   ports.RoleAssistant,
								Model:  req.Model,
								Blocks: []ports.ContentBlock{ports.TextBlock("Late response after cancel")},
								Usage:  ports.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
							}, nil
						}
						if stepCtx.Err() != nil {
							return nil, stepCtx.Err()
						}
						return nil, context.Canceled
					},
				},
			}
			engReg := engregistry.New(engregistry.WithClock(clk))
			if err := engReg.RegisterDriver("scripted", drv); err != nil {
				t.Fatalf("RegisterDriver: %v", err)
			}

			act, err := companion.NewActivator(companion.ActivatorConfig{
				DeviceID:          "dev-r2-3",
				AccountID:         testAccountAcme,
				DataDir:           filepath.Join(dir, "memory"),
				CancelWaitTimeout: 40 * time.Millisecond,
				Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
					return companion.BotSnapshot{
						Bot: app.BotRecord{
							ID:           req.BotID,
							AccountID:    req.AccountID,
							Name:         "Atlas",
							ApprovalMode: "full",
							MemoryOn:     true,
							ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
							Version:      1,
						},
						Conversations: []app.ConversationRecord{{
							ID:        convID,
							AccountID: req.AccountID,
							BotID:     req.BotID,
							Kind:      "direct",
							Title:     "Cancel race",
						}},
					}, nil
				}),
				Store:    store,
				Events:   evLog,
				Registry: engReg,
				Clock:    clk,
			})
			if err != nil {
				t.Fatalf("NewActivator: %v", err)
			}
			defer func() { _ = act.Close(ctx) }()

			p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r2-3", Fence: 4})
			if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
				t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
			}

			convRec, err := store.Repos().Conversations.Get(ctx, convID)
			if err != nil {
				t.Fatalf("Conversations.Get: %v", err)
			}
			runID, _, err := act.EnqueueConversationMessage(ctx, testAccountAcme, convRec, []gen.EventMessageBlock{{Kind: "text", Text: "Start slow work"}}, "user", "")
			if err != nil {
				t.Fatalf("EnqueueConversationMessage: %v", err)
			}

			select {
			case <-inFlight:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for driver to enter execution")
			}

			// Cancel while driver is blocked; CancelWaitTimeout (40ms) forces once-only cancellation.
			cancelledRec, err := act.CancelTrackedRun(ctx, testAccountAcme, runID, "owner@acme.test", "user_abort")
			if err != nil {
				t.Fatalf("CancelTrackedRun: %v", err)
			}
			if cancelledRec.Status != string(loop.StatusCancelled) || cancelledRec.EndedAt == nil {
				t.Fatalf("unexpected cancelled RunRecord: %+v", cancelledRec)
			}

			// Now unblock the slow driver so loop.Runner.Execute finishes unwinding.
			close(releaseDriver)

			// Drain all background goroutines via Close.
			if err := act.Close(ctx); err != nil {
				t.Fatalf("act.Close: %v", err)
			}

			// 1. SQLite status MUST stay "cancelled" (never clobbered to done/failed).
			finalRec, err := store.Repos().Runs.Get(ctx, runID)
			if err != nil {
				t.Fatalf("Runs.Get after unwind: %v", err)
			}
			if finalRec.Status != string(loop.StatusCancelled) {
				t.Fatalf("SQLite Runs.Status clobbered to %q after unwind, want cancelled", finalRec.Status)
			}

			// 2. Event log MUST contain EXACTLY 1 run.cancelled, 0 run.finished/run.failed,
			// and 0 late post-cancel assistant messages.
			evs, err := evLog.ListAfter(ctx, eventlog.ListFilter{BotID: testBotAtlas, SinceSeq: 0, Limit: 100})
			if err != nil {
				t.Fatalf("evLog.ListAfter: %v", err)
			}
			var cancelledCount, finishedCount, failedCount, lateAsstMsgCount int
			for _, ev := range evs {
				if ev.RunID != runID {
					continue
				}
				switch ev.Type {
				case "run.cancelled":
					cancelledCount++
				case "run.finished":
					finishedCount++
				case "run.failed":
					failedCount++
				case "message.created":
					if bytes.Contains(ev.Data, []byte(`"role":"assistant"`)) {
						lateAsstMsgCount++
					}
				}
			}
			if cancelledCount != 1 {
				t.Fatalf("run.cancelled event count = %d, want exactly 1", cancelledCount)
			}
			if finishedCount != 0 || failedCount != 0 {
				t.Fatalf("unexpected non-cancel terminal events: finished=%d failed=%d", finishedCount, failedCount)
			}
			if lateAsstMsgCount != 0 {
				t.Fatalf("expected 0 post-cancel assistant message.created events, got %d", lateAsstMsgCount)
			}

			// 3. SQLite Messages MUST NOT contain the post-cancel late assistant reply.
			msgs, err := store.Repos().Messages.List(ctx, ports.ListOpts{
				Limit:  20,
				Filter: map[string]string{"conversation_id": convID},
			})
			if err != nil {
				t.Fatalf("Messages.List: %v", err)
			}
			for _, m := range msgs.Items {
				if m.Role == "assistant" && strings.Contains(m.BlocksJSON, "Late response after cancel") {
					t.Fatalf("late post-cancel assistant message leaked into SQLite: %+v", m)
				}
			}

			// 4. Repeat CancelTrackedRun is idempotent (still 1 run.cancelled event).
			repeatRec, err := act.CancelTrackedRun(ctx, testAccountAcme, runID, "owner@acme.test", "user_abort")
			if err != nil || repeatRec.Status != string(loop.StatusCancelled) {
				t.Fatalf("idempotent repeat CancelTrackedRun: rec=%+v err=%v", repeatRec, err)
			}
			evsAfter, _ := evLog.ListAfter(ctx, eventlog.ListFilter{BotID: testBotAtlas, SinceSeq: 0, Limit: 100})
			var cancelledAfter int
			for _, ev := range evsAfter {
				if ev.RunID == runID && ev.Type == "run.cancelled" {
					cancelledAfter++
				}
			}
			if cancelledAfter != 1 {
				t.Fatalf("repeat cancel emitted duplicate event: count=%d", cancelledAfter)
			}
		})
	}
}

// TestR3_1_RunMessageCallerContextExpiryDoesNotSuppressDetachedRun verifies
// Bugbot Round 3 Finding #1 (MEDIUM): entry.queue.Enqueue detaches execution
// via context.WithoutCancel, so when RunMessage's caller context expires during
// wait, RunMessage MUST NOT claim a.finalized or suppress the still-executing
// run's assistant messages and terminal event in SQLite / eventlog; and the
// caller can still explicitly cancel the detached run via CancelTrackedRun.
func TestR3_1_RunMessageCallerContextExpiryDoesNotSuppressDetachedRun(t *testing.T) {
	t.Run("detached_run_persists_assistant_message_and_terminal_event_after_caller_expiry", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 0, 0, 0, time.UTC))

		dir := filepath.Join(t.TempDir(), "detached-complete")
		store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
		if err != nil {
			t.Fatalf("OpenSQLiteStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{Clock: clk})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}

		const convID = "conv-r3-1-complete"
		inFlight := make(chan struct{})
		releaseDriver := make(chan struct{})

		drv := &scriptedDriver{
			steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
				func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
					close(inFlight)
					<-releaseDriver
					return &ports.Message{
						Role:   ports.RoleAssistant,
						Model:  req.Model,
						Blocks: []ports.ContentBlock{ports.TextBlock("Detached reply survived caller timeout")},
						Usage:  ports.TokenUsage{InputTokens: 31, OutputTokens: 19, TotalTokens: 50},
					}, nil
				},
			},
		}
		engReg := engregistry.New(engregistry.WithClock(clk))
		if err := engReg.RegisterDriver("scripted", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		act, err := companion.NewActivator(companion.ActivatorConfig{
			DeviceID:  "dev-r3-1",
			AccountID: testAccountAcme,
			DataDir:   filepath.Join(dir, "memory"),
			Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
				return companion.BotSnapshot{
					Bot: app.BotRecord{
						ID:           req.BotID,
						AccountID:    req.AccountID,
						Name:         "Atlas",
						ApprovalMode: "full",
						MemoryOn:     true,
						ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
						Version:      1,
					},
					Conversations: []app.ConversationRecord{{
						ID:        convID,
						AccountID: req.AccountID,
						BotID:     req.BotID,
						Kind:      "direct",
						Title:     "Caller timeout",
					}},
				}, nil
			}),
			Store:    store,
			Events:   evLog,
			Registry: engReg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewActivator: %v", err)
		}
		defer func() { _ = act.Close(ctx) }()

		p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r3-1", Fence: 2})
		if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
			t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
		}

		callerCtx, callerCancel := context.WithCancel(ctx)
		type runOutcome struct {
			res companion.MessageResult
			err error
		}
		outCh := make(chan runOutcome, 1)
		go func() {
			res, rErr := act.RunMessage(callerCtx, companion.MessageRequest{
				AccountID:      testAccountAcme,
				BotID:          testBotAtlas,
				ConversationID: convID,
				Text:           "Run past caller wait",
			})
			outCh <- runOutcome{res: res, err: rErr}
		}()

		select {
		case <-inFlight:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for driver to enter execution")
		}

		// Cancel caller context while detached run is still executing.
		callerCancel()

		var outcome runOutcome
		select {
		case outcome = <-outCh:
		case <-time.After(3 * time.Second):
			t.Fatal("RunMessage did not return promptly after caller context cancellation")
		}
		if !errors.Is(outcome.err, context.Canceled) {
			t.Fatalf("RunMessage err = %v, want context.Canceled", outcome.err)
		}
		runID := outcome.res.RunID
		if runID == "" {
			t.Fatal("RunMessage returned empty RunID on wait cancellation")
		}

		// Unblock the detached run and wait for it to finish cleanly.
		close(releaseDriver)
		deadline := time.Now().Add(3 * time.Second)
		for act.HasActiveRun(runID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if act.HasActiveRun(runID) {
			t.Fatalf("detached run %q remained active after driver unblocked", runID)
		}

		// SQLite Runs row MUST reflect the detached run's real terminal done state + UsageJSON.
		runRec, err := store.Repos().Runs.Get(ctx, runID)
		if err != nil {
			t.Fatalf("Runs.Get: %v", err)
		}
		if runRec.Status != string(loop.StatusDone) {
			t.Fatalf("Runs.Status = %q, want %q", runRec.Status, loop.StatusDone)
		}
		if runRec.EndedAt == nil {
			t.Fatal("expected non-nil EndedAt on completed detached run")
		}
		var usage ports.TokenUsage
		if err := json.Unmarshal([]byte(runRec.UsageJSON), &usage); err != nil {
			t.Fatalf("unmarshal UsageJSON %q: %v", runRec.UsageJSON, err)
		}
		if usage.InputTokens != 31 || usage.OutputTokens != 19 {
			t.Fatalf("persisted UsageJSON = %+v, want input=31 output=19", usage)
		}

		// SQLite Messages MUST contain the assistant message with exact event ID.
		msgPage, err := store.Repos().Messages.List(ctx, ports.ListOpts{
			Limit:  20,
			Filter: map[string]string{"conversation_id": convID},
		})
		if err != nil {
			t.Fatalf("Messages.List: %v", err)
		}
		var foundAsst *app.MessageRecord
		for i := range msgPage.Items {
			if msgPage.Items[i].Role == string(ports.RoleAssistant) && msgPage.Items[i].RunID == runID {
				foundAsst = &msgPage.Items[i]
			}
		}
		if foundAsst == nil {
			t.Fatalf("detached assistant message missing from SQLite: %+v", msgPage.Items)
		}
		if foundAsst.ID != runID+"-msg-1" || !strings.Contains(foundAsst.BlocksJSON, "Detached reply survived caller timeout") {
			t.Fatalf("unexpected persisted assistant message: %+v", *foundAsst)
		}

		// Event log MUST contain run.started, assistant message.created, and run.finished (0 run.cancelled).
		evs, err := evLog.ListAfter(ctx, eventlog.ListFilter{BotID: testBotAtlas, Limit: 50})
		if err != nil {
			t.Fatalf("evLog.ListAfter: %v", err)
		}
		var started, asstMsg, finished, cancelled int
		for _, ev := range evs {
			if ev.RunID != runID {
				continue
			}
			switch ev.Type {
			case "run.started":
				started++
			case "message.created":
				if bytes.Contains(ev.Data, []byte(`"role":"assistant"`)) {
					asstMsg++
				}
			case "run.finished":
				finished++
			case "run.cancelled":
				cancelled++
			}
		}
		if started != 1 || asstMsg != 1 || finished != 1 || cancelled != 0 {
			t.Fatalf("unexpected detached run events: started=%d asstMsg=%d finished=%d cancelled=%d", started, asstMsg, finished, cancelled)
		}
	})

	t.Run("explicit_cancel_works_after_caller_expiry", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 5, 0, 0, time.UTC))

		dir := filepath.Join(t.TempDir(), "detached-cancel")
		store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
		if err != nil {
			t.Fatalf("OpenSQLiteStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{Clock: clk})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}

		const convID = "conv-r3-1-cancel"
		inFlight := make(chan struct{})
		drv := &scriptedDriver{
			steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
				func(stepCtx context.Context, _ ports.TurnRequest) (*ports.Message, error) {
					close(inFlight)
					<-stepCtx.Done()
					return nil, stepCtx.Err()
				},
			},
		}
		engReg := engregistry.New(engregistry.WithClock(clk))
		if err := engReg.RegisterDriver("scripted", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		act, err := companion.NewActivator(companion.ActivatorConfig{
			DeviceID:  "dev-r3-1c",
			AccountID: testAccountAcme,
			DataDir:   filepath.Join(dir, "memory"),
			Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
				return companion.BotSnapshot{
					Bot: app.BotRecord{
						ID:           req.BotID,
						AccountID:    req.AccountID,
						Name:         "Atlas",
						ApprovalMode: "full",
						MemoryOn:     true,
						ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
						Version:      1,
					},
					Conversations: []app.ConversationRecord{{
						ID:        convID,
						AccountID: req.AccountID,
						BotID:     req.BotID,
						Kind:      "direct",
						Title:     "Caller timeout then cancel",
					}},
				}, nil
			}),
			Store:    store,
			Events:   evLog,
			Registry: engReg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewActivator: %v", err)
		}
		defer func() { _ = act.Close(ctx) }()

		p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r3-1c", Fence: 2})
		if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
			t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
		}

		callerCtx, callerCancel := context.WithCancel(ctx)
		outCh := make(chan companion.MessageResult, 1)
		go func() {
			res, _ := act.RunMessage(callerCtx, companion.MessageRequest{
				AccountID:      testAccountAcme,
				BotID:          testBotAtlas,
				ConversationID: convID,
				Text:           "Wait then cancel",
			})
			outCh <- res
		}()

		select {
		case <-inFlight:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for driver")
		}
		callerCancel()
		msgRes := <-outCh
		if msgRes.RunID == "" {
			t.Fatal("expected non-empty RunID")
		}

		rec, err := act.CancelTrackedRun(ctx, testAccountAcme, msgRes.RunID, "owner@acme.test", "user_abort")
		if err != nil {
			t.Fatalf("CancelTrackedRun: %v", err)
		}
		if rec.Status != string(loop.StatusCancelled) {
			t.Fatalf("CancelTrackedRun status = %q, want cancelled", rec.Status)
		}
		if err := act.Close(ctx); err != nil {
			t.Fatalf("act.Close: %v", err)
		}

		evs, err := evLog.ListAfter(ctx, eventlog.ListFilter{BotID: testBotAtlas, Limit: 50})
		if err != nil {
			t.Fatalf("evLog.ListAfter: %v", err)
		}
		var cancelled int
		for _, ev := range evs {
			if ev.RunID == msgRes.RunID && ev.Type == "run.cancelled" {
				cancelled++
			}
		}
		if cancelled != 1 {
			t.Fatalf("run.cancelled count = %d, want 1", cancelled)
		}
	})
}

// TestR3_2_PostCancelToolAndRunScopedEventsSuppressedAfterTerminalClaim
// verifies Bugbot Round 3 Finding #2 (MEDIUM): when CancelTrackedRun times out
// waiting for a slow-unwinding tool call and commits RunCancelledEvent, the
// unwinding loop.Runner.handleToolCall's post-cancel ToolFinishedEvent (and any
// other late run-scoped event) MUST be suppressed so ZERO events appear after
// run.cancelled in eventlog.
func TestR3_2_PostCancelToolAndRunScopedEventsSuppressedAfterTerminalClaim(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 15, 0, 0, time.UTC))

	dir := filepath.Join(t.TempDir(), "post-cancel-tool")
	store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{Clock: clk})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}

	const convID = "conv-r3-2"
	toolEntered := make(chan struct{})
	releaseTool := make(chan struct{})

	drv := &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				return &ports.Message{
					Role:  ports.RoleAssistant,
					Model: req.Model,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "tc-slow-1",
							Name:      "box__slow_job",
							Arguments: json.RawMessage(`{}`),
						}),
					},
					Usage: ports.TokenUsage{InputTokens: 20, OutputTokens: 10, TotalTokens: 30},
				}, nil
			},
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("Should never be emitted")},
				}, nil
			},
		},
	}
	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:          "dev-r3-2",
		AccountID:         testAccountAcme,
		DataDir:           filepath.Join(dir, "memory"),
		CancelWaitTimeout: 40 * time.Millisecond,
		Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
			return companion.BotSnapshot{
				Bot: app.BotRecord{
					ID:           req.BotID,
					AccountID:    req.AccountID,
					Name:         "Atlas",
					ApprovalMode: "full",
					MemoryOn:     true,
					ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
					Version:      1,
				},
				Conversations: []app.ConversationRecord{{
					ID:        convID,
					AccountID: req.AccountID,
					BotID:     req.BotID,
					Kind:      "direct",
					Title:     "Slow tool cancel",
				}},
			}, nil
		}),
		BaseTools: func(_ context.Context, _ string, reg *loop.ToolRegistry) error {
			return reg.Register("box__slow_job", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
				close(toolEntered)
				// Ignore ctx.Done() to force CancelTrackedRun timeout before handleToolCall emits ToolFinishedEvent.
				<-releaseTool
				return loop.ToolResult{Content: "late tool output", Summary: "slow job done"}, nil
			}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithActionKind(ports.ActionKindRead))
		},
		Store:    store,
		Events:   evLog,
		Registry: engReg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	defer func() { _ = act.Close(ctx) }()

	p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r3-2", Fence: 6})
	if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
		t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
	}

	convRec, err := store.Repos().Conversations.Get(ctx, convID)
	if err != nil {
		t.Fatalf("Conversations.Get: %v", err)
	}
	runID, _, err := act.EnqueueConversationMessage(ctx, testAccountAcme, convRec, []gen.EventMessageBlock{{Kind: "text", Text: "Run slow tool"}}, "user", "")
	if err != nil {
		t.Fatalf("EnqueueConversationMessage: %v", err)
	}

	select {
	case <-toolEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for slow tool to start")
	}

	cancelledRec, err := act.CancelTrackedRun(ctx, testAccountAcme, runID, "owner@acme.test", "user_abort")
	if err != nil {
		t.Fatalf("CancelTrackedRun: %v", err)
	}
	if cancelledRec.Status != string(loop.StatusCancelled) {
		t.Fatalf("CancelTrackedRun status = %q, want cancelled", cancelledRec.Status)
	}

	// Unblock the slow tool so loop.Runner.handleToolCall attempts its post-cancel
	// ToolFinishedEvent (via context.WithoutCancel) and Execute attempts RunCancelledEvent.
	close(releaseTool)
	if err := act.Close(ctx); err != nil {
		t.Fatalf("act.Close: %v", err)
	}

	evs, err := evLog.ListAfter(ctx, eventlog.ListFilter{BotID: testBotAtlas, Limit: 100})
	if err != nil {
		t.Fatalf("evLog.ListAfter: %v", err)
	}
	var cancelSeq int64
	var cancelCount, toolStartedBefore int
	var postCancelTypes []string
	for _, ev := range evs {
		if ev.RunID != runID {
			continue
		}
		if ev.Type == "run.cancelled" {
			cancelCount++
			if cancelSeq == 0 {
				cancelSeq = ev.Seq
			}
			continue
		}
		if cancelSeq == 0 {
			if ev.Type == "tool.started" {
				toolStartedBefore++
			}
		} else if ev.Seq > cancelSeq {
			postCancelTypes = append(postCancelTypes, fmt.Sprintf("%s@seq=%d", ev.Type, ev.Seq))
		}
	}
	if cancelCount != 1 || cancelSeq == 0 {
		t.Fatalf("expected exactly 1 run.cancelled event, got count=%d seq=%d", cancelCount, cancelSeq)
	}
	if toolStartedBefore != 1 {
		t.Fatalf("expected 1 tool.started before run.cancelled, got %d", toolStartedBefore)
	}
	if len(postCancelTypes) != 0 {
		t.Fatalf("post-cancel run-scoped events leaked after run.cancelled@%d: %v", cancelSeq, postCancelTypes)
	}

	finalRec, err := store.Repos().Runs.Get(ctx, runID)
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if finalRec.Status != string(loop.StatusCancelled) {
		t.Fatalf("SQLite Runs.Status = %q, want cancelled", finalRec.Status)
	}
}

type failingAssistantMsgSink struct {
	inner loop.EventSink
	err   error
}

func (f *failingAssistantMsgSink) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	if ev, ok := req.Event.(gen.MessageCreatedEvent); ok && strings.EqualFold(ev.Role, string(ports.RoleAssistant)) {
		return gen.EventEnvelope{}, f.err
	}
	if ev, ok := req.Event.(*gen.MessageCreatedEvent); ok && ev != nil && strings.EqualFold(ev.Role, string(ports.RoleAssistant)) {
		return gen.EventEnvelope{}, f.err
	}
	return f.inner.Append(ctx, req)
}

// TestR3_3_RejectedAssistantMessageRolledBackFromSQLite verifies Bugbot Round 3
// Finding #3 (MEDIUM): when s.inner.Append rejects an assistant MessageCreatedEvent
// (due to a stale lease fence or sink failure), companionPersistingEventSink
// rolls back / deletes the uncommitted SQLite message row so rejected assistant
// messages never leak into ListMessages or future conversation history.
func TestR3_3_RejectedAssistantMessageRolledBackFromSQLite(t *testing.T) {
	t.Run("stale_fence_rolls_back_assistant_message_and_excludes_from_history", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 30, 0, 0, time.UTC))

		dir := filepath.Join(t.TempDir(), "stale-fence-rollback")
		store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
		if err != nil {
			t.Fatalf("OpenSQLiteStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{Clock: clk})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}

		const convID = "conv-r3-3-fence"
		var observedSecondHistory []ports.Message
		var staleFenceTriggeredOnMsg atomic.Bool

		// Advance the eventlog fence right as assistant MessageCreatedEvent reaches
		// evLog.Append (AFTER companionPersistingEventSink mirrored it into SQLite),
		// proving both pre-publish mirroring AND post-ErrStaleFence rollback!
		fenceFlipSink := &observingEventSink{
			inner: evLog,
			onAppend: func(evCtx context.Context, req eventlog.AppendRequest) {
				if ev, ok := req.Event.(gen.MessageCreatedEvent); ok && strings.EqualFold(ev.Role, string(ports.RoleAssistant)) && req.Fence != nil && *req.Fence == 2 {
					if _, gErr := store.Repos().Messages.Get(evCtx, ev.ID); gErr != nil {
						t.Errorf("expected mirrored assistant message %q before evLog.Append, got %v", ev.ID, gErr)
					}
					if err := evLog.SetFence(evCtx, testBotAtlas, 5); err != nil {
						t.Errorf("SetFence(5) before message.created append: %v", err)
					}
					staleFenceTriggeredOnMsg.Store(true)
				}
			},
		}

		drv := &scriptedDriver{
			steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
				func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
					return &ports.Message{
						Role:   ports.RoleAssistant,
						Model:  req.Model,
						Blocks: []ports.ContentBlock{ports.TextBlock("Fenced ghost reply that must NOT survive")},
						Usage:  ports.TokenUsage{InputTokens: 12, OutputTokens: 8, TotalTokens: 20},
					}, nil
				},
				func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
					observedSecondHistory = append([]ports.Message(nil), req.Messages...)
					return &ports.Message{
						Role:   ports.RoleAssistant,
						Model:  req.Model,
						Blocks: []ports.ContentBlock{ports.TextBlock("Clean reply on new fence")},
						Usage:  ports.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
					}, nil
				},
			},
		}
		engReg := engregistry.New(engregistry.WithClock(clk))
		if err := engReg.RegisterDriver("scripted", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		act, err := companion.NewActivator(companion.ActivatorConfig{
			DeviceID:  "dev-r3-3",
			AccountID: testAccountAcme,
			DataDir:   filepath.Join(dir, "memory"),
			Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
				return companion.BotSnapshot{
					Bot: app.BotRecord{
						ID:           req.BotID,
						AccountID:    req.AccountID,
						Name:         "Atlas",
						ApprovalMode: "full",
						MemoryOn:     true,
						ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
						Version:      1,
					},
					Conversations: []app.ConversationRecord{{
						ID:        convID,
						AccountID: req.AccountID,
						BotID:     req.BotID,
						Kind:      "direct",
						Title:     "Stale fence rollback",
					}},
				}, nil
			}),
			Store:     store,
			Events:    evLog,
			EventSink: fenceFlipSink,
			Registry:  engReg,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewActivator: %v", err)
		}
		defer func() { _ = act.Close(ctx) }()

		p2, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r3-3", Fence: 2})
		if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p2}); err != nil || res.Rejected {
			t.Fatalf("ApplyActivate(fence=2): res=%+v err=%v", res, err)
		}

		convRec, err := store.Repos().Conversations.Get(ctx, convID)
		if err != nil {
			t.Fatalf("Conversations.Get: %v", err)
		}
		runID, _, err := act.EnqueueConversationMessage(ctx, testAccountAcme, convRec, []gen.EventMessageBlock{{Kind: "text", Text: "First turn"}}, "user", "")
		if err != nil {
			t.Fatalf("EnqueueConversationMessage: %v", err)
		}

		deadline := time.Now().Add(3 * time.Second)
		for act.HasActiveRun(runID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if act.HasActiveRun(runID) {
			t.Fatalf("stale-fenced run %q remained active", runID)
		}
		if !staleFenceTriggeredOnMsg.Load() {
			t.Fatal("expected assistant MessageCreatedEvent at fence=2 to actually reach evLog.Append and hit ErrStaleFence")
		}

		// 1. Run MUST be interrupted in SQLite.
		rec, err := store.Repos().Runs.Get(ctx, runID)
		if err != nil {
			t.Fatalf("Runs.Get: %v", err)
		}
		if rec.Status != string(loop.StatusInterrupted) {
			t.Fatalf("Runs.Status = %q, want %q", rec.Status, loop.StatusInterrupted)
		}

		// 2. Rejected assistant message MUST NOT remain in SQLite Messages.
		msgs, err := store.Repos().Messages.List(ctx, ports.ListOpts{
			Limit:  50,
			Filter: map[string]string{"conversation_id": convID},
		})
		if err != nil {
			t.Fatalf("Messages.List: %v", err)
		}
		for _, m := range msgs.Items {
			if m.Role == string(ports.RoleAssistant) {
				t.Fatalf("fenced assistant message leaked into SQLite Messages: %+v", m)
			}
		}

		// 3. Re-activate at fence=5 and run a second turn: history MUST NOT contain the ghost reply.
		p5, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r3-3", Fence: 5})
		if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p5}); err != nil || res.Rejected {
			t.Fatalf("ApplyActivate(fence=5): res=%+v err=%v", res, err)
		}
		res2, err := act.RunMessage(ctx, companion.MessageRequest{
			AccountID:      testAccountAcme,
			BotID:          testBotAtlas,
			ConversationID: convID,
			Text:           "Second turn",
		})
		if err != nil {
			t.Fatalf("second RunMessage: %v", err)
		}
		if res2.Text != "Clean reply on new fence" {
			t.Fatalf("second reply = %q, want clean reply", res2.Text)
		}
		for _, hm := range observedSecondHistory {
			if strings.Contains(hm.Text(), "Fenced ghost reply") {
				t.Fatalf("rejected assistant message leaked into subsequent turn history: %+v", observedSecondHistory)
			}
		}
	})

	t.Run("sink_error_rolls_back_assistant_message", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 21, 35, 0, 0, time.UTC))

		dir := filepath.Join(t.TempDir(), "sink-error-rollback")
		store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
		if err != nil {
			t.Fatalf("OpenSQLiteStore: %v", err)
		}
		defer func() { _ = store.Close() }()

		evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{Clock: clk})
		if err != nil {
			t.Fatalf("eventlog.New: %v", err)
		}

		const convID = "conv-r3-3-err"
		drv := &scriptedDriver{
			steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
				func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
					return &ports.Message{
						Role:   ports.RoleAssistant,
						Model:  req.Model,
						Blocks: []ports.ContentBlock{ports.TextBlock("Uncommitted reply that must roll back")},
					}, nil
				},
			},
		}
		engReg := engregistry.New(engregistry.WithClock(clk))
		if err := engReg.RegisterDriver("scripted", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		act, err := companion.NewActivator(companion.ActivatorConfig{
			DeviceID:  "dev-r3-3e",
			AccountID: testAccountAcme,
			DataDir:   filepath.Join(dir, "memory"),
			Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
				return companion.BotSnapshot{
					Bot: app.BotRecord{
						ID:           req.BotID,
						AccountID:    req.AccountID,
						Name:         "Atlas",
						ApprovalMode: "full",
						MemoryOn:     true,
						ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
						Version:      1,
					},
					Conversations: []app.ConversationRecord{{
						ID:        convID,
						AccountID: req.AccountID,
						BotID:     req.BotID,
						Kind:      "direct",
						Title:     "Sink error rollback",
					}},
				}, nil
			}),
			Store:     store,
			Events:    evLog,
			EventSink: &failingAssistantMsgSink{inner: evLog, err: errors.New("simulated sink write failure")},
			Registry:  engReg,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewActivator: %v", err)
		}
		defer func() { _ = act.Close(ctx) }()

		p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r3-3e", Fence: 1})
		if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
			t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
		}

		res, runErr := act.RunMessage(ctx, companion.MessageRequest{
			AccountID:      testAccountAcme,
			BotID:          testBotAtlas,
			ConversationID: convID,
			Text:           "Trigger sink failure",
		})
		if runErr == nil {
			t.Fatal("expected RunMessage error when assistant message.created append fails")
		}

		rec, err := store.Repos().Runs.Get(ctx, res.RunID)
		if err != nil {
			t.Fatalf("Runs.Get: %v", err)
		}
		if rec.Status != string(loop.StatusFailed) {
			t.Fatalf("Runs.Status = %q, want failed", rec.Status)
		}

		msgs, err := store.Repos().Messages.List(ctx, ports.ListOpts{
			Limit:  20,
			Filter: map[string]string{"conversation_id": convID},
		})
		if err != nil {
			t.Fatalf("Messages.List: %v", err)
		}
		for _, m := range msgs.Items {
			if m.Role == string(ports.RoleAssistant) {
				t.Fatalf("rejected assistant message was not rolled back from SQLite: %+v", m)
			}
		}
	})
}

type blockingAuditRecorder struct {
	onRecord func(ctx context.Context, entry loop.AuditEntry)
}

func (b *blockingAuditRecorder) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if b.onRecord != nil {
		b.onRecord(ctx, entry)
	}
	return "aud-r4-" + entry.CallID, nil
}

// TestR4_1_SuppressedPostTerminalAppendPropagatesCancelledContext verifies
// Bugbot Round 4 Finding #1 (MEDIUM): when CancelTrackedRun times out and
// finalizes a run as cancelled while loop.Runner is unwinding with a cancelled
// run ctx, suppressed non-terminal Append calls (e.g. AuditAppendedEvent,
// ToolStartedEvent, MessageCreatedEvent) MUST return ctx.Err() instead of nil
// so Runner.handleToolCall halts BEFORE r.tools.Dispatch and never executes
// side-effecting tools on an already-cancelled run.
func TestR4_1_SuppressedPostTerminalAppendPropagatesCancelledContext(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 22, 30, 0, 0, time.UTC))

	dir := filepath.Join(t.TempDir(), "r4-1")
	store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "hugod.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{Clock: clk})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}

	const convID = "conv-r4-1"
	auditEntered := make(chan struct{})
	releaseAudit := make(chan struct{})
	var toolDispatched atomic.Int64

	drv := &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				return &ports.Message{
					Role:  ports.RoleAssistant,
					Model: req.Model,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "tc-r4-side-effect",
							Name:      "box__side_effect",
							Arguments: json.RawMessage(`{}`),
						}),
					},
					Usage: ports.TokenUsage{InputTokens: 15, OutputTokens: 8, TotalTokens: 23},
				}, nil
			},
		},
	}
	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:          "dev-r4-1",
		AccountID:         testAccountAcme,
		DataDir:           filepath.Join(dir, "memory"),
		CancelWaitTimeout: 40 * time.Millisecond,
		Audit: &blockingAuditRecorder{
			onRecord: func(_ context.Context, _ loop.AuditEntry) {
				close(auditEntered)
				// Block past CancelWaitTimeout so CancelTrackedRun cancels runCtx AND
				// claims a.finalized[runID]=cancelled before recordAuditAndEmit calls
				// r.appendEventOrFail(ctx, run, AuditAppendedEvent).
				<-releaseAudit
			},
		},
		Puller: companion.CloudStatePullerFunc(func(_ context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
			return companion.BotSnapshot{
				Bot: app.BotRecord{
					ID:           req.BotID,
					AccountID:    req.AccountID,
					Name:         "Atlas",
					ApprovalMode: "full",
					MemoryOn:     true,
					ModelsJSON:   `{"main":{"engine":"scripted","model":"r1a1"}}`,
					Version:      1,
				},
				Conversations: []app.ConversationRecord{{
					ID:        convID,
					AccountID: req.AccountID,
					BotID:     req.BotID,
					Kind:      "direct",
					Title:     "R4 cancel ctx propagation",
				}},
			}, nil
		}),
		BaseTools: func(_ context.Context, _ string, reg *loop.ToolRegistry) error {
			return reg.Register("box__side_effect", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
				toolDispatched.Add(1)
				return loop.ToolResult{Content: "side effect ran!"}, nil
			}, &ports.ToolAnnotations{ReadOnlyHint: false}, loop.WithActionKind(ports.ActionKindExec))
		},
		Store:    store,
		Events:   evLog,
		Registry: engReg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	defer func() { _ = act.Close(ctx) }()

	p, _ := json.Marshal(gen.BotActivateEvent{BotID: testBotAtlas, DeviceID: "dev-r4-1", Fence: 3})
	if res, err := act.ApplyActivate(ctx, ports.Command{AccountID: testAccountAcme, Type: companion.CommandTypeBotActivate, Payload: p}); err != nil || res.Rejected {
		t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
	}

	convRec, err := store.Repos().Conversations.Get(ctx, convID)
	if err != nil {
		t.Fatalf("Conversations.Get: %v", err)
	}
	runID, _, err := act.EnqueueConversationMessage(ctx, testAccountAcme, convRec, []gen.EventMessageBlock{{Kind: "text", Text: "Trigger side effect"}}, "user", "")
	if err != nil {
		t.Fatalf("EnqueueConversationMessage: %v", err)
	}

	select {
	case <-auditEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pre-dispatch audit.Record")
	}

	// CancelTrackedRun cancels runCtx, times out after 40ms, and claims StatusCancelled.
	cancelledRec, err := act.CancelTrackedRun(ctx, testAccountAcme, runID, "owner@acme.test", "user_abort")
	if err != nil {
		t.Fatalf("CancelTrackedRun: %v", err)
	}
	if cancelledRec.Status != string(loop.StatusCancelled) {
		t.Fatalf("CancelTrackedRun status = %q, want cancelled", cancelledRec.Status)
	}

	// Unblock audit.Record: recordAuditAndEmit calls appendEventOrFail(AuditAppendedEvent)
	// with cancelled runCtx -> MUST receive context.Canceled and halt BEFORE r.tools.Dispatch!
	close(releaseAudit)
	if err := act.Close(ctx); err != nil {
		t.Fatalf("act.Close: %v", err)
	}

	if got := toolDispatched.Load(); got != 0 {
		t.Fatalf("side-effecting tool dispatched %d times after run cancellation, want 0", got)
	}

	finalRec, err := store.Repos().Runs.Get(ctx, runID)
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if finalRec.Status != string(loop.StatusCancelled) {
		t.Fatalf("Runs.Status = %q, want cancelled", finalRec.Status)
	}

	evs, err := evLog.ListAfter(ctx, eventlog.ListFilter{BotID: testBotAtlas, Limit: 100})
	if err != nil {
		t.Fatalf("evLog.ListAfter: %v", err)
	}
	var cancelSeq int64
	var cancelCount int
	for _, ev := range evs {
		if ev.RunID != runID {
			continue
		}
		if ev.Type == "run.cancelled" {
			cancelCount++
			if cancelSeq == 0 {
				cancelSeq = ev.Seq
			}
			continue
		}
		if cancelSeq > 0 && ev.Seq > cancelSeq {
			t.Fatalf("unexpected post-cancel event %s@seq=%d after run.cancelled@%d", ev.Type, ev.Seq, cancelSeq)
		}
	}
	if cancelCount != 1 {
		t.Fatalf("run.cancelled count = %d, want 1", cancelCount)
	}
}
