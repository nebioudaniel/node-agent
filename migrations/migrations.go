// Package migrations embeds the SQL migration files so the coordinator can
// apply them at startup without needing the files on disk.
package migrations

import "embed"

// FS contains every .sql file in this directory.
//
//go:embed *.sql
var FS embed.FS
