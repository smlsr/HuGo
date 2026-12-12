//go:build !db

package bots

import "testing"

type postgresHarness struct {
	dsn   string
	store *Store
}

func postgresEnabled() bool { return false }

func openTestPostgres(_ *testing.T, _ ...Option) *postgresHarness { return nil }

func (h *postgresHarness) reset(_ *testing.T) {}

func runPostgresMigrationIdempotencyCheck(_ *testing.T) {}
