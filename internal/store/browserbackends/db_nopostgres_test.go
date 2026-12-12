//go:build !db

package browserbackends_test

import (
	"database/sql"
	"testing"

	"github.com/hugo-ai/hugo/internal/store/browserbackends"
)

const pgTestsEnabled = false

func openPostgresTestStore(t *testing.T, _ ...browserbackends.StoreOption) (*browserbackends.Store, *sql.DB, string) {
	t.Helper()
	t.Skip("postgres tests require -tags db")
	return nil, nil, ""
}
