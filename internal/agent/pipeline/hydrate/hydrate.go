// Package hydrate implements Stage 3 (`hydrate`) of the HUGO run pipeline
// (CAP-AGENT-PIPELINE-03, G11).
//
// Every run entrypoint (chat, channel, board, DM, routine) hydrates memory
// (`memstore.Toolset.ApplyToRun`), enabled skill summaries
// (`skillsloader.Index.Summaries`), and optional collaboration snapshots (KV,
// calendar window, attachments, agent directory) through one shared Hydrator.
//
// Invariant G11: the memory snapshot is frozen for the lifetime of a run so
// mid-run disk edits never invalidate the provider prompt cache; it refreshes
// only via RefreshAfterCompaction called at Stage 6 (`compact`).
package hydrate

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// MemoryApplier matches *memstore.Toolset.ApplyToRun.
type MemoryApplier interface {
	ApplyToRun(ctx context.Context, reg *loop.ToolRegistry, run *loop.Run) error
}

// SkillsProvider matches *skillsloader.Index.Summaries.
type SkillsProvider interface {
	Summaries() []contextasm.SkillSummary
}

// SkillsProviderFunc adapts a function to SkillsProvider.
type SkillsProviderFunc func() []contextasm.SkillSummary

// Summaries returns the skill summaries from f.
func (f SkillsProviderFunc) Summaries() []contextasm.SkillSummary {
	if f == nil {
		return nil
	}
	return f()
}

// Options carries optional per-run context coordinates for hydration.
type Options struct {
	ConversationID    string
	BoardID           string
	ChannelID         string
	RoutineID         string
	TaskSlug          string
	UserID            string
	KVMaxBytes        int
	DirectoryMaxBytes int
	CalendarWindow    time.Duration
	CalendarLimit     int
	Now               time.Time
}

// FrozenSnapshot is the immutable hydration snapshot frozen per run (G11).
type FrozenSnapshot struct {
	RunID            string
	Generation       int
	FrozenAt         time.Time
	Soul             string
	MemoryOn         bool
	Memory           string
	SharedMemory     string
	MemoryLimitBytes int
	Skills           []contextasm.SkillSummary
	KVPinned         collab.KVPinned
	LocalClock       *collab.LocalClock
	CalendarItems    []collab.CalendarItem
	Attachments      []collab.Attachment
	Directory        []collab.Endpoint
	DegradedSources  []string
}

// Config configures a shared Hydrator.
type Config struct {
	Memory       MemoryApplier
	ToolRegistry *loop.ToolRegistry
	Skills       SkillsProvider
	KV           collab.KVSnapshot
	Calendar     collab.CalendarWindow
	Attachments  collab.AttachmentStore
	Directory    collab.AddressResolver
	Clock        ports.Clock
	Pipeline     *pipeline.Runner
}

// Hydrator performs Stage 3 hydration and enforces per-run snapshot freezing (G11).
type Hydrator struct {
	memory      MemoryApplier
	toolReg     *loop.ToolRegistry
	skills      SkillsProvider
	kv          collab.KVSnapshot
	calendar    collab.CalendarWindow
	attachments collab.AttachmentStore
	directory   collab.AddressResolver
	clock       ports.Clock
	runner      *pipeline.Runner

	mu     sync.RWMutex
	frozen map[string]FrozenSnapshot
}

// New constructs a Hydrator from cfg.
func New(cfg Config) *Hydrator {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &Hydrator{
		memory:      cfg.Memory,
		toolReg:     cfg.ToolRegistry,
		skills:      cfg.Skills,
		kv:          cfg.KV,
		calendar:    cfg.Calendar,
		attachments: cfg.Attachments,
		directory:   cfg.Directory,
		clock:       clk,
		runner:      cfg.Pipeline,
		frozen:      make(map[string]FrozenSnapshot),
	}
}

// Hydrate populates run with its frozen snapshot. On the first call for run.ID,
// it loads memory, skills, and optional collaboration snapshots and freezes the
// result. Subsequent calls for the same run.ID re-apply the exact frozen
// snapshot without re-reading disk or database (G11).
func (h *Hydrator) Hydrate(ctx context.Context, run *loop.Run, opts Options) (FrozenSnapshot, error) {
	return h.hydrate(ctx, run, opts, true)
}

func (h *Hydrator) hydrate(ctx context.Context, run *loop.Run, opts Options, emitStage bool) (FrozenSnapshot, error) {
	if h == nil || run == nil {
		return FrozenSnapshot{}, nil
	}
	if strings.TrimSpace(run.AccountID) != "" {
		ctx = ports.WithAccount(ctx, run.AccountID)
	}

	var (
		snap FrozenSnapshot
		err  error
	)
	exec := func(ctx context.Context) (pipeline.StageResult, error) {
		if run.ID != "" {
			h.mu.RLock()
			cached, ok := h.frozen[run.ID]
			h.mu.RUnlock()
			if ok {
				applySnapshotToRun(run, cached)
				snap = cached
				return pipeline.StageResult{Outcome: pipeline.OutcomeOK, SlotCount: snapshotSlotCount(cached)}, nil
			}
		}

		snap, err = h.loadFresh(ctx, run, opts, 1)
		if err != nil {
			return pipeline.StageResult{Outcome: pipeline.OutcomeFailed, ErrorCode: "hydrate_failed"}, err
		}
		if run.ID != "" {
			h.mu.Lock()
			if existing, ok := h.frozen[run.ID]; ok {
				snap = existing
			} else {
				h.frozen[run.ID] = snap
			}
			h.mu.Unlock()
		}
		applySnapshotToRun(run, snap)

		outcome := pipeline.OutcomeOK
		if len(snap.DegradedSources) > 0 {
			outcome = pipeline.OutcomeFallback
		}
		return pipeline.StageResult{Outcome: outcome, SlotCount: snapshotSlotCount(snap)}, nil
	}

	if emitStage && h.runner != nil {
		st := &pipeline.State{
			RunID:          run.ID,
			AccountID:      run.AccountID,
			BotID:          run.BotID,
			ConversationID: run.ConversationID,
			Origin:         run.Origin,
			Run:            run,
		}
		_, _, runErr := h.runner.RunStage(ctx, st, pipeline.StageHydrate, func(ctx context.Context, _ *pipeline.State) (pipeline.StageResult, error) {
			return exec(ctx)
		})
		return snap, runErr
	}

	_, err = exec(ctx)
	return snap, err
}

// RefreshAfterCompaction unfreezes run.ID and reloads memory, skills, and
// collaboration snapshots. Callers MUST invoke this only from Stage 6 (`compact`)
// per invariant G11.
func (h *Hydrator) RefreshAfterCompaction(ctx context.Context, run *loop.Run, opts Options) (FrozenSnapshot, error) {
	if h == nil || run == nil {
		return FrozenSnapshot{}, nil
	}
	if strings.TrimSpace(run.AccountID) != "" {
		ctx = ports.WithAccount(ctx, run.AccountID)
	}

	nextGen := 1
	if run.ID != "" {
		h.mu.RLock()
		if prev, ok := h.frozen[run.ID]; ok {
			nextGen = prev.Generation + 1
		}
		h.mu.RUnlock()
	}

	snap, err := h.loadFresh(ctx, run, opts, nextGen)
	if err != nil {
		return FrozenSnapshot{}, err
	}
	if run.ID != "" {
		h.mu.Lock()
		if prev, ok := h.frozen[run.ID]; ok && prev.Generation >= snap.Generation {
			snap.Generation = prev.Generation + 1
		}
		h.frozen[run.ID] = snap
		h.mu.Unlock()
	}
	applySnapshotToRun(run, snap)
	return snap, nil
}

// Snapshot returns the currently frozen snapshot for runID if present.
func (h *Hydrator) Snapshot(runID string) (FrozenSnapshot, bool) {
	if h == nil || strings.TrimSpace(runID) == "" {
		return FrozenSnapshot{}, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.frozen[runID]
	return s, ok
}

// Release removes the frozen snapshot for runID once the run has terminated.
func (h *Hydrator) Release(runID string) {
	if h == nil || strings.TrimSpace(runID) == "" {
		return
	}
	h.mu.Lock()
	delete(h.frozen, runID)
	h.mu.Unlock()
}

// StageFunc returns a pipeline.StageFunc bound to this Hydrator for Stage 3.
func (h *Hydrator) StageFunc(opts Options) pipeline.StageFunc {
	return func(ctx context.Context, state *pipeline.State) (pipeline.StageResult, error) {
		if state == nil || state.Run == nil {
			return pipeline.StageResult{Outcome: pipeline.OutcomeSkipped}, nil
		}
		snap, err := h.hydrate(ctx, state.Run, opts, false)
		if err != nil {
			return pipeline.StageResult{Outcome: pipeline.OutcomeFailed, ErrorCode: "hydrate_failed"}, err
		}
		state.SetArtifact("hydrate.snapshot", snap)
		outcome := pipeline.OutcomeOK
		if len(snap.DegradedSources) > 0 {
			outcome = pipeline.OutcomeFallback
		}
		return pipeline.StageResult{Outcome: outcome, SlotCount: snapshotSlotCount(snap)}, nil
	}
}

func (h *Hydrator) loadFresh(ctx context.Context, run *loop.Run, opts Options, generation int) (FrozenSnapshot, error) {
	now := opts.Now
	if now.IsZero() {
		now = h.clock.Now().UTC()
	}

	// Stage into a shallow working run copy so we capture exact memory output
	// cleanly before freezing.
	work := *run
	var degraded []string

	if h.memory != nil {
		if err := h.memory.ApplyToRun(ctx, h.toolReg, &work); err != nil {
			return FrozenSnapshot{}, fmt.Errorf("hydrate memory: %w", err)
		}
	}

	var skills []contextasm.SkillSummary
	if h.skills != nil {
		raw := h.skills.Summaries()
		if len(raw) > 0 {
			skills = make([]contextasm.SkillSummary, len(raw))
			copy(skills, raw)
		}
	} else if len(run.Skills) > 0 {
		skills = make([]contextasm.SkillSummary, len(run.Skills))
		copy(skills, run.Skills)
	}

	var kvPinned collab.KVPinned
	if h.kv != nil {
		maxBytes := opts.KVMaxBytes
		if maxBytes <= 0 {
			maxBytes = 4096
		}
		if pinned, err := h.kv.Pinned(ctx, run.BotID, opts.TaskSlug, maxBytes); err != nil {
			degraded = append(degraded, "kv")
		} else {
			kvPinned = pinned
		}
	}

	var (
		localClock *collab.LocalClock
		calItems   []collab.CalendarItem
	)
	if h.calendar != nil {
		if clkVal, err := h.calendar.Clock(ctx, run.BotID, opts.TaskSlug, opts.UserID, now); err == nil {
			cp := clkVal
			localClock = &cp
		}
		window := opts.CalendarWindow
		if window <= 0 {
			window = 48 * time.Hour
		}
		limit := opts.CalendarLimit
		if limit <= 0 {
			limit = 20
		}
		if items, err := h.calendar.Upcoming(ctx, run.BotID, now, window, limit); err != nil {
			degraded = append(degraded, "calendar")
		} else {
			calItems = items
		}
	}

	var attachments []collab.Attachment
	if h.attachments != nil && run.ID != "" {
		if atts, err := h.attachments.ListForRun(ctx, run.ID, collab.AttachmentIn); err != nil {
			degraded = append(degraded, "attachments")
		} else {
			attachments = atts
		}
	}

	var directory []collab.Endpoint
	if h.directory != nil {
		dirMax := opts.DirectoryMaxBytes
		if dirMax <= 0 {
			dirMax = 4096
		}
		if addrs, err := h.directory.Directory(ctx, run.BotID, dirMax); err != nil {
			degraded = append(degraded, "directory")
		} else {
			directory = addrs
		}
	}

	return FrozenSnapshot{
		RunID:            run.ID,
		Generation:       generation,
		FrozenAt:         now,
		Soul:             work.Soul,
		MemoryOn:         work.MemoryOn,
		Memory:           work.Memory,
		SharedMemory:     work.SharedMemory,
		MemoryLimitBytes: work.MemoryLimitBytes,
		Skills:           skills,
		KVPinned:         kvPinned,
		LocalClock:       localClock,
		CalendarItems:    calItems,
		Attachments:      attachments,
		Directory:        directory,
		DegradedSources:  degraded,
	}, nil
}

func applySnapshotToRun(run *loop.Run, snap FrozenSnapshot) {
	if snap.Soul != "" {
		run.Soul = snap.Soul
	}
	run.MemoryOn = snap.MemoryOn
	run.Memory = snap.Memory
	run.SharedMemory = snap.SharedMemory
	if snap.MemoryLimitBytes > 0 {
		run.MemoryLimitBytes = snap.MemoryLimitBytes
	}
	if len(snap.Skills) > 0 {
		skills := make([]contextasm.SkillSummary, len(snap.Skills))
		copy(skills, snap.Skills)
		run.Skills = skills
	}
}

func snapshotSlotCount(snap FrozenSnapshot) int {
	n := 0
	if snap.MemoryOn && (snap.Memory != "" || snap.SharedMemory != "") {
		n++
	}
	if len(snap.Skills) > 0 {
		n++
	}
	if len(snap.KVPinned.Entries) > 0 {
		n++
	}
	if len(snap.CalendarItems) > 0 {
		n++
	}
	if len(snap.Attachments) > 0 {
		n++
	}
	if len(snap.Directory) > 0 {
		n++
	}
	return n
}
