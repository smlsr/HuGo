package browserbackends

import (
	cryptorand "crypto/rand"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	ulidLength   = 26
	ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

type ulidGenerator struct {
	mu      sync.Mutex
	hasLast bool
	lastMS  uint64
	entropy [10]byte
}

var defaultULIDGen = &ulidGenerator{}

// NewULID generates a monotonic 26-character Crockford Base32 ULID using the
// current UTC millisecond timestamp and 80 bits of cryptographic randomness.
func NewULID() string {
	return newULIDAt(time.Now().UTC())
}

func newULIDAt(t time.Time) string {
	var ms uint64
	if raw := t.UTC().UnixMilli(); raw > 0 {
		ms = uint64(raw)
	}

	defaultULIDGen.mu.Lock()
	var ent [10]byte
	if defaultULIDGen.hasLast && ms == defaultULIDGen.lastMS {
		ent = defaultULIDGen.entropy
		carry := true
		for i := len(ent) - 1; i >= 0 && carry; i-- {
			ent[i]++
			carry = ent[i] == 0
		}
		if carry {
			ms++
			if _, err := cryptorand.Read(ent[:]); err != nil {
				defaultULIDGen.mu.Unlock()
				panic(fmt.Sprintf("browserbackends: crypto/rand failed: %v", err))
			}
		}
		defaultULIDGen.lastMS = ms
		defaultULIDGen.entropy = ent
	} else {
		if _, err := cryptorand.Read(ent[:]); err != nil {
			defaultULIDGen.mu.Unlock()
			panic(fmt.Sprintf("browserbackends: crypto/rand failed: %v", err))
		}
		defaultULIDGen.hasLast = true
		defaultULIDGen.lastMS = ms
		defaultULIDGen.entropy = ent
	}
	defaultULIDGen.mu.Unlock()

	var out [ulidLength]byte
	out[0] = ulidAlphabet[(ms>>45)&0x1f]
	out[1] = ulidAlphabet[(ms>>40)&0x1f]
	out[2] = ulidAlphabet[(ms>>35)&0x1f]
	out[3] = ulidAlphabet[(ms>>30)&0x1f]
	out[4] = ulidAlphabet[(ms>>25)&0x1f]
	out[5] = ulidAlphabet[(ms>>20)&0x1f]
	out[6] = ulidAlphabet[(ms>>15)&0x1f]
	out[7] = ulidAlphabet[(ms>>10)&0x1f]
	out[8] = ulidAlphabet[(ms>>5)&0x1f]
	out[9] = ulidAlphabet[ms&0x1f]

	hi := uint64(ent[0])<<32 | uint64(ent[1])<<24 | uint64(ent[2])<<16 | uint64(ent[3])<<8 | uint64(ent[4])
	lo := uint64(ent[5])<<32 | uint64(ent[6])<<24 | uint64(ent[7])<<16 | uint64(ent[8])<<8 | uint64(ent[9])

	out[10] = ulidAlphabet[(hi>>35)&0x1f]
	out[11] = ulidAlphabet[(hi>>30)&0x1f]
	out[12] = ulidAlphabet[(hi>>25)&0x1f]
	out[13] = ulidAlphabet[(hi>>20)&0x1f]
	out[14] = ulidAlphabet[(hi>>15)&0x1f]
	out[15] = ulidAlphabet[(hi>>10)&0x1f]
	out[16] = ulidAlphabet[(hi>>5)&0x1f]
	out[17] = ulidAlphabet[hi&0x1f]

	out[18] = ulidAlphabet[(lo>>35)&0x1f]
	out[19] = ulidAlphabet[(lo>>30)&0x1f]
	out[20] = ulidAlphabet[(lo>>25)&0x1f]
	out[21] = ulidAlphabet[(lo>>20)&0x1f]
	out[22] = ulidAlphabet[(lo>>15)&0x1f]
	out[23] = ulidAlphabet[(lo>>10)&0x1f]
	out[24] = ulidAlphabet[(lo>>5)&0x1f]
	out[25] = ulidAlphabet[lo&0x1f]

	return string(out[:])
}

// IsValidULID reports whether s is a syntactically valid 26-character Crockford
// Base32 ULID whose leading timestamp character does not overflow 48 bits.
func IsValidULID(s string) bool {
	if len(s) != ulidLength || s[0] > '7' {
		return false
	}
	for i := 0; i < ulidLength; i++ {
		if strings.IndexByte(ulidAlphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

func trimChar26(s string) string {
	return strings.TrimRight(s, " ")
}

func trimChar26Ptr(p *string) *string {
	if p == nil {
		return nil
	}
	v := trimChar26(*p)
	return &v
}

func normalizeTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

func normalizeTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC().Truncate(time.Microsecond)
	return &v
}

func optionalStringPtr(s string) *string {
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

// JSON stores a raw JSON document mapped to jsonb on PostgreSQL and text on SQLite.
type JSON json.RawMessage

// Value validates and encodes JSON as a UTF-8 string accepted by both Postgres
// jsonb and SQLite text columns.
func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, fmt.Errorf("browserbackends: json value must not be empty: %w", ports.ErrInvalidInput)
	}
	if !json.Valid(j) {
		return nil, fmt.Errorf("browserbackends: invalid json value: %w", ports.ErrInvalidInput)
	}
	return string(j), nil
}

// Scan decodes a Postgres jsonb or SQLite text value into JSON.
func (j *JSON) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*j = nil
		return nil
	case []byte:
		cp := make([]byte, len(v))
		copy(cp, v)
		*j = JSON(cp)
		return nil
	case string:
		*j = JSON([]byte(v))
		return nil
	default:
		return fmt.Errorf("browserbackends: unsupported json scan source %T", src)
	}
}

// MarshalJSON encodes j as raw JSON.
func (j JSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return json.RawMessage(j).MarshalJSON()
}

// UnmarshalJSON copies data into j.
func (j *JSON) UnmarshalJSON(data []byte) error {
	if j == nil {
		return errors.New("browserbackends: UnmarshalJSON on nil *JSON")
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	*j = JSON(cp)
	return nil
}

// GormDataType returns the logical GORM data type name.
func (JSON) GormDataType() string { return "json" }

// GormDBDataType selects jsonb on PostgreSQL and text on SQLite.
func (JSON) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectPostgres) {
		return "jsonb"
	}
	return "text"
}

// BrowserBackendRecord mirrors the browser_backends table (0010_browser_backends.sql).
// SecretEnc is omitted from JSON and redacted in slog output.
type BrowserBackendRecord struct {
	ID               string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID        string     `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	Name             string     `gorm:"column:name;type:text;not null" json:"name"`
	Kind             string     `gorm:"column:kind;type:text;not null" json:"kind"`
	RunsOn           string     `gorm:"column:runs_on;type:text;not null" json:"runs_on"`
	Enabled          bool       `gorm:"column:enabled;not null" json:"enabled"`
	EndpointURL      *string    `gorm:"column:endpoint_url;type:text" json:"endpoint_url,omitempty"`
	Config           JSON       `gorm:"column:config;not null" json:"config"`
	CredentialSource string     `gorm:"column:credential_source;type:text;not null" json:"credential_source"`
	SecretRef        *string    `gorm:"column:secret_ref;type:text" json:"secret_ref,omitempty"`
	SecretEnc        []byte     `gorm:"column:secret_enc" json:"-"`
	HasSecret        bool       `gorm:"column:has_secret;->" json:"has_secret"`
	Health           string     `gorm:"column:health;type:text;not null" json:"health"`
	LastProbedAt     *time.Time `gorm:"column:last_probed_at" json:"last_probed_at,omitempty"`
	Version          int64      `gorm:"column:version;not null" json:"version"`
	CreatedAt        time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt        time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
}

// TableName returns the SQL table name for BrowserBackendRecord.
func (BrowserBackendRecord) TableName() string { return "browser_backends" }

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC microseconds.
func (r *BrowserBackendRecord) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar26(r.ID)
	r.AccountID = trimChar26(r.AccountID)
	r.LastProbedAt = normalizeTimePtr(r.LastProbedAt)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	if len(r.SecretEnc) > 0 {
		r.HasSecret = true
	}
	return nil
}

// LogValue redacts SecretEnc so encrypted key material can never be emitted to structured logs.
func (r BrowserBackendRecord) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.String("account_id", r.AccountID),
		slog.String("name", r.Name),
		slog.String("kind", r.Kind),
		slog.String("runs_on", r.RunsOn),
		slog.Bool("enabled", r.Enabled),
		slog.Bool("has_secret", r.HasSecret || len(r.SecretEnc) > 0),
		slog.String("secret_enc", "[REDACTED]"),
		slog.String("health", r.Health),
		slog.Int64("version", r.Version),
	)
}

func (r BrowserBackendRecord) toPort() (ports.BrowserBackendConfig, error) {
	var cfgMap map[string]any
	if len(r.Config) > 0 {
		if err := json.Unmarshal(r.Config, &cfgMap); err != nil {
			return ports.BrowserBackendConfig{}, fmt.Errorf("browserbackends: decode config json: %w", err)
		}
		if len(cfgMap) == 0 {
			cfgMap = nil
		}
	}
	return ports.BrowserBackendConfig{
		ID:               r.ID,
		AccountID:        r.AccountID,
		Name:             r.Name,
		Kind:             ports.BrowserBackendKind(r.Kind),
		RunsOn:           ports.BrowserRunsOn(r.RunsOn),
		Enabled:          r.Enabled,
		EndpointURL:      derefString(r.EndpointURL),
		Config:           cfgMap,
		CredentialSource: ports.BrowserCredentialSource(r.CredentialSource),
		SecretRef:        derefString(r.SecretRef),
		HasSecret:        r.HasSecret || len(r.SecretEnc) > 0,
		Health:           ports.BrowserBackendHealthState(r.Health),
		LastProbedAt:     normalizeTimePtr(r.LastProbedAt),
		Version:          r.Version,
		CreatedAt:        normalizeTime(r.CreatedAt),
		UpdatedAt:        normalizeTime(r.UpdatedAt),
	}, nil
}

// BrowserRoutingPolicyRecord mirrors the browser_routing_policies table (0010_browser_backends.sql).
type BrowserRoutingPolicyRecord struct {
	ID              string    `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID       string    `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	BotID           *string   `gorm:"column:bot_id;type:char(26)" json:"bot_id,omitempty"`
	Mode            string    `gorm:"column:mode;type:text;not null" json:"mode"`
	BackendOrder    JSON      `gorm:"column:backend_order;not null" json:"backend_order"`
	OfflineFallback string    `gorm:"column:offline_fallback;type:text;not null" json:"offline_fallback"`
	SnapshotFirst   bool      `gorm:"column:snapshot_first;not null" json:"snapshot_first"`
	ScreenshotMode  string    `gorm:"column:screenshot_mode;type:text;not null" json:"screenshot_mode"`
	Version         int64     `gorm:"column:version;not null" json:"version"`
	UpdatedAt       time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

// TableName returns the SQL table name for BrowserRoutingPolicyRecord.
func (BrowserRoutingPolicyRecord) TableName() string { return "browser_routing_policies" }

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC microseconds.
func (r *BrowserRoutingPolicyRecord) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar26(r.ID)
	r.AccountID = trimChar26(r.AccountID)
	r.BotID = trimChar26Ptr(r.BotID)
	r.UpdatedAt = normalizeTime(r.UpdatedAt)
	return nil
}

func (r BrowserRoutingPolicyRecord) toPort() (ports.BrowserRoutingPolicy, error) {
	var order []ports.BrowserBackendKind
	if len(r.BackendOrder) > 0 {
		if err := json.Unmarshal(r.BackendOrder, &order); err != nil {
			return ports.BrowserRoutingPolicy{}, fmt.Errorf("browserbackends: decode backend_order json: %w", err)
		}
		if len(order) == 0 {
			order = nil
		}
	}
	return ports.BrowserRoutingPolicy{
		ID:              r.ID,
		AccountID:       r.AccountID,
		BotID:           derefString(r.BotID),
		Mode:            ports.BrowserRoutingMode(r.Mode),
		BackendOrder:    order,
		OfflineFallback: ports.BrowserOfflineFallback(r.OfflineFallback),
		SnapshotFirst:   r.SnapshotFirst,
		ScreenshotMode:  ports.BrowserScreenshotMode(r.ScreenshotMode),
		Version:         r.Version,
		UpdatedAt:       normalizeTime(r.UpdatedAt),
	}, nil
}

// BrowserRoutingRuleRecord mirrors the browser_routing_rules table (0010_browser_backends.sql).
type BrowserRoutingRuleRecord struct {
	ID                string    `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID         string    `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	PolicyID          string    `gorm:"column:policy_id;type:char(26);not null;index" json:"policy_id"`
	Priority          int       `gorm:"column:priority;not null" json:"priority"`
	DomainPattern     string    `gorm:"column:domain_pattern;type:text;not null" json:"domain_pattern"`
	Mode              string    `gorm:"column:mode;type:text;not null" json:"mode"`
	BackendOrder      JSON      `gorm:"column:backend_order;not null" json:"backend_order"`
	OfflineFallback   string    `gorm:"column:offline_fallback;type:text;not null" json:"offline_fallback"`
	StickyProxy       bool      `gorm:"column:sticky_proxy;not null" json:"sticky_proxy"`
	ProxyCountry      *string   `gorm:"column:proxy_country;type:text" json:"proxy_country,omitempty"`
	PersistentContext bool      `gorm:"column:persistent_context;not null" json:"persistent_context"`
	Locked            bool      `gorm:"column:locked;not null" json:"locked"`
	CreatedAt         time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the SQL table name for BrowserRoutingRuleRecord.
func (BrowserRoutingRuleRecord) TableName() string { return "browser_routing_rules" }

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC microseconds.
func (r *BrowserRoutingRuleRecord) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar26(r.ID)
	r.AccountID = trimChar26(r.AccountID)
	r.PolicyID = trimChar26(r.PolicyID)
	r.CreatedAt = normalizeTime(r.CreatedAt)
	return nil
}

func (r BrowserRoutingRuleRecord) toPort() (ports.BrowserRoutingRule, error) {
	var order []ports.BrowserBackendKind
	if len(r.BackendOrder) > 0 {
		if err := json.Unmarshal(r.BackendOrder, &order); err != nil {
			return ports.BrowserRoutingRule{}, fmt.Errorf("browserbackends: decode rule backend_order json: %w", err)
		}
		if len(order) == 0 {
			order = nil
		}
	}
	return ports.BrowserRoutingRule{
		ID:                r.ID,
		AccountID:         r.AccountID,
		PolicyID:          r.PolicyID,
		Priority:          r.Priority,
		DomainPattern:     r.DomainPattern,
		Mode:              ports.BrowserRoutingMode(r.Mode),
		BackendOrder:      order,
		OfflineFallback:   ports.BrowserOfflineFallback(r.OfflineFallback),
		StickyProxy:       r.StickyProxy,
		ProxyCountry:      derefString(r.ProxyCountry),
		PersistentContext: r.PersistentContext,
		Locked:            r.Locked,
		CreatedAt:         normalizeTime(r.CreatedAt),
	}, nil
}

// BrowserSessionRecord mirrors the browser_sessions table (0010_browser_backends.sql).
type BrowserSessionRecord struct {
	ID              string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID       string     `gorm:"column:account_id;type:char(26);not null;index" json:"account_id"`
	BotID           string     `gorm:"column:bot_id;type:char(26);not null;index" json:"bot_id"`
	RunID           *string    `gorm:"column:run_id;type:char(26)" json:"run_id,omitempty"`
	BackendID       string     `gorm:"column:backend_id;type:char(26);not null" json:"backend_id"`
	BackendKind     string     `gorm:"column:backend_kind;type:text;not null" json:"backend_kind"`
	Tier            string     `gorm:"column:tier;type:text;not null" json:"tier"`
	RemoteSessionID *string    `gorm:"column:remote_session_id;type:text" json:"remote_session_id,omitempty"`
	RemoteContextID *string    `gorm:"column:remote_context_id;type:text" json:"remote_context_id,omitempty"`
	SiteOrigin      *string    `gorm:"column:site_origin;type:text" json:"site_origin,omitempty"`
	State           string     `gorm:"column:state;type:text;not null" json:"state"`
	StartedAt       time.Time  `gorm:"column:started_at;not null" json:"started_at"`
	EndedAt         *time.Time `gorm:"column:ended_at" json:"ended_at,omitempty"`
}

// TableName returns the SQL table name for BrowserSessionRecord.
func (BrowserSessionRecord) TableName() string { return "browser_sessions" }

// BeforeCreate populates a ULID primary key and UTC StartedAt when unset.
func (r *BrowserSessionRecord) BeforeCreate(_ *gorm.DB) error {
	if strings.TrimSpace(r.ID) == "" {
		r.ID = NewULID()
	}
	if r.StartedAt.IsZero() {
		r.StartedAt = normalizeTime(time.Now().UTC())
	} else {
		r.StartedAt = normalizeTime(r.StartedAt)
	}
	r.EndedAt = normalizeTimePtr(r.EndedAt)
	return nil
}

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC microseconds.
func (r *BrowserSessionRecord) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar26(r.ID)
	r.AccountID = trimChar26(r.AccountID)
	r.BotID = trimChar26(r.BotID)
	r.RunID = trimChar26Ptr(r.RunID)
	r.BackendID = trimChar26(r.BackendID)
	r.StartedAt = normalizeTime(r.StartedAt)
	r.EndedAt = normalizeTimePtr(r.EndedAt)
	return nil
}

// SignInLiveViewRecord projects the additive Live View columns on sign_in_requests
// added by 0010_browser_backends.sql / bot/0003_browser_backends.sql.
type SignInLiveViewRecord struct {
	ID                string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	AccountID         string     `gorm:"column:account_id;type:char(26);not null" json:"account_id"`
	HandoffMode       string     `gorm:"column:handoff_mode;type:text;not null" json:"handoff_mode"`
	BackendKind       string     `gorm:"column:backend_kind;type:text;not null" json:"backend_kind"`
	LiveViewURLEnc    []byte     `gorm:"column:live_view_url_enc" json:"-"`
	LiveViewExpiresAt *time.Time `gorm:"column:live_view_expires_at" json:"live_view_expires_at,omitempty"`
}

// TableName returns the SQL table name for SignInLiveViewRecord.
func (SignInLiveViewRecord) TableName() string { return "sign_in_requests" }

// AfterFind trims Postgres char(26) padding and normalizes timestamps to UTC microseconds.
func (r *SignInLiveViewRecord) AfterFind(_ *gorm.DB) error {
	r.ID = trimChar26(r.ID)
	r.AccountID = trimChar26(r.AccountID)
	r.LiveViewExpiresAt = normalizeTimePtr(r.LiveViewExpiresAt)
	return nil
}

// LogValue redacts LiveViewURLEnc so encrypted Live View URLs can never leak into logs.
func (r SignInLiveViewRecord) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.String("account_id", r.AccountID),
		slog.String("handoff_mode", r.HandoffMode),
		slog.String("backend_kind", r.BackendKind),
		slog.Bool("has_live_view_url", len(r.LiveViewURLEnc) > 0),
		slog.String("live_view_url_enc", "[REDACTED]"),
	)
}
