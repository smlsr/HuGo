// Package ports defines the hexagonal port interfaces that decouple HUGO
// services from external infrastructure (databases, secret stores, object
// storage, message buses, tunnels, model drivers, computer providers, MCP
// sessions, and third-party adapters).
package ports

import (
	"context"
	"errors"
	"strings"
)

// Core sentinel errors returned by port implementations and mapped to HTTP
// problem+json statuses by internal/httpx.
var (
	// ErrNotFound indicates that the requested resource does not exist or is
	// owned by another account (mapped to HTTP 404 to prevent existence leaks).
	ErrNotFound = errors.New("ports: not found")

	// ErrConflict indicates a uniqueness violation, stale optimistic version,
	// duplicate registration, or idempotency key mismatch (mapped to HTTP 409).
	ErrConflict = errors.New("ports: conflict")

	// ErrInvalidInput indicates a malformed argument, invalid reference, or
	// schema constraint violation (mapped to HTTP 422).
	ErrInvalidInput = errors.New("ports: invalid input")

	// ErrMissingAccount indicates that a tenant-scoped port was called without
	// an account ID attached to the context via WithAccount.
	ErrMissingAccount = errors.New("ports: missing account in context")

	// ErrInsufficientBalance indicates that an account does not have enough
	// available credit balance to satisfy a BalanceLedger.Reserve request
	// (mapped to HTTP 402 Payment Required).
	ErrInsufficientBalance = errors.New("ports: insufficient balance")
)

const (
	// DefaultPageLimit is the default maximum number of items returned by Repo.List
	// when ListOpts.Limit is zero or negative.
	DefaultPageLimit = 50

	// MaxPageLimit is the upper bound enforced on ListOpts.Limit, matching the
	// OpenAPI Limit parameter contract.
	MaxPageLimit = 200
)

type accountContextKey struct{}

// WithAccount returns a derived context carrying accountID for tenant-scoped
// port operations. Passing a blank or whitespace-only accountID stores no
// account so RequireAccount still fails closed.
func WithAccount(ctx context.Context, accountID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(accountID)
	if trimmed == "" {
		return context.WithValue(ctx, accountContextKey{}, "")
	}
	return context.WithValue(ctx, accountContextKey{}, trimmed)
}

// AccountFromContext extracts the non-empty account ID from ctx. It returns
// ("", false) when ctx is nil or carries no account ID.
func AccountFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	id, ok := ctx.Value(accountContextKey{}).(string)
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// RequireAccount extracts the non-empty account ID from ctx or returns
// ErrMissingAccount when absent.
func RequireAccount(ctx context.Context) (string, error) {
	id, ok := AccountFromContext(ctx)
	if !ok {
		return "", ErrMissingAccount
	}
	return id, nil
}

// ListOpts configures cursor-based pagination and optional field filtering for
// Repo.List calls.
type ListOpts struct {
	// Cursor is the opaque pagination token returned in a prior Page.NextCursor.
	// An empty Cursor starts from the first item.
	Cursor string

	// Limit caps the number of items returned. Values <= 0 default to
	// DefaultPageLimit; values > MaxPageLimit are clamped to MaxPageLimit.
	Limit int

	// Filter specifies optional exact-match field predicates (for example
	// {"bot_id": "..."} or {"status": "open"}).
	Filter map[string]string
}

// NormalizeLimit resolves Limit against DefaultPageLimit and MaxPageLimit.
func (o ListOpts) NormalizeLimit() int {
	if o.Limit <= 0 {
		return DefaultPageLimit
	}
	if o.Limit > MaxPageLimit {
		return MaxPageLimit
	}
	return o.Limit
}

// Page holds one page of repository results and an optional continuation cursor.
type Page[T any] struct {
	// Items contains the page's entities in deterministic order.
	Items []T

	// NextCursor is non-empty when additional items exist after this page.
	NextCursor string
}

// Tx executes a callback inside an atomic database transaction. Implementations
// bind the active transaction to the context passed to fn so repositories and
// outbox writers participating in fn commit or roll back together. Returning a
// non-nil error or panicking rolls back all changes made within fn.
type Tx interface {
	InTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// Repo is the base CRUD and pagination contract for an aggregate of type T.
//
// Tenant-scoped implementations MUST resolve the account ID from ctx via
// RequireAccount and return ErrMissingAccount when absent. Reads and deletes
// targeting another account's entity MUST return ErrNotFound so existence is
// never leaked across tenants.
type Repo[T any] interface {
	Get(ctx context.Context, id string) (T, error)
	List(ctx context.Context, opts ListOpts) (Page[T], error)
	Put(ctx context.Context, item T) error
	Delete(ctx context.Context, id string) error
}

// VersionedRepo extends Repo with compare-and-swap writes checked against an
// entity's expected base version or revision. Implementations return ErrConflict
// when the stored version does not match baseVersion.
type VersionedRepo[T any] interface {
	Repo[T]
	PutIfVersion(ctx context.Context, item T, baseVersion int64) error
}

// FireClaimer atomically claims a routine fire ID (for example via
// INSERT ... ON CONFLICT DO NOTHING) so at most one scheduler starts a run for
// a given fire ID. Tenant-scoped implementations resolve the account ID from
// ctx via RequireAccount and return ErrMissingAccount when absent.
type FireClaimer[T any] interface {
	ClaimFire(ctx context.Context, run T) (won bool, err error)
}

// BalanceLedger performs transactional credit balance reservation, settlement,
// and release for metered inference and companion compute.
//
// Implementations resolve the account ID from ctx via RequireAccount
// (returning ErrMissingAccount when absent), reject non-positive reservation
// or release amounts and negative settlement amounts with ErrInvalidInput,
// return ErrInsufficientBalance when available balance is lower than the
// requested reservation, and return ErrConflict when releasing or settling
// more than is currently reserved.
type BalanceLedger interface {
	Reserve(ctx context.Context, amountMicros int64) error
	Settle(ctx context.Context, reservedMicros, actualMicros int64) error
	Release(ctx context.Context, amountMicros int64) error
}

// Per-aggregate repository interfaces corresponding to the schema groups in
// docs/spec/SCHEMA.md and docs/spec/PORTS.md. Each interface is generic over
// the owning store package's entity model and embeds Repo[T] so implementations
// pass the shared core conformance suite without coupling pkg/ports to GORM
// models or generated OpenAPI structs.

// --- 0001_core ---

// AccountRepo stores account (tenant/org) records (global scope).
type AccountRepo[T any] interface{ Repo[T] }

// UserRepo stores user identity records (global scope).
type UserRepo[T any] interface{ Repo[T] }

// MembershipRepo stores user-to-account membership records (tenant scope).
type MembershipRepo[T any] interface{ Repo[T] }

// GrantRepo stores role grant records (tenant scope).
type GrantRepo[T any] interface{ Repo[T] }

// SessionRepo stores active and revoked session records (global scope).
type SessionRepo[T any] interface{ Repo[T] }

// APIKeyRepo stores hashed account API key records (tenant scope).
type APIKeyRepo[T any] interface{ Repo[T] }

// OIDCProviderRepo stores per-account OIDC identity provider configurations (tenant scope).
type OIDCProviderRepo[T any] interface{ Repo[T] }

// SSOGroupMappingRepo stores IdP group-to-role mapping records (tenant scope).
type SSOGroupMappingRepo[T any] interface{ Repo[T] }

// PushTokenRepo stores mobile and web push notification tokens (tenant scope).
type PushTokenRepo[T any] interface{ Repo[T] }

// --- 0002_devices_sync ---

// DeviceRepo stores linked hugod and companion device records (tenant + bot scope).
type DeviceRepo[T any] interface{ Repo[T] }

// DeviceEventRepo stores synced per-device event log rows (tenant scope).
type DeviceEventRepo[T any] interface{ Repo[T] }

// CommandRepo stores cloud-to-bot command log rows (tenant + bot scope).
type CommandRepo[T any] interface{ Repo[T] }

// BotLeaseRepo stores active bot controller leases with fencing tokens (tenant scope).
type BotLeaseRepo[T any] interface{ Repo[T] }

// BlobMetaRepo stores content-addressed blob metadata rows (tenant scope).
type BlobMetaRepo[T any] interface{ Repo[T] }

// --- 0003_bots ---

// BotRepo stores bot configuration aggregates (tenant + bot scope).
type BotRepo[T any] interface{ Repo[T] }

// ChannelRepo stores multi-bot channel aggregates (tenant + bot scope).
type ChannelRepo[T any] interface{ Repo[T] }

// ConversationRepo stores conversation threads (tenant + bot scope).
type ConversationRepo[T any] interface{ Repo[T] }

// MessageRepo stores conversation messages (tenant + bot scope).
type MessageRepo[T any] interface{ Repo[T] }

// RunRepo stores bot execution run records (tenant + bot scope).
type RunRepo[T any] interface{ Repo[T] }

// ToolCallRepo stores tool invocation records for runs (tenant + bot scope).
type ToolCallRepo[T any] interface{ Repo[T] }

// AssignmentRepo stores bot-to-bot delegated assignment records (tenant + bot scope).
type AssignmentRepo[T any] interface{ Repo[T] }

// MemoryFileRepo stores versioned bot memory Markdown files (tenant + bot scope).
type MemoryFileRepo[T any] interface{ Repo[T] }

// MemoryJournalRepo stores memory change history rows for undo (tenant + bot scope).
type MemoryJournalRepo[T any] interface{ Repo[T] }

// --- 0004_approvals_audit ---

// ApprovalRepo stores policy approval cards and answers (tenant + bot scope).
type ApprovalRepo[T any] interface{ Repo[T] }

// PolicyRuleRepo stores CEL policy rule definitions (tenant + bot scope).
type PolicyRuleRepo[T any] interface{ Repo[T] }

// AuditEventRepo stores append-only hash-chained audit events (tenant + bot scope).
type AuditEventRepo[T any] interface{ Repo[T] }

// --- 0005_routines ---

// RoutineRepo stores scheduled and event-driven routines (tenant + bot scope).
type RoutineRepo[T any] interface{ Repo[T] }

// RoutineRunRepo stores routine fire records keyed by unique fire_id (tenant + bot scope).
type RoutineRunRepo[T any] interface{ Repo[T] }

// WebhookEndpointRepo stores per-routine incoming webhook endpoints (tenant scope).
type WebhookEndpointRepo[T any] interface{ Repo[T] }

// InboundEmailRepo stores inbound e-mail trigger records (tenant scope).
type InboundEmailRepo[T any] interface{ Repo[T] }

// --- 0006_mcp_skills_plugins ---

// MCPServerRepo stores configured MCP server definitions (tenant + bot scope).
type MCPServerRepo[T any] interface{ Repo[T] }

// SkillRepo stores authored, taught, and plugin skill definitions (tenant + bot scope).
type SkillRepo[T any] interface{ Repo[T] }

// TeachRecordingRepo stores teach-mode recording sessions (tenant + bot scope).
type TeachRecordingRepo[T any] interface{ Repo[T] }

// PluginInstallRepo stores installed plugin records per account (tenant + bot scope).
type PluginInstallRepo[T any] interface{ Repo[T] }

// RegistryPluginRepo stores published registry plugins and versions (global scope).
type RegistryPluginRepo[T any] interface{ Repo[T] }

// --- 0007_computers_plans ---

// ComputerRepo stores companion computer records (tenant + bot scope).
type ComputerRepo[T any] interface{ Repo[T] }

// SignInRequestRepo stores browser sign-in handoff requests (tenant + bot scope).
type SignInRequestRepo[T any] interface{ Repo[T] }

// PlanRepo stores subscription plan definitions (global scope).
type PlanRepo[T any] interface{ Repo[T] }

// EntitlementOverrideRepo stores per-account entitlement overrides (tenant scope).
type EntitlementOverrideRepo[T any] interface{ Repo[T] }

// KeyEscrowRepo stores device-encrypted escrowed secret blobs (tenant scope).
type KeyEscrowRepo[T any] interface{ Repo[T] }

// --- 0008_billing ---

// PriceListRepo stores metered model pricing rows (global scope).
type PriceListRepo[T any] interface{ Repo[T] }

// VirtualKeyRepo stores encrypted per-account Bifrost virtual keys (tenant scope).
type VirtualKeyRepo[T any] interface{ Repo[T] }

// CreditBalanceRepo stores per-account credit balances and reservations (tenant scope).
type CreditBalanceRepo[T any] interface{ Repo[T] }

// UsageLedgerRepo stores metered inference, computer, and storage usage entries (tenant scope).
type UsageLedgerRepo[T any] interface{ Repo[T] }

// InvoiceRepo stores billing period invoices (tenant scope).
type InvoiceRepo[T any] interface{ Repo[T] }
