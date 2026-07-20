// Package migrations embeds the SQL migration files into the binary so the
// server can apply them at startup without external tooling.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
