SHELL := /bin/sh

# This machine's shell may export a stale GOROOT; dropping it keeps `go` on the
# toolchain that matches the installed binary.
GO := env -u GOROOT go

DB_PATH ?= var/data/silphium.db
BIND ?= 127.0.0.1:8000
ENDPOINT ?= ws://$(BIND)
DB_USER ?= root
DB_PASS ?= root
NS ?= silphium
DB ?= main

.PHONY: db schema build run test release-build release-notes release-upload

# Start a local SurrealDB on files (surrealkv) under var/. Foreground: Ctrl-C
# stops it. Installs the binary first when it is missing.
db:
	@bin=$$(scripts/install-surreal.sh) && { \
		echo "SurrealDB: $$bin"; \
		echo "数据目录: $(DB_PATH)"; \
		exec "$$bin" start --user "$(DB_USER)" --pass "$(DB_PASS)" --bind "$(BIND)" "surrealkv://$(DB_PATH)"; \
	}

# Apply every numbered migration in schema/, in file order. All statements are
# idempotent, so this is safe to run any number of times. The SurrealDB CLI drops
# a history.txt in the working directory, so it runs from var/tmp.
schema:
	@mkdir -p var/tmp
	@bin=$$(scripts/install-surreal.sh) && for f in "$(CURDIR)"/schema/*.surql; do \
		echo "应用 $$f"; \
		(cd var/tmp && "$$bin" sql -e "$(ENDPOINT)" -u "$(DB_USER)" -p "$(DB_PASS)" --ns "$(NS)" --db "$(DB)" < "$$f") || exit 1; \
	done

build:
	$(GO) build -o bin/silphium ./cmd/silphium

run: build
	./bin/silphium chat

test:
	$(GO) vet ./...
	$(GO) test ./...

# Run the memory baseline (M4-0). Reads testdata/memory-eval/cases.json,
# replays the scripted conversations through the real stack, and prints the
# score table plus the doc line. Needs a live SurrealDB and a reachable model
# gateway; the same env vars the chat command reads (SILPHIUM_TEST_ENDPOINT,
# SILPHIUM_BASE_URL, SILPHIUM_EXTRACT_MODEL, …) apply.
eval-memory:
	$(GO) run ./cmd/evalmem -cases testdata/memory-eval/cases.json

# Cross-compile the release archives into dist/ and write checksums.txt.
# Version comes from the first argument, else the VERSION file.
#   make release-build            # use VERSION
#   make release-build V=0.1.1    # one-off
release-build:
	@scripts/build-release.sh $(V)

# Print the release body for a version: CHANGELOG section + artifact table.
#   make release-notes V=0.1.0
release-notes:
	@scripts/release-notes.sh $(V) dist

# Upload dist/ to GitHub, Gitee and GitCode. Needs gh, gitee, gc logged in.
#   make release-upload V=0.1.0
release-upload:
	@scripts/upload-release.sh $(V)
