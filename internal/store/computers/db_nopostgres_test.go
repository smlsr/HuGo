//go:build !db

package computers_test

import (
	"database/sql"
	"testing"

	"github.com/hugo-ai/hugo/internal/store/computers"
)

const pgTestsEnabled = false

func openPostgresTestStore(t *testing.T, _ ...computers.StoreOption) (*computers.Store, *sql.DB) {
	t.Helper()
	t.Skip("postgres tests require -tags db")
	return nil, nil
}
