package notifications

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	_ Store             = (*MemoryStore)(nil)
	_ CrossTenantLookup = (*MemoryStore)(nil)
)

// MemoryStore is a thread-safe in-memory implementation of Store and
// CrossTenantLookup enforcing strict tenant isolation (ports.RequireAccount).
type MemoryStore struct {
	mu            sync.RWMutex
	clock         ports.Clock
	notifications map[string]Notification           // keyed by id
	deliveries    map[string][]NotificationDelivery // keyed by notification_id
	idempotency   map[string]string                 // keyed by account_id + ":" + key -> notif id
	endpoints     map[string][]ports.NotificationEndpoint
	members       map[string]map[string]struct{} // keyed by account_id -> user_id set
}

// NewMemoryStore constructs an empty MemoryStore.
func NewMemoryStore(clock ports.Clock) *MemoryStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryStore{
		clock:         clock,
		notifications: make(map[string]Notification),
		deliveries:    make(map[string][]NotificationDelivery),
		idempotency:   make(map[string]string),
		endpoints:     make(map[string][]ports.NotificationEndpoint),
		members:       make(map[string]map[string]struct{}),
	}
}

// AddMember records userID as a member of accountID for UserInAccount checks.
func (m *MemoryStore) AddMember(accountID, userID string) {
	acctID := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acctID == "" || uid == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.members[acctID] == nil {
		m.members[acctID] = make(map[string]struct{})
	}
	m.members[acctID][uid] = struct{}{}
}

// RegisterEndpoint adds or replaces an endpoint for accountID in memory.
func (m *MemoryStore) RegisterEndpoint(accountID string, ep ports.NotificationEndpoint) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ep.AccountID = accountID
	if ep.EndpointKind == ports.NotificationEndpointKindCompanion {
		ep.EligibleForNotifications = false
		ep.NotificationsEnabled = false
		ep.PushRegistered = false
		ep.PushToken = ""
	} else {
		ep.EligibleForNotifications = ep.EndpointKind.IsHumanAttended() && ep.NotificationsEnabled
	}
	list := m.endpoints[accountID]
	for i := range list {
		if ep.DeviceID != "" && list[i].DeviceID == ep.DeviceID && list[i].PushTokenID == ep.PushTokenID {
			list[i] = ep
			m.endpoints[accountID] = list
			return
		}
	}
	m.endpoints[accountID] = append(list, ep)
}

func (m *MemoryStore) CreateNotificationWithDeliveries(ctx context.Context, notif Notification, deliveries []NotificationDelivery) (Notification, []NotificationDelivery, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	notif.AccountID = acctID
	if notif.CreatedAt.IsZero() {
		notif.CreatedAt = m.clock.Now().UTC()
	}
	notif.normalize()

	if notif.IdempotencyKey != nil && strings.TrimSpace(*notif.IdempotencyKey) != "" {
		ikey := acctID + ":" + strings.TrimSpace(*notif.IdempotencyKey)
		if _, exists := m.idempotency[ikey]; exists {
			return Notification{}, nil, ports.ErrConflict
		}
		m.idempotency[ikey] = notif.ID
	}

	cpDelivs := make([]NotificationDelivery, len(deliveries))
	for i, d := range deliveries {
		d.AccountID = acctID
		d.NotificationID = notif.ID
		if d.AttemptedAt.IsZero() {
			d.AttemptedAt = notif.CreatedAt
		}
		d.normalize()
		cpDelivs[i] = d
	}

	m.notifications[notif.ID] = cloneNotification(notif)
	m.deliveries[notif.ID] = slices.Clone(cpDelivs)
	return cloneNotification(notif), slices.Clone(cpDelivs), nil
}

func (m *MemoryStore) FindByIdempotencyKey(ctx context.Context, key string) (Notification, []NotificationDelivery, bool, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, false, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Notification{}, nil, false, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	id, ok := m.idempotency[acctID+":"+key]
	if !ok {
		return Notification{}, nil, false, nil
	}
	n, exists := m.notifications[id]
	if !exists || n.AccountID != acctID {
		return Notification{}, nil, false, nil
	}
	return cloneNotification(n), slices.Clone(m.deliveries[id]), true, nil
}

func visibleToViewer(n Notification, viewer Viewer) bool {
	if n.TargetUserID == nil || strings.TrimSpace(*n.TargetUserID) == "" {
		return true
	}
	uid := strings.TrimSpace(viewer.UserID)
	return uid != "" && *n.TargetUserID == uid
}

func (m *MemoryStore) GetNotification(ctx context.Context, id string, viewer Viewer) (Notification, []NotificationDelivery, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	n, ok := m.notifications[id]
	if !ok || n.AccountID != acctID || !visibleToViewer(n, viewer) {
		return Notification{}, nil, ports.ErrNotFound
	}
	return cloneNotification(n), slices.Clone(m.deliveries[id]), nil
}

func (m *MemoryStore) ListNotifications(ctx context.Context, opts ListNotificationsOpts) (ports.Page[Notification], error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[Notification]{}, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = ports.DefaultPageLimit
	}
	if limit > ports.MaxPageLimit {
		limit = ports.MaxPageLimit
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	cur := strings.TrimSpace(opts.Cursor)

	var matching []Notification
	for _, n := range m.notifications {
		if n.AccountID != acctID {
			continue
		}
		if !visibleToViewer(n, opts.Viewer) {
			continue
		}
		if opts.UnreadOnly && n.ReadAt != nil {
			continue
		}
		if cur != "" && n.ID >= cur {
			continue
		}
		matching = append(matching, cloneNotification(n))
	}
	sort.Slice(matching, func(i, j int) bool {
		return matching[i].ID > matching[j].ID
	})

	var nextCursor string
	if len(matching) > limit {
		nextCursor = matching[limit-1].ID
		matching = matching[:limit]
	}
	return ports.Page[Notification]{
		Items:      matching,
		NextCursor: nextCursor,
	}, nil
}

func (m *MemoryStore) MarkRead(ctx context.Context, id string, viewer Viewer, readAt time.Time) (Notification, []NotificationDelivery, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Notification{}, nil, err
	}
	if readAt.IsZero() {
		readAt = m.clock.Now().UTC()
	}
	readAt = normTime(readAt)

	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.notifications[id]
	if !ok || n.AccountID != acctID || !visibleToViewer(n, viewer) {
		return Notification{}, nil, ports.ErrNotFound
	}
	if n.ReadAt == nil {
		t := readAt
		n.ReadAt = &t
		m.notifications[id] = n
	}
	return cloneNotification(n), slices.Clone(m.deliveries[id]), nil
}

func (m *MemoryStore) ListEndpoints(ctx context.Context, userID string) ([]ports.NotificationEndpoint, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	uid := strings.TrimSpace(userID)
	var out []ports.NotificationEndpoint
	for _, ep := range m.endpoints[acctID] {
		if uid != "" && ep.EndpointKind != ports.NotificationEndpointKindCompanion && ep.UserID != "" && ep.UserID != uid {
			continue
		}
		out = append(out, ep)
	}
	return out, nil
}

func (m *MemoryStore) ResolveDeviceEndpoint(ctx context.Context, deviceID string) (ports.NotificationEndpoint, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.NotificationEndpoint{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ports.NotificationEndpoint{}, ports.ErrNotFound
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	var (
		best  ports.NotificationEndpoint
		found bool
	)
	for _, ep := range m.endpoints[acctID] {
		if ep.DeviceID != deviceID {
			continue
		}
		if ep.EndpointKind == ports.NotificationEndpointKindCompanion {
			return ep, nil
		}
		if !found {
			best = ep
			found = true
			continue
		}
		// Match SQL ordering `notifications_enabled DESC, created_at DESC, id DESC`:
		// an enabled token beats a newer disabled token; equal states prefer the
		// most recently registered entry.
		if ep.NotificationsEnabled && !best.NotificationsEnabled {
			best = ep
		} else if ep.NotificationsEnabled == best.NotificationsEnabled {
			best = ep
		}
	}
	if !found {
		return ports.NotificationEndpoint{}, ports.ErrNotFound
	}
	return best, nil
}

func (m *MemoryStore) UserInAccount(ctx context.Context, userID string) (bool, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	if set, ok := m.members[acctID]; ok {
		if _, exists := set[uid]; exists {
			return true, nil
		}
	}
	for _, ep := range m.endpoints[acctID] {
		if ep.UserID == uid {
			return true, nil
		}
	}
	return false, nil
}

func (m *MemoryStore) LookupNotificationAccount(_ context.Context, id string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	n, ok := m.notifications[id]
	if !ok {
		return "", false, nil
	}
	return n.AccountID, true, nil
}

func (m *MemoryStore) LookupDeviceAccount(_ context.Context, deviceID string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for acctID, eps := range m.endpoints {
		for _, ep := range eps {
			if ep.DeviceID == deviceID {
				return acctID, true, nil
			}
		}
	}
	return "", false, nil
}

func cloneNotification(n Notification) Notification {
	cp := n
	cp.TargetUserID = cloneStringPtr(n.TargetUserID)
	cp.TargetDeviceID = cloneStringPtr(n.TargetDeviceID)
	cp.IconURL = cloneStringPtr(n.IconURL)
	cp.ImageURL = cloneStringPtr(n.ImageURL)
	cp.ActionURL = cloneStringPtr(n.ActionURL)
	cp.Category = cloneStringPtr(n.Category)
	cp.IdempotencyKey = cloneStringPtr(n.IdempotencyKey)
	if n.Metadata != nil {
		cp.Metadata = JSONMap(maps.Clone(n.Metadata))
	}
	cp.ReadAt = normTimePtr(n.ReadAt)
	return cp
}
