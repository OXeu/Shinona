<p align="center">
  <img src="web/public/shinona-logo.webp" width="64" height="64" alt="Shinona logo" />
</p>
<h3 align="center">Shinona</h3>
<p align="center">A self-hosted web app for running <a href="https://github.com/sky-valley/pi">pi</a> agents in sandbox workspaces.</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README_zh.md">简体中文</a>
</p>

<p align="center">
  <a href="docs/guide.md">Documentation</a> · <a href="#quick-start">Quick Start</a> · <a href="CONTRIBUTING.md">Contributing</a>
</p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.4-00ADD8?logo=go&amp;logoColor=white" alt="Go 1.27.4" /></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Vue-3-42b883?logo=vuedotjs&amp;logoColor=white" alt="Vue 3" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-blue" alt="Apache License 2.0" /></a>
</p>

## Preview

![Shinona showing the session sidebar, an agent conversation, and the workspace panel](docs/assets/preview.webp)

## Features

- Organize multi-turn conversations by project, follow replies and tool output as they arrive, and resume interrupted runs from saved steps.
- Share an E2B sandbox or an SSH-hosted Docker container across each project's sessions, with interactive terminals, files, and Git changes.
- Connect an OpenAI-compatible model endpoint and select MCP servers in the composer.
- Sign in with OpenID Connect and use the UI in English, Simplified Chinese, or Traditional Chinese.

## Quick Start

Install Go 1.27.4 or later, Make, a C compiler for the default SQLite-enabled build, and Node.js 24.11 or later in the 24.x series with npm. Node.js 22.18+ in the 22.x series and Node.js 26+ also work.

1. Register an OpenID Connect client with callback URL `http://127.0.0.1:5173/auth/oauth/callback`. Set `SHINONA_OAUTH_ISSUER`, `SHINONA_OAUTH_CLIENT_ID`, and `SHINONA_OAUTH_CLIENT_SECRET` in the checkout root’s `.env`, then start the API.

   ```sh
   make common
   go run ./cmd/shinona
   ```

2. In a second terminal, install the web dependencies and start the frontend.

   ```sh
   make bootstrap
   npm --prefix web run dev
   ```

3. Sign in at [http://127.0.0.1:5173](http://127.0.0.1:5173). On a new installation, the first successful sign-in becomes an administrator.
4. In **Settings → Model**, set an OpenAI-compatible base URL and API key. Fetch the model list and select a default model.
5. For E2B, set the API key in **Settings → Sandbox** and add the control-plane URL if you self-host E2B. For SSH, add a Docker host in **Settings → SSH servers** and select it under the project's **Manage sandbox** menu.

See the [guide](docs/guide.md) for OIDC account pre-creation, upgrades, LAN preview, MCP, and workspace configuration. [.env.example](.env.example) lists the startup variables.

## Deployment

Shinona serves HTTP and runs its embedded step workers in one process. The [Dockerfile](Dockerfile) builds a SQLite-enabled Linux amd64
binary with `CGO_ENABLED=1` and `-tags embedweb`. Deploy it with Docker and [docker-compose.ab.yml](docker-compose.ab.yml) for router-ab.
`SHINONA_DATABASE` defaults to `/data/shinona.db`, stored in the `shinona-data:/data` volume. Configure router-ab's `volumeCopies` and
`sqliteCopies` for online SQLite snapshots between A/B slots. `SHINONA_DATABASE` also accepts external MySQL or PostgreSQL URLs.
See the [deployment guide](docs/guide.md#deploy).

## Star History

[![Shinona GitHub star history](https://api.star-history.com/svg?repos=OXeu/shinona&type=Date)](https://www.star-history.com/#OXeu/shinona&Date)

## LICENSE

Shinona uses the [Apache License 2.0](LICENSE).
