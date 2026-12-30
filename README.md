<div align="center">

![new-api](/web/public/logo.png)

# New API

**An AI gateway for models, applications, and agents**

<p align="center">
  <a href="https://github.com/Calcium-Ion/new-api/releases/latest">
    <img src="https://img.shields.io/github/v/release/Calcium-Ion/new-api?color=brightgreen&include_prereleases" alt="release">
  </a><!--
  --><a href="https://github.com/users/Calcium-Ion/packages/container/package/new-api">
    <img src="https://img.shields.io/badge/docker-ghcr.io-blue" alt="docker">
  </a><!--
  --><a href="https://hub.docker.com/r/CalciumIon/new-api">
    <img src="https://img.shields.io/badge/docker-dockerHub-blue" alt="docker">
  </a>
  <a href="https://atomgit.com/QuantumNous/new-api" target="_blank">
    <img alt="AtomGit G-Star" src="https://atomgit.com/QuantumNous/new-api/star/badge.svg"/>
  </a>
</p>

<p align="center">
  <a href="https://trendshift.io/repositories/20180" target="_blank">
    <img src="https://trendshift.io/api/badge/repositories/20180" alt="QuantumNous%2Fnew-api | Trendshift" style="width: 250px; height: 55px;" width="250" height="55"/>
  </a>
  <br>
  <a href="https://hellogithub.com/repository/QuantumNous/new-api" target="_blank">
    <img src="https://api.hellogithub.com/v1/widgets/recommend.svg?rid=539ac4217e69431684ad4a0bab768811&claim_uid=tbFPfKIDHpc4TzR" alt="Featured｜HelloGitHub" style="width: 250px; height: 54px;" width="250" height="54" />
  </a><!--
  -->
  <a href="https://atomgit.com/QuantumNous/new-api" target="_blank">
    <img alt="AtomGit G-Star" src="https://atomgit.com/QuantumNous/new-api/star/new_badge.svg" width="250" height="55" />
  </a>
</p>

<p align="center">
  <a href="#features">Features</a> •
  <a href="#quick-start">Quick start</a> •
  <a href="#repository-layout">Layout</a> •
  <a href="#documentation">Documentation</a> •
  <a href="./CHANGELOG.md">Changelog (中文)</a> •
  <a href="#screenshots">Screenshots</a>
</p>

</div>

---

## 📝 Project Description

New API is a self-hosted AI gateway for applications, agents, and teams. Connect upstream model services such as OpenAI, Anthropic, Google Gemini, Azure OpenAI, AWS Bedrock, Vertex AI, DeepSeek, and Qwen, expose a consistent API to your clients, and manage routing, access, usage, and costs in one place.

This repository is a customized fork of [QuantumNous/new-api](https://github.com/QuantumNous/new-api). Use the [fork releases](https://github.com/Victor-Tau/new-api/releases) for the Linux amd64 server. The project badges above refer to upstream.

> [!IMPORTANT]
> - This project is intended solely for lawful and authorized AI API gateway, organization-level authentication, multi-model management, usage analytics, cost accounting, and private deployment scenarios.
> - Users must lawfully obtain upstream API keys, accounts, model services, and interface permissions, and must comply with upstream terms of service and applicable laws and regulations.
> - When providing generative AI services to the public, users should comply with applicable regulatory requirements and fulfill all filing, licensing, content safety, real-name verification, log retention, tax, and upstream authorization obligations required by their jurisdiction.

<!-- -->

> [!WARNING]
> When operating this project as a public generative AI service or API resale service, users should first complete all required filing, licensing, content safety, real-name verification, log retention, tax, payment, and upstream authorization obligations.

---

<a id="features"></a>

## Features

### Added in this fork

| Area | Features |
| --- | --- |
| [Enterprise sites](./docs/architecture/enterprise-multi-tenancy.md) | Separate consoles and API keys, model groups with per-organization contracts, prepaid wallets, member limits, and ledger exports |
| Membership | VIP levels with rolling growth points, top-up discounts by level, discount groups by verified email domain |
| Referrals | Invitation rewards and top-up rebates, credited automatically after a configurable delay |
| Payments and email | Stripe top-ups with a small-amount service fee, thin webhook events, [electronic invoices](./docs/guides/api-endpoints.md#电子发票) for verified CNY payments, and HTML account emails |
| Private transport | [CPR gateway](./cpr-transfer/README.md) for HTTP and WebSocket requests on channel type 65 |
| Routing | Forced service tier per channel, WebSocket-only Responses channels, model mapping during body passthrough |
| Codex | Model catalog at `GET /retail/v1/codex/models`, usage log labels for subagent and context compaction requests |

See [fork features](./docs/architecture/fork-features.md) (中文) for the endpoints, options, and code behind each item.

### Gateway

| Area | Features |
| --- | --- |
| Protocols | OpenAI Chat Completions, Responses, and Realtime; Anthropic Messages; Gemini; embeddings, rerank, images, and audio, with conversion between the text protocols through [RelayKit](./relaykit/README.md) |
| Routing | Model mappings, channel priorities and weights, retries, channel affinity, and multiple upstream keys |
| Usage and costs | Quotas, subscriptions, usage logs, cache accounting, and expression-based pricing |
| Access control | Users, groups, fine-grained permissions, API key restrictions, OAuth/OIDC, passkeys, two-factor authentication, and login session management |
| Asynchronous tasks | Image, video, and other task APIs through [JavaScript plugins](./pluginkit/README.md) |
| Web console | Channel, model, and user management, usage and audit logs, and a playground, in English and Simplified Chinese |

Available features depend on the channel, upstream model, and conversion path. See the [endpoint list](./docs/guides/api-endpoints.md) (中文).

<a id="quick-start"></a>

## Quick start

The published `calciumion/new-api` image contains the upstream project without the fork features. The installer in the [Docker installation guide](./docs/deployment/deployment.md) starts PostgreSQL and Redis and sets the gateway's required `SQL_DSN` automatically.

For a local trial with an existing PostgreSQL server, create an empty database reachable from Docker. Export `SQL_DSN` with its `postgres://` or `postgresql://` URL in the shell. Generate a secret once with `openssl rand -hex 32`, save it securely and export it as `SESSION_SECRET`. Run the prebuilt image from an empty working directory.

```bash
: "${SQL_DSN:?Export the PostgreSQL connection URL first}"
: "${SESSION_SECRET:?Export a persistent random session secret first}"
mkdir -p data updates
docker run --platform linux/amd64 --name new-api -d --restart unless-stopped \
  -p 127.0.0.1:3000:3000 \
  -e TZ=Asia/Shanghai \
  -e SQL_DSN \
  -e SESSION_SECRET \
  -v "$(pwd)/data:/data" \
  -v "$(pwd)/updates:/updates" \
  ghcr.io/victor-tau/new-api:latest
```

Open [the platform console](http://localhost:3000/platform/) and complete the setup wizard to create the administrator account. Back up PostgreSQL separately from the `data` and `updates` directories. Reuse the same `SESSION_SECRET` when you recreate the container, or users must sign in again.

Each site has its own URL and sign-in session. The platform console manages the installation and organizations. Use the [personal console](http://localhost:3000/retail/) for personal subscriptions, top-ups, and API keys. An organization with the site path `acme` uses `/acme/` for its console and `/acme/v1` for OpenAI clients.

> [!IMPORTANT]
> Upgrading an existing installation requires changing client Base URLs, OAuth redirects, payment callbacks, and health probes. Existing personal keys remain valid at `https://example.com/retail/v1`. Sign in again on each site. Requests to the previous unprefixed paths return 404. Keep the site prefix intact at the reverse proxy and check `GET /platform/api/status` for health. Review the [cutover and rollback steps](./docs/architecture/enterprise-multi-tenancy.md#地址切换与回退) before upgrading.

To make a personal request, follow these steps.

1. In the platform console, add a channel with your upstream API key, models, and group, and run a channel test.
2. Configure model pricing and make sure the user has quota or a valid subscription.
3. Sign in at `/retail/`, create a personal API key, and set it as `NEW_API_KEY`.

```bash
curl --fail-with-body http://localhost:3000/retail/v1/responses \
  -H "Authorization: Bearer ${NEW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"your-enabled-model","input":"Hello!"}'
```

To onboard an organization, configure two-factor authentication or a passkey for the platform operator. Create the organization and share the one-time activation code privately with its administrator. Define model groups, preview and publish a contract, grant access to the administrator, and credit the wallet. The administrator activates their account at the organization's sign-in page and grants members their own limits and model groups.

For production, use the [Compose configuration](./docker-compose.yml) with PostgreSQL and Redis. Set `POSTGRES_PASSWORD`, `REDIS_PASSWORD`, and `SESSION_SECRET` in `.env` first. See the [deployment guide](./docs/deployment/deployment.md) (中文) for HTTPS, reverse proxies, and updates. Server releases target Linux amd64 only.

| Component | Options |
| --- | --- |
| Main database | PostgreSQL ≥ 9.6, required via `SQL_DSN` |
| Log database | Uses the main database by default. Set `LOG_SQL_DSN` to a PostgreSQL URL for a separate database. |
| Cache | In-memory, with optional Redis |

<a id="repository-layout"></a>

## Repository layout

```text
.
├── main.go                  Server entry point; embeds web/dist
├── router/ middleware/ controller/
│                            HTTP routes, access checks, API handlers
├── service/ model/          Business logic and persistence
├── relay/                   Upstream adapters and request relay
├── internal/                Updates, CPR transport and test infrastructure
├── cpr-transfer/            Standalone Rust gateway for channel type 65
├── setting/ common/ constant/ dto/ types/ logger/ i18n/ oauth/
│                            Settings, shared code, translations, sign-in providers
├── pkg/                     Internal libraries (billing expressions, plugin registry, ...)
├── relaykit/ tokenkit/ pluginkit/
│                            Independent Go modules: protocols, token counting, plugin API
├── plugins/tasks/           Built-in JavaScript task plugins
├── web/                     React web console
├── electron/                Desktop wrapper
├── e2e/                     Cross-layer tests
├── deploy/                  Docker installation and environment samples
├── scripts/                 Operations scripts
├── docs/                    Documentation
├── Dockerfile, docker-compose.yml
└── Dockerfile.dev, docker-compose.dev.yml, makefile
```

Build, type-check, and test locally first. The [development guide](./docs/deployment/local-development.md) (中文) covers Go, Rust, and the web console. After an authorized push, check the commit SHA and results in [CI](./.github/workflows/ci.yml) for the full database matrix and in [CPR verification](./.github/workflows/cpr.yml) when applicable. Only the [release workflow](./.github/workflows/release.yml) builds and publishes official server releases. Read [AGENTS.md](./AGENTS.md) before contributing.

To merge upstream changes, add the original project as a remote:

```bash
git remote add upstream https://github.com/QuantumNous/new-api.git
```

<a id="documentation"></a>

## Documentation

Start with the [documentation index](./docs/README.md). Guides under `docs/` are in Simplified Chinese.

| Topic | Document |
| --- | --- |
| Architecture | [Overview](./docs/architecture/overview.md) · [Relay performance](./docs/architecture/relay-performance.md) · [Enterprise sites](./docs/architecture/enterprise-multi-tenancy.md) · [Fork features](./docs/architecture/fork-features.md) · [Authentication and sessions](./docs/architecture/authentication.md) |
| Deployment | [Deployment](./docs/deployment/deployment.md) · [Environment variables](./docs/deployment/environment-variables.md) · [Local development and CI](./docs/deployment/local-development.md) · [BT Panel](./docs/deployment/bt-panel.md) |
| Usage | [API endpoints](./docs/guides/api-endpoints.md) · [Channel settings](./docs/guides/channel-settings.md) · OpenAPI: [management](./docs/openapi/api.json), [relay](./docs/openapi/relay.json) |
| Extensions | [Task plugins](./pluginkit/README.md) · [Task Plugin API v1](./pluginkit/v1.md) · [RelayKit](./relaykit/README.md) · [TokenKit](./tokenkit/README.md) · [Desktop app](./electron/README.md) |
| Development | [AGENTS.md](./AGENTS.md) · [Documentation and decisions](./.agents/rules/documentation.md) · [Frontend conventions](./web/AGENTS.md) |

Upstream resources:

| Resource | Link |
| --- | --- |
| Official documentation | [Guides](https://docs.newapi.ai/en/docs) · [Installation](https://docs.newapi.ai/en/docs/installation) · [Environment variables](https://docs.newapi.ai/en/docs/installation/config-maintenance/environment-variables) · [API reference](https://docs.newapi.ai/en/docs/api) |
| Project exploration | [DeepWiki](https://deepwiki.com/QuantumNous/new-api) |
| Questions and discussion | [FAQ](https://docs.newapi.ai/en/docs/support/faq) · [Community](https://docs.newapi.ai/en/docs/support/community-interaction) |
| Upstream issues and releases | [GitHub Issues](https://github.com/QuantumNous/new-api/issues) · [Releases](https://github.com/QuantumNous/new-api/releases) |

---

<a id="screenshots"></a>

## Screenshots

Accounts, channels, plugin installation states, usage, prices, and costs shown below are simulated data. The marketplace displays the official plugin catalog. Click an image to view it at full size.

| Usage dashboard | Plugin marketplace |
| --- | --- |
| [![Usage dashboard with simulated requests, costs, and performance metrics](docs/images/screenshots/dashboard.en.jpg)](docs/images/screenshots/dashboard.en.jpg) | [![Official plugin marketplace with simulated installation status](docs/images/screenshots/plugin-marketplace.en.jpg)](docs/images/screenshots/plugin-marketplace.en.jpg) |
| **Model square** | **Usage logs** |
| [![Model square with simulated model pricing and availability](docs/images/screenshots/models.en.jpg)](docs/images/screenshots/models.en.jpg) | [![Usage logs with simulated tokens, costs, and response times](docs/images/screenshots/usage-logs.en.jpg)](docs/images/screenshots/usage-logs.en.jpg) |

---

## 🤝 Trusted Partners

<p align="center">
  <em>No particular order</em>
</p>

<p align="center">
  <a href="https://www.cherry-ai.com/" target="_blank">
    <img src="./docs/images/cherry-studio.png" alt="Cherry Studio" height="80" />
  </a><!--
  --><a href="https://github.com/iOfficeAI/AionUi/" target="_blank">
    <img src="./docs/images/aionui.png" alt="Aion UI" height="80" />
  </a><!--
  --><a href="https://bda.pku.edu.cn/" target="_blank">
    <img src="./docs/images/pku.png" alt="Peking University" height="80" />
  </a><!--
  --><a href="https://www.aliyun.com/" target="_blank">
    <img src="./docs/images/aliyun.png" alt="Alibaba Cloud" height="80" />
  </a><!--
  --><a href="https://io.net/" target="_blank">
    <img src="./docs/images/io-net.png" alt="IO.NET" height="80" />
  </a>
</p>

---

## 🙏 Special Thanks

<p align="center">
  <a href="https://www.jetbrains.com/?from=new-api" target="_blank">
    <img src="https://resources.jetbrains.com/storage/products/company/brand/logos/jb_beam.png" alt="JetBrains Logo" width="120" />
  </a>
</p>

<p align="center">
  <strong>Thanks to <a href="https://www.jetbrains.com/?from=new-api">JetBrains</a> for providing free open-source development license for this project</strong>
</p>

---

## 🔗 Related Projects

### Upstream Projects

| Project | Description |
|------|------|
| [One API](https://github.com/songquanpeng/one-api) | Original project base |
| [Midjourney-Proxy](https://github.com/novicezk/midjourney-proxy) | Midjourney interface support |

### Supporting Tools

| Project | Description |
|------|------|
| [new-api-key-tool](https://github.com/Calcium-Ion/new-api-key-tool) | Key quota query tool |
| [new-api-horizon](https://github.com/Calcium-Ion/new-api-horizon) | New API high-performance optimized version |

---

## Attribution

This fork is based on [QuantumNous/new-api](https://github.com/QuantumNous/new-api), originally developed from [One API](https://github.com/songquanpeng/one-api). See [NOTICE](./NOTICE) for upstream license terms and attribution.

---

## 🌟 Star History

<div align="center">

[![Star History Chart](https://api.star-history.com/svg?repos=Calcium-Ion/new-api&type=Date)](https://star-history.com/#Calcium-Ion/new-api&Date)

</div>

---

<div align="center">

### 💖 Thank you for using New API

If this project is helpful to you, welcome to give us a ⭐️ Star！

**[Official Documentation](https://docs.newapi.ai/en/docs)** • **[Issue Feedback](https://github.com/Calcium-Ion/new-api/issues)** • **[Latest Release](https://github.com/Calcium-Ion/new-api/releases)**

<sub>Built with ❤️ by QuantumNous</sub>

</div>
