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

Version 1.0.0 requires a fresh installation. Keep existing databases and backups separate. Follow the [four-service installation guide](./docs/deployment/deployment.md#四服务-docker-安装) with a verified image, three HTTPS origins and a new directory outside the repository.

```bash
scripts/domain-stack init /srv/new-api-1 new-api:1.0.0 \
  https://admin.example.com https://user.example.com https://biz.example.com
```

Open `https://admin.example.com/platform/` to create the administrator and register a second factor. Deploy the [customer frontend](./deploy/customer-site.conf.example) on the two customer origins. Keep each site's path intact at the reverse proxy. The platform console can search request logs across all authorized users, with separate personal and enterprise filters.

To make a personal request, follow these steps.

1. Add a channel, models and group in the platform console. Set [the channel credential](./docs/deployment/environment-variables.md#渠道和回执) on the relay.
2. Configure pricing, publish the configuration and verify all three acknowledgements. Fund the user or grant a subscription.
3. Sign in at `https://user.example.com/retail/`, create a personal API key and set it as `NEW_API_KEY`.

```bash
curl --fail-with-body https://user.example.com/retail/v1/responses \
  -H "Authorization: Bearer ${NEW_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"model":"your-enabled-model","input":"Hello!"}'
```

To onboard an organization, configure two-factor authentication or a passkey for the platform operator. Create the organization and share the one-time activation code privately with its administrator. Define model groups, preview and publish a contract, grant access to the administrator, and credit the wallet. The administrator activates their account at the organization's sign-in page and grants members their own limits and model groups.

The [Compose stack](./docker-compose.yml) uses separate PostgreSQL databases for platform administration, retail, enterprise operations and enterprise identity. Each service may use a separate log database. Back up both enterprise databases at the same recovery point and retain pending relay receipts.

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
