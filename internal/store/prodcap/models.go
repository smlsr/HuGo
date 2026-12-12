package prodcap

import (
	"crypto/rand"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu       sync.Mutex
	ulidLastMS   uint64
	ulidLastRand [10]byte
)

// NewULID generates a monotonically increasing 26-character Crockford Base32 ULID.
func NewULID() string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	ms := uint64(time.Now().UTC().UnixMilli())
	if ms == ulidLastMS {
		carry := true
		for i := len(ulidLastRand) - 1; i >= 0 && carry; i-- {
			ulidLastRand[i]++
			carry = ulidLastRand[i] == 0
		}
	} else {
		ulidLastMS = ms
		if _, err := rand.Read(ulidLastRand[:]); err != nil {
			for i := range ulidLastRand {
				ulidLastRand[i] = byte((ms >> (uint(i) * 4)) ^ uint64(i*31+7))
			}
		}
	}

	var b [16]byte
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	copy(b[6:], ulidLastRand[:])

	var out [26]byte
	out[0] = crockfordAlphabet[(b[0]&224)>>5]
	out[1] = crockfordAlphabet[b[0]&31]
	out[2] = crockfordAlphabet[(b[1]&248)>>3]
	out[3] = crockfordAlphabet[((b[1]&7)<<2)|((b[2]&192)>>6)]
	out[4] = crockfordAlphabet[(b[2]&62)>>1]
	out[5] = crockfordAlphabet[((b[2]&1)<<4)|((b[3]&240)>>4)]
	out[6] = crockfordAlphabet[((b[3]&15)<<1)|((b[4]&128)>>7)]
	out[7] = crockfordAlphabet[(b[4]&124)>>2]
	out[8] = crockfordAlphabet[((b[4]&3)<<3)|((b[5]&224)>>5)]
	out[9] = crockfordAlphabet[b[5]&31]
	out[10] = crockfordAlphabet[(b[6]&248)>>3]
	out[11] = crockfordAlphabet[((b[6]&7)<<2)|((b[7]&192)>>6)]
	out[12] = crockfordAlphabet[(b[7]&62)>>1]
	out[13] = crockfordAlphabet[((b[7]&1)<<4)|((b[8]&240)>>4)]
	out[14] = crockfordAlphabet[((b[8]&15)<<1)|((b[9]&128)>>7)]
	out[15] = crockfordAlphabet[(b[9]&124)>>2]
	out[16] = crockfordAlphabet[((b[9]&3)<<3)|((b[10]&224)>>5)]
	out[17] = crockfordAlphabet[b[10]&31]
	out[18] = crockfordAlphabet[(b[11]&248)>>3]
	out[19] = crockfordAlphabet[((b[11]&7)<<2)|((b[12]&192)>>6)]
	out[20] = crockfordAlphabet[(b[12]&62)>>1]
	out[21] = crockfordAlphabet[((b[12]&1)<<4)|((b[13]&240)>>4)]
	out[22] = crockfordAlphabet[((b[13]&15)<<1)|((b[14]&128)>>7)]
	out[23] = crockfordAlphabet[(b[14]&124)>>2]
	out[24] = crockfordAlphabet[((b[14]&3)<<3)|((b[15]&224)>>5)]
	out[25] = crockfordAlphabet[b[15]&31]
	return string(out[:])
}

// JSONText wraps canonical JSON text stored in PostgreSQL jsonb or SQLite TEXT.
type JSONText string

// Value implements driver.Valuer.
func (j JSONText) Value() (driver.Value, error) {
	if strings.TrimSpace(string(j)) == "" {
		return "{}", nil
	}
	return string(j), nil
}

// Scan implements sql.Scanner.
func (j *JSONText) Scan(value any) error {
	if value == nil {
		*j = ""
		return nil
	}
	switch v := value.(type) {
	case []byte:
		*j = JSONText(string(v))
	case string:
		*j = JSONText(v)
	default:
		return fmt.Errorf("prodcap: cannot scan %T into JSONText", value)
	}
	return nil
}

// GormDBDataType selects jsonb on PostgreSQL and text on SQLite.
func (JSONText) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == "postgres" {
		return "jsonb"
	}
	return "text"
}

func trimChar(s string) string {
	return strings.TrimRight(s, " ")
}

func trimCharPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimRight(*p, " ")
	return &v
}

func normalizeTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Microsecond)
}

func normalizeTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := normalizeTime(*t)
	return &v
}

func normalizeJSON(raw JSONText, fallback string) (JSONText, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return JSONText(fallback), nil
	}
	if !json.Valid([]byte(trimmed)) {
		return "", fmt.Errorf("invalid JSON payload")
	}
	return JSONText(trimmed), nil
}

// --- 1. client_version_policies (global) ---

// ClientVersionPolicyRow maps the global client_version_policies table.
type ClientVersionPolicyRow struct {
	Platform            string    `gorm:"column:platform;primaryKey"`
	MinSupportedVersion string    `gorm:"column:min_supported_version;not null"`
	RecommendedVersion  string    `gorm:"column:recommended_version;not null"`
	ForceUpdate         bool      `gorm:"column:force_update;not null"`
	UpdateURL           string    `gorm:"column:update_url;not null"`
	ReleaseNotesURL     *string   `gorm:"column:release_notes_url"`
	Message             *string   `gorm:"column:message"`
	UpdatedBy           string    `gorm:"column:updated_by;not null"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null"`
}

// TableName returns "client_version_policies".
func (ClientVersionPolicyRow) TableName() string { return "client_version_policies" }

// AfterFind normalizes timestamps to UTC microseconds.
func (r *ClientVersionPolicyRow) AfterFind(_ *gorm.DB) error {
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

// --- 2. routines additive workflow columns (tenant + bot) ---

// RoutineWorkflow represents the tenant-scoped CR-009 additive columns on routines.
type RoutineWorkflow struct {
	ID               string  `gorm:"column:id;primaryKey"`
	AccountID        string  `gorm:"column:account_id;not null"`
	BotID            string  `gorm:"column:bot_id;not null"`
	Name             string  `gorm:"column:name;not null"`
	WorkflowMode     string  `gorm:"column:workflow_mode;not null"`
	BriefingTemplate *string `gorm:"column:briefing_template"`
}

// TableName returns "routines".
func (RoutineWorkflow) TableName() string { return "routines" }

// AfterFind trims Postgres char(26) padding on ULID columns.
func (r *RoutineWorkflow) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimChar(r.BotID)
	return nil
}

// --- 3. routine_steps (tenant + bot, RLS) ---

// RoutineStep maps the tenant-scoped routine_steps table.
type RoutineStep struct {
	ID           string    `gorm:"column:id;primaryKey"`
	AccountID    string    `gorm:"column:account_id;not null"`
	RoutineID    string    `gorm:"column:routine_id;not null"`
	StepKey      string    `gorm:"column:step_key;not null"`
	Title        string    `gorm:"column:title;not null"`
	StepOrder    int       `gorm:"column:step_order;not null"`
	DependsOn    JSONText  `gorm:"column:depends_on;not null"`
	ConditionCEL *string   `gorm:"column:condition_cel"`
	ToolOrPrompt JSONText  `gorm:"column:tool_or_prompt;not null"`
	TimeoutSec   int       `gorm:"column:timeout_sec;not null"`
	RetryPolicy  JSONText  `gorm:"column:retry_policy;not null"`
	OnFailure    string    `gorm:"column:on_failure;not null"`
	CreatedAt    time.Time `gorm:"column:created_at;not null"`
}

// TableName returns "routine_steps".
func (RoutineStep) TableName() string { return "routine_steps" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *RoutineStep) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.RoutineID = trimChar(r.RoutineID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	return nil
}

// --- 4. routine_step_runs (tenant + bot, RLS) ---

// RoutineStepRun maps the tenant-scoped routine_step_runs table.
type RoutineStepRun struct {
	ID            string     `gorm:"column:id;primaryKey"`
	AccountID     string     `gorm:"column:account_id;not null"`
	FireID        string     `gorm:"column:fire_id;not null"`
	RoutineID     string     `gorm:"column:routine_id;not null"`
	StepID        string     `gorm:"column:step_id;not null"`
	Status        string     `gorm:"column:status;not null"`
	Attempt       int        `gorm:"column:attempt;not null"`
	OutputBlobSHA *string    `gorm:"column:output_blob_sha"`
	OutputSummary *string    `gorm:"column:output_summary"`
	ErrorCode     *string    `gorm:"column:error_code"`
	StartedAt     *time.Time `gorm:"column:started_at"`
	FinishedAt    *time.Time `gorm:"column:finished_at"`
}

// TableName returns "routine_step_runs".
func (RoutineStepRun) TableName() string { return "routine_step_runs" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *RoutineStepRun) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.RoutineID = trimChar(r.RoutineID)
	r.StepID = trimChar(r.StepID)
	r.StartedAt = normalizeTimePtr(r.StartedAt)
	r.FinishedAt = normalizeTimePtr(r.FinishedAt)
	return nil
}

// --- 5. research_bundles (tenant + bot, RLS) ---

// ResearchBundle maps the tenant-scoped research_bundles table.
type ResearchBundle struct {
	ID              string    `gorm:"column:id;primaryKey"`
	AccountID       string    `gorm:"column:account_id;not null"`
	BotID           string    `gorm:"column:bot_id;not null"`
	ConversationID  *string   `gorm:"column:conversation_id"`
	RunID           *string   `gorm:"column:run_id"`
	Title           string    `gorm:"column:title;not null"`
	Query           string    `gorm:"column:query;not null"`
	Status          string    `gorm:"column:status;not null"`
	SubQuestions    JSONText  `gorm:"column:sub_questions;not null"`
	Contradictions  JSONText  `gorm:"column:contradictions;not null"`
	ArtifactBlobSHA *string   `gorm:"column:artifact_blob_sha"`
	ArtifactFormat  string    `gorm:"column:artifact_format;not null"`
	StorageTier     string    `gorm:"column:storage_tier;not null"`
	CreatedAt       time.Time `gorm:"column:created_at;not null"`
	UpdatedAt       time.Time `gorm:"column:updated_at;not null"`
}

// TableName returns "research_bundles".
func (ResearchBundle) TableName() string { return "research_bundles" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *ResearchBundle) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimChar(r.BotID)
	r.ConversationID = trimCharPtr(r.ConversationID)
	r.RunID = trimCharPtr(r.RunID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

// --- 6. gatherer_sources (tenant + bot, RLS) ---

// GathererSource maps the tenant-scoped gatherer_sources table.
type GathererSource struct {
	ID              string    `gorm:"column:id;primaryKey"`
	AccountID       string    `gorm:"column:account_id;not null"`
	BundleID        string    `gorm:"column:bundle_id;not null"`
	SourceKind      string    `gorm:"column:source_kind;not null"`
	URI             string    `gorm:"column:uri;not null"`
	Title           *string   `gorm:"column:title"`
	SnapshotBlobSHA *string   `gorm:"column:snapshot_blob_sha"`
	ContentHash     *string   `gorm:"column:content_hash"`
	Tainted         bool      `gorm:"column:tainted;not null"`
	FetchedAt       time.Time `gorm:"column:fetched_at;not null"`
}

// TableName returns "gatherer_sources".
func (GathererSource) TableName() string { return "gatherer_sources" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *GathererSource) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BundleID = trimChar(r.BundleID)
	r.FetchedAt = normalizeTime(r.FetchedAt)
	return nil
}

// --- 7. gatherer_notes (tenant + bot, RLS) ---

// GathererNote maps the tenant-scoped gatherer_notes table.
type GathererNote struct {
	ID             string    `gorm:"column:id;primaryKey"`
	AccountID      string    `gorm:"column:account_id;not null"`
	BundleID       string    `gorm:"column:bundle_id;not null"`
	SourceID       *string   `gorm:"column:source_id"`
	SubQuestionIdx int       `gorm:"column:sub_question_idx;not null"`
	Claim          string    `gorm:"column:claim;not null"`
	Excerpt        string    `gorm:"column:excerpt;not null"`
	Confidence     string    `gorm:"column:confidence;not null"`
	CreatedAt      time.Time `gorm:"column:created_at;not null"`
}

// TableName returns "gatherer_notes".
func (GathererNote) TableName() string { return "gatherer_notes" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *GathererNote) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BundleID = trimChar(r.BundleID)
	r.SourceID = trimCharPtr(r.SourceID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	return nil
}

// LogValue redacts untrusted excerpt text in structured logs.
func (r GathererNote) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.String("account_id", r.AccountID),
		slog.String("bundle_id", r.BundleID),
		slog.String("confidence", r.Confidence),
		slog.String("excerpt", "[REDACTED]"),
	)
}

// --- 8. mfa_site_policies (tenant + bot, RLS) ---

// MFASitePolicy maps the tenant-scoped mfa_site_policies table.
type MFASitePolicy struct {
	ID                     string    `gorm:"column:id;primaryKey"`
	AccountID              string    `gorm:"column:account_id;not null"`
	BotID                  *string   `gorm:"column:bot_id"`
	Domain                 string    `gorm:"column:domain;not null"`
	PreferLocalHostProfile bool      `gorm:"column:prefer_local_host_profile;not null"`
	VaultTOTPSecretID      *string   `gorm:"column:vault_totp_secret_id"`
	AllowMailOTPMatch      bool      `gorm:"column:allow_mail_otp_match;not null"`
	AllowSMSOTPMatch       bool      `gorm:"column:allow_sms_otp_match;not null"`
	OTPSenderAllowlist     JSONText  `gorm:"column:otp_sender_allowlist;not null"`
	OTPWindowSec           int       `gorm:"column:otp_window_sec;not null"`
	MaxAttempts            int       `gorm:"column:max_attempts;not null"`
	UpdatedAt              time.Time `gorm:"column:updated_at;not null"`
}

// TableName returns "mfa_site_policies".
func (MFASitePolicy) TableName() string { return "mfa_site_policies" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *MFASitePolicy) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimCharPtr(r.BotID)
	r.VaultTOTPSecretID = trimCharPtr(r.VaultTOTPSecretID)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

// LogValue redacts vault secret identifiers so secret references do not leak into logs.
func (r MFASitePolicy) LogValue() slog.Value {
	hasVault := r.VaultTOTPSecretID != nil && *r.VaultTOTPSecretID != ""
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.String("account_id", r.AccountID),
		slog.String("domain", r.Domain),
		slog.Bool("has_vault_totp", hasVault),
		slog.Bool("allow_mail_otp", r.AllowMailOTPMatch),
		slog.Bool("allow_sms_otp", r.AllowSMSOTPMatch),
		slog.Int("max_attempts", r.MaxAttempts),
	)
}

// --- 9. storage_policies (tenant + bot, RLS) ---

// StoragePolicy maps the tenant-scoped storage_policies table.
type StoragePolicy struct {
	ID                  string    `gorm:"column:id;primaryKey"`
	AccountID           string    `gorm:"column:account_id;not null"`
	DeviceID            string    `gorm:"column:device_id;not null"`
	DefaultTier         string    `gorm:"column:default_tier;not null"`
	CacheCapBytes       int64     `gorm:"column:cache_cap_bytes;not null"`
	EvictionPolicy      string    `gorm:"column:eviction_policy;not null"`
	ProtectAuthProfiles bool      `gorm:"column:protect_auth_profiles;not null"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null"`
}

// TableName returns "storage_policies".
func (StoragePolicy) TableName() string { return "storage_policies" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *StoragePolicy) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.DeviceID = trimChar(r.DeviceID)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

// --- 10. storage_object_tiers (tenant + bot, RLS) ---

// StorageObjectTier maps the tenant-scoped storage_object_tiers table.
type StorageObjectTier struct {
	ID             string    `gorm:"column:id;primaryKey"`
	AccountID      string    `gorm:"column:account_id;not null"`
	DeviceID       string    `gorm:"column:device_id;not null"`
	BlobSHA        string    `gorm:"column:blob_sha;not null"`
	Category       string    `gorm:"column:category;not null"`
	Tier           string    `gorm:"column:tier;not null"`
	SizeBytes      int64     `gorm:"column:size_bytes;not null"`
	Pinned         bool      `gorm:"column:pinned;not null"`
	CloudSynced    bool      `gorm:"column:cloud_synced;not null"`
	LastAccessedAt time.Time `gorm:"column:last_accessed_at;not null"`
}

// TableName returns "storage_object_tiers".
func (StorageObjectTier) TableName() string { return "storage_object_tiers" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *StorageObjectTier) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.DeviceID = trimChar(r.DeviceID)
	r.LastAccessedAt = normalizeTime(r.LastAccessedAt)
	return nil
}

// --- 11. known_connector_directory (global) ---

// KnownConnectorEntry maps the global known_connector_directory table.
type KnownConnectorEntry struct {
	ID            string    `gorm:"column:id;primaryKey"`
	DomainPattern string    `gorm:"column:domain_pattern;not null"`
	VendorName    string    `gorm:"column:vendor_name;not null"`
	ConnectorKind string    `gorm:"column:connector_kind;not null"`
	EndpointURL   string    `gorm:"column:endpoint_url;not null"`
	Transport     string    `gorm:"column:transport;not null"`
	AuthMethod    string    `gorm:"column:auth_method;not null"`
	TrustTier     string    `gorm:"column:trust_tier;not null"`
	Capabilities  JSONText  `gorm:"column:capabilities;not null"`
	Signature     string    `gorm:"column:signature;not null"`
	UpdatedAt     time.Time `gorm:"column:updated_at;not null"`
}

// TableName returns "known_connector_directory".
func (KnownConnectorEntry) TableName() string { return "known_connector_directory" }

// AfterFind normalizes timestamps.
func (r *KnownConnectorEntry) AfterFind(_ *gorm.DB) error {
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

// --- 12. integration_domain_policies (tenant + bot, RLS) ---

// IntegrationDomainPolicy maps the tenant-scoped integration_domain_policies table.
type IntegrationDomainPolicy struct {
	ID                 string    `gorm:"column:id;primaryKey"`
	AccountID          string    `gorm:"column:account_id;not null"`
	BotID              *string   `gorm:"column:bot_id"`
	Domain             string    `gorm:"column:domain;not null"`
	RoutingMode        string    `gorm:"column:routing_mode;not null"`
	DeniedConnectors   JSONText  `gorm:"column:denied_connectors;not null"`
	ApprovedConnectors JSONText  `gorm:"column:approved_connectors;not null"`
	Reason             *string   `gorm:"column:reason"`
	UpdatedBy          string    `gorm:"column:updated_by;not null"`
	UpdatedAt          time.Time `gorm:"column:updated_at;not null"`
}

// TableName returns "integration_domain_policies".
func (IntegrationDomainPolicy) TableName() string { return "integration_domain_policies" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *IntegrationDomainPolicy) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimCharPtr(r.BotID)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

// --- 13. discovered_integrations (tenant + bot, RLS) ---

// DiscoveredIntegration maps the tenant-scoped discovered_integrations table.
type DiscoveredIntegration struct {
	ID             string    `gorm:"column:id;primaryKey"`
	AccountID      string    `gorm:"column:account_id;not null"`
	Domain         string    `gorm:"column:domain;not null"`
	Protocol       string    `gorm:"column:protocol;not null"`
	EndpointURL    string    `gorm:"column:endpoint_url;not null"`
	OriginVerified bool      `gorm:"column:origin_verified;not null"`
	DNSSECValid    *bool     `gorm:"column:dnssec_valid"`
	TrustTier      string    `gorm:"column:trust_tier;not null"`
	Status         string    `gorm:"column:status;not null"`
	Metadata       JSONText  `gorm:"column:metadata;not null"`
	DiscoveredAt   time.Time `gorm:"column:discovered_at;not null"`
	ExpiresAt      time.Time `gorm:"column:expires_at;not null"`
}

// TableName returns "discovered_integrations".
func (DiscoveredIntegration) TableName() string { return "discovered_integrations" }

// AfterFind trims char(26) ULID fields and normalizes timestamps.
func (r *DiscoveredIntegration) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.DiscoveredAt = normalizeTime(r.DiscoveredAt)
	r.ExpiresAt = normalizeTime(r.ExpiresAt)
	return nil
}
