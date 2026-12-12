// Package capabilities implements the dual-dialect GORM store (PostgreSQL 17
// and pure-Go SQLite via modernc.org/sqlite) for migration 0009_capabilities
// and bot/0002_capabilities: skill_files, skill_script_approvals, expanded
// assignments payload columns, knowledge_entries, knowledge_revisions,
// credentials, and credential_grants (CAP-DB-SCHEMA / CR-003).
package capabilities

import (
	"crypto/rand"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// --- Monotonic Crockford Base32 ULID generator (zero external deps) ---

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu      sync.Mutex
	ulidLastMS  uint64
	ulidLastRnd [10]byte
)

// NewULID returns a lexicographically sortable, strictly monotonic 26-character
// Crockford Base32 ULID.
func NewULID() string {
	ulidMu.Lock()
	defer ulidMu.Unlock()

	nowMS := uint64(time.Now().UTC().UnixMilli())
	var rnd [10]byte
	if nowMS <= ulidLastMS {
		nowMS = ulidLastMS
		rnd = ulidLastRnd
		carry := true
		for i := len(rnd) - 1; i >= 0 && carry; i-- {
			rnd[i]++
			carry = rnd[i] == 0
		}
		if carry {
			nowMS++
			if _, err := rand.Read(rnd[:]); err != nil {
				panic("capabilities: crypto/rand read failed: " + err.Error())
			}
		}
	} else {
		if _, err := rand.Read(rnd[:]); err != nil {
			panic("capabilities: crypto/rand read failed: " + err.Error())
		}
	}
	ulidLastMS = nowMS
	ulidLastRnd = rnd

	var b [16]byte
	b[0] = byte(nowMS >> 40)
	b[1] = byte(nowMS >> 32)
	b[2] = byte(nowMS >> 24)
	b[3] = byte(nowMS >> 16)
	b[4] = byte(nowMS >> 8)
	b[5] = byte(nowMS)
	copy(b[6:], rnd[:])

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

// --- JSON column types (jsonb on Postgres, TEXT on SQLite) ---

// JSONRaw stores non-null JSON payloads across Postgres jsonb and SQLite TEXT.
type JSONRaw json.RawMessage

func (j JSONRaw) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "{}", nil
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("%w: invalid json payload", ports.ErrInvalidInput)
	}
	return string(j), nil
}

func (j *JSONRaw) Scan(src any) error {
	if src == nil {
		*j = JSONRaw("{}")
		return nil
	}
	switch v := src.(type) {
	case []byte:
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSONRaw(cp)
		return nil
	case string:
		*j = JSONRaw([]byte(v))
		return nil
	default:
		return fmt.Errorf("%w: unsupported json scan type %T", ports.ErrInvalidInput, src)
	}
}

func (j JSONRaw) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("{}"), nil
	}
	return []byte(j), nil
}

func (j *JSONRaw) UnmarshalJSON(data []byte) error {
	if !json.Valid(data) {
		return fmt.Errorf("%w: invalid json payload", ports.ErrInvalidInput)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSONRaw(cp)
	return nil
}

// NullableJSONRaw stores optional JSON payloads across Postgres jsonb and SQLite TEXT.
type NullableJSONRaw []byte

func (j NullableJSONRaw) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("%w: invalid nullable json payload", ports.ErrInvalidInput)
	}
	return string(j), nil
}

func (j *NullableJSONRaw) Scan(src any) error {
	if src == nil {
		*j = nil
		return nil
	}
	switch v := src.(type) {
	case []byte:
		if len(v) == 0 {
			*j = nil
			return nil
		}
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = NullableJSONRaw(cp)
		return nil
	case string:
		if v == "" {
			*j = nil
			return nil
		}
		*j = NullableJSONRaw([]byte(v))
		return nil
	default:
		return fmt.Errorf("%w: unsupported nullable json scan type %T", ports.ErrInvalidInput, src)
	}
}

func (j NullableJSONRaw) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return []byte(j), nil
}

func (j *NullableJSONRaw) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*j = nil
		return nil
	}
	if !json.Valid(data) {
		return fmt.Errorf("%w: invalid nullable json payload", ports.ErrInvalidInput)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = NullableJSONRaw(cp)
	return nil
}

// --- Normalization helpers ---

func trimChar(s string) string {
	return strings.TrimRight(s, " ")
}

func trimCharPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := trimChar(*p)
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

// --- GORM Models (0009_capabilities.sql & bot/0002_capabilities.sql) ---

// SkillFile models a row in `skill_files`.
type SkillFile struct {
	SkillID     string    `gorm:"column:skill_id;primaryKey;size:26" json:"skill_id"`
	Revision    int       `gorm:"column:revision;primaryKey" json:"revision"`
	Path        string    `gorm:"column:path;primaryKey" json:"path"`
	AccountID   string    `gorm:"column:account_id;size:26;not null;index:idx_skill_files_account" json:"account_id"`
	BlobSHA     string    `gorm:"column:blob_sha;not null" json:"blob_sha"`
	Size        int64     `gorm:"column:size;not null" json:"size"`
	ContentType string    `gorm:"column:content_type;not null" json:"content_type"`
	Executable  bool      `gorm:"column:executable;not null" json:"executable"`
	SHA256      string    `gorm:"column:sha256;not null" json:"sha256"`
	CreatedAt   time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (SkillFile) TableName() string { return "skill_files" }

func (f *SkillFile) AfterFind(_ *gorm.DB) error {
	f.SkillID = trimChar(f.SkillID)
	f.AccountID = trimChar(f.AccountID)
	f.CreatedAt = normalizeTime(f.CreatedAt)
	return nil
}

func (f SkillFile) toPort() ports.SkillFile {
	return ports.SkillFile{
		SkillID:     f.SkillID,
		Revision:    f.Revision,
		Path:        f.Path,
		AccountID:   f.AccountID,
		BlobSHA:     f.BlobSHA,
		Size:        f.Size,
		ContentType: f.ContentType,
		Executable:  f.Executable,
		SHA256:      f.SHA256,
		CreatedAt:   f.CreatedAt,
	}
}

func skillFileFromPort(p ports.SkillFile) SkillFile {
	return SkillFile{
		SkillID:     p.SkillID,
		Revision:    p.Revision,
		Path:        p.Path,
		AccountID:   p.AccountID,
		BlobSHA:     p.BlobSHA,
		Size:        p.Size,
		ContentType: p.ContentType,
		Executable:  p.Executable,
		SHA256:      p.SHA256,
		CreatedAt:   normalizeTime(p.CreatedAt),
	}
}

// SkillScriptApproval models a row in `skill_script_approvals`.
type SkillScriptApproval struct {
	ID           string     `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID    string     `gorm:"column:account_id;size:26;not null;index:idx_skill_script_approvals_account" json:"account_id"`
	SkillID      string     `gorm:"column:skill_id;size:26;not null;index:idx_skill_script_approvals_skill_id" json:"skill_id"`
	ScriptPath   string     `gorm:"column:script_path;not null" json:"script_path"`
	ScriptSHA256 string     `gorm:"column:script_sha256;not null" json:"script_sha256"`
	Runtime      string     `gorm:"column:runtime;not null" json:"runtime"`
	ApprovedBy   string     `gorm:"column:approved_by;size:26;not null" json:"approved_by"`
	ApprovedAt   time.Time  `gorm:"column:approved_at;not null" json:"approved_at"`
	RevokedAt    *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
}

func (SkillScriptApproval) TableName() string { return "skill_script_approvals" }

func (a *SkillScriptApproval) BeforeCreate(_ *gorm.DB) error {
	if a.ID == "" {
		a.ID = NewULID()
	}
	return nil
}

func (a *SkillScriptApproval) AfterFind(_ *gorm.DB) error {
	a.ID = trimChar(a.ID)
	a.AccountID = trimChar(a.AccountID)
	a.SkillID = trimChar(a.SkillID)
	a.ApprovedBy = trimChar(a.ApprovedBy)
	a.ApprovedAt = normalizeTime(a.ApprovedAt)
	a.RevokedAt = normalizeTimePtr(a.RevokedAt)
	return nil
}

func (a SkillScriptApproval) toPort() ports.SkillScriptApproval {
	return ports.SkillScriptApproval{
		ID:           a.ID,
		AccountID:    a.AccountID,
		SkillID:      a.SkillID,
		ScriptPath:   a.ScriptPath,
		ScriptSHA256: a.ScriptSHA256,
		Runtime:      ports.SkillScriptRuntime(a.Runtime),
		ApprovedBy:   a.ApprovedBy,
		ApprovedAt:   a.ApprovedAt,
		RevokedAt:    normalizeTimePtr(a.RevokedAt),
	}
}

func skillApprovalFromPort(p ports.SkillScriptApproval) SkillScriptApproval {
	return SkillScriptApproval{
		ID:           p.ID,
		AccountID:    p.AccountID,
		SkillID:      p.SkillID,
		ScriptPath:   p.ScriptPath,
		ScriptSHA256: p.ScriptSHA256,
		Runtime:      string(p.Runtime),
		ApprovedBy:   p.ApprovedBy,
		ApprovedAt:   normalizeTime(p.ApprovedAt),
		RevokedAt:    normalizeTimePtr(p.RevokedAt),
	}
}

// AssignmentPayload projects the 5 expand-only A2A structured columns added to
// `assignments` by 0009_capabilities.sql / bot/0002_capabilities.sql (D-042).
type AssignmentPayload struct {
	ID                string          `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID         string          `gorm:"column:account_id;size:26;not null" json:"account_id"`
	Payload           NullableJSONRaw `gorm:"column:payload" json:"payload,omitempty"`
	ArtifactRefs      NullableJSONRaw `gorm:"column:artifact_refs" json:"artifact_refs,omitempty"`
	ResultData        NullableJSONRaw `gorm:"column:result_data" json:"result_data,omitempty"`
	ResultArtifacts   NullableJSONRaw `gorm:"column:result_artifacts" json:"result_artifacts,omitempty"`
	DelegatedByUserID *string         `gorm:"column:delegated_by_user_id;size:26" json:"delegated_by_user_id,omitempty"`
}

func (AssignmentPayload) TableName() string { return "assignments" }

func (a *AssignmentPayload) AfterFind(_ *gorm.DB) error {
	a.ID = trimChar(a.ID)
	a.AccountID = trimChar(a.AccountID)
	a.DelegatedByUserID = trimCharPtr(a.DelegatedByUserID)
	return nil
}

// KnowledgeEntry models a row in `knowledge_entries`.
type KnowledgeEntry struct {
	ID          string    `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID   string    `gorm:"column:account_id;size:26;not null;index:idx_knowledge_entries_account" json:"account_id"`
	Layer       string    `gorm:"column:layer;not null" json:"layer"`
	ScopeID     string    `gorm:"column:scope_id;not null" json:"scope_id"`
	Key         string    `gorm:"column:key;not null" json:"key"`
	Title       string    `gorm:"column:title;not null" json:"title"`
	Content     string    `gorm:"column:content;not null" json:"content"`
	Status      string    `gorm:"column:status;not null" json:"status"`
	Rev         int64     `gorm:"column:rev;not null" json:"rev"`
	SourceRunID *string   `gorm:"column:source_run_id;size:26" json:"source_run_id,omitempty"`
	SourceBotID *string   `gorm:"column:source_bot_id;size:26" json:"source_bot_id,omitempty"`
	UpdatedBy   string    `gorm:"column:updated_by;not null" json:"updated_by"`
	ApprovedBy  *string   `gorm:"column:approved_by;size:26" json:"approved_by,omitempty"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
	CreatedAt   time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (KnowledgeEntry) TableName() string { return "knowledge_entries" }

func (k *KnowledgeEntry) BeforeCreate(_ *gorm.DB) error {
	if k.ID == "" {
		k.ID = NewULID()
	}
	return nil
}

func (k *KnowledgeEntry) AfterFind(_ *gorm.DB) error {
	k.ID = trimChar(k.ID)
	k.AccountID = trimChar(k.AccountID)
	k.SourceRunID = trimCharPtr(k.SourceRunID)
	k.SourceBotID = trimCharPtr(k.SourceBotID)
	k.ApprovedBy = trimCharPtr(k.ApprovedBy)
	k.UpdatedAt = normalizeTime(k.UpdatedAt)
	k.CreatedAt = normalizeTime(k.CreatedAt)
	return nil
}

func (k KnowledgeEntry) toPort() ports.KnowledgeEntry {
	return ports.KnowledgeEntry{
		ID:          k.ID,
		AccountID:   k.AccountID,
		Layer:       ports.KnowledgeLayer(k.Layer),
		ScopeID:     k.ScopeID,
		Key:         k.Key,
		Title:       k.Title,
		Content:     k.Content,
		Status:      ports.KnowledgeStatus(k.Status),
		Rev:         k.Rev,
		SourceRunID: trimCharPtr(k.SourceRunID),
		SourceBotID: trimCharPtr(k.SourceBotID),
		UpdatedBy:   k.UpdatedBy,
		ApprovedBy:  trimCharPtr(k.ApprovedBy),
		UpdatedAt:   k.UpdatedAt,
		CreatedAt:   k.CreatedAt,
	}
}

func knowledgeEntryFromPort(p ports.KnowledgeEntry) KnowledgeEntry {
	return KnowledgeEntry{
		ID:          p.ID,
		AccountID:   p.AccountID,
		Layer:       string(p.Layer),
		ScopeID:     p.ScopeID,
		Key:         p.Key,
		Title:       p.Title,
		Content:     p.Content,
		Status:      string(p.Status),
		Rev:         p.Rev,
		SourceRunID: p.SourceRunID,
		SourceBotID: p.SourceBotID,
		UpdatedBy:   p.UpdatedBy,
		ApprovedBy:  p.ApprovedBy,
		UpdatedAt:   normalizeTime(p.UpdatedAt),
		CreatedAt:   normalizeTime(p.CreatedAt),
	}
}

// KnowledgeRevision models a row in `knowledge_revisions`.
type KnowledgeRevision struct {
	ID        string    `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID string    `gorm:"column:account_id;size:26;not null;index:idx_knowledge_revisions_account" json:"account_id"`
	EntryID   string    `gorm:"column:entry_id;size:26;not null;index:idx_knowledge_revisions_entry_id" json:"entry_id"`
	Layer     string    `gorm:"column:layer;not null" json:"layer"`
	ScopeID   string    `gorm:"column:scope_id;not null" json:"scope_id"`
	Key       string    `gorm:"column:key;not null" json:"key"`
	Rev       int64     `gorm:"column:rev;not null" json:"rev"`
	Before    *string   `gorm:"column:before" json:"before,omitempty"`
	After     string    `gorm:"column:after;not null" json:"after"`
	Summary   string    `gorm:"column:summary;not null" json:"summary"`
	RunID     *string   `gorm:"column:run_id;size:26" json:"run_id,omitempty"`
	Actor     string    `gorm:"column:actor;not null" json:"actor"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (KnowledgeRevision) TableName() string { return "knowledge_revisions" }

func (r *KnowledgeRevision) BeforeCreate(_ *gorm.DB) error {
	if r.ID == "" {
		r.ID = NewULID()
	}
	return nil
}

func (r *KnowledgeRevision) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.EntryID = trimChar(r.EntryID)
	r.RunID = trimCharPtr(r.RunID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	return nil
}

func (r KnowledgeRevision) toPort() ports.KnowledgeRevision {
	return ports.KnowledgeRevision{
		ID:        r.ID,
		AccountID: r.AccountID,
		EntryID:   r.EntryID,
		Layer:     ports.KnowledgeLayer(r.Layer),
		ScopeID:   r.ScopeID,
		Key:       r.Key,
		Rev:       r.Rev,
		Before:    r.Before,
		After:     r.After,
		Summary:   r.Summary,
		RunID:     trimCharPtr(r.RunID),
		Actor:     r.Actor,
		CreatedAt: r.CreatedAt,
	}
}

// Credential models a row in `credentials`. Ciphertext and DEKWrapped are
// tagged json:"-" and redacted by LogValue so encrypted blobs never leak into
// external JSON responses or structured logs (D-044).
type Credential struct {
	ID           string     `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID    string     `gorm:"column:account_id;size:26;not null;index:idx_credentials_account" json:"account_id"`
	Scope        string     `gorm:"column:scope;not null" json:"scope"`
	OwnerUserID  *string    `gorm:"column:owner_user_id;size:26" json:"owner_user_id,omitempty"`
	Name         string     `gorm:"column:name;not null" json:"name"`
	Kind         string     `gorm:"column:kind;not null" json:"kind"`
	SitePatterns JSONRaw    `gorm:"column:site_patterns;not null" json:"site_patterns"`
	UsernameHint *string    `gorm:"column:username_hint" json:"username_hint,omitempty"`
	Ciphertext   []byte     `gorm:"column:ciphertext;not null" json:"-"`
	DEKWrapped   []byte     `gorm:"column:dek_wrapped;not null" json:"-"`
	KeyVersion   string     `gorm:"column:key_version;not null" json:"key_version"`
	AllowedTools JSONRaw    `gorm:"column:allowed_tools;not null" json:"allowed_tools"`
	CreatedBy    string     `gorm:"column:created_by;size:26;not null" json:"created_by"`
	RotatedAt    *time.Time `gorm:"column:rotated_at" json:"rotated_at,omitempty"`
	LastUsedAt   *time.Time `gorm:"column:last_used_at" json:"last_used_at,omitempty"`
	RevokedAt    *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	Version      int64      `gorm:"column:version;not null" json:"version"`
	CreatedAt    time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

func (Credential) TableName() string { return "credentials" }

func (c *Credential) BeforeCreate(_ *gorm.DB) error {
	if c.ID == "" {
		c.ID = NewULID()
	}
	return nil
}

func (c *Credential) AfterFind(_ *gorm.DB) error {
	c.ID = trimChar(c.ID)
	c.AccountID = trimChar(c.AccountID)
	c.OwnerUserID = trimCharPtr(c.OwnerUserID)
	c.CreatedBy = trimChar(c.CreatedBy)
	c.RotatedAt = normalizeTimePtr(c.RotatedAt)
	c.LastUsedAt = normalizeTimePtr(c.LastUsedAt)
	c.RevokedAt = normalizeTimePtr(c.RevokedAt)
	c.CreatedAt = normalizeTime(c.CreatedAt)
	return nil
}

// LogValue redacts encrypted credential bytes from structured logs.
func (c Credential) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.String("account_id", c.AccountID),
		slog.String("scope", c.Scope),
		slog.String("name", c.Name),
		slog.String("kind", c.Kind),
		slog.String("key_version", c.KeyVersion),
		slog.Int64("version", c.Version),
		slog.String("ciphertext", "[REDACTED]"),
		slog.String("dek_wrapped", "[REDACTED]"),
	)
}

func (c Credential) toMeta(allowedBotIDs []string) (ports.CredentialMeta, error) {
	var patterns []string
	if len(c.SitePatterns) > 0 {
		if err := json.Unmarshal(c.SitePatterns, &patterns); err != nil {
			return ports.CredentialMeta{}, fmt.Errorf("%w: decode site_patterns", ports.ErrInvalidInput)
		}
	}
	var tools []string
	if len(c.AllowedTools) > 0 {
		if err := json.Unmarshal(c.AllowedTools, &tools); err != nil {
			return ports.CredentialMeta{}, fmt.Errorf("%w: decode allowed_tools", ports.ErrInvalidInput)
		}
	}
	return ports.CredentialMeta{
		ID:            c.ID,
		AccountID:     c.AccountID,
		Scope:         ports.CredentialScope(c.Scope),
		OwnerUserID:   trimCharPtr(c.OwnerUserID),
		Name:          c.Name,
		Kind:          ports.CredentialKind(c.Kind),
		SitePatterns:  patterns,
		UsernameHint:  c.UsernameHint,
		KeyVersion:    c.KeyVersion,
		AllowedTools:  tools,
		AllowedBotIDs: allowedBotIDs,
		CreatedBy:     c.CreatedBy,
		RotatedAt:     normalizeTimePtr(c.RotatedAt),
		LastUsedAt:    normalizeTimePtr(c.LastUsedAt),
		RevokedAt:     normalizeTimePtr(c.RevokedAt),
		Version:       c.Version,
		CreatedAt:     c.CreatedAt,
	}, nil
}

// CredentialGrant models a row in `credential_grants`.
type CredentialGrant struct {
	ID           string    `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID    string    `gorm:"column:account_id;size:26;not null;index:idx_credential_grants_account" json:"account_id"`
	CredentialID string    `gorm:"column:credential_id;size:26;not null;index:idx_credential_grants_credential_id" json:"credential_id"`
	BotID        string    `gorm:"column:bot_id;size:26;not null;index:idx_credential_grants_bot_id" json:"bot_id"`
	GrantedBy    string    `gorm:"column:granted_by;size:26;not null" json:"granted_by"`
	CreatedAt    time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (CredentialGrant) TableName() string { return "credential_grants" }

func (g *CredentialGrant) BeforeCreate(_ *gorm.DB) error {
	if g.ID == "" {
		g.ID = NewULID()
	}
	return nil
}

func (g *CredentialGrant) AfterFind(_ *gorm.DB) error {
	g.ID = trimChar(g.ID)
	g.AccountID = trimChar(g.AccountID)
	g.CredentialID = trimChar(g.CredentialID)
	g.BotID = trimChar(g.BotID)
	g.GrantedBy = trimChar(g.GrantedBy)
	g.CreatedAt = normalizeTime(g.CreatedAt)
	return nil
}

func (g CredentialGrant) toPort() ports.CredentialGrant {
	return ports.CredentialGrant{
		ID:           g.ID,
		AccountID:    g.AccountID,
		CredentialID: g.CredentialID,
		BotID:        g.BotID,
		GrantedBy:    g.GrantedBy,
		CreatedAt:    g.CreatedAt,
	}
}

// --- Static DSN error classification (never echoes credentials or raw driver messages) ---

func classifyOpenError(err error) string {
	if err == nil {
		return ""
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Sprintf("postgres server error (SQLSTATE %s)", pgErr.Code)
	}
	if errors.Is(err, os.ErrPermission) {
		return "permission denied"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "database path does not exist"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns lookup failed"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "network i/o timeout"
		}
		return "network error"
	}
	return "invalid configuration or driver error"
}
