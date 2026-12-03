// Package migrations holds the schema, embedded so the binary carries it.
//
// The alternative — shipping .sql files beside the binary — means a container
// whose schema and code can disagree, and an operator who can "fix" a migration
// by editing a file in a running image. Embedding makes the pair atomic: one
// artifact, one schema, and a rollback of the image is a rollback of both.
package migrations

import "embed"

// Files is every migration, up and down. golang-migrate reads it through
// source/iofs.
//
// The pattern is *.sql rather than all: because this directory is also sqlc's
// schema input, and a stray .go file here (this one) must not become a
// migration.
//
//go:embed *.sql
var Files embed.FS
