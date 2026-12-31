WEB_DIR = ./web
API_DIR = .
DEV_WEB_PORT ?= 5173
DEV_STACK_DIR ?= $(HOME)/.local/share/new-api-dev-v1
DEV_PLATFORM_ORIGIN ?= https://admin.localhost
DEV_RETAIL_ORIGIN ?= https://user.localhost
DEV_ENTERPRISE_ORIGIN ?= https://biz.localhost
DEV_COMPOSE = docker compose --env-file .env -f compose.yaml -f "$(CURDIR)/docker-compose.dev.yml"
RELEASE_VERSION ?= $(shell cat VERSION)
RELEASE_COMMIT ?= $(shell git rev-parse HEAD)
RELEASE_TIME ?= $(shell date -u +%FT%TZ)
export RELEASE_VERSION RELEASE_COMMIT RELEASE_TIME

.PHONY: all build-shared-relay build-tokenkit-rust build-cpr-gateway build-linux-amd64 build-web build-all-web start-api dev dev-api dev-api-rebuild dev-web reset-setup test

all: build-all-web start-api

# Keep release assembly and cache warming in GitHub Actions.
.PHONY: require-actions warm-linux-amd64 assemble-linux-amd64
build-linux-amd64 warm-linux-amd64 assemble-linux-amd64: | require-actions
require-actions:
	@test "$$GITHUB_ACTIONS" = true || { echo "Release targets require GitHub Actions. See docs/deployment/local-development.md." >&2; exit 1; }

build-web:
	@echo "Building web frontend..."
	@cd $(WEB_DIR) && bun install --frozen-lockfile
	@cd $(WEB_DIR) && DISABLE_ESLINT_PLUGIN='true' VITE_REACT_APP_VERSION="$$RELEASE_VERSION" bun run build

build-all-web: build-web
	@cd $(WEB_DIR) && VITE_REACT_APP_VERSION="$$RELEASE_VERSION" bun run build:customer

# Keep the two Rust runtimes private to their archives. TokenKit preserves
# unwinding and the system allocator, Relay has a dedicated jemalloc heap.
relay-exports = relay_execution relay_prefix relay_dispatch relay_open relay_close relay_wait relay_apply relay_persist relay_allocator relay_buffer relay_free
build-shared-relay:
	@cd internal/sharedrelay/engine && cargo build --release --locked --target-dir target $(RELAY_CARGO_FLAGS)
	@cd internal/sharedrelay/engine/target/release && \
		ld -r $(addprefix -u ,$(relay-exports)) libshared_relay.a -o relay.o && \
		objcopy --wildcard --keep-global-symbol='relay_*' --strip-debug relay.o && \
		ar rcs librelay_host.a relay.o

build-tokenkit-rust:
	@cd tokenkit/rust && cargo build --release --locked --target-dir target

build-cpr-gateway:
	@cd cpr-transfer && RUSTFLAGS="-C target-feature=+crt-static" cargo build --locked --release --target x86_64-unknown-linux-gnu --target-dir target
	@mkdir -p internal/cprgateway/dist
	@cp cpr-transfer/target/x86_64-unknown-linux-gnu/release/cpr-transfer internal/cprgateway/dist/cpr-transfer
	@readelf -l internal/cprgateway/dist/cpr-transfer | awk '/INTERP/ {exit 1} /Program Headers/ {found=1} END {if (!found) exit 1}'

build-linux-amd64: build-shared-relay build-tokenkit-rust build-cpr-gateway
	@$(MAKE) assemble-linux-amd64

# Use the same target, profile and compiler flags for cached dependencies.
# The cache holds Go packages only. Both payloads are replaced before linking.
release-go = GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=1 GOWORK=off go build -trimpath -pgo="$$profile"
release-tags = relay_rust,tokenkit_rust,netgo,osusergo,cpr_gateway,release_bundle
release-profile = GOWORK=off go mod download github.com/MoeForge/moejs && profile=$$(GOWORK=off go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo

warm-linux-amd64:
	@mkdir -p internal/releasebundle/dist
	@touch internal/releasebundle/dist/index.html internal/releasebundle/cpr-transfer
	@$(release-profile) && $(release-go) -tags $(release-tags) ./internal/siteapp

assemble-linux-amd64:
	@git check-ref-format "refs/tags/$$RELEASE_VERSION" || { echo "Set RELEASE_VERSION to a valid release tag"; exit 1; }
	@test -s web/dist/index.html && test -s tokenkit/rust/target/release/libtokenkit.a && test -x internal/cprgateway/dist/cpr-transfer
	@test -s internal/cprgateway/dist/cpr-transfer && test -s internal/sharedrelay/engine/target/release/librelay_host.a
	@mkdir -p build
	@rm -rf internal/releasebundle/dist
	@cp -R web/dist internal/releasebundle/dist
	@cp internal/cprgateway/dist/cpr-transfer internal/releasebundle/cpr-transfer
	@$(release-profile) && $(release-go) -tags $(release-tags) \
			-ldflags "-s -w -extldflags=-static -X github.com/QuantumNous/new-api/common.Version=$$RELEASE_VERSION -X github.com/QuantumNous/new-api/internal/update.Commit=$$RELEASE_COMMIT -X github.com/QuantumNous/new-api/internal/update.BuildTime=$$RELEASE_TIME -X github.com/QuantumNous/new-api/internal/update.PublicKey=$$RELEASE_PUBLIC_KEY" \
			-o "build/new-api-$$RELEASE_VERSION" .
	@cd build && sha256sum "new-api-$$RELEASE_VERSION" > checksums-linux.txt

start-api:
	@cd $(API_DIR) && go run . "$(or $(NEW_API_SERVICE),platform)"

dev-api:
	@set -e; docker image inspect new-api-dev:local >/dev/null; \
	if [ ! -e "$(DEV_STACK_DIR)" ]; then \
		mkdir -p "$$(dirname "$(DEV_STACK_DIR)")"; \
		scripts/domain-stack init "$(DEV_STACK_DIR)" new-api-dev:local "$(DEV_PLATFORM_ORIGIN)" "$(DEV_RETAIL_ORIGIN)" "$(DEV_ENTERPRISE_ORIGIN)"; \
		touch "$(DEV_STACK_DIR)/private/admin/dev-stack"; \
	fi; \
	cd "$(DEV_STACK_DIR)"; test -f private/admin/dev-stack; \
	$(DEV_COMPOSE) up -d --no-build

dev-api-rebuild:
	@docker build -f Dockerfile.dev -t new-api-dev:local .
	@$(MAKE) dev-api

dev-web:
	@echo "Starting web frontend dev server..."
	@echo "Web frontend: http://localhost:$(DEV_WEB_PORT)"
	@cd $(WEB_DIR) && bun install
	@cd $(WEB_DIR) && NEW_API_WEB_TARGET=customer VITE_REACT_APP_SERVER_URL=http://127.0.0.1:3001 bun run dev -- --host 0.0.0.0 --port $(DEV_WEB_PORT)

dev: dev-api dev-web

# The main package embeds the ignored web/dist output and is covered after build-web.
test:
	@echo "Testing root Go module..."
	@root_module=$$(GOWORK=off go list -m); \
		root_packages=$$(GOWORK=off go list -e ./... | grep -vxF "$$root_module"); \
		GOWORK=off go test $$root_packages
	@echo "Testing relaykit Go module..."
	@cd relaykit && GOWORK=off go test ./...
	@echo "Testing tokenkit Go module..."
	@cd tokenkit && GOWORK=off go test ./...
	@echo "Testing pluginkit Go module..."
	@cd pluginkit && GOWORK=off go test ./...

reset-setup:
	@set -e; cd "$(DEV_STACK_DIR)"; test -f private/admin/dev-stack; \
	db_id=$$($(DEV_COMPOSE) ps -q platform-db); \
	test -n "$$db_id"; \
	test "$$(docker inspect --format '{{index .Config.Labels "new-api.development"}}' "$$db_id")" = "1.0.0"; \
	docker exec "$$db_id" psql -v ON_ERROR_STOP=1 --single-transaction -U postgres -d platform_db \
		-c 'DELETE FROM setups;' \
		-c 'DELETE FROM users WHERE role = 100;' \
		-c "DELETE FROM options WHERE key IN ('SelfUseModeEnabled', 'DemoSiteEnabled');"; \
	$(DEV_COMPOSE) restart platform

NOTE_SCRIPTS := .agents/skills/write-notes-like-deepseek/scripts
NOTES_BOARD_TITLE := new-api 工程决策看板

.PHONY: verify-issues verify-notes check-anchors notes-board notes-board-bundle
verify-issues:
	python3 scripts/verify_issues.py

verify-notes:
	npx tsx $(NOTE_SCRIPTS)/verify-agent-note-tree.ts
	npx tsx $(NOTE_SCRIPTS)/verify-agent-note-format.ts
	npx tsx $(NOTE_SCRIPTS)/verify-archived-agent-notes.ts

check-anchors:
	npx tsx $(NOTE_SCRIPTS)/check-note-anchors.ts

notes-board:
	npx tsx $(NOTE_SCRIPTS)/build-board.ts --init board.html "$(NOTES_BOARD_TITLE)"

notes-board-bundle:
	npx tsx $(NOTE_SCRIPTS)/build-board.ts --bundle .agents/notes demo.html "$(NOTES_BOARD_TITLE)"
