package modelprofiles

import (
	"context"
	"crypto/rand"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const crockfordBase32 = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var ulidMu sync.Mutex
var ulidLastMS uint64
var ulidLastRand [10]byte

// NewULID generates a 26-character monotonic Crockford Base32 ULID.
func NewULID() string {
	return newULIDAt(time.Now().UTC())
}

func newULIDAt(ts time.Time) string {
	ms := uint64(ts.UnixMilli())

	ulidMu.Lock()
	var rnd [10]byte
	if ms == ulidLastMS {
		rnd = ulidLastRand
		for i := len(rnd) - 1; i >= 0; i-- {
			rnd[i]++
			if rnd[i] != 0 {
				break
			}
		}
	} else {
		_, _ = rand.Read(rnd[:])
		ulidLastMS = ms
	}
	ulidLastRand = rnd
	ulidMu.Unlock()

	var out [26]byte
	out[0] = crockfordBase32[(ms>>45)&0x1F]
	out[1] = crockfordBase32[(ms>>40)&0x1F]
	out[2] = crockfordBase32[(ms>>35)&0x1F]
	out[3] = crockfordBase32[(ms>>30)&0x1F]
	out[4] = crockfordBase32[(ms>>25)&0x1F]
	out[5] = crockfordBase32[(ms>>20)&0x1F]
	out[6] = crockfordBase32[(ms>>15)&0x1F]
	out[7] = crockfordBase32[(ms>>10)&0x1F]
	out[8] = crockfordBase32[(ms>>5)&0x1F]
	out[9] = crockfordBase32[ms&0x1F]

	out[10] = crockfordBase32[(rnd[0]&0xF8)>>3]
	out[11] = crockfordBase32[((rnd[0]&0x07)<<2)|((rnd[1]&0xC0)>>6)]
	out[12] = crockfordBase32[(rnd[1]&0x3E)>>1]
	out[13] = crockfordBase32[((rnd[1]&0x01)<<4)|((rnd[2]&0xF0)>>4)]
	out[14] = crockfordBase32[((rnd[2]&0x0F)<<1)|((rnd[3]&0x80)>>7)]
	out[15] = crockfordBase32[(rnd[3]&0x7C)>>2]
	out[16] = crockfordBase32[((rnd[3]&0x03)<<3)|((rnd[4]&0xE0)>>5)]
	out[17] = crockfordBase32[rnd[4]&0x1F]
	out[18] = crockfordBase32[(rnd[5]&0xF8)>>3]
	out[19] = crockfordBase32[((rnd[5]&0x07)<<2)|((rnd[6]&0xC0)>>6)]
	out[20] = crockfordBase32[(rnd[6]&0x3E)>>1]
	out[21] = crockfordBase32[((rnd[6]&0x01)<<4)|((rnd[7]&0xF0)>>4)]
	out[22] = crockfordBase32[((rnd[7]&0x0F)<<1)|((rnd[8]&0x80)>>7)]
	out[23] = crockfordBase32[(rnd[8]&0x7C)>>2]
	out[24] = crockfordBase32[((rnd[8]&0x03)<<3)|((rnd[9]&0xE0)>>5)]
	out[25] = crockfordBase32[rnd[9]&0x1F]
	return string(out[:])
}

// StringSliceJSON stores a []string as a JSON array in Postgres jsonb and SQLite TEXT.
type StringSliceJSON []string

// Value implements driver.Valuer.
func (s StringSliceJSON) Value() (driver.Value, error) {
	if len(s) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal([]string(s))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan implements sql.Scanner.
func (s *StringSliceJSON) Scan(src any) error {
	if src == nil {
		*s = nil
		return nil
	}
	var raw []byte
	switch v := src.(type) {
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("modelprofiles: unsupported StringSliceJSON scan type %T", src)
	}
	if len(raw) == 0 {
		*s = nil
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*s = StringSliceJSON(out)
	return nil
}

// SelectionModeSliceJSON stores []modelselect.SelectionMode as a JSON array.
type SelectionModeSliceJSON []modelselect.SelectionMode

// Value implements driver.Valuer.
func (s SelectionModeSliceJSON) Value() (driver.Value, error) {
	if len(s) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal([]modelselect.SelectionMode(s))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Scan implements sql.Scanner.
func (s *SelectionModeSliceJSON) Scan(src any) error {
	if src == nil {
		*s = nil
		return nil
	}
	var raw []byte
	switch v := src.(type) {
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("modelprofiles: unsupported SelectionModeSliceJSON scan type %T", src)
	}
	if len(raw) == 0 {
		*s = nil
		return nil
	}
	var out []modelselect.SelectionMode
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*s = SelectionModeSliceJSON(out)
	return nil
}

// ModelProfileRow maps to the model_profiles table (0016 / bot 0006).
type ModelProfileRow struct {
	ID                     string     `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID              string     `gorm:"column:account_id;size:26;not null" json:"account_id"`
	Scope                  string     `gorm:"column:scope;not null" json:"scope"`
	OwnerUserID            string     `gorm:"column:owner_user_id;size:26;not null" json:"owner_user_id"`
	BotID                  *string    `gorm:"column:bot_id;size:26" json:"bot_id,omitempty"`
	Name                   string     `gorm:"column:name;not null" json:"name"`
	Slug                   string     `gorm:"column:slug;not null" json:"slug"`
	Description            *string    `gorm:"column:description" json:"description,omitempty"`
	Instructions           string     `gorm:"column:instructions;not null" json:"instructions"`
	FallbackModelRef       string     `gorm:"column:fallback_model_ref;not null" json:"fallback_model_ref"`
	DefaultReasoningEffort string     `gorm:"column:default_reasoning_effort;not null" json:"default_reasoning_effort"`
	IsDefault              bool       `gorm:"column:is_default;not null" json:"is_default"`
	LockedByOrg            bool       `gorm:"column:locked_by_org;not null" json:"locked_by_org"`
	Version                int64      `gorm:"column:version;not null" json:"version"`
	CreatedAt              time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt              time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
	DeletedAt              *time.Time `gorm:"column:deleted_at" json:"deleted_at,omitempty"`
}

// TableName binds ModelProfileRow to model_profiles.
func (ModelProfileRow) TableName() string { return "model_profiles" }

// AfterFind trims Postgres char(26) right-padding and normalizes timestamps.
func (r *ModelProfileRow) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.OwnerUserID = trimChar(r.OwnerUserID)
	r.BotID = trimCharPtr(r.BotID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	r.DeletedAt = normalizeTimePtr(r.DeletedAt)
	return nil
}

func (r ModelProfileRow) toPort() modelselect.ModelProfile {
	return modelselect.ModelProfile{
		ID:                     r.ID,
		AccountID:              r.AccountID,
		Scope:                  modelselect.ProfileScope(r.Scope),
		OwnerUserID:            r.OwnerUserID,
		BotID:                  derefString(r.BotID),
		Name:                   r.Name,
		Slug:                   r.Slug,
		Description:            derefString(r.Description),
		Instructions:           r.Instructions,
		FallbackModelRef:       r.FallbackModelRef,
		DefaultReasoningEffort: modelselect.ReasoningEffort(r.DefaultReasoningEffort),
		IsDefault:              r.IsDefault,
		LockedByOrg:            r.LockedByOrg,
		Version:                r.Version,
		CreatedAt:              normalizeTime(r.CreatedAt),
		UpdatedAt:              normalizeTime(r.UpdatedAt),
		DeletedAt:              normalizeTimePtr(r.DeletedAt),
	}
}

func modelProfileRowFromPort(p modelselect.ModelProfile) ModelProfileRow {
	return ModelProfileRow{
		ID:                     p.ID,
		AccountID:              p.AccountID,
		Scope:                  string(p.Scope),
		OwnerUserID:            p.OwnerUserID,
		BotID:                  nullableString(p.BotID),
		Name:                   p.Name,
		Slug:                   p.Slug,
		Description:            nullableString(p.Description),
		Instructions:           p.Instructions,
		FallbackModelRef:       p.FallbackModelRef,
		DefaultReasoningEffort: string(p.DefaultReasoningEffort),
		IsDefault:              p.IsDefault,
		LockedByOrg:            p.LockedByOrg,
		Version:                p.Version,
		CreatedAt:              normalizeTime(p.CreatedAt),
		UpdatedAt:              normalizeTime(p.UpdatedAt),
		DeletedAt:              normalizeTimePtr(p.DeletedAt),
	}
}

// AccountModelPolicyRow maps to the account_model_policies table (0016 / bot 0006).
type AccountModelPolicyRow struct {
	ID                     string                 `gorm:"column:id;primaryKey;size:26" json:"id"`
	AccountID              string                 `gorm:"column:account_id;size:26;not null" json:"account_id"`
	BotID                  *string                `gorm:"column:bot_id;size:26" json:"bot_id,omitempty"`
	RoleName               *string                `gorm:"column:role_name" json:"role_name,omitempty"`
	LockMode               string                 `gorm:"column:lock_mode;not null" json:"lock_mode"`
	LockedProfileID        *string                `gorm:"column:locked_profile_id;size:26" json:"locked_profile_id,omitempty"`
	DefaultCloudModel      *string                `gorm:"column:default_cloud_model" json:"default_cloud_model,omitempty"`
	AllowedModes           SelectionModeSliceJSON `gorm:"column:allowed_modes;not null" json:"allowed_modes"`
	AllowCustomProfileText bool                   `gorm:"column:allow_custom_profile_text;not null" json:"allow_custom_profile_text"`
	AllowLocalBYOK         bool                   `gorm:"column:allow_local_byok;not null" json:"allow_local_byok"`
	AllowedCloudModels     StringSliceJSON        `gorm:"column:allowed_cloud_models;not null" json:"allowed_cloud_models"`
	AllowedLocalProviders  StringSliceJSON        `gorm:"column:allowed_local_providers;not null" json:"allowed_local_providers"`
	MaxReasoningEffort     string                 `gorm:"column:max_reasoning_effort;not null" json:"max_reasoning_effort"`
	MaxCostTier            string                 `gorm:"column:max_cost_tier;not null" json:"max_cost_tier"`
	Version                int64                  `gorm:"column:version;not null" json:"version"`
	UpdatedBy              *string                `gorm:"column:updated_by;size:26" json:"updated_by,omitempty"`
	UpdatedAt              time.Time              `gorm:"column:updated_at;not null" json:"updated_at"`
}

// TableName binds AccountModelPolicyRow to account_model_policies.
func (AccountModelPolicyRow) TableName() string { return "account_model_policies" }

// AfterFind trims Postgres char(26) right-padding and normalizes timestamps.
func (r *AccountModelPolicyRow) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar(r.ID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimCharPtr(r.BotID)
	r.LockedProfileID = trimCharPtr(r.LockedProfileID)
	r.UpdatedBy = trimCharPtr(r.UpdatedBy)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

func (r AccountModelPolicyRow) toPort() modelselect.AccountModelPolicy {
	var modes []modelselect.SelectionMode
	if len(r.AllowedModes) > 0 {
		modes = append([]modelselect.SelectionMode(nil), r.AllowedModes...)
	}
	var cloudModels []string
	if len(r.AllowedCloudModels) > 0 {
		cloudModels = append([]string(nil), r.AllowedCloudModels...)
	}
	var localProviders []string
	if len(r.AllowedLocalProviders) > 0 {
		localProviders = append([]string(nil), r.AllowedLocalProviders...)
	}
	return modelselect.AccountModelPolicy{
		ID:                     r.ID,
		AccountID:              r.AccountID,
		BotID:                  derefString(r.BotID),
		RoleName:               derefString(r.RoleName),
		LockMode:               modelselect.LockMode(r.LockMode),
		LockedProfileID:        derefString(r.LockedProfileID),
		DefaultCloudModel:      derefString(r.DefaultCloudModel),
		AllowedModes:           modes,
		AllowCustomProfileText: r.AllowCustomProfileText,
		AllowLocalBYOK:         r.AllowLocalBYOK,
		AllowedCloudModels:     cloudModels,
		AllowedLocalProviders:  localProviders,
		MaxReasoningEffort:     modelselect.ReasoningEffort(r.MaxReasoningEffort),
		MaxCostTier:            modelselect.CostTier(r.MaxCostTier),
		Version:                r.Version,
		UpdatedBy:              derefString(r.UpdatedBy),
		UpdatedAt:              normalizeTime(r.UpdatedAt),
	}
}

func accountModelPolicyRowFromPort(p modelselect.AccountModelPolicy) AccountModelPolicyRow {
	var modes SelectionModeSliceJSON
	if len(p.AllowedModes) > 0 {
		modes = append(SelectionModeSliceJSON(nil), p.AllowedModes...)
	}
	var cloudModels StringSliceJSON
	if len(p.AllowedCloudModels) > 0 {
		cloudModels = append(StringSliceJSON(nil), p.AllowedCloudModels...)
	}
	var localProviders StringSliceJSON
	if len(p.AllowedLocalProviders) > 0 {
		localProviders = append(StringSliceJSON(nil), p.AllowedLocalProviders...)
	}
	return AccountModelPolicyRow{
		ID:                     p.ID,
		AccountID:              p.AccountID,
		BotID:                  nullableString(p.BotID),
		RoleName:               nullableString(p.RoleName),
		LockMode:               string(p.LockMode),
		LockedProfileID:        nullableString(p.LockedProfileID),
		DefaultCloudModel:      nullableString(p.DefaultCloudModel),
		AllowedModes:           modes,
		AllowCustomProfileText: p.AllowCustomProfileText,
		AllowLocalBYOK:         p.AllowLocalBYOK,
		AllowedCloudModels:     cloudModels,
		AllowedLocalProviders:  localProviders,
		MaxReasoningEffort:     string(p.MaxReasoningEffort),
		MaxCostTier:            string(p.MaxCostTier),
		Version:                p.Version,
		UpdatedBy:              nullableString(p.UpdatedBy),
		UpdatedAt:              normalizeTime(p.UpdatedAt),
	}
}

// SelectionReceiptRow maps to the model_selection_receipts table (0016 / bot 0006).
type SelectionReceiptRow struct {
	SelectionID     string    `gorm:"column:selection_id;primaryKey;size:26" json:"selection_id"`
	AccountID       string    `gorm:"column:account_id;size:26;not null" json:"account_id"`
	BotID           string    `gorm:"column:bot_id;size:26;not null" json:"bot_id"`
	ConversationID  string    `gorm:"column:conversation_id;size:26;not null" json:"conversation_id"`
	RunID           *string   `gorm:"column:run_id;size:26" json:"run_id,omitempty"`
	ActorUserID     string    `gorm:"column:actor_user_id;size:26;not null" json:"actor_user_id"`
	ModeRequested   string    `gorm:"column:mode_requested;not null" json:"mode_requested"`
	ProfileID       *string   `gorm:"column:profile_id;size:26" json:"profile_id,omitempty"`
	ResolvedTarget  string    `gorm:"column:resolved_target;not null" json:"resolved_target"`
	ProviderScope   string    `gorm:"column:provider_scope;not null" json:"provider_scope"`
	ReasoningEffort string    `gorm:"column:reasoning_effort;not null" json:"reasoning_effort"`
	Complexity      string    `gorm:"column:complexity;not null" json:"complexity"`
	DecisionSource  string    `gorm:"column:decision_source;not null" json:"decision_source"`
	RationaleShort  *string   `gorm:"column:rationale_short" json:"rationale_short,omitempty"`
	RouterLatencyMS int       `gorm:"column:router_latency_ms;not null" json:"router_latency_ms"`
	CreatedAt       time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName binds SelectionReceiptRow to model_selection_receipts.
func (SelectionReceiptRow) TableName() string { return "model_selection_receipts" }

// AfterFind trims Postgres char(26) right-padding and normalizes timestamps.
func (r *SelectionReceiptRow) AfterFind(_ *gorm.DB) error {
	r.SelectionID = trimChar(r.SelectionID)
	r.AccountID = trimChar(r.AccountID)
	r.BotID = trimChar(r.BotID)
	r.ConversationID = trimChar(r.ConversationID)
	r.RunID = trimCharPtr(r.RunID)
	r.ActorUserID = trimChar(r.ActorUserID)
	r.ProfileID = trimCharPtr(r.ProfileID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	return nil
}

func (r SelectionReceiptRow) toPort() modelselect.SelectionReceipt {
	return modelselect.SelectionReceipt{
		SelectionID:     r.SelectionID,
		AccountID:       r.AccountID,
		BotID:           r.BotID,
		ConversationID:  r.ConversationID,
		RunID:           derefString(r.RunID),
		ActorUserID:     r.ActorUserID,
		ModeRequested:   modelselect.SelectionMode(r.ModeRequested),
		ProfileID:       derefString(r.ProfileID),
		ResolvedTarget:  r.ResolvedTarget,
		ProviderScope:   modelselect.ProviderScope(r.ProviderScope),
		ReasoningEffort: modelselect.ReasoningEffort(r.ReasoningEffort),
		Complexity:      modelselect.ComplexityTier(r.Complexity),
		DecisionSource:  modelselect.DecisionSource(r.DecisionSource),
		RationaleShort:  derefString(r.RationaleShort),
		RouterLatencyMS: r.RouterLatencyMS,
		CreatedAt:       normalizeTime(r.CreatedAt),
	}
}

func selectionReceiptRowFromPort(p modelselect.SelectionReceipt) SelectionReceiptRow {
	return SelectionReceiptRow{
		SelectionID:     p.SelectionID,
		AccountID:       p.AccountID,
		BotID:           p.BotID,
		ConversationID:  p.ConversationID,
		RunID:           nullableString(p.RunID),
		ActorUserID:     p.ActorUserID,
		ModeRequested:   string(p.ModeRequested),
		ProfileID:       nullableString(p.ProfileID),
		ResolvedTarget:  p.ResolvedTarget,
		ProviderScope:   string(p.ProviderScope),
		ReasoningEffort: string(p.ReasoningEffort),
		Complexity:      string(p.Complexity),
		DecisionSource:  string(p.DecisionSource),
		RationaleShort:  nullableString(p.RationaleShort),
		RouterLatencyMS: p.RouterLatencyMS,
		CreatedAt:       normalizeTime(p.CreatedAt),
	}
}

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

func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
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

// classifyOpenError maps driver/network open errors to fixed static phrases so
// connection strings, credentials, or query options are never echoed in logs or errors.
func classifyOpenError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "connection timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "connection canceled"
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code := pgErr.Code
		if len(code) == 5 && isASCIIAlnum(code) {
			return "postgres server error (SQLSTATE " + code + ")"
		}
		return "postgres server error (SQLSTATE unknown)"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "dns lookup failed"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection refused"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "network i/o timeout"
		}
		return "network error"
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "database path does not exist"
	}
	if errors.Is(err, fs.ErrPermission) {
		return "permission denied"
	}
	return "invalid configuration or driver error"
}

func isASCIIAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}
