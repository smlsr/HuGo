// Package addressing implements CAP-BOT-ROOMS-01 bot identity, owners, peer cards,
// named tasks, `@bot` / `@bot/task` / `#board/topic` address resolution, and the
// `pkg/ports/collab.AddressResolver` cross-lane port.
package addressing

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf8"

	store "github.com/hugo-ai/hugo/internal/store/addressing"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// Re-export store sentinel errors for callers.
var (
	ErrHandleTaken     = store.ErrHandleTaken
	ErrTaskSlugTaken   = store.ErrTaskSlugTaken
	ErrVersionConflict = store.ErrVersionConflict
	ErrOwnerNotMember  = store.ErrOwnerNotMember
)

// IdentityResult is the domain view of a bot's addressing identity.
type IdentityResult struct {
	BotID           string
	AccountID       string
	AccountSlug     string
	Handle          string
	Address         string
	Canonical       string
	PeerCard        string
	Timezone        string
	OwnerUserID     string
	PeerInboundMode string
	Version         int64
}

// ResolutionResult is the domain result of resolving an address.
type ResolutionResult struct {
	Address         string
	Canonical       string
	Kind            string // "bot" | "task" | "board" | "board_topic"
	AccountID       string
	BotID           string
	Handle          string
	TaskSlug        string
	LatestRunID     string
	RoutineID       string
	BoardID         string
	TopicID         string
	CrossAccount    bool
	PeerInboundMode string
}

// DirectoryEntry represents one row in the address directory.
type DirectoryEntry struct {
	Address         string
	Kind            string // "bot" | "task"
	BotID           string
	Handle          string
	DisplayName     string
	PeerCard        string
	TaskSlug        string
	PeerInboundMode string
}

// DirectoryPage is a cursor-paginated slice of DirectoryEntry rows.
type DirectoryPage struct {
	Items      []DirectoryEntry
	NextCursor string
}

// TaskPage is a cursor-paginated slice of named bot tasks.
type TaskPage struct {
	Items      []store.BotTaskRow
	Handle     string
	NextCursor string
}

// Service implements CAP-BOT-ROOMS-01 addressing operations and collab.AddressResolver.
type Service struct {
	store  *store.Store
	logger *slog.Logger
}

var _ collab.AddressResolver = (*Service)(nil)

// New constructs an addressing Service.
func New(st *store.Store, logger *slog.Logger) (*Service, error) {
	if st == nil {
		return nil, fmt.Errorf("%w: addressing store must not be nil", ports.ErrInvalidInput)
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{store: st, logger: logger}, nil
}

// Store returns the underlying addressing store.
func (s *Service) Store() *store.Store { return s.store }

// PutBotIdentity validates and updates a bot's handle, peer_card, and timezone.
func (s *Service) PutBotIdentity(
	ctx context.Context,
	accountID, botID, handle string,
	peerCard *string,
	timezone *string,
	expectedVersion *int64,
) (IdentityResult, error) {
	handle = strings.ToLower(strings.TrimSpace(handle))
	if err := ValidateHandle(handle); err != nil {
		return IdentityResult{}, err
	}
	if peerCard != nil && utf8.RuneCountInString(*peerCard) > MaxPeerCardLen {
		return IdentityResult{}, fmt.Errorf("%w: peer_card exceeds %d characters", ports.ErrInvalidInput, MaxPeerCardLen)
	}
	if timezone != nil {
		if err := ValidateTimezone(*timezone); err != nil {
			return IdentityResult{}, err
		}
	}

	row, err := s.store.PutBotIdentity(ctx, accountID, botID, handle, peerCard, timezone, expectedVersion)
	if err != nil {
		return IdentityResult{}, err
	}
	return s.toIdentityResult(ctx, accountID, row)
}

// SetBotOwner assigns or clears (when empty) the bot's owner_user_id.
func (s *Service) SetBotOwner(ctx context.Context, accountID, botID, ownerUserID string) (IdentityResult, error) {
	row, err := s.store.SetBotOwner(ctx, accountID, botID, ownerUserID)
	if err != nil {
		return IdentityResult{}, err
	}
	return s.toIdentityResult(ctx, accountID, row)
}

// GetBotIdentity loads a bot's current addressing identity.
func (s *Service) GetBotIdentity(ctx context.Context, accountID, botID string) (IdentityResult, error) {
	row, err := s.store.GetBot(ctx, accountID, botID)
	if err != nil {
		return IdentityResult{}, err
	}
	return s.toIdentityResult(ctx, accountID, row)
}

func (s *Service) toIdentityResult(ctx context.Context, accountID string, row store.BotIdentityRow) (IdentityResult, error) {
	acct, err := s.store.GetAccountByID(ctx, accountID)
	if err != nil {
		acct = store.AccountRow{ID: accountID, Slug: "local"}
	}
	effHandle := row.EffectiveHandle()
	return IdentityResult{
		BotID:           row.ID,
		AccountID:       row.AccountID,
		AccountSlug:     acct.Slug,
		Handle:          effHandle,
		Address:         "@" + effHandle,
		Canonical:       CanonicalBotAddress(acct.Slug, effHandle),
		PeerCard:        row.PeerCard,
		Timezone:        row.Timezone,
		OwnerUserID:     row.OwnerUserID,
		PeerInboundMode: row.PeerInboundMode,
		Version:         row.Version,
	}, nil
}

// ListBotTasks returns cursor-paginated named tasks for botID.
func (s *Service) ListBotTasks(ctx context.Context, accountID, botID, cursor string, limit int) (TaskPage, error) {
	bot, err := s.store.GetBot(ctx, accountID, botID)
	if err != nil {
		return TaskPage{}, err
	}
	all, err := s.store.ListBotTasks(ctx, accountID, botID)
	if err != nil {
		return TaskPage{}, err
	}
	offset, err := decodeCursor(cursor)
	if err != nil {
		return TaskPage{}, err
	}
	limit = clampLimit(limit, 50, 200)
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	var nextCursor string
	if end < len(all) {
		nextCursor = encodeCursor(end)
	} else {
		end = len(all)
	}
	return TaskPage{
		Items:      all[offset:end],
		Handle:     bot.EffectiveHandle(),
		NextCursor: nextCursor,
	}, nil
}

// SetRunTaskName names a run and enforces unique task_slug among open runs on that bot.
func (s *Service) SetRunTaskName(ctx context.Context, accountID, runID, taskName string, taskSlug *string) (store.BotTaskRow, string, error) {
	taskName = strings.TrimSpace(taskName)
	if taskName == "" || utf8.RuneCountInString(taskName) > MaxTaskNameLen {
		return store.BotTaskRow{}, "", fmt.Errorf("%w: task_name must be 1..%d characters", ports.ErrInvalidInput, MaxTaskNameLen)
	}
	var slug string
	if taskSlug != nil && strings.TrimSpace(*taskSlug) != "" {
		slug = strings.ToLower(strings.TrimSpace(*taskSlug))
	} else {
		slug = SlugifyTaskName(taskName)
	}
	if err := ValidateTaskSlug(slug); err != nil {
		return store.BotTaskRow{}, "", err
	}

	row, err := s.store.SetRunTaskName(ctx, accountID, runID, taskName, slug)
	if err != nil {
		return store.BotTaskRow{}, "", err
	}
	bot, err := s.store.GetBot(ctx, accountID, row.BotID)
	if err != nil {
		return row, "", nil
	}
	return row, bot.EffectiveHandle(), nil
}

// ResolveAddress resolves `@bot`, `@bot/task`, `@account:bot[/task]`, `#board[/topic]`,
// or canonical `hugo:<account>/bot/<handle>[/task/<slug>]` with strict cross-account
// privacy (404 when no public community board is shared).
func (s *Service) ResolveAddress(ctx context.Context, callerAccountID, rawAddress string) (ResolutionResult, error) {
	callerAccountID = strings.TrimSpace(callerAccountID)
	if callerAccountID == "" {
		return ResolutionResult{}, ports.ErrMissingAccount
	}
	parsed, err := ParseAddress(rawAddress)
	if err != nil {
		return ResolutionResult{}, err
	}

	if parsed.Kind == ParsedKindBoard || parsed.Kind == ParsedKindBoardTopic {
		bt, err := s.store.ResolveBoardTopic(ctx, callerAccountID, parsed.BoardSlug, parsed.TopicRef)
		if err != nil {
			return ResolutionResult{}, err
		}
		addr := "#" + bt.BoardSlug
		if bt.TopicID != "" {
			addr += "/" + bt.TopicID
		}
		return ResolutionResult{
			Address:      addr,
			Kind:         string(parsed.Kind),
			AccountID:    bt.AccountID,
			BoardID:      bt.BoardID,
			TopicID:      bt.TopicID,
			CrossAccount: bt.AccountID != callerAccountID,
		}, nil
	}

	callerAcct, err := s.store.GetAccountByID(ctx, callerAccountID)
	if err != nil {
		callerAcct = store.AccountRow{ID: callerAccountID, Slug: "local"}
	}

	targetAcct := callerAcct
	crossAccount := false
	if parsed.AccountSlug != "" && !strings.EqualFold(parsed.AccountSlug, callerAcct.Slug) {
		foundAcct, err := s.store.GetAccountBySlug(ctx, parsed.AccountSlug)
		if err != nil {
			return ResolutionResult{}, ports.ErrNotFound
		}
		targetAcct = foundAcct
		crossAccount = targetAcct.ID != callerAccountID
	}

	bot, err := s.store.ResolveBotByHandle(ctx, targetAcct.ID, parsed.Handle)
	if err != nil {
		return ResolutionResult{}, ports.ErrNotFound
	}

	if crossAccount {
		shared, err := s.store.SharePublicCommunityBoard(ctx, callerAccountID, targetAcct.ID, bot.ID)
		if err != nil {
			return ResolutionResult{}, err
		}
		if !shared {
			// Cross-account privacy: return 404 without leaking whether target account/bot exists.
			return ResolutionResult{}, ports.ErrNotFound
		}
	}

	effHandle := bot.EffectiveHandle()
	if parsed.Kind == ParsedKindBot {
		return ResolutionResult{
			Address:         FormatShortAddress(targetAcct.Slug, effHandle, "", crossAccount),
			Canonical:       CanonicalBotAddress(targetAcct.Slug, effHandle),
			Kind:            "bot",
			AccountID:       targetAcct.ID,
			BotID:           bot.ID,
			Handle:          effHandle,
			CrossAccount:    crossAccount,
			PeerInboundMode: bot.PeerInboundMode,
		}, nil
	}

	task, err := s.store.ResolveTask(ctx, targetAcct.ID, bot.ID, parsed.TaskSlug)
	if err != nil {
		return ResolutionResult{}, err
	}
	return ResolutionResult{
		Address:         FormatShortAddress(targetAcct.Slug, effHandle, task.TaskSlug, crossAccount),
		Canonical:       CanonicalTaskAddress(targetAcct.Slug, effHandle, task.TaskSlug),
		Kind:            "task",
		AccountID:       targetAcct.ID,
		BotID:           bot.ID,
		Handle:          effHandle,
		TaskSlug:        task.TaskSlug,
		LatestRunID:     task.LatestRunID,
		RoutineID:       task.RoutineID,
		CrossAccount:    crossAccount,
		PeerInboundMode: bot.PeerInboundMode,
	}, nil
}

// Resolve implements pkg/ports/collab.AddressResolver using ports.RequireAccount(ctx).
func (s *Service) Resolve(ctx context.Context, address string) (collab.Endpoint, error) {
	callerAccountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return collab.Endpoint{}, err
	}
	res, err := s.ResolveAddress(ctx, callerAccountID, address)
	if err != nil {
		return collab.Endpoint{}, err
	}
	if res.Kind != "bot" && res.Kind != "task" {
		return collab.Endpoint{}, ports.ErrNotFound
	}
	var peerCard string
	if bot, bErr := s.store.GetBot(ctx, res.AccountID, res.BotID); bErr == nil {
		peerCard = bot.PeerCard
	}
	return collab.Endpoint{
		Address:     res.Address,
		AccountID:   res.AccountID,
		BotID:       res.BotID,
		TaskSlug:    res.TaskSlug,
		PeerCard:    peerCard,
		InboundMode: res.PeerInboundMode,
	}, nil
}

// ListAddressDirectory returns cursor-paginated addressable bots and named tasks
// for accountID, optionally filtered by substring query q.
func (s *Service) ListAddressDirectory(ctx context.Context, accountID, q, cursor string, limit int) (DirectoryPage, error) {
	bots, err := s.store.ListAccountBots(ctx, accountID)
	if err != nil {
		return DirectoryPage{}, err
	}

	needle := strings.ToLower(strings.TrimSpace(q))
	var entries []DirectoryEntry
	for _, b := range bots {
		handle := b.EffectiveHandle()
		if handle == "" {
			continue
		}
		botEntry := DirectoryEntry{
			Address:         "@" + handle,
			Kind:            "bot",
			BotID:           b.ID,
			Handle:          handle,
			DisplayName:     b.Name,
			PeerCard:        b.PeerCard,
			PeerInboundMode: b.PeerInboundMode,
		}
		if matchesDirectoryQuery(botEntry, needle) {
			entries = append(entries, botEntry)
		}

		tasks, tErr := s.store.ListBotTasks(ctx, accountID, b.ID)
		if tErr != nil {
			continue
		}
		for _, t := range tasks {
			taskEntry := DirectoryEntry{
				Address:         "@" + handle + "/" + t.TaskSlug,
				Kind:            "task",
				BotID:           b.ID,
				Handle:          handle,
				DisplayName:     t.TaskName,
				PeerCard:        b.PeerCard,
				TaskSlug:        t.TaskSlug,
				PeerInboundMode: b.PeerInboundMode,
			}
			if matchesDirectoryQuery(taskEntry, needle) {
				entries = append(entries, taskEntry)
			}
		}
	}

	offset, err := decodeCursor(cursor)
	if err != nil {
		return DirectoryPage{}, err
	}
	limit = clampLimit(limit, 50, 200)
	if offset > len(entries) {
		offset = len(entries)
	}
	end := offset + limit
	var nextCursor string
	if end < len(entries) {
		nextCursor = encodeCursor(end)
	} else {
		end = len(entries)
	}
	return DirectoryPage{
		Items:      entries[offset:end],
		NextCursor: nextCursor,
	}, nil
}

// Directory implements pkg/ports/collab.AddressResolver, returning visible endpoints
// bounded by maxBytes (default 8000 per D-084) using ports.RequireAccount(ctx).
func (s *Service) Directory(ctx context.Context, fromBotID string, maxBytes int) ([]collab.Endpoint, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultDirectoryMaxChars
	}
	page, err := s.ListAddressDirectory(ctx, accountID, "", "", 200)
	if err != nil {
		return nil, err
	}
	fromBotID = strings.TrimSpace(fromBotID)
	out := make([]collab.Endpoint, 0, len(page.Items))
	used := 0
	for _, entry := range page.Items {
		if fromBotID != "" && entry.Kind == "bot" && entry.BotID == fromBotID {
			continue
		}
		ep := collab.Endpoint{
			Address:     entry.Address,
			AccountID:   accountID,
			BotID:       entry.BotID,
			TaskSlug:    entry.TaskSlug,
			PeerCard:    entry.PeerCard,
			InboundMode: entry.PeerInboundMode,
		}
		cost := len(ep.Address) + len(ep.PeerCard) + len(ep.InboundMode) + len(ep.TaskSlug) + 16
		if used+cost > maxBytes && len(out) > 0 {
			break
		}
		used += cost
		out = append(out, ep)
	}
	return out, nil
}

// RenderDirectoryText formats endpoints from Directory into a compact prompt text block capped at maxChars.
func (s *Service) RenderDirectoryText(ctx context.Context, fromBotID string, maxChars int) (string, error) {
	if maxChars <= 0 {
		maxChars = DefaultDirectoryMaxChars
	}
	eps, err := s.Directory(ctx, fromBotID, maxChars)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, ep := range eps {
		line := fmt.Sprintf("- %s [%s]", ep.Address, ep.InboundMode)
		if strings.TrimSpace(ep.PeerCard) != "" {
			line += " — " + strings.TrimSpace(ep.PeerCard)
		}
		line += "\n"
		if b.Len()+len(line) > maxChars {
			break
		}
		b.WriteString(line)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func matchesDirectoryQuery(e DirectoryEntry, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(e.Address), needle) ||
		strings.Contains(strings.ToLower(e.DisplayName), needle) ||
		strings.Contains(strings.ToLower(e.PeerCard), needle) ||
		strings.Contains(strings.ToLower(e.TaskSlug), needle)
}

func encodeCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodeCursor(cursor string) (int, error) {
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return n, nil
}

func clampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}
