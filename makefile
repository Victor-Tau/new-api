WEB_DIR = ./web
API_DIR = .
DEV_WEB_PORT ?= 5173
DEV_COMPOSE_FILE = docker-compose.dev.yml
DEV_POSTGRES_SERVICE = postgres
DEV_API_SERVICE = new-api
DEV_POSTGRES_DB = new-api
DEV_POSTGRES_USER = root
RELEASE_VERSION ?= $(shell cat VERSION)
RELEASE_COMMIT ?= $(shell git rev-parse HEAD)
RELEASE_TIME ?= $(shell date -u +%FT%TZ)
export RELEASE_VERSION RELEASE_COMMIT RELEASE_TIME

.PHONY: all build-tokenkit-rust build-cpr-gateway build-linux-amd64 build-web build-all-web start-api dev dev-api dev-api-rebuild dev-web reset-setup test

all: build-all-web start-api

# These targets compile source, including development servers and Go tests.
.PHONY: require-actions warm-linux-amd64 assemble-linux-amd64
build-web build-tokenkit-rust build-cpr-gateway build-linux-amd64 warm-linux-amd64 assemble-linux-amd64 start-api dev-api-rebuild dev-web test: | require-actions
require-actions:
	@test "$$GITHUB_ACTIONS" = true || { echo "Push your branch and use GitHub Actions. See docs/deployment/local-development.md." >&2; exit 1; }

build-web:
	@echo "Building web frontend..."
	@cd $(WEB_DIR) && bun install --frozen-lockfile
	@cd $(WEB_DIR) && DISABLE_ESLINT_PLUGIN='true' VITE_REACT_APP_VERSION="$$RELEASE_VERSION" bun run build

build-all-web: build-web

build-tokenkit-rust:
	@cd tokenkit/rust && cargo build --release --locked --target-dir target

build-cpr-gateway:
	@cd cpr-transfer && RUSTFLAGS="-C target-feature=+crt-static" cargo build --locked --release --target x86_64-unknown-linux-gnu --target-dir target
	@mkdir -p internal/cprgateway/dist
	@cp cpr-transfer/target/x86_64-unknown-linux-gnu/release/cpr-transfer internal/cprgateway/dist/cpr-transfer
	@readelf -l internal/cprgateway/dist/cpr-transfer | awk '/INTERP/ {exit 1} /Program Headers/ {found=1} END {if (!found) exit 1}'

build-linux-amd64: build-tokenkit-rust build-cpr-gateway
	@$(MAKE) assemble-linux-amd64

# Use the same target, profile and compiler flags for cached dependencies.
# Warming builds a library package without the embedded gateway or main.
release-go = GOOS=linux GOARCH=amd64 GOAMD64=v1 CGO_ENABLED=1 GOWORK=off go build -trimpath -pgo="$$profile"
release-tags = tokenkit_rust,netgo,osusergo
release-profile = GOWORK=off go mod download github.com/MoeForge/moejs && profile=$$(GOWORK=off go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo

warm-linux-amd64:
	@$(release-profile) && $(release-go) -tags $(release-tags) ./router

assemble-linux-amd64:
	@git check-ref-format "refs/tags/$$RELEASE_VERSION" || { echo "Set RELEASE_VERSION to a valid release tag"; exit 1; }
	@test -s web/dist/index.html && test -s tokenkit/rust/target/release/libtokenkit.a && test -x internal/cprgateway/dist/cpr-transfer
	@mkdir -p build
	@$(release-profile) && $(release-go) -tags $(release-tags),cpr_gateway \
			-ldflags "-s -w -extldflags=-static -X github.com/QuantumNous/new-api/common.Version=$$RELEASE_VERSION -X github.com/QuantumNous/new-api/internal/update.Commit=$$RELEASE_COMMIT -X github.com/QuantumNous/new-api/internal/update.BuildTime=$$RELEASE_TIME -X github.com/QuantumNous/new-api/internal/update.PublicKey=$$RELEASE_PUBLIC_KEY" \
			-o "build/new-api-$$RELEASE_VERSION" .
	@cd build && sha256sum "new-api-$$RELEASE_VERSION" > checksums-linux.txt

start-api:
	@echo "Starting api dev server..."
	@cd $(API_DIR) && go run main.go &

dev-api:
	@echo "Starting api services (docker)..."
	@docker compose -f $(DEV_COMPOSE_FILE) up -d --no-build

dev-api-rebuild:
	@echo "Rebuilding and starting api service (docker)..."
	@docker build -f Dockerfile.dev -t new-api-dev:local .
	@docker compose -f $(DEV_COMPOSE_FILE) up -d --no-build $(DEV_API_SERVICE)

dev-web:
	@echo "Starting web frontend dev server..."
	@echo "Web frontend: http://localhost:$(DEV_WEB_PORT)"
	@cd $(WEB_DIR) && bun install
	@cd $(WEB_DIR) && bun run dev -- --host 0.0.0.0 --port $(DEV_WEB_PORT)

dev: require-actions dev-api dev-web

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
	@echo "Resetting local setup wizard state..."
	@set -e; db_id=$$(docker compose -f $(DEV_COMPOSE_FILE) ps -q $(DEV_POSTGRES_SERVICE)); \
	if [ -n "$$db_id" ] && [ "$$(docker inspect --format '{{.Name}}' "$$db_id")" = "/new-api-dev-pg" ]; then \
		echo "Detected running docker dev PostgreSQL. Removing setup record and root users..."; \
		docker exec "$$db_id" \
			psql -v ON_ERROR_STOP=1 --single-transaction -U $(DEV_POSTGRES_USER) -d $(DEV_POSTGRES_DB) \
			-c 'DELETE FROM setups;' \
			-c 'DELETE FROM users WHERE role = 100;' \
			-c "DELETE FROM options WHERE key IN ('SelfUseModeEnabled', 'DemoSiteEnabled');"; \
		echo "Restarting docker dev api so setup status is recalculated..."; \
		docker compose -f $(DEV_COMPOSE_FILE) restart $(DEV_API_SERVICE); \
	else \
		echo "Start the isolated Docker development stack with 'make dev-api' before resetting setup."; \
		exit 1; \
	fi

NOTE_SCRIPTS := .agents/skills/write-notes-like-deepseek/scripts
NOTES_BOARD_TITLE := new-api 工程决策看板

.PHONY: verify-notes check-anchors notes-board notes-board-bundle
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
