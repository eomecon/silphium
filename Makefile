SHELL := /bin/sh

# This machine's shell may export a stale GOROOT; dropping it keeps `go` on the
# toolchain that matches the installed binary.
GO := env -u GOROOT go
GOFMT := env -u GOROOT gofmt

# Minimum toolchain. Below it the build fails with confusing "package X is not
# in GOROOT" errors, because this machine also has a 2022-era go1.17.8 that
# /etc/paths.d/go puts on PATH for non-interactive shells (background jobs,
# hooks, CI runners). Fail with one readable line instead: see check-go.
GO_MIN := 1.21
GO_MAJOR_MIN := 1

DB_PATH ?= var/data/silphium.db
BIND ?= 127.0.0.1:20180
ENDPOINT ?= ws://$(BIND)
DB_USER ?= root
DB_PASS ?= root
NS ?= silphium
DB ?= main

.PHONY: check-go fmt-check vet lint check check-ui db schema web-install web-build build update-local run test cover cover-check release-build release-notes release-upload eval-memory

COVER_PROFILE ?= var/coverage.out

# Packages with endpoint-gated integration tests share one local test DB and
# migrate schema on startup; serializing them avoids concurrent schema writes.
GO_TEST_ARGS ?= $(if $(SILPHIUM_TEST_ENDPOINT),-p 1,)

# Refuse a toolchain this module cannot compile on. `go` below may be 1.17 from
# /usr/local/go when this runs without the interactive shell's PATH.
check-go:
	@v=$$($(GO) env GOVERSION 2>/dev/null | sed 's/^go//'); \
	major=$$(echo "$$v" | cut -d. -f1); minor=$$(echo "$$v" | cut -d. -f2); \
	if [ -z "$$v" ]; then \
		echo "找不到 go：$(GO) 失败" >&2; exit 1; \
	fi; \
	if [ "$$major" -lt $(GO_MAJOR_MIN) ] 2>/dev/null || { [ "$$major" -eq 1 ] && [ "$$minor" -lt 21 ]; } 2>/dev/null; then \
		echo "需要 go $(GO_MIN)+，PATH 命中的是 go$${v}（$$(command -v go)）" >&2; \
		echo "这台机器 /etc/paths.d/go 把 go1.17.8 放进了非交互 shell 的 PATH；" >&2; \
		echo "根治：sudo rm /etc/paths.d/go" >&2; \
		exit 1; \
	fi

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

# Frontend bundle embedded into the Go binary. node_modules is reused when the
# lockfile has not changed; dist is rebuilt on every call.
web-install:
	@if [ ! -f web/node_modules/.package-lock.json ] || [ web/package-lock.json -nt web/node_modules/.package-lock.json ]; then \
		cd web && npm ci; \
	fi

web-build: web-install
	cd web && npm run build

build: check-go web-build
	$(GO) build -o bin/silphium ./cmd/silphium

# Build, atomically install the local binary, restart Gateway, and verify the
# live process serves the embedded UI.
update-local:
	@scripts/update-local.sh

run: build
	./bin/silphium chat

test: check-go web-build
	$(GO) vet ./...
	$(GO) test $(GO_TEST_ARGS) ./...

fmt-check: check-go
	@files=$$(find . -type f -name '*.go' -not -path './.git/*' -not -path './web/node_modules/*' -not -path './var/*' -not -path './dist/*' -exec $(GOFMT) -l {} +); \
	if [ -n "$$files" ]; then \
		echo "gofmt 未通过，请格式化以下文件：" >&2; \
		echo "$$files" >&2; \
		exit 1; \
	fi

vet: check-go
	$(GO) vet ./...

# Prefer golangci-lint when it is already installed locally; otherwise fall back
# to go vet so the check gate never downloads tools from the public network.
lint: check-go
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "lint: 未找到 golangci-lint，使用 go vet ./..."; \
		$(GO) vet ./...; \
	fi

check: fmt-check vet test lint

# Page-shell guard for /ui pages (docs/design/frontend-layout.md); CI runs it too.
check-ui:
	@python3 scripts/check_page_layout.py

# Unit tests with a coverage profile, then the per-package table and the
# worst-covered functions (100% ones are left out of the function list).
cover: check-go web-build
	@mkdir -p $(dir $(COVER_PROFILE))
	$(GO) test ./... -count=1 -coverprofile=$(COVER_PROFILE)
	@echo ""
	@echo "Worst-covered functions:"
	@$(GO) tool cover -func=$(COVER_PROFILE) | awk '$$NF != "100.0%"' | sort -k3 -n | head -20
	@echo ""
	@scripts/cover-check.sh $(COVER_PROFILE) || true

# Enforce the per-package coverage floors in scripts/cover-check.sh. This is
# the gate CI runs; it fails the build when a package drops below its floor.
cover-check: check-go web-build
	@mkdir -p $(dir $(COVER_PROFILE))
	$(GO) test ./... -count=1 -coverprofile=$(COVER_PROFILE)
	@scripts/cover-check.sh $(COVER_PROFILE)

# Run the memory baseline (M4-0). Reads testdata/memory-eval/cases.json,
# replays the scripted conversations through the real stack, and prints the
# score table plus the doc line. Needs a live SurrealDB and a reachable model
# gateway; the same env vars the chat command reads (SILPHIUM_TEST_ENDPOINT,
# SILPHIUM_BASE_URL, SILPHIUM_EXTRACT_MODEL, …) apply.
eval-memory: check-go
	$(GO) run ./cmd/evalmem -cases testdata/memory-eval/cases.json

# Cross-compile the release archives into dist/ and write checksums.txt.
# Version comes from the first argument, else the top release heading in
# docs/CHANGELOG.md.
#   make release-build            # use docs/CHANGELOG.md
#   make release-build V=0.1.1    # one-off
release-build: check-go web-build
	@scripts/build-release.sh $(V)

# Print the release body for a version: docs/CHANGELOG.md section + artifact table.
#   make release-notes V=0.1.0
release-notes:
	@scripts/release-notes.sh $(V) dist

# Upload dist/ to GitHub, Gitee and GitCode. Needs gh, gitee, gc logged in.
#   make release-upload            # use docs/CHANGELOG.md
#   make release-upload V=0.1.0
release-upload:
	@scripts/upload-release.sh $(V)

readme:
	python3 scripts/readme.py
