.PHONY: generate generate-go verify-generate

# renovate: datasource=docker depName=sqlc/sqlc
SQLC_VERSION := 1.31.1

# Local codegen, containerised so a dev needs no sqlc install.
generate:
	docker run --rm -v "$(CURDIR):/src" -w /src sqlc/sqlc:$(SQLC_VERSION) generate

# Same codegen as a Go tool rather than a container. This is the CI path: the
# ci-go image already has Go, so it avoids docker-in-docker. Pinned to the SAME
# version as `generate` so both routes emit byte-identical output.
generate-go:
	go run github.com/sqlc-dev/sqlc/cmd/sqlc@v$(SQLC_VERSION) generate

# Fail if the committed generated code no longer matches the .sql sources.
# Without this internal/db/dbq can silently drift from internal/db/queries — a
# hand-edit, a half-applied regen, or a schema change with no regen would all
# pass CI while the typed layer lied about the SQL underneath it.
#
# The diff prints BEFORE the exit-code check on purpose: when this fails, the
# log then contains sqlc's exact expected output, which is what you commit.
verify-generate: generate-go
	# -N (intent-to-add) so a BRAND-NEW generated file is visible to `git diff`,
	# which otherwise ignores untracked paths entirely — a whole missing
	# *.sql.go would sail straight through the check below.
	git add -N -- internal/db/dbq
	git --no-pager diff -- internal/db/dbq
	git diff --quiet -- internal/db/dbq
