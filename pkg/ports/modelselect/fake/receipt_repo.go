package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var _ modelselect.SelectionReceiptRepo = (*SelectionReceiptRepo)(nil)

// SelectionReceiptRepo is a thread-safe, tenant-isolated in-memory
// implementation of modelselect.SelectionReceiptRepo.
type SelectionReceiptRepo struct {
	mu    sync.RWMutex
	clock ports.Clock
	items map[string]map[string]modelselect.SelectionReceipt
}

// NewSelectionReceiptRepo constructs an empty in-memory SelectionReceiptRepo.
func NewSelectionReceiptRepo(clock ports.Clock) *SelectionReceiptRepo {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &SelectionReceiptRepo{
		clock: clock,
		items: make(map[string]map[string]modelselect.SelectionReceipt),
	}
}

// Put stores a non-content SelectionReceipt for the caller's account.
func (r *SelectionReceiptRepo) Put(ctx context.Context, receipt modelselect.SelectionReceipt) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := modelselect.ValidateSelectionReceipt(receipt); err != nil {
		return err
	}
	parsed, _ := modelselect.ParseModelRef(receipt.ResolvedTarget)

	cp := receipt
	cp.AccountID = acct
	cp.SelectionID = strings.TrimSpace(cp.SelectionID)
	cp.BotID = strings.TrimSpace(cp.BotID)
	cp.ConversationID = strings.TrimSpace(cp.ConversationID)
	cp.RunID = strings.TrimSpace(cp.RunID)
	cp.ActorUserID = strings.TrimSpace(cp.ActorUserID)
	cp.ProfileID = strings.TrimSpace(cp.ProfileID)
	cp.ProviderScope = parsed.Scope
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = r.clock.Now().UTC()
	} else {
		cp.CreatedAt = cp.CreatedAt.UTC()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items[acct] == nil {
		r.items[acct] = make(map[string]modelselect.SelectionReceipt)
	}
	if _, exists := r.items[acct][cp.SelectionID]; exists {
		return ports.ErrConflict
	}
	r.items[acct][cp.SelectionID] = cp
	return nil
}

// Get retrieves the SelectionReceipt for selectionID in the caller's account.
func (r *SelectionReceiptRepo) Get(ctx context.Context, selectionID string) (modelselect.SelectionReceipt, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.SelectionReceipt{}, err
	}
	selID := strings.TrimSpace(selectionID)
	if selID == "" {
		return modelselect.SelectionReceipt{}, ports.ErrNotFound
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.items[acct][selID]
	if !ok {
		return modelselect.SelectionReceipt{}, ports.ErrNotFound
	}
	return item, nil
}

// AttachRun associates runID with an existing SelectionReceipt in the caller's account.
func (r *SelectionReceiptRepo) AttachRun(ctx context.Context, selectionID, runID string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	selID := strings.TrimSpace(selectionID)
	rID := strings.TrimSpace(runID)
	if selID == "" || rID == "" {
		return fmt.Errorf("%w: selection_id and run_id are required", ports.ErrInvalidInput)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	item, ok := r.items[acct][selID]
	if !ok {
		return ports.ErrNotFound
	}
	if item.RunID != "" {
		if item.RunID == rID {
			return nil
		}
		return ports.ErrConflict
	}
	item.RunID = rID
	r.items[acct][selID] = item
	return nil
}

// Count returns the number of receipts stored for accountID.
func (r *SelectionReceiptRepo) Count(accountID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.items[accountID])
}
