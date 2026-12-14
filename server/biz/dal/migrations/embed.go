// Package migrations embeds Goose SQL migrations into the server binary.
package migrations

import "embed"

// FS holds all ordered SQL migration files executed by goose/v3.
//
//go:embed *.sql
var FS embed.FS
