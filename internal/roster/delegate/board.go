package delegate

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// OpenBoardStatuses returns the default kanban status columns representing open
// assignments on the team board.
func OpenBoardStatuses() []AssignmentStatus {
	return []AssignmentStatus{StatusOpen, StatusWorking, StatusWaiting}
}

// AllBoardStatuses returns every assignment status in canonical kanban order.
func AllBoardStatuses() []AssignmentStatus {
	return []AssignmentStatus{
		StatusOpen,
		StatusWorking,
		StatusWaiting,
		StatusDone,
		StatusFailed,
		StatusCancelled,
	}
}

// BoardQuery filters assignments returned by QueryBoard for the team kanban board.
type BoardQuery struct {
	// Statuses optionally selects which status columns to include.
	// When empty, defaults to OpenBoardStatuses() (open, working, waiting),
	// or AllBoardStatuses() when IncludeClosed is true.
	Statuses []AssignmentStatus

	// IncludeClosed includes done, failed, and cancelled columns when Statuses is empty.
	IncludeClosed bool

	// RootID optionally narrows the board to one root delegation tree.
	RootID string

	// AssigneeBotID optionally narrows to assignments assigned to this bot.
	AssigneeBotID string

	// RequesterBotID optionally narrows to assignments requested by this bot.
	RequesterBotID string

	// Origin optionally narrows to a specific root origin (person | routine | outside).
	Origin Origin

	// Mode optionally narrows to a specific assignment mode (work | consult | notify).
	Mode AssignmentMode

	// ActorSubject is the Casbin subject (e.g. "user:<id>") checked for assignment:read
	// when an Authorizer is configured.
	ActorSubject string
}

// BoardColumn represents one status column on the delegation team board.
type BoardColumn struct {
	Status      AssignmentStatus `json:"status"`
	Count       int              `json:"count"`
	Assignments []Assignment     `json:"assignments"`
}

// Board is the grouped kanban snapshot of assignments by status for one account.
type Board struct {
	AccountID string                            `json:"account_id"`
	Total     int                               `json:"total"`
	Columns   []BoardColumn                     `json:"columns"`
	ByStatus  map[AssignmentStatus][]Assignment `json:"by_status"`
}

// QueryBoard queries open (or caller-selected) assignments grouped by status
// for the team kanban board, enforcing strict tenant isolation and optional
// Casbin assignment:read authorization.
func (s *Service) QueryBoard(ctx context.Context, q BoardQuery) (*Board, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "roster.board.query")
	defer span.End()

	if err := s.authorizeCasbin(ctx, accountID, q.ActorSubject, "assignment", "read"); err != nil {
		s.logOutcome(ctx, accountID, "", "", "board_authz_denied")
		return nil, err
	}

	columnsOrder, wantedStatuses, err := resolveBoardStatuses(q)
	if err != nil {
		return nil, err
	}
	if q.Origin != "" && !q.Origin.Valid() {
		return nil, fmt.Errorf("%w: invalid board origin filter %q", ports.ErrInvalidInput, q.Origin)
	}
	if q.Mode != "" && !q.Mode.Valid() {
		return nil, fmt.Errorf("%w: invalid board mode filter %q", ports.ErrInvalidInput, q.Mode)
	}

	// Push index-friendly exact filters down to the repository query.
	repoFilter := make(map[string]string)
	if rootID := strings.TrimSpace(q.RootID); rootID != "" {
		repoFilter["root_id"] = rootID
	}
	if q.Origin != "" {
		repoFilter["origin"] = string(q.Origin)
	}
	if q.Mode != "" {
		repoFilter["mode"] = string(q.Mode)
	}
	if len(columnsOrder) == 1 {
		repoFilter["status"] = string(columnsOrder[0])
	}

	models, err := s.listAllAssignments(ctx, repoFilter)
	if err != nil {
		return nil, fmt.Errorf("list assignments for board: %w", err)
	}

	byStatus := make(map[AssignmentStatus][]Assignment, len(columnsOrder))
	for _, st := range columnsOrder {
		byStatus[st] = []Assignment{}
	}

	assigneeFilter := strings.TrimSpace(q.AssigneeBotID)
	requesterFilter := strings.TrimSpace(q.RequesterBotID)
	total := 0

	for _, m := range models {
		if m.AccountID != accountID {
			continue
		}
		a, err := modelToAssignment(m)
		if err != nil {
			return nil, err
		}
		if !wantedStatuses[a.Status] {
			continue
		}
		if assigneeFilter != "" && a.Assignee.BotID != assigneeFilter && a.Assignee.ID != assigneeFilter {
			continue
		}
		if requesterFilter != "" && a.Requester.BotID != requesterFilter && a.Requester.ID != requesterFilter {
			continue
		}
		byStatus[a.Status] = append(byStatus[a.Status], a)
		total++
	}

	columns := make([]BoardColumn, 0, len(columnsOrder))
	for _, st := range columnsOrder {
		items := byStatus[st]
		sortBoardAssignments(items)
		byStatus[st] = items
		columns = append(columns, BoardColumn{
			Status:      st,
			Count:       len(items),
			Assignments: items,
		})
	}

	board := &Board{
		AccountID: accountID,
		Total:     total,
		Columns:   columns,
		ByStatus:  byStatus,
	}

	span.SetAttributes(
		attribute.Int("board.columns", len(columns)),
		attribute.Int("board.total", total),
	)
	span.SetStatus(codes.Ok, "")
	return board, nil
}

func resolveBoardStatuses(q BoardQuery) ([]AssignmentStatus, map[AssignmentStatus]bool, error) {
	if len(q.Statuses) == 0 {
		var order []AssignmentStatus
		if q.IncludeClosed {
			order = AllBoardStatuses()
		} else {
			order = OpenBoardStatuses()
		}
		wanted := make(map[AssignmentStatus]bool, len(order))
		for _, st := range order {
			wanted[st] = true
		}
		return order, wanted, nil
	}

	wanted := make(map[AssignmentStatus]bool, len(q.Statuses))
	order := make([]AssignmentStatus, 0, len(q.Statuses))
	for _, st := range q.Statuses {
		if !st.Valid() {
			return nil, nil, fmt.Errorf("%w: invalid board status %q", ports.ErrInvalidInput, st)
		}
		if !wanted[st] {
			wanted[st] = true
			order = append(order, st)
		}
	}
	return order, wanted, nil
}

// sortBoardAssignments orders cards deterministically within a column: cards
// with an earlier deadline come first, followed by cards without deadlines,
// tie-broken by assignment ID ascending.
func sortBoardAssignments(items []Assignment) {
	sort.Slice(items, func(i, j int) bool {
		di, dj := items[i].Deadline, items[j].Deadline
		switch {
		case di != nil && dj != nil && !di.Equal(*dj):
			return di.Before(*dj)
		case di != nil && dj == nil:
			return true
		case di == nil && dj != nil:
			return false
		default:
			return items[i].ID < items[j].ID
		}
	})
}
