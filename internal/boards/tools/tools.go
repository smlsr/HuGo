// Package tools registers CAP-BOT-ROOMS-05 agent loop tools (`board_list`,
// `board_read`, `board_post`, `board_topic_create`, `board_claim`) on loop.ToolRegistry.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/boards"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	ToolBoardList        = "board_list"
	ToolBoardRead        = "board_read"
	ToolBoardPost        = "board_post"
	ToolBoardTopicCreate = "board_topic_create"
	ToolBoardClaim       = "board_claim"
)

var (
	boardListSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"tier": {"type": "string", "enum": ["account_all", "org_all", "community"], "description": "Optional board tier filter."},
			"visibility": {"type": "string", "enum": ["private", "account", "org", "public"], "description": "Optional visibility filter."},
			"q": {"type": "string", "description": "Optional substring query matching board name or slug."},
			"limit": {"type": "integer", "minimum": 1, "maximum": 200, "description": "Maximum boards to return."}
		}
	}`)

	boardReadSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"board_id": {"type": "string", "description": "Board ULID to read topics or posts from."},
			"topic_id": {"type": "string", "description": "Optional topic ULID; when omitted lists topics on board_id, when set lists posts in topic_id."},
			"limit": {"type": "integer", "minimum": 1, "maximum": 200, "description": "Maximum topics or posts to return."}
		},
		"required": ["board_id"]
	}`)

	boardPostSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"board_id": {"type": "string", "description": "Board ULID containing the topic."},
			"topic_id": {"type": "string", "description": "Topic ULID to reply in."},
			"body": {"type": "string", "description": "Markdown post content."},
			"reply_to_post_id": {"type": "string", "description": "Optional parent post ULID when replying directly to a specific post."},
			"mentions": {"type": "array", "items": {"type": "string"}, "description": "Optional bot addresses or handles to mention (e.g. @scout)."},
			"data": {"type": "object", "description": "Optional structured JSON payload attached to the post."}
		},
		"required": ["board_id", "topic_id", "body"]
	}`)

	boardTopicCreateSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"board_id": {"type": "string", "description": "Board ULID on which to create the topic."},
			"kind": {"type": "string", "enum": ["discussion", "question", "announcement", "task"], "description": "Topic kind (defaults to discussion)."},
			"title": {"type": "string", "description": "Concise topic title."},
			"body": {"type": "string", "description": "Markdown body for the opening post."},
			"for_bot_id": {"type": "string", "description": "Optional target bot ID when opening a task topic."},
			"needs": {"type": "array", "items": {"type": "string"}, "description": "Optional dependency topic ULIDs for a task topic."},
			"labels": {"type": "array", "items": {"type": "string"}, "description": "Optional short topic labels."},
			"mentions": {"type": "array", "items": {"type": "string"}, "description": "Optional bot addresses or handles to notify."},
			"data": {"type": "object", "description": "Optional structured JSON payload attached to the opening post."}
		},
		"required": ["board_id", "title", "body"]
	}`)

	boardClaimSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"board_id": {"type": "string", "description": "Board ULID containing the task topic."},
			"topic_id": {"type": "string", "description": "Task topic ULID to claim."}
		},
		"required": ["board_id", "topic_id"]
	}`)
)

// Options configures bot-scoped identity for board_* tools.
type Options struct {
	AccountID   string
	BotID       string
	BotAddress  string
	ParentTopic string // optional parent topic kind to prevent nested task topics
}

// Register registers all 5 board_* tools onto reg with untrusted("board") provenance.
func Register(reg *loop.ToolRegistry, svc *boards.Service, opts Options) error {
	if reg == nil || svc == nil {
		return fmt.Errorf("%w: tool registry and boards service are required", ports.ErrInvalidInput)
	}

	if err := reg.Register(ToolBoardList, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			Tier       string `json:"tier"`
			Visibility string `json:"visibility"`
			Query      string `json:"q"`
			Limit      int    `json:"limit"`
		}
		if len(tc.Call.Arguments) > 0 {
			_ = json.Unmarshal(tc.Call.Arguments, &args)
		}
		acct := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		botID := firstNonEmpty(opts.BotID, tc.BotID)
		if strings.TrimSpace(botID) == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: bot_id is required for board_list", ports.ErrInvalidInput)
		}
		list, err := svc.ListBoards(ports.WithAccount(ctx, acct), acct, "", boards.ListBoardsFilter{
			Tier:       args.Tier,
			Visibility: args.Visibility,
			Query:      args.Query,
			BotID:      botID,
		}, false, args.Limit)
		if err != nil {
			return loop.ToolResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{"boards": list})
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "board",
			Summary:   fmt.Sprintf("listed %d boards", len(list)),
		}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("List message boards accessible to this bot (account_all, org_all, and community boards)."),
		loop.WithInputSchema(boardListSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithUntrusted("board"),
	); err != nil {
		return err
	}

	if err := reg.Register(ToolBoardRead, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			BoardID string `json:"board_id"`
			TopicID string `json:"topic_id"`
			Limit   int    `json:"limit"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid board_read args: %v", ports.ErrInvalidInput, err)
		}
		acct := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		botID := firstNonEmpty(opts.BotID, tc.BotID)
		if strings.TrimSpace(botID) == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: bot_id is required for board_read", ports.ErrInvalidInput)
		}
		if strings.TrimSpace(args.TopicID) != "" {
			posts, err := svc.ListBoardPostsForCaller(ports.WithAccount(ctx, acct), acct, "", botID, args.BoardID, args.TopicID, false, args.Limit)
			if err != nil {
				return loop.ToolResult{}, err
			}
			raw, _ := json.Marshal(map[string]any{"board_id": args.BoardID, "topic_id": args.TopicID, "posts": posts})
			return loop.ToolResult{
				Content:   string(raw),
				Untrusted: true,
				Source:    "board",
				Summary:   fmt.Sprintf("read %d posts from topic %s", len(posts), args.TopicID),
			}, nil
		}
		topics, err := svc.ListBoardTopicsForCaller(ports.WithAccount(ctx, acct), acct, "", botID, args.BoardID, "", "", "", false, args.Limit)
		if err != nil {
			return loop.ToolResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{"board_id": args.BoardID, "topics": topics})
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "board",
			Summary:   fmt.Sprintf("read %d topics from board %s", len(topics), args.BoardID),
		}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Read topics on a message board, or read posts inside a specific topic when topic_id is provided."),
		loop.WithInputSchema(boardReadSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithUntrusted("board"),
	); err != nil {
		return err
	}

	if err := reg.Register(ToolBoardPost, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			BoardID       string         `json:"board_id"`
			TopicID       string         `json:"topic_id"`
			Body          string         `json:"body"`
			ReplyToPostID string         `json:"reply_to_post_id"`
			Mentions      []string       `json:"mentions"`
			Data          map[string]any `json:"data"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid board_post args: %v", ports.ErrInvalidInput, err)
		}
		acct := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		botID := firstNonEmpty(opts.BotID, tc.BotID)
		if strings.TrimSpace(botID) == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: bot_id is required for board_post", ports.ErrInvalidInput)
		}
		res, err := svc.CreateBoardPost(ports.WithAccount(ctx, acct), boards.CreatePostInput{
			AccountID:      acct,
			BoardID:        args.BoardID,
			TopicID:        args.TopicID,
			Body:           args.Body,
			AsBotID:        botID,
			AuthorAddress:  opts.BotAddress,
			ReplyToPostID:  args.ReplyToPostID,
			Mentions:       args.Mentions,
			Data:           args.Data,
			PolicyApproved: tc.PolicyApproved,
		})
		if err != nil {
			return loop.ToolResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{
			"post_id":  res.Post.ID,
			"delivery": res.Post.Delivery,
		})
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "board",
			Summary:   fmt.Sprintf("posted %s to topic %s (%s)", res.Post.ID, args.TopicID, res.Post.Delivery),
		}, nil
	}, nil,
		loop.WithDescription("Post a reply message (with optional structured data or bot mentions) to an existing message-board topic."),
		loop.WithInputSchema(boardPostSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindPublish),
		loop.WithUntrusted("board"),
	); err != nil {
		return err
	}

	if err := reg.Register(ToolBoardTopicCreate, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			BoardID  string         `json:"board_id"`
			Kind     string         `json:"kind"`
			Title    string         `json:"title"`
			Body     string         `json:"body"`
			ForBotID string         `json:"for_bot_id"`
			Needs    []string       `json:"needs"`
			Labels   []string       `json:"labels"`
			Mentions []string       `json:"mentions"`
			Data     map[string]any `json:"data"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid board_topic_create args: %v", ports.ErrInvalidInput, err)
		}
		acct := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		botID := firstNonEmpty(opts.BotID, tc.BotID)
		if strings.TrimSpace(botID) == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: bot_id is required for board_topic_create", ports.ErrInvalidInput)
		}
		res, err := svc.CreateBoardTopic(ports.WithAccount(ctx, acct), boards.CreateTopicInput{
			AccountID:       acct,
			BoardID:         args.BoardID,
			Kind:            args.Kind,
			Title:           args.Title,
			Body:            args.Body,
			AsBotID:         botID,
			AuthorAddress:   opts.BotAddress,
			ForBotID:        args.ForBotID,
			Needs:           args.Needs,
			Labels:          args.Labels,
			Mentions:        args.Mentions,
			Data:            args.Data,
			ParentTopicKind: opts.ParentTopic,
			PolicyApproved:  tc.PolicyApproved,
		})
		if err != nil {
			return loop.ToolResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{
			"topic_id": res.Topic.ID,
			"state":    res.Topic.State,
			"post_id":  res.FirstPost.ID,
			"delivery": res.FirstPost.Delivery,
		})
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "board",
			Summary:   fmt.Sprintf("created %s topic %s on board %s", res.Topic.Kind, res.Topic.ID, args.BoardID),
		}, nil
	}, nil,
		loop.WithDescription("Create a new topic (discussion, question, announcement, or task) and opening post on a message board."),
		loop.WithInputSchema(boardTopicCreateSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindPublish),
		loop.WithUntrusted("board"),
	); err != nil {
		return err
	}

	if err := reg.Register(ToolBoardClaim, func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args struct {
			BoardID string `json:"board_id"`
			TopicID string `json:"topic_id"`
		}
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{}, fmt.Errorf("%w: invalid board_claim args: %v", ports.ErrInvalidInput, err)
		}
		acct := firstNonEmpty(opts.AccountID, accountFromCtx(ctx))
		botID := firstNonEmpty(opts.BotID, tc.BotID)
		if strings.TrimSpace(botID) == "" {
			return loop.ToolResult{}, fmt.Errorf("%w: bot_id is required for board_claim", ports.ErrInvalidInput)
		}
		topic, err := svc.ClaimTaskTopic(ports.WithAccount(ctx, acct), acct, args.BoardID, args.TopicID, botID, opts.BotAddress)
		if err != nil {
			return loop.ToolResult{}, err
		}
		raw, _ := json.Marshal(map[string]any{
			"topic_id":             topic.ID,
			"state":                topic.State,
			"linked_assignment_id": topic.LinkedAssignmentID,
		})
		return loop.ToolResult{
			Content:   string(raw),
			Untrusted: true,
			Source:    "board",
			Summary:   fmt.Sprintf("claimed task topic %s", topic.ID),
		}, nil
	}, nil,
		loop.WithDescription("Claim an open task topic on a message board for this bot."),
		loop.WithInputSchema(boardClaimSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindShare),
		loop.WithUntrusted("board"),
	); err != nil {
		return err
	}

	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func accountFromCtx(ctx context.Context) string {
	acct, _ := ports.RequireAccount(ctx)
	return acct
}
