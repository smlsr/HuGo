// Package moderation implements CAP-BOT-ROOMS-05 topic and post moderation actions
// with fail-closed hash-chained audit rows and post-approval wake callbacks.
package moderation

import (
	"context"
	"fmt"
	"strings"
	"time"

	store "github.com/hugo-ai/hugo/internal/store/boards"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TopicAction applies one moderation action (`lock`, `unlock`, `pin`, `unpin`, `hide`, `unhide`, `archive`, `reopen`)
// to topicID on boardID, writing a fail-closed audit row in the same transaction.
func TopicAction(
	ctx context.Context,
	st *store.Store,
	accountID, boardID, topicID, action, actor string,
	now time.Time,
) (store.TopicRow, error) {
	act := strings.TrimSpace(action)
	switch act {
	case "lock", "unlock", "pin", "unpin", "hide", "unhide", "archive", "reopen":
	default:
		return store.TopicRow{}, fmt.Errorf("%w: unknown topic moderation action %q", ports.ErrInvalidInput, action)
	}

	audit := &store.AuditEntry{
		AccountID: accountID,
		Actor:     actor,
		Action:    "board.topic.moderate",
		Kind:      "board_topic",
		Target:    topicID,
		Outcome:   act,
		At:        now,
	}

	return st.UpdateTopic(ctx, accountID, boardID, topicID, nil, func(cur *store.TopicRow) error {
		switch act {
		case "lock":
			cur.Locked = true
		case "unlock":
			cur.Locked = false
		case "pin":
			cur.Pinned = true
		case "unpin":
			cur.Pinned = false
		case "hide":
			cur.Hidden = true
		case "unhide":
			cur.Hidden = false
		case "archive":
			cur.State = "archived"
		case "reopen":
			if cur.Kind == "task" {
				cur.State = "ready"
			} else {
				cur.State = "open"
			}
		}
		return nil
	}, audit)
}

// PostAction applies one moderation action (`hide`, `unhide`, `approve`) to postID on boardID,
// writing a fail-closed audit row in the same transaction.
// Returns the updated PostRow and whether it transitioned from pending_moderation -> delivered.
func PostAction(
	ctx context.Context,
	st *store.Store,
	accountID, boardID, postID, action, actor string,
	now time.Time,
) (store.PostRow, bool, error) {
	act := strings.TrimSpace(action)
	var nextDelivery string
	switch act {
	case "hide":
		nextDelivery = "hidden"
	case "unhide", "approve":
		nextDelivery = "delivered"
	default:
		return store.PostRow{}, false, fmt.Errorf("%w: unknown post moderation action %q", ports.ErrInvalidInput, action)
	}

	cur, err := st.GetPost(ctx, accountID, boardID, postID)
	if err != nil {
		return store.PostRow{}, false, err
	}
	wasPending := cur.Delivery == "pending_moderation"

	audit := &store.AuditEntry{
		AccountID: accountID,
		Actor:     actor,
		Action:    "board.post.moderate",
		Kind:      "board_post",
		Target:    postID,
		Outcome:   act,
		At:        now,
	}
	updated, err := st.UpdatePostDelivery(ctx, accountID, boardID, postID, nextDelivery, audit)
	if err != nil {
		return store.PostRow{}, false, err
	}
	return updated, wasPending && act == "approve", nil
}
