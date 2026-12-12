package devices_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// conformanceDeviceIDs lists the fixed IDs used by conformance.RunRepoSuite so
// foreign-keyed child repos (device_events, commands) can pre-seed matching
// parent device rows cleanly.
var conformanceDeviceIDs = []string{
	"01J0ITEM000000000000000001",
	"01J0PAGE000000000000000001",
	"01J0PAGE000000000000000002",
	"01J0PAGE000000000000000003",
	"01J0PAGE000000000000000004",
	"01J0PAGE000000000000000005",
	"01J0ACMEITEM00000000000001",
	"01J0TX00000000000000000001",
	"01J0TX00000000000000000002",
	"01J0TX00000000000000000003",
}

const (
	testAcmeHostDeviceID     = "01J0DEVACME000000000000001"
	testAcmeCompDeviceID     = "01J0DEVACME000000000000002"
	testGlobexHostDeviceID   = "01J0DEVGLBX000000000000001"
	testAcmeApproverUserID   = "01J0USRACME000000000000001"
	testGlobexApproverUserID = "01J0USRGLBX000000000000001"
)

// seqOneAdapter adapts a composite-keyed (device_id, seq/cseq) repository to
// single-ID conformance.RunRepoSuite queries by fixing seq/cseq=1 for Get/Delete.
// Production Get/Delete keep strict "<device_id>:<seq>" parsing; direct
// multi-sequence tests below exercise unwrapped composite IDs thoroughly.
type seqOneAdapter[T any] struct {
	inner ports.Repo[T]
}

func (a seqOneAdapter[T]) Get(ctx context.Context, id string) (T, error) {
	return a.inner.Get(ctx, devices.FormatSeqID(id, 1))
}

func (a seqOneAdapter[T]) List(ctx context.Context, opts ports.ListOpts) (ports.Page[T], error) {
	return a.inner.List(ctx, opts)
}

func (a seqOneAdapter[T]) Put(ctx context.Context, item T) error {
	return a.inner.Put(ctx, item)
}

func (a seqOneAdapter[T]) Delete(ctx context.Context, id string) error {
	return a.inner.Delete(ctx, devices.FormatSeqID(id, 1))
}

func openSQLiteTestStore(t *testing.T, includeCloudTables bool, opts ...devices.StoreOption) (*devices.Store, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "devices-test.db")
	sqlDB, err := devices.OpenSQLiteDB(ctx, dbFile)
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("bot migrate Up: %v", err)
	}
	if includeCloudTables {
		if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
			t.Fatalf("MigrateSQLiteCloudTables: %v", err)
		}
	}

	gormDB, err := devices.OpenGORM(sqlDB, devices.DialectSQLite)
	if err != nil {
		t.Fatalf("OpenGORM(sqlite): %v", err)
	}
	store, err := devices.NewStore(gormDB, devices.DialectSQLite, opts...)
	if err != nil {
		t.Fatalf("NewStore(sqlite): %v", err)
	}
	return store, sqlDB
}

func seedParentDevices(t *testing.T, store *devices.Store, accountID string, ids []string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	for _, id := range ids {
		err := store.Devices.Put(ctx, devices.Device{
			ID:        id,
			Name:      "dev-" + id,
			Kind:      devices.DeviceKindDesktop,
			PublicKey: []byte("ed25519-pub-" + id),
		})
		if err != nil {
			t.Fatalf("seed device %s: %v", id, err)
		}
	}
}

func strPtr(s string) *string { return &s }

// runAllSixConformanceSuites executes conformance.RunRepoSuite across every
// 0002_devices_sync repository on either SQLite or Postgres.
func runAllSixConformanceSuites(t *testing.T, newStore func(t *testing.T) *devices.Store) {
	t.Helper()

	t.Run("devices", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.Device] {
			s := newStore(t)
			return conformance.RepoFixture[devices.Device]{
				Repo:         s.Devices,
				Tx:           s.Tx,
				TenantScoped: true,
				NewItem: func(id, label string) devices.Device {
					return devices.Device{
						ID:        id,
						Name:      label,
						Kind:      devices.DeviceKindDesktop,
						PublicKey: []byte("pk-" + id),
						Version:   strPtr("0.1.0"),
					}
				},
				IDOf:      func(d devices.Device) string { return d.ID },
				LabelOf:   func(d devices.Device) string { return d.Name },
				FilterKey: "name",
			}
		})
	})

	t.Run("device_links", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.DeviceLink] {
			s := newStore(t)
			exp := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
			return conformance.RepoFixture[devices.DeviceLink]{
				Repo:         s.DeviceLinks,
				Tx:           s.Tx,
				TenantScoped: false,
				NewItem: func(id, label string) devices.DeviceLink {
					lbl := label
					return devices.DeviceLink{
						DeviceCode: id,
						UserCode:   "UC-" + id,
						PublicKey:  []byte("link-pk-" + id),
						AccountID:  &lbl,
						ExpiresAt:  exp,
					}
				},
				IDOf: func(l devices.DeviceLink) string { return l.DeviceCode },
				LabelOf: func(l devices.DeviceLink) string {
					if l.AccountID == nil {
						return ""
					}
					return *l.AccountID
				},
				FilterKey: "account_id",
			}
		})
	})

	t.Run("device_events", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.DeviceEvent] {
			s := newStore(t)
			seedParentDevices(t, s, conformance.AcmeAccountID, conformanceDeviceIDs)
			return conformance.RepoFixture[devices.DeviceEvent]{
				Repo:         seqOneAdapter[devices.DeviceEvent]{inner: s.DeviceEvents},
				Tx:           s.Tx,
				TenantScoped: true,
				NewItem: func(id, label string) devices.DeviceEvent {
					return devices.DeviceEvent{
						DeviceID: id,
						Seq:      1,
						Fence:    1,
						Type:     label,
						Payload:  devices.JSONB(`{"k":"v"}`),
					}
				},
				IDOf:      func(e devices.DeviceEvent) string { return e.DeviceID },
				LabelOf:   func(e devices.DeviceEvent) string { return e.Type },
				FilterKey: "type",
			}
		})
	})

	t.Run("commands", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.Command] {
			s := newStore(t)
			seedParentDevices(t, s, conformance.AcmeAccountID, conformanceDeviceIDs)
			return conformance.RepoFixture[devices.Command]{
				Repo:         seqOneAdapter[devices.Command]{inner: s.Commands},
				Tx:           s.Tx,
				TenantScoped: true,
				NewItem: func(id, label string) devices.Command {
					return devices.Command{
						DeviceID: id,
						CSeq:     1,
						Type:     label,
						Payload:  devices.JSONB(`{"op":"test"}`),
						Status:   devices.CommandStatusPending,
					}
				},
				IDOf:      func(c devices.Command) string { return c.DeviceID },
				LabelOf:   func(c devices.Command) string { return c.Type },
				FilterKey: "type",
			}
		})
	})

	t.Run("bot_leases", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.BotLease] {
			s := newStore(t)
			seedParentDevices(t, s, conformance.AcmeAccountID, []string{"even", "odd", "atlas", "atlas-v2", "acme-secret", "globex-owned", "committed", "rolled-back", "panicked"})
			exp := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
			return conformance.RepoFixture[devices.BotLease]{
				Repo:         s.BotLeases,
				Tx:           s.Tx,
				TenantScoped: true,
				NewItem: func(id, label string) devices.BotLease {
					return devices.BotLease{
						BotID:     id,
						DeviceID:  label,
						Fence:     1,
						ExpiresAt: exp,
					}
				},
				IDOf:      func(l devices.BotLease) string { return l.BotID },
				LabelOf:   func(l devices.BotLease) string { return l.DeviceID },
				FilterKey: "device_id",
			}
		})
	})

	t.Run("blobs", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.Blob] {
			s := newStore(t)
			return conformance.RepoFixture[devices.Blob]{
				Repo:         s.Blobs,
				Tx:           s.Tx,
				TenantScoped: true,
				NewItem: func(id, label string) devices.Blob {
					ct := label
					return devices.Blob{
						SHA256:      id,
						Size:        128,
						ContentType: &ct,
					}
				},
				IDOf: func(b devices.Blob) string { return b.SHA256 },
				LabelOf: func(b devices.Blob) string {
					if b.ContentType == nil {
						return ""
					}
					return *b.ContentType
				},
				FilterKey: "content_type",
			}
		})
	})
}

// runDomainHelpersSuite exercises downstream helpers for AUTH-DEVICE-CRED,
// SYNC-INGEST, SYNC-COMMANDS, SYNC-BLOBS, and HA-LEASE on either SQLite or Postgres.
func runDomainHelpersSuite(t *testing.T, newStore func(t *testing.T) *devices.Store) {
	t.Helper()

	t.Run("device_revoke_and_touch_last_seen", func(t *testing.T) {
		s := newStore(t)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		base := time.Date(2026, 12, 12, 10, 0, 0, 123456000, time.FixedZone("EST", -5*3600))

		if err := s.Devices.Put(acmeCtx, devices.Device{
			ID:        testAcmeHostDeviceID,
			Name:      "atlas-host",
			Kind:      devices.DeviceKindDesktop,
			PublicKey: []byte{1, 2, 3, 4},
			CreatedAt: base,
		}); err != nil {
			t.Fatalf("Put device: %v", err)
		}

		seen := base.Add(2 * time.Minute)
		if err := s.Devices.TouchLastSeen(acmeCtx, testAcmeHostDeviceID, seen, strPtr("0.2.0")); err != nil {
			t.Fatalf("TouchLastSeen: %v", err)
		}
		active, err := s.Devices.GetActive(acmeCtx, testAcmeHostDeviceID)
		if err != nil {
			t.Fatalf("GetActive: %v", err)
		}
		if active.Version == nil || *active.Version != "0.2.0" {
			t.Fatalf("version = %v, want 0.2.0", active.Version)
		}
		if active.LastSeenAt == nil || !active.LastSeenAt.Equal(seen.UTC().Truncate(time.Microsecond)) {
			t.Fatalf("last_seen_at = %v, want %v", active.LastSeenAt, seen.UTC().Truncate(time.Microsecond))
		}

		rev1 := base.Add(5 * time.Minute)
		if err := s.Devices.Revoke(acmeCtx, testAcmeHostDeviceID, rev1); err != nil {
			t.Fatalf("Revoke #1: %v", err)
		}
		// Second revoke must preserve original revoked_at timestamp.
		if err := s.Devices.Revoke(acmeCtx, testAcmeHostDeviceID, rev1.Add(time.Hour)); err != nil {
			t.Fatalf("Revoke #2: %v", err)
		}
		if _, err := s.Devices.GetActive(acmeCtx, testAcmeHostDeviceID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("GetActive after revoke: want ErrNotFound, got %v", err)
		}
		revoked, err := s.Devices.Get(acmeCtx, testAcmeHostDeviceID)
		if err != nil || revoked.RevokedAt == nil || !revoked.RevokedAt.Equal(rev1.UTC().Truncate(time.Microsecond)) {
			t.Fatalf("revoked device mismatch: dev=%+v err=%v", revoked, err)
		}

		// List filter revoked=true/false
		revList, err := s.Devices.List(acmeCtx, ports.ListOpts{Filter: map[string]string{"revoked": "true"}})
		if err != nil || len(revList.Items) != 1 {
			t.Fatalf("List revoked=true: items=%d err=%v", len(revList.Items), err)
		}
		actList, err := s.Devices.List(acmeCtx, ports.ListOpts{Filter: map[string]string{"revoked": "false"}})
		if err != nil || len(actList.Items) != 0 {
			t.Fatalf("List revoked=false: items=%d err=%v", len(actList.Items), err)
		}
	})

	t.Run("device_links_approve_expiry_and_unique_user_code", func(t *testing.T) {
		s := newStore(t)
		ctx := context.Background()
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)
		globexCtx := ports.WithAccount(ctx, conformance.GlobexAccountID)

		now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		validExp := now.Add(10 * time.Minute)
		expiredExp := now.Add(-1 * time.Second)
		halfSecAfter := now.Add(500 * time.Millisecond)

		if err := s.DeviceLinks.Put(ctx, devices.DeviceLink{
			DeviceCode: "dc-valid",
			UserCode:   "ABCD-1234",
			PublicKey:  []byte("pk-valid"),
			ExpiresAt:  validExp,
		}); err != nil {
			t.Fatalf("Put valid link: %v", err)
		}
		// Duplicate user_code on different device_code must fail with ErrConflict.
		if err := s.DeviceLinks.Put(ctx, devices.DeviceLink{
			DeviceCode: "dc-other",
			UserCode:   "ABCD-1234",
			PublicKey:  []byte("pk-other"),
			ExpiresAt:  validExp,
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("duplicate user_code Put: want ErrConflict, got %v", err)
		}

		// Approve valid link.
		approved, err := s.DeviceLinks.Approve(acmeCtx, "ABCD-1234", testAcmeApproverUserID, now)
		if err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if approved.AccountID == nil || *approved.AccountID != conformance.AcmeAccountID {
			t.Fatalf("approved account_id = %v, want acme", approved.AccountID)
		}
		if approved.ApprovedBy == nil || *approved.ApprovedBy != testAcmeApproverUserID {
			t.Fatalf("approved_by = %v, want %s", approved.ApprovedBy, testAcmeApproverUserID)
		}
		// Second approval (even from another account) must return ErrConflict.
		if _, err := s.DeviceLinks.Approve(globexCtx, "ABCD-1234", testGlobexApproverUserID, now); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("second Approve: want ErrConflict, got %v", err)
		}

		// Expired link returns ErrLinkExpired.
		if err := s.DeviceLinks.Put(ctx, devices.DeviceLink{
			DeviceCode: "dc-expired",
			UserCode:   "EXPD-0001",
			PublicKey:  []byte("pk-exp"),
			ExpiresAt:  expiredExp,
		}); err != nil {
			t.Fatalf("Put expired link: %v", err)
		}
		// Half-second and 510ms after now (tests fractional-second comparison on SQLite & Postgres).
		if err := s.DeviceLinks.Put(ctx, devices.DeviceLink{
			DeviceCode: "dc-halfsec",
			UserCode:   "HALF-0002",
			PublicKey:  []byte("pk-half"),
			ExpiresAt:  halfSecAfter.In(time.FixedZone("EST", -5*3600)),
		}); err != nil {
			t.Fatalf("Put halfsec link: %v", err)
		}
		if err := s.DeviceLinks.Put(ctx, devices.DeviceLink{
			DeviceCode: "dc-510ms",
			UserCode:   "HALF-0003",
			PublicKey:  []byte("pk-510"),
			ExpiresAt:  now.Add(510 * time.Millisecond),
		}); err != nil {
			t.Fatalf("Put 510ms link: %v", err)
		}

		if _, err := s.DeviceLinks.Approve(acmeCtx, "EXPD-0001", testAcmeApproverUserID, now); !errors.Is(err, devices.ErrLinkExpired) {
			t.Fatalf("Approve expired: want ErrLinkExpired, got %v", err)
		}
		if _, err := s.DeviceLinks.Approve(acmeCtx, "UNKNOWN-CODE", testAcmeApproverUserID, now); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Approve unknown: want ErrNotFound, got %v", err)
		}

		deleted, err := s.DeviceLinks.DeleteExpired(ctx, now)
		if err != nil {
			t.Fatalf("DeleteExpired: %v", err)
		}
		if deleted != 1 {
			t.Fatalf("DeleteExpired count = %d, want 1 (only dc-expired, NOT dc-halfsec/dc-510ms)", deleted)
		}
		deleted2, err := s.DeviceLinks.DeleteExpired(ctx, halfSecAfter)
		if err != nil || deleted2 != 1 {
			t.Fatalf("DeleteExpired(halfSecAfter) = (%d, %v), want (1, nil) (only dc-halfsec)", deleted2, err)
		}
		if _, err := s.DeviceLinks.Get(ctx, "dc-510ms"); err != nil {
			t.Fatalf("dc-510ms was wrongly deleted by DeleteExpired(halfSecAfter): %v", err)
		}
		byUser, err := s.DeviceLinks.GetByUserCode(ctx, "ABCD-1234")
		if err != nil || byUser.DeviceCode != "dc-valid" {
			t.Fatalf("GetByUserCode = (%+v, %v), want dc-valid", byUser, err)
		}
	})

	t.Run("device_events_composite_pagination_and_batch_ingest", func(t *testing.T) {
		s := newStore(t)
		seedParentDevices(t, s, conformance.AcmeAccountID, []string{testAcmeHostDeviceID})
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

		batch := []devices.DeviceEvent{
			{DeviceID: testAcmeHostDeviceID, Seq: 1, Fence: 1, Type: "run.started", Payload: devices.JSONB(`{"n":1}`)},
			{DeviceID: testAcmeHostDeviceID, Seq: 2, Fence: 1, Type: "run.delta", Payload: devices.JSONB(`{"n":2}`)},
			{DeviceID: testAcmeHostDeviceID, Seq: 10, Fence: 1, Type: "run.done", Payload: devices.JSONB(`{"n":10}`)},
		}
		inserted, err := s.DeviceEvents.AppendBatch(acmeCtx, batch)
		if err != nil || inserted != 3 {
			t.Fatalf("AppendBatch #1 = (%d, %v), want (3, nil)", inserted, err)
		}
		// Re-sending overlapping batch must be idempotent.
		batch2 := append(batch[1:], devices.DeviceEvent{
			DeviceID: testAcmeHostDeviceID, Seq: 11, Fence: 1, Type: "run.done", Payload: devices.JSONB(`{"n":11}`),
		})
		inserted2, err := s.DeviceEvents.AppendBatch(acmeCtx, batch2)
		if err != nil || inserted2 != 1 {
			t.Fatalf("AppendBatch #2 = (%d, %v), want (1, nil)", inserted2, err)
		}

		highest, err := s.DeviceEvents.HighestSeq(acmeCtx, testAcmeHostDeviceID)
		if err != nil || highest != 11 {
			t.Fatalf("HighestSeq = (%d, %v), want (11, nil)", highest, err)
		}

		after2, err := s.DeviceEvents.ListAfterSeq(acmeCtx, testAcmeHostDeviceID, 2, 10)
		if err != nil || len(after2) != 2 || after2[0].Seq != 10 || after2[1].Seq != 11 {
			t.Fatalf("ListAfterSeq = (%+v, %v), want seqs [10, 11]", after2, err)
		}

		// Bare ID without ":seq" must return ErrNotFound.
		if _, err := s.DeviceEvents.Get(acmeCtx, testAcmeHostDeviceID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get bare deviceID: want ErrNotFound, got %v", err)
		}
		got10, err := s.DeviceEvents.Get(acmeCtx, devices.FormatSeqID(testAcmeHostDeviceID, 10))
		if err != nil || got10.Seq != 10 {
			t.Fatalf("Get formatted seq 10: (%+v, %v)", got10, err)
		}

		// Cursor pagination across seq 1, 2, 10, 11 must preserve numeric seq order.
		var seqs []int64
		cur := ""
		for {
			page, err := s.DeviceEvents.List(acmeCtx, ports.ListOpts{Cursor: cur, Limit: 2})
			if err != nil {
				t.Fatalf("List events: %v", err)
			}
			for _, it := range page.Items {
				seqs = append(seqs, it.Seq)
			}
			if page.NextCursor == "" {
				break
			}
			cur = page.NextCursor
		}
		wantSeqs := []int64{1, 2, 10, 11}
		if len(seqs) != len(wantSeqs) {
			t.Fatalf("paginated seqs = %v, want %v", seqs, wantSeqs)
		}
		for i := range wantSeqs {
			if seqs[i] != wantSeqs[i] {
				t.Fatalf("paginated seq[%d] = %d, want %d", i, seqs[i], wantSeqs[i])
			}
		}
	})

	t.Run("commands_enqueue_monotonic_and_terminal_rejection", func(t *testing.T) {
		s := newStore(t)
		seedParentDevices(t, s, conformance.AcmeAccountID, []string{testAcmeHostDeviceID, testAcmeCompDeviceID})
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

		c1, err := s.Commands.Enqueue(acmeCtx, testAcmeHostDeviceID, "bot.update", devices.JSONB(`{"v":1}`))
		if err != nil || c1.CSeq != 1 || c1.Status != devices.CommandStatusPending {
			t.Fatalf("Enqueue #1 = (%+v, %v)", c1, err)
		}
		c2, err := s.Commands.Enqueue(acmeCtx, testAcmeHostDeviceID, "routine.fire", devices.JSONB(`{"v":2}`))
		if err != nil || c2.CSeq != 2 {
			t.Fatalf("Enqueue #2 = (%+v, %v)", c2, err)
		}
		cOther, err := s.Commands.Enqueue(acmeCtx, testAcmeCompDeviceID, "bot.update", devices.JSONB(`{}`))
		if err != nil || cOther.CSeq != 1 {
			t.Fatalf("Enqueue other device = (%+v, %v), want cseq=1", cOther, err)
		}

		// Transition pending -> delivered -> rejected (final).
		if _, err := s.Commands.UpdateStatus(acmeCtx, testAcmeHostDeviceID, 1, devices.CommandStatusDelivered, nil); err != nil {
			t.Fatalf("UpdateStatus delivered: %v", err)
		}
		// Backward delivered -> pending refused.
		if _, err := s.Commands.UpdateStatus(acmeCtx, testAcmeHostDeviceID, 1, devices.CommandStatusPending, nil); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("backward transition: want ErrConflict, got %v", err)
		}
		reason := devices.JSONB(`{"reason":"routine_deleted"}`)
		rej, err := s.Commands.UpdateStatus(acmeCtx, testAcmeHostDeviceID, 1, devices.CommandStatusRejected, &reason)
		if err != nil || rej.Status != devices.CommandStatusRejected || rej.Result == nil {
			t.Fatalf("UpdateStatus rejected = (%+v, %v)", rej, err)
		}
		// Terminal rejected -> applied must return ErrConflict.
		if _, err := s.Commands.UpdateStatus(acmeCtx, testAcmeHostDeviceID, 1, devices.CommandStatusApplied, nil); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("transition out of rejected: want ErrConflict, got %v", err)
		}

		pending, err := s.Commands.ListPending(acmeCtx, testAcmeHostDeviceID, 10)
		if err != nil || len(pending) != 1 || pending[0].CSeq != 2 {
			t.Fatalf("ListPending = (%+v, %v), want [cseq=2]", pending, err)
		}
		portCmd := rej.ToPortCommand()
		if portCmd.Status != ports.CommandStatusRejected || portCmd.CSeq != 1 {
			t.Fatalf("ToPortCommand mismatch: %+v", portCmd)
		}
	})

	t.Run("bot_leases_fencing_takeover_and_no_reconnect_grab", func(t *testing.T) {
		s := newStore(t)
		seedParentDevices(t, s, conformance.AcmeAccountID, []string{testAcmeHostDeviceID, testAcmeCompDeviceID})
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		const botID = "01J0BOTATLAS00000000000001"

		t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
		// Host acquires initial lease (fence=1, 45s TTL).
		l1, err := s.BotLeases.AcquireOrTakeover(acmeCtx, botID, testAcmeHostDeviceID, t0, t0.Add(45*time.Second))
		if err != nil || l1.Fence != 1 || l1.DeviceID != testAcmeHostDeviceID {
			t.Fatalf("initial AcquireOrTakeover = (%+v, %v)", l1, err)
		}
		// Companion cannot steal active lease at t0+30s.
		if _, err := s.BotLeases.AcquireOrTakeover(acmeCtx, botID, testAcmeCompDeviceID, t0.Add(30*time.Second), t0.Add(75*time.Second)); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("early takeover: want ErrConflict, got %v", err)
		}
		// Host renews at t0+15s with matching fence.
		l1r, err := s.BotLeases.Renew(acmeCtx, botID, testAcmeHostDeviceID, 1, t0.Add(60*time.Second))
		if err != nil || l1r.Fence != 1 {
			t.Fatalf("Renew = (%+v, %v)", l1r, err)
		}
		// After 60s expiry, companion takes over with fence=2.
		tTakeover := t0.Add(60 * time.Second)
		l2, err := s.BotLeases.AcquireOrTakeover(acmeCtx, botID, testAcmeCompDeviceID, tTakeover, tTakeover.Add(45*time.Second))
		if err != nil || l2.Fence != 2 || l2.DeviceID != testAcmeCompDeviceID {
			t.Fatalf("expired takeover = (%+v, %v), want companion fence=2", l2, err)
		}
		// Host reconnects while companion holds active lease -> refused (ErrConflict).
		if _, err := s.BotLeases.AcquireOrTakeover(acmeCtx, botID, testAcmeHostDeviceID, tTakeover.Add(10*time.Second), tTakeover.Add(55*time.Second)); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("host reconnect grab: want ErrConflict, got %v", err)
		}
		// Stale fence renew or release from host -> ErrConflict.
		if _, err := s.BotLeases.Renew(acmeCtx, botID, testAcmeHostDeviceID, 1, tTakeover.Add(60*time.Second)); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("stale renew: want ErrConflict, got %v", err)
		}
		if err := s.BotLeases.Release(acmeCtx, botID, testAcmeHostDeviceID, 1); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("stale release: want ErrConflict, got %v", err)
		}
		// User explicit pin (ForceTakeover) hands back to host with fence=3.
		l3, err := s.BotLeases.ForceTakeover(acmeCtx, botID, testAcmeHostDeviceID, tTakeover.Add(90*time.Second))
		if err != nil || l3.Fence != 3 || l3.DeviceID != testAcmeHostDeviceID {
			t.Fatalf("ForceTakeover = (%+v, %v), want host fence=3", l3, err)
		}
		// Release with current fence succeeds.
		if err := s.BotLeases.Release(acmeCtx, botID, testAcmeHostDeviceID, 3); err != nil {
			t.Fatalf("Release: %v", err)
		}
		if _, err := s.BotLeases.Get(acmeCtx, botID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get after Release: want ErrNotFound, got %v", err)
		}
	})

	t.Run("blobs_dedupe_and_exists", func(t *testing.T) {
		s := newStore(t)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)
		sha := strings.Repeat("a", 64)

		created, err := s.Blobs.PutIfAbsent(acmeCtx, devices.Blob{
			SHA256:      sha,
			Size:        4096,
			ContentType: strPtr("application/octet-stream"),
		})
		if err != nil || !created {
			t.Fatalf("PutIfAbsent #1 = (%v, %v), want (true, nil)", created, err)
		}
		created2, err := s.Blobs.PutIfAbsent(acmeCtx, devices.Blob{
			SHA256: sha,
			Size:   9999,
		})
		if err != nil || created2 {
			t.Fatalf("PutIfAbsent #2 = (%v, %v), want (false, nil)", created2, err)
		}
		// Original size preserved on dedupe.
		got, err := s.Blobs.Get(acmeCtx, sha)
		if err != nil || got.Size != 4096 {
			t.Fatalf("Get after dedupe = (%+v, %v), want size 4096", got, err)
		}
		// Globex does not see acme's blob, and can store the same sha independently.
		existsGlobex, err := s.Blobs.Exists(globexCtx, sha)
		if err != nil || existsGlobex {
			t.Fatalf("globex Exists = (%v, %v), want (false, nil)", existsGlobex, err)
		}
		createdGlobex, err := s.Blobs.PutIfAbsent(globexCtx, devices.Blob{SHA256: sha, Size: 512})
		if err != nil || !createdGlobex {
			t.Fatalf("globex PutIfAbsent = (%v, %v), want (true, nil)", createdGlobex, err)
		}
	})

	t.Run("nested_savepoint_tx_rollback", func(t *testing.T) {
		s := newStore(t)
		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		outerID := "01J0NEST000000000000000001"
		innerID := "01J0NEST000000000000000002"

		err := s.Tx.InTx(acmeCtx, func(txCtx context.Context) error {
			if err := s.Devices.Put(txCtx, devices.Device{
				ID: outerID, Name: "outer", Kind: devices.DeviceKindDesktop, PublicKey: []byte("pk1"),
			}); err != nil {
				return err
			}
			// Inner savepoint fails and rolls back only innerID.
			innerErr := s.Tx.InTx(txCtx, func(innerCtx context.Context) error {
				if err := s.Devices.Put(innerCtx, devices.Device{
					ID: innerID, Name: "inner", Kind: devices.DeviceKindServer, PublicKey: []byte("pk2"),
				}); err != nil {
					return err
				}
				return errors.New("abort inner savepoint")
			})
			if innerErr == nil {
				return errors.New("expected inner error")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("outer InTx: %v", err)
		}
		if _, err := s.Devices.Get(acmeCtx, outerID); err != nil {
			t.Fatalf("outer device missing after commit: %v", err)
		}
		if _, err := s.Devices.Get(acmeCtx, innerID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("inner device should have rolled back: got %v", err)
		}
	})
}

// runCrossTenantSuite verifies AC-2 exhaustively across all five tenant-scoped
// repositories, including cross-tenant device_id foreign-key attachment guards.
func runCrossTenantSuite(t *testing.T, newStore func(t *testing.T) *devices.Store) {
	t.Helper()

	s := newStore(t)
	noAcctCtx := context.Background()
	acmeCtx := ports.WithAccount(noAcctCtx, conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(noAcctCtx, conformance.GlobexAccountID)
	exp := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	seedParentDevices(t, s, conformance.AcmeAccountID, []string{testAcmeHostDeviceID})
	seedParentDevices(t, s, conformance.GlobexAccountID, []string{testGlobexHostDeviceID})

	// Seed one acme row in every tenant table.
	if err := s.DeviceEvents.Put(acmeCtx, devices.DeviceEvent{
		DeviceID: testAcmeHostDeviceID, Seq: 1, Fence: 1, Type: "run.started", Payload: devices.JSONB(`{"a":1}`),
	}); err != nil {
		t.Fatalf("acme put device_event: %v", err)
	}
	if err := s.Commands.Put(acmeCtx, devices.Command{
		DeviceID: testAcmeHostDeviceID, CSeq: 1, Type: "bot.update", Payload: devices.JSONB(`{}`), Status: devices.CommandStatusPending,
	}); err != nil {
		t.Fatalf("acme put command: %v", err)
	}
	const acmeBotID = "01J0BOTACME000000000000001"
	if err := s.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: acmeBotID, DeviceID: testAcmeHostDeviceID, Fence: 1, ExpiresAt: exp,
	}); err != nil {
		t.Fatalf("acme put bot_lease: %v", err)
	}
	acmeSHA := strings.Repeat("b", 64)
	if err := s.Blobs.Put(acmeCtx, devices.Blob{SHA256: acmeSHA, Size: 64}); err != nil {
		t.Fatalf("acme put blob: %v", err)
	}

	// 1. Globex reading any acme row by id MUST return ports.ErrNotFound.
	if _, err := s.Devices.Get(globexCtx, testAcmeHostDeviceID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("devices cross-tenant Get: want ErrNotFound, got %v", err)
	}
	if _, err := s.DeviceEvents.Get(globexCtx, devices.FormatSeqID(testAcmeHostDeviceID, 1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("device_events cross-tenant Get: want ErrNotFound, got %v", err)
	}
	if _, err := s.DeviceEvents.GetBySeq(globexCtx, testAcmeHostDeviceID, 1); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("device_events cross-tenant GetBySeq: want ErrNotFound, got %v", err)
	}
	if _, err := s.Commands.Get(globexCtx, devices.FormatSeqID(testAcmeHostDeviceID, 1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("commands cross-tenant Get: want ErrNotFound, got %v", err)
	}
	if _, err := s.Commands.GetByCSeq(globexCtx, testAcmeHostDeviceID, 1); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("commands cross-tenant GetByCSeq: want ErrNotFound, got %v", err)
	}
	if _, err := s.BotLeases.Get(globexCtx, acmeBotID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("bot_leases cross-tenant Get: want ErrNotFound, got %v", err)
	}
	if _, err := s.Blobs.Get(globexCtx, acmeSHA); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("blobs cross-tenant Get: want ErrNotFound, got %v", err)
	}

	// 2. Globex deleting or mutating any acme row MUST fail without touching acme's row.
	if err := s.Devices.Delete(globexCtx, testAcmeHostDeviceID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("devices cross-tenant Delete: want ErrNotFound, got %v", err)
	}
	if err := s.Devices.Revoke(globexCtx, testAcmeHostDeviceID, exp); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("devices cross-tenant Revoke: want ErrNotFound, got %v", err)
	}
	if err := s.DeviceEvents.Delete(globexCtx, devices.FormatSeqID(testAcmeHostDeviceID, 1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("device_events cross-tenant Delete: want ErrNotFound, got %v", err)
	}
	if err := s.Commands.Delete(globexCtx, devices.FormatSeqID(testAcmeHostDeviceID, 1)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("commands cross-tenant Delete: want ErrNotFound, got %v", err)
	}
	if _, err := s.Commands.UpdateStatus(globexCtx, testAcmeHostDeviceID, 1, devices.CommandStatusApplied, nil); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("commands cross-tenant UpdateStatus: want ErrNotFound, got %v", err)
	}
	if err := s.BotLeases.Delete(globexCtx, acmeBotID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("bot_leases cross-tenant Delete: want ErrNotFound, got %v", err)
	}
	if err := s.Blobs.Delete(globexCtx, acmeSHA); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("blobs cross-tenant Delete: want ErrNotFound, got %v", err)
	}

	// 3. Globex MUST NOT attach new events, commands, or bot leases to acme's device_id.
	if err := s.DeviceEvents.Put(globexCtx, devices.DeviceEvent{
		DeviceID: testAcmeHostDeviceID, Seq: 99, Fence: 1, Type: "spoof", Payload: devices.JSONB(`{}`),
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant device_event attach to acme device: want ErrNotFound, got %v", err)
	}
	if _, err := s.DeviceEvents.AppendBatch(globexCtx, []devices.DeviceEvent{{
		DeviceID: testAcmeHostDeviceID, Seq: 99, Fence: 1, Type: "spoof", Payload: devices.JSONB(`{}`),
	}}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant AppendBatch to acme device: want ErrNotFound, got %v", err)
	}
	if err := s.Commands.Put(globexCtx, devices.Command{
		DeviceID: testAcmeHostDeviceID, CSeq: 99, Type: "spoof", Payload: devices.JSONB(`{}`), Status: devices.CommandStatusPending,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant command attach to acme device: want ErrNotFound, got %v", err)
	}
	if _, err := s.Commands.Enqueue(globexCtx, testAcmeHostDeviceID, "spoof", devices.JSONB(`{}`)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Enqueue to acme device: want ErrNotFound, got %v", err)
	}
	if err := s.BotLeases.Put(globexCtx, devices.BotLease{
		BotID: "01J0BOTGLBX000000000000099", DeviceID: testAcmeHostDeviceID, Fence: 1, ExpiresAt: exp,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant bot_lease attach to acme device: want ErrNotFound, got %v", err)
	}
	if _, err := s.BotLeases.AcquireOrTakeover(globexCtx, acmeBotID, testGlobexHostDeviceID, exp.Add(time.Hour), exp.Add(2*time.Hour)); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("cross-tenant AcquireOrTakeover on acme bot_id: want ErrConflict, got %v", err)
	}

	// 4. Missing account in context MUST return ports.ErrMissingAccount on all tenant repos.
	if _, err := s.Devices.Get(noAcctCtx, testAcmeHostDeviceID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("devices missing account: want ErrMissingAccount, got %v", err)
	}
	if _, err := s.DeviceEvents.Get(noAcctCtx, devices.FormatSeqID(testAcmeHostDeviceID, 1)); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("device_events missing account: want ErrMissingAccount, got %v", err)
	}
	if _, err := s.Commands.Get(noAcctCtx, devices.FormatSeqID(testAcmeHostDeviceID, 1)); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("commands missing account: want ErrMissingAccount, got %v", err)
	}
	if _, err := s.BotLeases.Get(noAcctCtx, acmeBotID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("bot_leases missing account: want ErrMissingAccount, got %v", err)
	}
	if _, err := s.Blobs.Get(noAcctCtx, acmeSHA); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("blobs missing account: want ErrMissingAccount, got %v", err)
	}
}

func TestAC1_ConformanceSQLite(t *testing.T) {
	// 1. Verify the two bot tables (devices, commands) directly against the exact
	// embedded db/migrations/bot/0001_bot.sql schema with zero extra DDL.
	t.Run("bot_migration_0001_tables", func(t *testing.T) {
		t.Run("devices", func(t *testing.T) {
			conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.Device] {
				s, _ := openSQLiteTestStore(t, false)
				return conformance.RepoFixture[devices.Device]{
					Repo:         s.Devices,
					Tx:           s.Tx,
					TenantScoped: true,
					NewItem: func(id, label string) devices.Device {
						return devices.Device{
							ID:        id,
							Name:      label,
							Kind:      devices.DeviceKindDesktop,
							PublicKey: []byte("bot-pk-" + id),
						}
					},
					IDOf:      func(d devices.Device) string { return d.ID },
					LabelOf:   func(d devices.Device) string { return d.Name },
					FilterKey: "name",
				}
			})
		})
		t.Run("commands", func(t *testing.T) {
			conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[devices.Command] {
				s, _ := openSQLiteTestStore(t, false)
				seedParentDevices(t, s, conformance.AcmeAccountID, conformanceDeviceIDs)
				return conformance.RepoFixture[devices.Command]{
					Repo:         seqOneAdapter[devices.Command]{inner: s.Commands},
					Tx:           s.Tx,
					TenantScoped: true,
					NewItem: func(id, label string) devices.Command {
						return devices.Command{
							DeviceID: id,
							CSeq:     1,
							Type:     label,
							Payload:  devices.JSONB(`{"source":"bot"}`),
							Status:   devices.CommandStatusPending,
						}
					},
					IDOf:      func(c devices.Command) string { return c.DeviceID },
					LabelOf:   func(c devices.Command) string { return c.Type },
					FilterKey: "type",
				}
			})
		})
	})

	// 2. Verify all six 0002_devices_sync repositories and domain helpers on SQLite.
	t.Run("all_six_repos", func(t *testing.T) {
		runAllSixConformanceSuites(t, func(t *testing.T) *devices.Store {
			s, _ := openSQLiteTestStore(t, true)
			return s
		})
	})
	t.Run("domain_helpers", func(t *testing.T) {
		runDomainHelpersSuite(t, func(t *testing.T) *devices.Store {
			s, _ := openSQLiteTestStore(t, true)
			return s
		})
	})
}

func TestAC2_CrossTenantIsolationSQLite(t *testing.T) {
	runCrossTenantSuite(t, func(t *testing.T) *devices.Store {
		s, _ := openSQLiteTestStore(t, true)
		return s
	})
}

func snapshotSQLiteMaster(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	rows, err := sqlDB.Query(`SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var typ, name, tbl, ddl string
		if err := rows.Scan(&typ, &name, &tbl, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		fmt.Fprintf(&b, "%s|%s|%s|%s\n", typ, name, tbl, ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("sqlite_master rows: %v", err)
	}
	return b.String()
}

func extractGooseUpSQL(t *testing.T, fsys fs.FS, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	text := string(raw)
	upIdx := strings.Index(text, "-- +goose Up")
	if upIdx < 0 {
		t.Fatalf("%s missing -- +goose Up marker", name)
	}
	body := text[upIdx+len("-- +goose Up"):]
	if downIdx := strings.Index(body, "-- +goose Down"); downIdx >= 0 {
		body = body[:downIdx]
	}
	return strings.TrimSpace(body)
}

func TestAC3_MigrationIdempotentSQLite(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "idempotent.db")
	sqlDB, err := devices.OpenSQLiteDB(ctx, dbFile)
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	defer sqlDB.Close()

	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	first, err := runner.Up(ctx)
	if err != nil {
		t.Fatalf("first Up: %v", err)
	}
	if len(first.Applied) == 0 {
		t.Fatalf("expected initial bot migration to apply")
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("first MigrateSQLiteCloudTables: %v", err)
	}
	snap1 := snapshotSQLiteMaster(t, sqlDB)

	// Re-run goose Up AND re-execute the raw Up SQL of 0001_bot.sql + cloud tables.
	second, err := runner.Up(ctx)
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if len(second.Applied) != 0 {
		t.Fatalf("second Up applied %d migrations, want 0", len(second.Applied))
	}
	botUpSQL := extractGooseUpSQL(t, db.BotMigrations(), "0001_bot.sql")
	if _, err := sqlDB.ExecContext(ctx, botUpSQL); err != nil {
		t.Fatalf("raw re-apply 0001_bot.sql failed: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("second MigrateSQLiteCloudTables: %v", err)
	}
	snap2 := snapshotSQLiteMaster(t, sqlDB)

	if snap1 != snap2 {
		t.Fatalf("SQLite schema changed after second migration run\nbefore:\n%s\nafter:\n%s", snap1, snap2)
	}
}

func TestAC4_CleanCheckoutVerification(t *testing.T) {
	t.Run("embedded_migrations_and_dialect_switch", func(t *testing.T) {
		upSQL := extractGooseUpSQL(t, db.CloudMigrations(), "0002_devices_sync.sql")
		for _, tbl := range []string{"devices", "device_links", "device_events", "commands", "bot_leases", "blobs"} {
			if !strings.Contains(upSQL, "CREATE TABLE IF NOT EXISTS "+tbl+" (") {
				t.Fatalf("0002_devices_sync.sql missing table %s", tbl)
			}
		}

		if d, err := devices.DialectFromMigrate(migrate.DialectPostgres); err != nil || d != devices.DialectPostgres || d.JSONType() != "jsonb" || d.BytesType() != "bytea" || d.TimestampType() != "timestamptz" || d.ULIDType() != "char(26)" {
			t.Fatalf("postgres dialect helpers mismatch: d=%q err=%v", d, err)
		}
		if d, err := devices.DialectFromMigrate(migrate.DialectSQLite); err != nil || d != devices.DialectSQLite || d.JSONType() != "text" || d.BytesType() != "blob" || d.TimestampType() != "datetime" || d.ULIDType() != "text" {
			t.Fatalf("sqlite dialect helpers mismatch: d=%q err=%v", d, err)
		}
		if err := devices.Dialect("mysql").Validate(); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid dialect Validate: want ErrInvalidInput, got %v", err)
		}
		if _, err := devices.OpenGORM(nil, devices.DialectSQLite); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("OpenGORM(nil): want ErrInvalidInput, got %v", err)
		}

		ulid := devices.NewULID(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
		if len(ulid) != 26 {
			t.Fatalf("NewULID len = %d, want 26 (%q)", len(ulid), ulid)
		}

		comp := devices.FormatSeqID(testAcmeHostDeviceID, 42)
		devID, seq, ok := devices.ParseSeqID(comp)
		if !ok || devID != testAcmeHostDeviceID || seq != 42 {
			t.Fatalf("ParseSeqID(%q) = (%q, %d, %v)", comp, devID, seq, ok)
		}
		if _, _, ok := devices.ParseSeqID("01J0MISSING000000000000000"); ok {
			t.Fatalf("ParseSeqID unexpectedly accepted bare ULID")
		}
		if _, _, ok := devices.ParseSeqID(testAcmeHostDeviceID + ":-1"); ok {
			t.Fatalf("ParseSeqID unexpectedly accepted negative seq")
		}
	})

	t.Run("structured_logs_never_leak_keys_codes_or_payloads", func(t *testing.T) {
		var buf bytes.Buffer
		logger := telemetry.NewLogger("hugo-cloud",
			telemetry.WithLogOutput(&buf),
			telemetry.WithDisableOTelLogBridge(),
		)
		clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
		s, _ := openSQLiteTestStore(t, true, devices.WithLogger(logger), devices.WithClock(clock))

		acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		secretKey := "SECRET_PUBLIC_KEY_MARKER_999"
		secretCode := "SECRET_DEVICE_CODE_888"
		secretPayload := "SECRET_MESSAGE_PAYLOAD_777"

		if err := s.Devices.Put(acmeCtx, devices.Device{
			ID:        testAcmeHostDeviceID,
			Name:      "atlas-host",
			Kind:      devices.DeviceKindDesktop,
			PublicKey: []byte(secretKey),
		}); err != nil {
			t.Fatalf("Put device: %v", err)
		}
		if err := s.DeviceLinks.Put(context.Background(), devices.DeviceLink{
			DeviceCode: secretCode,
			UserCode:   "USER-9999",
			PublicKey:  []byte(secretKey),
			ExpiresAt:  clock.Now().Add(10 * time.Minute),
		}); err != nil {
			t.Fatalf("Put device_link: %v", err)
		}
		if _, err := s.Commands.Enqueue(acmeCtx, testAcmeHostDeviceID, "bot.update", devices.JSONB(`{"body":"`+secretPayload+`"}`)); err != nil {
			t.Fatalf("Enqueue command: %v", err)
		}

		logged := buf.String()
		if !strings.Contains(logged, `"msg":"db.db_devices"`) {
			t.Fatalf("expected db.db_devices structured log event, got:\n%s", logged)
		}
		for _, forbidden := range []string{secretKey, secretCode, "USER-9999", secretPayload} {
			if strings.Contains(logged, forbidden) {
				t.Fatalf("log leaked sensitive value %q:\n%s", forbidden, logged)
			}
		}

		// Verify every line is valid JSON carrying required schema fields.
		for _, line := range strings.Split(strings.TrimSpace(logged), "\n") {
			var obj map[string]any
			if err := json.Unmarshal([]byte(line), &obj); err != nil {
				t.Fatalf("invalid JSON log line %q: %v", line, err)
			}
			for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "account_id", "outcome"} {
				if _, ok := obj[field]; !ok {
					t.Fatalf("log line missing field %q: %s", field, line)
				}
			}
		}
	})

	t.Run("seed_framework_typed_repo_adapter_compatibility", func(t *testing.T) {
		ctx := context.Background()
		s, _ := openSQLiteTestStore(t, false)
		repoStore, err := seed.NewRepoStore(s.Tx, map[string]seed.EntityRepository{
			"devices": seed.NewTypedRepoAdapter[devices.Device](s.Devices, seed.TypedRepoConfig[devices.Device]{
				TenantScoped: true,
				GetID:        func(d devices.Device) string { return d.ID },
				FromRecord: func(r seed.Record) (devices.Device, error) {
					id, _ := r["id"].(string)
					acct, _ := r["account_id"].(string)
					name, _ := r["name"].(string)
					kind, _ := r["kind"].(string)
					pk, _ := r["public_key"].(string)
					return devices.Device{
						ID:        id,
						AccountID: acct,
						Name:      name,
						Kind:      kind,
						PublicKey: []byte(pk),
					}, nil
				},
				ToRecord: func(d devices.Device) seed.Record {
					return seed.Record{
						"id":         d.ID,
						"account_id": d.AccountID,
						"name":       d.Name,
						"kind":       d.Kind,
						"public_key": string(d.PublicKey),
					}
				},
			}),
		})
		if err != nil {
			t.Fatalf("NewRepoStore: %v", err)
		}

		manifests := fstest.MapFS{
			"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 210-devices.yaml\n")},
			"210-devices.yaml": {Data: []byte(fmt.Sprintf(`
version: 1
entity: devices
natural_key: [account_id, name]
tenant_scoped: true
records:
  - account_id: %s
    name: atlas-host
    kind: desktop
    public_key: ed25519-seed-host
  - account_id: %s
    name: atlas-companion
    kind: companion
    public_key: ed25519-seed-companion
`, conformance.AcmeAccountID, conformance.AcmeAccountID))},
		}

		runner, err := seed.NewRunner(repoStore, seed.WithFS(manifests))
		if err != nil {
			t.Fatalf("seed.NewRunner: %v", err)
		}
		r1, err := runner.Run(ctx, seed.RunOptions{})
		if err != nil || r1.RowsChanged != 2 {
			t.Fatalf("seed Run #1 = (%+v, %v), want RowsChanged=2", r1, err)
		}
		r2, err := runner.Run(ctx, seed.RunOptions{})
		if err != nil || r2.RowsChanged != 0 {
			t.Fatalf("seed Run #2 (idempotent) = (%+v, %v), want RowsChanged=0", r2, err)
		}
		rReset, err := runner.Run(ctx, seed.RunOptions{Reset: true})
		if err != nil || rReset.RowsReset != 2 || rReset.RowsChanged != 2 {
			t.Fatalf("seed Run --reset = (%+v, %v), want RowsReset=2 RowsChanged=2", rReset, err)
		}

		// Verify filter validation rejects unknown keys cleanly.
		acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)
		if _, err := s.Devices.List(acmeCtx, ports.ListOpts{Filter: map[string]string{"unknown": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("unknown filter: want ErrInvalidInput, got %v", err)
		}
		if _, err := s.Devices.List(acmeCtx, ports.ListOpts{Cursor: "not-valid-cursor"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("invalid cursor: want ErrInvalidInput, got %v", err)
		}
		// Verify seq formatting keeps lexicographic order identical to numeric order.
		if devices.FormatSeqID("dev", 2) >= devices.FormatSeqID("dev", 10) {
			t.Fatalf("FormatSeqID ordering broken: %s vs %s", devices.FormatSeqID("dev", 2), devices.FormatSeqID("dev", 10))
		}
		if _, err := strconv.ParseInt(strings.Split(devices.FormatSeqID("dev", 99), ":")[1], 10, 64); err != nil {
			t.Fatalf("FormatSeqID parse: %v", err)
		}
	})
}
