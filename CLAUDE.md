# CLAUDE.md — Repository Guide for new-api

At the start of every session and every new task, before planning, coding, reviewing, or answering a project question, Read the repo-root `AGENTS.md` in full with the Read tool. Claude Code does not reliably inline an `@AGENTS.md` import, and memory, summaries, a grep, or an earlier turn's mention are not a substitute. `AGENTS.md` holds the binding rules; if this file and `AGENTS.md` disagree, follow `AGENTS.md`.

- If the task touches `web/`, also Read `web/AGENTS.md` before editing frontend files.
- If the task touches billing as defined under **Billing rules (mandatory read gate)** in `AGENTS.md`, also Read `.agents/rules/billing.md` in full before planning or editing.
- Before removing code or merging upstream, check `docs/architecture/fork-features.md`: the features listed there exist only in this fork.

## Stack

Go (Gin, GORM) backend, React 19 + TypeScript + Rsbuild console, SQLite/MySQL/PostgreSQL, optional Redis and ClickHouse (logs). Use Bun for the frontend.

## Directories

| Path | Responsibility |
| --- | --- |
| `router/`, `middleware/`, `controller/` | Routes, access checks, request handlers |
| `service/`, `model/` | Business logic; GORM models and migrations |
| `relay/` | Request relay; upstream adapters in `relay/channel/` |
| `setting/`, `common/`, `constant/`, `dto/`, `types/`, `i18n/`, `logger/`, `oauth/` | Runtime settings, shared code, backend text, sign-in providers |
| `pkg/` | Internal libraries, including `billingexpr/` and `jsplugin/` |
| `relaykit/`, `tokenkit/`, `pluginkit/` | Independent Go modules; must build with `GOWORK=off` on their own |
| `plugins/tasks/` | Built-in JavaScript task plugins |
| `web/`, `electron/` | Web console, desktop wrapper |
| `deploy/`, `scripts/`, `docs/` | Deployment samples, operations scripts, documentation |

## Commands

| Task | Command |
| --- | --- |
| Backend in Docker (port 3000) | `make dev-api`; after Go changes `make dev-api-rebuild` |
| Frontend dev server (port 5173) | `make dev-web` |
| Build the frontend | `make build-web` |
| Run the backend from source | `go run .` (needs `web/dist`) |
| Vet and build Go | `GOWORK=off go vet ./...`, `GOWORK=off go build ./...`; repeat in each independent module you changed |
| Test all Go modules | `make test` |
| Frontend checks, in `web/` | `bun check -b`, `bun run lint`, `bun run test` |
| Release binary (Linux amd64 only) | `make build-linux-amd64 RELEASE_VERSION=<tag>` |

## Constraints

- **Embedded files:** `//go:embed` compiles in `web/dist`, `web/public/email-assets/*.png`, `service/email_templates/email.html`, `plugins/tasks/`, `pluginkit/v1.schema.json`, `pluginkit/v1.d.ts`, `i18n/locales/*.yaml`, `common/log_text.zh-CN.json`, and `common/limiter/lua/rate_limit.lua`. Update the directive when you move one.
- **`web/dist` is not in Git.** The root package does not compile without it. For backend-only work, run `mkdir -p web/dist && touch web/dist/index.html`.
- **Keep `VERSION`.** It is empty on purpose; the Dockerfiles, `makefile`, and image workflows read or write it.
- **Keep the root directory clean.** Put scripts in `scripts/` and list them in `scripts/README.md`, deployment samples in `deploy/`, and documents in `docs/`. Do not leave logs, backups, or drafts in the repository.
- **Before you move or delete a file,** search for its path in Go code, the Dockerfiles, compose files, `makefile`, `.github/workflows/`, `electron/package.json`, and Markdown links.
- **Documentation:** add files under `docs/` only when the user asks for it, and link every new document from `docs/README.md`. Check statements against the code. Move outdated documents to `docs/archive/`, mark them `[DEPRECATED]`, and list them in `docs/archive/README.md`.
- **Environment variables:** when you add, change, or remove one, update `docs/deployment/environment-variables.md`, and `deploy/.env.example` if it lists the variable.
