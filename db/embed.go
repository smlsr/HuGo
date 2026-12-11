// Package db embeds HUGO's SQL migration sets for the cloud Postgres store and
// the bot SQLite store.
package db

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var cloudMigrations embed.FS

//go:embed migrations/bot/*.sql
var botMigrations embed.FS

// CloudMigrations returns an fs.FS rooted at db/migrations containing the
// embedded Postgres migrations for hugo-cloud.
func CloudMigrations() fs.FS {
	sub, err := fs.Sub(cloudMigrations, "migrations")
	if err != nil {
		panic("db: cloud migrations sub-fs: " + err.Error())
	}
	return sub
}

// BotMigrations returns an fs.FS rooted at db/migrations/bot containing the
// embedded SQLite migrations for hugod.
func BotMigrations() fs.FS {
	sub, err := fs.Sub(botMigrations, "migrations/bot")
	if err != nil {
		panic("db: bot migrations sub-fs: " + err.Error())
	}
	return sub
}
