# Shinona guide

See the [English README](../README.md) or [简体中文 README](../README_zh.md) for a product overview.

## Run locally

Use Go 1.27.4 or later, Make, a C compiler for the default SQLite-enabled build, and Node.js 24.11 or later in the 24.x series with npm. Node.js 22.18+ in the 22.x series and Node.js 26+ also work.

`SHINONA_DATABASE` defaults to the local SQLite file `shinona.db`. It also accepts MySQL URLs (`mysql://user:password@host:3306/shinona`) and PostgreSQL URLs (`postgres://user:password@host:5432/shinona` or `postgresql://`). For MySQL or PostgreSQL, you can build with `-tags nosqlite` and `CGO_ENABLED=0` to omit the SQLite driver.

MySQL interpolates bound parameters by default so ordinary parameterized statements can execute in one database round trip.
Set `?interpolateParams=false` on the MySQL URL to opt out. The connection handshake defaults to `utf8mb4_bin`.
An explicit `charset` query option still requests a session character set.
When selecting a different character set, set a matching `collation` and disable interpolation for driver-incompatible character sets.

Register an OpenID Connect (OIDC) client with callback URL `http://127.0.0.1:5173/auth/oauth/callback`. Set `SHINONA_OAUTH_ISSUER`, `SHINONA_OAUTH_CLIENT_ID`, and `SHINONA_OAUTH_CLIENT_SECRET` in the project-root `.env` and start the API.

```sh
make common
go run ./cmd/shinona
```

In a second terminal, start the frontend.

```sh
make bootstrap
npm --prefix web run dev
```

Open `http://127.0.0.1:5173`. Vite proxies `/auth`, `/api/v1/`, `/api/pin-agents`, `/api/terminal/v1`, and `/api/preview/v1` to the Go API on
`127.0.0.1:8780`, including WebSocket upgrades for port previews. Shinona reads `.env` from its working directory with godotenv.
Exported variables take precedence over the file. Vite also reads `SHINONA_ADDR` and can use `SHINONA_API_ORIGIN` as an explicit
development proxy target. See [.env.example](../.env.example) for startup values.

### Preview on a trusted LAN

Start the API with `SHINONA_WEB_ORIGIN` set to the exact address other devices use, for example `http://192.168.1.20:5174`. Set `SHINONA_ADDR` to `0.0.0.0:8780` when another device connects. Build the web app and serve the preview on all IPv4 interfaces.

```sh
npm --prefix web run build
npm --prefix web run preview -- --host 0.0.0.0 --port 5174 --strictPort
```

Open the configured origin from the LAN so sign-in callbacks and terminal requests use the same address. HTTP carries sign-in and session traffic unencrypted. Use HTTPS for access beyond a trusted LAN.

### Single-binary build

To serve the web app from a single Go binary, build the frontend into `web/dist` first and compile with `-tags embedweb`.

```sh
make bootstrap
make build
```

The embedded binary is written to `.tmp/bin/shinona`. The web build emits gzip and Brotli sidecars. The server negotiates these representations, issues strong ETags, and serves byte ranges from the original assets.

When `embedweb` is enabled, Shinona serves the built assets from `/` and falls back to `index.html` for browser history routes. The `/auth/*`, `/api/*`, and `/preview/*` routes stay reserved for the backend. Set `SHINONA_WEB_ORIGIN` to the exact origin users open in their browser (for example `http://127.0.0.1:8780` when visiting the Go server directly) so host checks, cookies, and OAuth callbacks match. Default `go build` and `go run` omit the embedded frontend and use the common checkout prepared by `make common`.

## Language

Shinona supports English (US), Simplified Chinese (China), and Traditional Chinese (Hong Kong). Change the language on the sign-in page or in **Settings**. A browser stores its selection locally. On a first visit, Shinona uses the first supported browser preference and falls back to US English. The locale applies to the interface, dates, and app notifications. Conversation text and configured names keep their original language.

## Settings

Set the listen address with `SHINONA_ADDR`, the database with `SHINONA_DATABASE`, and the browser origin with `SHINONA_WEB_ORIGIN` in the startup environment or `.env`. If upgrading from a release with a saved Web origin, copy its value to `SHINONA_WEB_ORIGIN` before restarting.

OIDC sign-in limits are per IPv4 address or IPv6 /64 network. If you run Shinona behind a reverse proxy, set `SHINONA_TRUSTED_PROXIES` to the proxy's CIDR range and have the proxy append the client address to `X-Forwarded-For`.

**Sandbox**, **Shinona SSO**, and **Network** configure the instance. These settings use saved instance overrides first, then the
startup environment, then built-in defaults. **Use startup value** removes an individual override. A validated instance change takes effect in the saving
process immediately. Other Shinona instances sharing the database check the saved revision on their next settings access after a
five-second cache TTL. Concurrent requests can keep using the current configuration while a refresh is in progress.

In self-hosted deployments, **Settings → Network** lets operators allow active super administrator accounts to connect to
private and local network endpoints for **MCP servers**, **Model**, personal **SSH servers**, **OIDC**, and **Pin Agent** integrations.
The startup setting is `SHINONA_ALLOW_ADMIN_PRIVATE_ENDPOINTS`, which defaults to `false`. Regular accounts remain restricted
to public network addresses under this setting; existing explicit model and SSH endpoint allowlists are unaffected.

Each account configures its own **Model** and **MCP servers**. Those endpoints use public network addresses by default. An operator can allow specific private model endpoints by listing their HTTPS origins in `SHINONA_TRUSTED_MODEL_ORIGINS`. After upgrading from shared settings, enter the model and MCP settings for each account.

Grant an existing account access to instance settings by ID. Use the ID printed by `create-oidc-user` or returned by `GET /auth/session` for a signed-in account.

```sh
go run ./cmd/shinona grant-admin USER_ID
```

Use `revoke-admin USER_ID` to remove access. Administrators control which endpoints receive deployment credentials and which OpenID Connect issuer can sign users in. Shinona stores saved settings secrets in plaintext in the database. Settings API responses redact secret values and report whether they are set. Restrict access to the database and its backups.

## Agent workspace

Drag the dividers or focus them and use the arrow keys to resize the navigation, session list, recent list, and workspace panel. The Recent list starts with up to five read, inactive conversations that contain at least one turn. Opening a completed conversation marks the displayed turn as read. Use a session's menu to pin, rename, or remove it. Pinned sessions appear first within their group. You can remove and archive a session once all its turns are idle.

Use the project selector to add a project or filter sessions. **All projects** includes recent sessions from every project in your account. Send a message from the welcome composer to create a session in the selected project, or in the default project when **All projects** is selected. Project names can contain up to 80 characters and must be unique within your account. Session search matches titles and project names.

Opening session search focuses the input. The search icon, placeholder or typed text, and close button share the same vertical center. The focused field has a continuous ring around its rounded edge. The close button has a transparent resting background and an inset, rounded hover background. Press Escape or choose **Close** to clear the query and return focus to the search button.

Use the More menu beside a project to open **Manage sandbox**. The page shows the provider, the current status, and the sandbox ID when available. From there you can create, destroy, or recreate the workspace and set a provider and template for the project. E2B projects can also override their timeout and timeout action. Empty fields inherit the instance defaults. Changing the provider, effective template, or timeout action destroys the current workspace, and the next use provisions a new one. Destroying or recreating a sandbox also closes its terminal shells. If the project configuration or selected sandbox has changed since you loaded the page, review the refreshed status before confirming again. Conversation history stays in Shinona.

You can remove a named project once it has no running turns. Removal closes its terminals and destroys its retained sandbox before stopping queued turns and moving its sessions to the default project. Conversation history remains available. If sandbox cleanup fails, the project remains and its turns stay with it.

The workspace panel has **Changes & Commit**, **Git History**, and **Files**. You can inspect the workspace during and between turns
once the agent or terminal has provisioned it. Files supports folders and UTF-8 previews. The Git panels use a repository at the
selected workspace folder and support diffs, the latest 40 commits, and a local commit of selected paths. A commit requires exclusive
workspace access. Unrelated staged changes stay staged.

In the **Files** tab, open a folder and choose **Set as working directory** to use that folder for **Changes & Commit** and **Git History**. The selection applies to all sessions in the project, including sessions in the account's default project. You can change it during a turn while the workspace is available. Changes, history, diffs, and commits stay inside the selected folder. Renames across the folder boundary appear as additions or deletions. **Files** continues to browse the whole workspace, and choosing the workspace root restores the default behavior.

If the project or working directory changes while you review changes, select the files again before committing. API clients include the `selection` returned by `GET /api/v1/sessions/{id}/workspace/changes` in the commit request. A missing selection returns `409 WORKSPACE_SELECTION_CHANGED` immediately. A stale selection returns the same error when the [commit operation completes](#sandbox-peek).

Chat renders assistant Markdown in a virtualized transcript. Each activity group expands directly to its thinking and tool calls. On success, the last activity button displays the elapsed time. Tool calls start collapsed, including failures. Chat errors appear as system messages. The composer handles queue and running state.

Use **Revert message** under a user prompt once the session is idle. Confirm to remove that turn and all later turns from the transcript and future model context, and replace the composer draft with the selected prompt and images. Shinona retains the reverted records in the database and leaves workspace files and Git history in place.

### Bidirectional workspace files and hybrid session artifacts

The authenticated API under `/api/v1/sessions/{id}/workspace` can create or edit UTF-8 files up to 512 KiB, upload files up to 16 MiB,
extract supported archives, create directories, and delete paths. It also serves raw files up to 16 MiB and folder archives up to 32 MiB.
Paths are relative to the workspace root. File mutations take exclusive workspace access.

An agent can publish workspace files in the transcript with `publish_artifact`. Shinona stores files up to 4 MiB in the database.
Larger artifacts keep metadata and read the original path in the sandbox at download time. A live artifact can expire when the file
changes or the workspace is no longer available. List artifacts at `GET /api/v1/sessions/{id}/artifacts` and download them at
`GET /api/v1/artifacts/{artifactId}/download`.

## Authentication

Shinona signs users in through OpenID Connect. Login uses revocable, seven-day, HTTP-only cookies with SameSite Lax. An HTTPS `SHINONA_WEB_ORIGIN` enables secure cookies. HTTP origins are accepted on loopback or an explicitly configured private IP address. The REST API requires sign-in, scopes sessions and preferences by account ID, and checks the browser origin on writes.

`SHINONA_AUTH_RATE_LIMIT_ENTRIES` caps the number of recently used address buckets for the OIDC start route. It defaults to 8192 and accepts 1–262144. Restart Shinona after changing the setting.

Configure the provider with the startup variables before signing in. Administrators can manage provider configuration under **Settings → Shinona SSO**. Use a provider or client that restricts sign-in to your intended users.

| Setting | Value |
| --- | --- |
| `SHINONA_WEB_ORIGIN` | Browser origin. The default is `http://127.0.0.1:5173`. |
| `SHINONA_OAUTH_ISSUER` | The provider's public HTTPS discovery issuer, such as `https://accounts.google.com`. |
| `SHINONA_OAUTH_CLIENT_ID`, `SHINONA_OAUTH_CLIENT_SECRET` | The provider's confidential web client credentials. |
| Callback URL | Append `/auth/oauth/callback` to `SHINONA_WEB_ORIGIN`. Open the app from that exact origin. |

OIDC uses the authorization-code flow with PKCE, state, and nonce checks. The provider's exact issuer and subject identify an account. Email is profile information. Accounts are created on first sign-in unless the issuer and subject already belong to an account.

### First administrator and pre-created accounts

On a new database, the first successful OIDC session grants its account administrator access in the same transaction. The grant is awarded once, even if sign-ins overlap. Later accounts start as members, and deleting or demoting the first administrator does not reopen the grant. Complete the first sign-in with the intended administrator before opening the application to other eligible users.

You can pre-create an account to obtain its ID before the user signs in. Use the exact issuer and subject that the provider issues for your client.

```sh
go run ./cmd/shinona create-oidc-user https://id.example.com/tenant OIDC_SUBJECT you@example.test
```

The command prints the account ID. It accepts an HTTPS issuer, a non-empty subject, and a valid email address, which it trims and lowercases. Pre-created accounts start as members. If a pre-created account signs in first, it becomes administrator. If another account signs in first, that account becomes administrator instead. Use `grant-admin USER_ID` to grant or recover administrator access explicitly.

### Upgrade an existing database

Back up the database and stop older Shinona processes before starting the upgrade. The migration removes password credentials, email verification data, and saved Resend settings. All users must sign in again. Existing OIDC bindings, account IDs, roles, and account data are preserved. A database with existing accounts keeps its existing role assignments and skips the automatic first-admin grant.

For an account that previously signed in only with a password, verify the new issuer and subject with your identity provider and bind them to its existing account ID before the user signs in. Use the account ID from your existing installation or account records.

```sh
go run ./cmd/shinona bind-oidc-user USER_ID https://id.example.com/tenant OIDC_SUBJECT
```

Binding preserves ownership and permissions and requires both an unbound account and an unclaimed issuer and subject. If the database has no enabled OIDC administrator, bind an existing admin or run `grant-admin USER_ID` for an enabled OIDC account.

### Account

Open **Account** from the avatar menu to edit the nickname or upload a PNG, JPEG, or WebP avatar up to 512 KiB. Resetting an uploaded avatar restores the OIDC profile picture when available.

### User management

Administrators can open **User management** from the avatar menu to search accounts, grant or revoke administrator access, and disable or re-enable other users. A disabled account loses its login sessions and keeps its projects and conversation history.

An administrator can permanently delete another account from the same menu. This removes its projects, conversations, settings, and OIDC binding from Shinona and stops its active turns. Retained workspaces, including any detached terminal shells, and snapshots can be cleaned up through their provider. An eligible OIDC identity can sign in again as a new account after deletion.

## Sandboxes

A project uses one workspace with one filesystem and one process table, hosted in an E2B sandbox or a Docker container on an SSH host.

Sessions in the same project can run turns concurrently. Each turn holds a shared project lease from workspace setup through cleanup. Resumable turns acquire it for each step. Workspace inspections can borrow a live workspace or take a shared lease of their own.

Sandbox lifecycle changes and workspace commits take the exclusive side of that in-process project lease. If the lease is busy, the operation returns `409 WORKSPACE_BUSY`. Lifecycle changes also take a database project lock that blocks new turn claims and checks for running turns across instances. Terminal workspace requests use a separate shared lease that excludes lifecycle changes, so terminal requests and turns can proceed concurrently.

Shinona bounds workspace requests independently of the sandbox's idle lifetime. `SHINONA_WORKSPACE_OPERATION_TIMEOUT_SECONDS` sets the service deadline for workspace reads, edits, status checks, and terminal operations, including creation (default 15, range 1–600). `SHINONA_PROJECT_SANDBOX_TIMEOUT_SECONDS` controls project sandbox lifecycle requests and agent startup through sandbox acquisition (default 120, range 1–900).

`SHINONA_WORKSPACE_CLEANUP_TIMEOUT_SECONDS` controls the time allowed for workspace cleanup, including releasing terminal request connections and closing shells during project or session cleanup (default 5, range 1–60). E2B uses it to stop interrupted commands, discard newly created sandboxes that a project did not retain, and clear bindings after remote sandbox deletion. SSH uses it to close an unresponsive transport after command cancellation. Restart Shinona to apply startup changes.

E2B and SSH share one sandbox per account and project across sessions and turns. Shinona uses E2B as the instance default when both providers are configured. A project keeps its assigned provider until you switch it from **Manage sandbox**. The optional **Terminal** panel sits below the chat. Drag the divider or focus it and use the arrow keys to resize. Each tab runs an independent interactive shell in the project workspace. The terminal uses Bash when available and falls back to `sh`. A conversation supports up to eight tabs, and a sandbox supports up to 32. Shinona keeps shells detached when the panel is hidden or the browser disconnects.

Each browser remembers the active tab and panel visibility by conversation and restores up to 256 KiB of recent output per tab. Closing a tab ends its shell. When a conversation is archived, Shinona tries to close its shells in the current project sandbox.

Forward `/api/terminal/v1` and `/api/terminal/v1/` over HTTP through the reverse proxy. Preserve browser `Origin` and `Sec-Fetch-Site` headers for same-origin JSON writes (`/create`, `/close`, `/input`, `/resize`). Polling works with ordinary proxy response buffering.

Agent turns require an OpenAI-compatible endpoint that serves streaming Chat Completions. The E2B template needs `sh` for workspace shell access.

1. Enter the API root in **Settings → Model**, such as `https://api.openai.com/v1`.
2. Set the API key.
3. Use **Fetch models** and select the default model. Shinona requests `GET /models` under that base URL.

The model picker requires a model catalog. [OpenAI model listing reference](https://developers.openai.com/api/reference/resources/models/methods/list)

### Composer

- Attach PNG, JPEG, or WebP images using the picker, paste, or drag and drop. A turn accepts up to four images totaling 4 MiB. The endpoint and model must support images. User messages load their images separately from the transcript. Model requests include earlier images when the model accepts them.
- In **Options**, select the model, permissions, and thinking effort for the next turn. **Read only** exposes the sandbox read tool. **Workspace access** also exposes write, shell commands, and tools from the selected MCP servers. Thinking effort depends on endpoint support. The context indicator updates when the model endpoint reports token usage. It shows the latest measured context usage and the model's context limit when available.
- In **Options**, use **Set as default** to save those three choices to your account for newly opened composers. **Reset to defaults** restores the saved choices in the current composer. If a saved model disappears from the catalog, the composer uses the account's default model.
- A conversation restores the options and MCP servers from its latest submitted turn. The browser remembers each conversation's unsent selection for the signed-in account and restores it when the page reloads.
- During a turn, the composer button stops the run when the draft is empty and queues the draft when it has text or an image. Right-click the queue button or press **Shift+F10** to open the action menu. In **Settings → Preferences**, choose **Queue** or **Steer** for Enter during a run. Steer supplies text to pi at its next checkpoint. Stopping an active turn leaves its queued turns intact.
- Add, edit, and remove your remote servers in **Settings → MCP servers**. Enter a unique name, the Streamable HTTP endpoint URL, and choose **No authentication**, **Bearer token**, or **OAuth**. Each Shinona account can connect to an OAuth server from this page. The composer lets you enable multiple MCP servers. Each submission uses the current selections and exposes the selected servers’ remote tools with text results. [MCP Streamable HTTP specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http)

For OAuth, save the server and select **Sign in**. Shinona discovers the authorization server and uses authorization code with PKCE S256. If the server requires a pre-registered client, register `SHINONA_WEB_ORIGIN` followed by `/auth/mcp/callback` as the redirect URL. Enter the registered client ID in the MCP server settings and provide the client secret if the registration requires one. Leave the client ID empty to use a Client ID Metadata Document or Dynamic Client Registration when the authorization server supports it. The metadata document requires Shinona to be reachable over HTTPS.

Shinona saves each account's grant in the database and can refresh it when the provider issues a refresh token. **Disconnect** removes Shinona's saved grant. [MCP authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)

Each account can configure up to 16 MCP servers. Server URLs must omit embedded credentials, queries, and fragments. **Remove all** clears the current account's server list and its saved grants. MCP responses can contain up to 4 MiB per JSON response or server-sent event, and up to 16 MiB per event stream. Tool discovery accepts up to 64 tools per server and reports an error if listing would require more than 64 pages.

### Sandbox peek

These REST endpoints use sandbox peek to return results asynchronously. Append any path in the second column to its base path.

| Base path | Requests |
| --- | --- |
| `/api/v1/sessions/{id}/workspace` | `PUT /root`, `GET /changes`, `GET /history`, `GET /files`, `GET /preview`, `POST /commits` |
| `/api/v1/projects/{id}/sandbox` | `GET`, `PUT /config`, `POST`, `DELETE`, `POST /recreate` |
| `/api/v1/projects/{id}` | `DELETE` |
| `/api/v1/settings/ssh` | `POST /connection-test` |

The server validates the request format before starting background work. Workspace inspections, `PUT /api/v1/sessions/{id}/workspace/root`,
and workspace commits verify session ownership synchronously. Workspace commits check session ownership again in the background.
Project operations and connection tests for saved SSH servers check resource ownership in the background.
The server returns `202 Accepted` with `{"peekId":"...","status":"pending"}` while the operation runs independently of the request.
The server stores the final response in memory. Background workspace inspections batch sandbox work into a single command.
`GET /api/v1/sessions/{id}/workspace/root` reads the saved working directory from the database synchronously.

Poll `GET /api/v1/sandbox/peek/{peekId}` from the same account with no request body. The web app uses exponential backoff starting at 100 ms
and capped at 3 seconds. Each poll immediately looks up the entry in memory, without sandbox or database calls in the peek handler. It
returns the same `202` response while the operation is running. The first poll to collect the finished result returns the operation's
HTTP status and body, including the [coded error header](#http-errors) on failures, and removes the entry.

Peek entries live in the server process. A poll returns HTTP `404` with `X-Shinona-Error-Code: PEEK_NOT_FOUND` and a JSON `message` if it reaches another instance, belongs to another account, or references an expired or consumed entry. The web app automatically resends the initial request on that error, up to three restarts.

### E2B Cloud and self-hosted E2B

Configure the E2B API key in **Settings → Sandbox**. The E2B template defaults to `base`. New workspaces run as `root` in `/root`. Set **Workspace user** or **Workspace directory** to override them. These settings also accept startup values from `SHINONA_E2B_WORKSPACE_USER` and `SHINONA_E2B_WORK_DIRECTORY`. Changes take effect on the next connection. Clearing an override restores the `root` default without recreating the sandbox.

Outbound access follows the E2B project or self-hosted network configuration. Shinona requests private ingress to obtain a traffic access token on self-hosted runtimes that issue credentials for private sandbox URLs. [E2B network controls](https://e2b.dev/resources/run-ai-generated-code-safely)

For background workspace inspections, E2B reuses a warm sandbox handle when the sandbox ID and idle timeout match, skipping a control-plane `Connect` call. The handle is cached for half the idle timeout, up to two minutes. If a warm inspection encounters a transport failure while its context is still active, Shinona discards the handle and retries through the normal connection path.

Shinona saves the sandbox ID and its private data-plane tokens in the database for each account, project, and E2B control plane. Sessions without a named project use the account's default workspace. Configure the fallback active window and expiration action under **Settings → Sandbox** with **Timeout in seconds** and **On timeout**. Their startup values are `SHINONA_E2B_TIMEOUT` (300 seconds) and `SHINONA_E2B_ON_TIMEOUT` (`pause`). Each project can override either value. Shinona requests this window when connecting or creating a sandbox and renews it while an agent holds the workspace. Detached terminal shells follow the sandbox's idle lifetime. E2B runtime limits still apply. On expiration, **Pause** preserves the filesystem and memory, and **Kill** terminates the sandbox. The action is set when the sandbox is created. [E2B sandbox persistence](https://docs.e2b.dev/sandbox/persistence)

If a project still has a sandbox on a previous E2B control plane, Shinona keeps the project and its remaining binding when removal cannot finish. An operator can restore the previous connection. Select E2B in **Manage sandbox**, destroy the old sandbox, then retry project removal. Repeat the cleanup for each control plane that still has a binding.

Self-hosted deployments need to support the sandbox connect endpoint and auto-pause if **Pause** is selected. With **Pause**, when E2B reports that a saved sandbox is gone, the next turn tries to restore an existing snapshot. If none is usable or snapshot listing is unsupported, Shinona provisions a clean workspace from the configured template. With **Kill**, the next turn after expiration provisions directly from the template. Temporary outages and authentication errors leave the saved workspace association in place. [E2B snapshots](https://docs.e2b.dev/sandbox/snapshots)

For a self-hosted deployment, configure the endpoints as follows.

- Set **E2B base URL** (`SHINONA_E2B_BASE_URL`) to the control plane. Typical values are `https://api.<cluster-domain>` and `http://127.0.0.1:3000` for local development.
- **E2B API version** (`SHINONA_E2B_API_VERSION`) defaults to `auto`. It tries v2 first and can switch to v1 when the route is unavailable. Shinona caches the discovered version per control-plane endpoint across settings reloads for the lifetime of the process. Set `v1` or `v2` to use a specific version.
- Set the cluster domain separately for wildcard sandbox hosts. The adapter uses the sandbox domain returned by E2B and falls back to `SHINONA_E2B_DOMAIN` when configured.
- For a separate header-routed envd proxy, set `SHINONA_E2B_PROXY_URL`, for example `http://127.0.0.1:3002`.

Shinona authenticates data-plane calls with the sandbox credentials returned by E2B, including the traffic token for private ingress. The E2B SDK equivalents `E2B_API_URL`, `E2B_SANDBOX_URL`, and `E2B_DOMAIN` also work. [E2B self-hosted runtime configuration](https://github.com/e2b-dev/runtime/blob/main/DEV-LOCAL.md)

### SSH

Use a Linux SSH host with `sh`, `base64`, and a user that can run the Docker CLI. In **Settings → SSH servers**, add a name, host and port, SSH user, and verified SHA256 host key fingerprint. Paste a private key or select it from your device. Use a key without a passphrase. **Test connection** checks SSH authentication and access to Docker on a saved server or a draft. Shinona stores the key with the account and only returns the server details when you load settings. Choose a saved SSH server under the project's **Manage sandbox** menu. You can edit a server while projects use it. Future connections use the updated settings, and workspace files stay on the host where they were created. To remove a server, switch those projects to another provider first. If cleanup fails during a provider switch, you can continue after confirming that the previous workspace may remain on its original provider.

User-configured SSH hosts use public network addresses by default. An operator can allow exact private addresses through `SHINONA_TRUSTED_SSH_ADDRESSES`. An operator can also supply an optional shared SSH provider with the startup values in [.env.example](../.env.example).

An edit can keep the saved private key while the normalized host and port match the server's current address. If another edit changes the address before a keyless save completes, the save is rejected and asks for a private key.

When you change a saved server's host or port, provide a private key again before saving or testing the draft. Shinona rejects a changed address with an omitted key before it connects. Edits to the same canonical host and port can keep the saved key.

The SSH provider keeps one container per account and project across runs and SSH connections. It creates new containers as UID and GID 0 (root) with an owned home and workspace, all Linux capabilities dropped, and no-new-privileges enabled. The default limits are 2 CPUs, 4 GiB of memory with no additional swap, and 512 processes. Operators can override these settings for shared and personal SSH providers using the `SHINONA_SSH_CONTAINER_*` startup variables.

The default Docker image is `buildpack-deps:bookworm-scm` and the default working directory is `/workspace`. Custom images need `sh`, `sleep`, `setsid`, and standard file utilities. Preloaded workspace files need permissions that let the configured user read or modify them. Include a user entry for the configured UID if tools need to resolve its name. Terminal shells run detached inside the sandbox and use Bash when installed, otherwise `sh`. The terminal runner uses `python3` when available and falls back to `script` from util-linux together with `stty`. The repository panel requires Git.

The `script` backend supports `tty` implementations that omit the trailing newline. It records the device path with a newline and can still resize terminals whose previously recorded paths end at EOF.

The terminal launcher uses `setsid` or `nohup` when available. With neither utility, it detaches the worker by ignoring hangups. Each launch path passes the working directory, terminal dimensions, and original shell umask to both terminal backends.

Shinona applies resource limits to existing containers when they next run. Their original user and capabilities remain in effect until the project sandbox is recreated. Export any workspace files you want to retain before using **Recreate sandbox**.

### Sandbox port preview and environment snapshots

List listening ports at `GET /api/v1/sessions/{id}/preview/ports` and request a preview URL with
`POST /api/v1/sessions/{id}/preview/access`. Open the returned URL directly in a browser tab. By default, Shinona returns the provider's
native E2B URL when available or a `direct_proxy` URL that requires the session owner's Shinona login.

Direct previews share Shinona's browser origin. Open apps you trust there, or configure the separate preview origin below.
The proxy adds a trailing slash to the preview URL so relative links, assets, and requests resolve under the forwarded port.
It forwards forms and WebSockets, rewrites redirects to the upstream app to stay under the preview URL, and scopes app cookies to
that URL's path. Shinona's login cookies stay with Shinona. For apps that generate URLs from a base path, use the preview mount
passed in `X-Forwarded-Prefix`.

- Route `/api/preview/v1/` to Shinona on the app origin and pass WebSocket upgrades through any reverse proxy.
- To serve isolated previews, set `SHINONA_PREVIEW_ORIGIN` to an HTTP(S) origin with a different hostname or port from the app
  and webhooks. Shinona issues signed URLs that expire after 15 minutes. Route `/preview/` on that host to Shinona.
- Share `SHINONA_PREVIEW_SIGNING_SECRET` across replicas that serve isolated previews. It accepts a hex or raw secret.
  When unset, each instance generates its own secret.
- Set `SHINONA_PREVIEW_DISABLE_WS=true` to disable preview proxy WebSocket upgrades when the reverse proxy only supports HTTP.

Capture a provisioned project sandbox with `POST /api/v1/projects/{id}/snapshots`. E2B uses its snapshot API where supported and
SSH-backed Docker saves a container image. Each account can keep up to 20 snapshots. Applying a snapshot sets the target project's
provider and template for future provisioning. If the effective provider or template changes, Shinona destroys its current workspace.

## Pin Agent integrations

By default, Shinona connects to remote A2A Agent Cards and JSON-RPC endpoints on public network addresses. Active super
administrators can use private endpoints when the operator enables the option under [Settings → Network](#settings).
In trusted deployments that embed the A2A adapter, setting `AllowPrivateEndpoints` explicitly permits private addresses,
including non-loopback private networks, at URL validation and when dialing through the adapter's default HTTP client.

Rotating a webhook replaces the URL token and, when configured, its bearer or signing secret in one atomic update. If persistence fails, the previous URL and secret remain valid. Trigger bodies larger than 256 KiB return HTTP 413. The body limit uses the underlying HTTP response writer so the server closes an over-limit HTTP/1.x connection even when middleware wraps that writer.

### Pin Agent schedules and notification channels

Enable the `schedule` plugin on a Pin Agent to run cron or one-time prompts. Schedules use the agent's main session or a new isolated
session. Set an overlap policy to skip or queue runs when the main session is busy. The schedules API supports manual runs and run history.
Use `always` or `on_error` to send automatic outcome notifications. Enable `notify` to let the agent send or silence notifications
from its turn.

Notification channels belong to the account and are managed at `/api/v1/notifications/channels`. Channels support webhook, Feishu,
Telegram, Slack, Discord, and email. External delivery follows the account's minimum severity and quiet hours. Urgent notifications
bypass quiet hours.

- `email_resend` uses a Resend API key as the channel secret and defaults to `https://api.resend.com`.
- `email_smtp` accepts `host[:port]`, `smtp://host[:port]`, or `smtps://host[:port]`. The default ports are 587 for SMTP and 465 for
  implicit TLS. Use the channel secret for the SMTP password. SMTP authentication requires TLS.
- Both email kinds accept a `from|to` target or a JSON string containing `from` and `to`. SMTP also accepts a `username` in the
  JSON target and defaults it to the sender address.

Browser Web Push uses account-scoped subscriptions at `/api/v1/notifications/web-push`. To enable delivery, set
`SHINONA_VAPID_PUBLIC_KEY` and `SHINONA_VAPID_PRIVATE_KEY` to a matching base64url P-256 key pair. The public key is an
uncompressed point and the private key is a 32-byte scalar. Set `SHINONA_VAPID_SUBJECT` to a `mailto:` or HTTPS contact URL
to override the default `mailto:shinona@localhost`. Restart Shinona to apply the settings. Keep the same keys across restarts
and replicas so existing browser subscriptions can still receive notifications. The status endpoint returns the public key for
subscription registration, and the test endpoint sends a notification to the account's registered browsers.

### Two-way ChatOps IM bridges

ChatOps channels link Telegram, Feishu, or Slack to a Pin Agent's main session. An allowed text message starts a turn, and Shinona
sends the outcome back to the originating conversation. Manage channels at `/api/v1/pin-agents/{id}/chatops`.

Webhook channels use the callback URL returned when you create the channel or rotate its token. Register that URL with the provider.
It uses `SHINONA_WEBHOOK_ORIGIN` when set and otherwise uses `SHINONA_WEB_ORIGIN`. Forward `/api/chatops/hooks/` to Shinona.
Set the bot credential for replies, the App ID for Feishu, and the provider's webhook verification secret where applicable.
After rotating the callback token, register the new URL with the provider.

Telegram also supports `long_poll`. Remove the bot's Telegram webhook and set `SHINONA_CHATOPS_ENABLE_LONG_POLL=true` on a
single, continuously running Shinona process. It defaults to `false`. Use webhooks instead of long polling in multi-instance deployments.

Configure at least one of the user and chat allowlists with provider IDs. A message must pass each configured list.
Admin users bypass the user list and can bypass the chat list in direct messages. Accepted turns use `READ_ONLY` by default.
Set `permissionOverride` to `WORKSPACE` to grant workspace access to all accepted messages on a channel. Accepted admin direct
messages always use `WORKSPACE`.

## Session transfer

The session list uses `GET /api/v1/sessions`. Clients can send `If-None-Match` for an unchanged `304` response. Add `delta=true` with a previously received ETag in that header to request changes. When the requested base has left the cache, the server returns the current full list. The browser polls every 2.5 seconds while any session is active and pauses automatically when all sessions are idle or when the tab is hidden, revalidating when returning to the tab, coming back online, or switching project filters. Visible tabs showing the same account and project filter share requests when the browser supports Shared Workers. When the last waiting tab cancels its refresh, the worker cancels the shared request.

`GET /api/v1/sessions/{id}/transcript` returns a Protobuf `TranscriptPage` with media type `application/protobuf`, including `stop_code` (`TRANSCRIPT_STOP_NONE` when active, `TRANSCRIPT_STOP_IDLE` when idle, or `TRANSCRIPT_STOP_NOT_FOUND` when unavailable) and `running_revision` when a turn is running. A page returns up to 30 turns and a cursor for fetching earlier turns with `beforeSequence`. Pages and incremental sync responses group turns using a 4 MiB budget for stored message data. A turn larger than the budget can be returned on its own.

`POST /api/v1/sessions/{id}/transcript` accepts a Protobuf `TranscriptSyncRequest` (`application/protobuf`) carrying `known_turns` (up to 64 `TurnVersion` entries), `include_earlier_turn`, and `running_revision`. It returns a `TranscriptSyncResponse` containing `turn_ids`, `changed_turns`, `earlier_turn_id`, `stop_code`, and the current `running_revision`. Changed turns include records new to the caller and records whose status, timestamp, or database-backed running revision differs.

The latest paged GET and successful sync responses include an opaque `X-Shinona-Sync-Tag` header when the session is visible. Keep the tag with the transcript snapshot and send it in the same header on the next sync. Set `include_earlier_turn=true` when using the tag from a GET. If the transcript and sandbox settings still match, the server returns `204 No Content` with an empty body and the client can keep its snapshot. A missing tag, a changed snapshot, or an unavailable session returns the usual `200` Protobuf response, including `TRANSCRIPT_STOP_NOT_FOUND` for an unavailable session.

The latest GET and sync POST reuse transcript metadata within a request. An unchanged sync or a validated cache hit needs one transcript
database query. An idle page can load without a read transaction when its head matches the metadata. Concurrent changes that invalidate
that read use a fresh transactional snapshot. Active responses keep the running revision, visible turns, and live steering consistent.
Incremental sync and export use stored byte counts for page and batch limits, so metadata reads can leave message bodies in the database
until needed.

If the latest page contains only submissions that have never started, it can carry the most recent started turn in `earlier_turn`. Older pages still follow the cursor, and can include that turn in their normal sequence. Sync clients can set `include_earlier_turn` to receive the same record and its updates via `earlier_turn_id` using the usual version checks.

With `paged=false`, the response uses `application/vnd.shinona.transcript-stream+protobuf`. Each unsigned varint length is followed by one `TranscriptExportFrame`. The stream starts with a header, delivers the turns in sequence, and finishes with an end frame whose `failure` is `NONE` on success. An end frame with `LIMIT`, `TIMEOUT`, or `INTERNAL` reports an export that stopped after streaming began. EOF without an end frame means the transfer was interrupted. Errors before streaming starts use the normal JSON error response with an HTTP status.

The full export allows up to 5,000 turns, 128 MiB before compression, and 45 seconds including time spent waiting for an export slot. Use pagination for larger histories. The server applies Zstandard to JSON and Protobuf responses of at least 1 KiB when the client accepts `zstd`.

Set `SHINONA_TRANSCRIPT_EXPORT_CONCURRENCY` (1–32) and `SHINONA_TRANSCRIPT_PAGE_CONCURRENCY` (1–128) to tune the two request limits independently. The CPU-scaled defaults range from 1–4 full exports and 8–32 paginated requests. Restart Shinona after changing either value.

`SHINONA_SQLITE_READ_CONNECTIONS` accepts 1–64 and retains its historical name for compatibility. On file-backed SQLite it limits the
read-only pool, which defaults to Go CPU concurrency bounded to 2–16. The file database has a separate single writer. In-memory databases
serialize reads and writes through one query connection. A separate connection keeps their data alive when the query connection is replaced.
On MySQL and PostgreSQL it sets the maximum open connections for the shared read/write pool. That pool defaults to 16 open connections and
keeps at most eight idle connections by default. An explicit setting configures both limits. Connections can remain idle for one minute
and have a three-minute maximum lifetime.
Restart Shinona to apply the change.

These startup settings control retained session list and transcript data. Each accepts 0–512 MiB, with 0 disabling that cache. The byte budgets account for cached payloads. Entry-count and per-entry limits still apply, and process memory also includes indexing and in-flight responses.

| Setting | Cached data | Default |
| --- | --- | ---: |
| `SHINONA_SESSION_LIST_CACHE_MIB` | Session list snapshots and their encoded responses | 16 MiB |
| `SHINONA_SQLITE_TRANSCRIPT_CACHE_MIB` | Decoded latest pages from SQLite, MySQL, and PostgreSQL | 32 MiB |
| `SHINONA_TRANSCRIPT_TURN_CACHE_MIB` | Encoded Protobuf turns | 32 MiB |
| `SHINONA_TRANSCRIPT_RESPONSE_CACHE_MIB` | Encoded HTTP pages and small exports | 16 MiB |

An open conversation in a visible browser tab loads `GET /api/v1/sessions/{id}/transcript`, then polls `POST /api/v1/sessions/{id}/transcript` every 2.5 seconds while `stop_code` is `TRANSCRIPT_STOP_NONE`. The browser reveals newly arrived reply text with a smooth sweep-and-fade progression across the 2.5-second poll interval—holding subsequent tool calls, thinking groups, and rich blocks until preceding body text finishes revealing—unless reduced motion is preferred or the tab is hidden. When the server returns `TRANSCRIPT_STOP_IDLE` or `TRANSCRIPT_STOP_NOT_FOUND`, the client stops polling immediately—including across tab focus/visibility switches—until a local turn action or an external session-list update indicates new activity. A hidden tab cancels any in-flight poll and pauses automatic transcript refreshes while active, resuming when the tab becomes visible again. Requests for transcript pages, sync updates, and read markers time out after 15 seconds.

On a reverse proxy, forward `/api/v1/` over HTTP to Shinona.

## HTTP errors

Shinona's standard coded error response includes `X-Shinona-Error-Code` and a JSON body with `code` and `message`. The browser reads the code from the header and uses the HTTP status separately. For a missing sandbox peek, the JSON body contains only `message` and the header carries `PEEK_NOT_FOUND`.

`SameOriginJSON` can reject auth and terminal writes with a plain-text `415` when the content type is missing or incompatible, or a plain-text `403` for a cross-origin request. The embedded SPA fallback returns plain-text `404` responses for unmatched API, auth, and asset paths. Clients can handle these responses by HTTP status. The REST group's own checks return coded JSON errors such as `JSON_REQUIRED` and `CROSS_ORIGIN_REQUEST`.

## Architecture and limits

API responses include `Server-Timing` metrics in milliseconds. `app` measures elapsed time before the Go server starts the response.
Repeated phases are summed and include `desc="calls=N"`, where `N` is the number of recorded calls. Phases can be nested or run in parallel,
so their durations can overlap.

Firefox displays phase durations in the Network Timings panel in a secure context. Use HTTPS for a LAN preview, or loopback HTTP when viewing the preview on the same host. A plain HTTP LAN preview still shows the raw `Server-Timing` value under Response Headers.

| API | Business phases |
| --- | --- |
| Sign-in and OAuth | Session lookup and creation, OIDC token exchange and verification, MCP resource and issuer discovery, registration, and grant persistence. |
| REST | Model discovery reports upstream HTTP, catalog decoding, normalization, and caller wait time. Background sandbox peek work runs outside HTTP request timing. |
| Database-backed APIs | `sqlite`, `mysql`, or `postgres` records SQL statement timing across the request. |
| Transcript and attachments | Transcript admission wait, retrieval, stored turn JSON decoding (`transcript_json`), cache hits, and Protobuf encoding. Attachments report retrieval and image decoding. |
| Terminals | `GET /api/terminal/v1` measures session lookup and tab listing (`terminal_list`). Under the same prefix, `/poll`, `/create`, `/close`, `/input`, and `/resize` report `terminal_poll`, `terminal_register`, `terminal_close`, `pty_input`, and `pty_resize`, respectively. |

SQL statement timing includes row scanning when the ORM performs it within the measured operation. The corresponding `_enqueue` phase
measures elapsed turn enqueue time, including the transaction.

| Layer | Responsibility |
| --- | --- |
| [cmd/shinona](../cmd/shinona) | Startup configuration, account CLI, HTTP routing, and wiring for adapters, workers, and plugins. |
| [internal/auth](../internal/auth) | Sign-in and login sessions, account identities and administration, and auth storage contracts. |
| [internal/run](../internal/run) | Sessions and projects, turn queues, steering, transcript reads, step workers, and workspace and terminal coordination. |
| [internal/pinagent](../internal/pinagent) | Pin Agent creation and updates, draft validation, token helpers, and store contracts for agents and their integrations. |
| [internal/settings](../internal/settings) | Instance and account settings, including defaults, overrides, validation, and credential redaction. |
| [internal/sandbox](../internal/sandbox) | Provider and workspace contracts, file and command helpers, durable execution, and PTY support. |
| [internal/workspace](../internal/workspace) | Workspace file browsing and previews, Git status and history, diffs, and commits within the selected scope. |
| [internal/adapter/httpserver](../internal/adapter/httpserver), [rest](../internal/adapter/rest), [terminal](../internal/adapter/terminal) | Shared HTTP middleware and SPA serving, Gin REST routes, and terminal HTTP endpoints. |
| [internal/adapter/httpauth](../internal/adapter/httpauth), [oidc](../internal/adapter/oidc) | Auth and account HTTP handlers, cookie sessions, and OIDC discovery, token exchange, and verification. |
| [internal/adapter/sqlstore](../internal/adapter/sqlstore) | GORM persistence, schema migrations, and database coordination for SQLite, MySQL, and PostgreSQL. |
| [internal/adapter/pigo](../internal/adapter/pigo) | Pi step execution, model requests, context compaction, and tool assembly. |
| [internal/adapter/e2b](../internal/adapter/e2b), [sshsandbox](../internal/adapter/sshsandbox), [demo](../internal/adapter/demo) | E2B and SSH Docker providers, plus a demo agent and provider for local development. |
| [internal/adapter/a2a](../internal/adapter/a2a) | Agent Cards, inbound JSON-RPC, outbound peers, and task lifecycle and recovery for Pin Agents. |
| [internal/adapter/webhook](../internal/adapter/webhook) | Pin Agent webhook management, trigger authentication, and turn submission. |
| [internal/adapter/mcp](../internal/adapter/mcp) | Remote MCP tool discovery and invocation, OAuth discovery and registration, and grant refresh. |
| [internal/adapter/sessiontransfer](../internal/adapter/sessiontransfer) | Protobuf schema, message mapping, transcript encoding and export framing, and attachment downloads. |
| [internal/adapter/httpclient](../internal/adapter/httpclient) | Outbound endpoint and dialing policy, redirect control, and response size limits. |
| [web/src/app](../web/src/app), [web/src/shared](../web/src/shared) | Vue app shell, routing, and Pinia setup, plus shared UI, HTTP, translations, and notifications. |
| [web/src/features/sessions](../web/src/features/sessions) | Session navigation, composer and turn actions, and transcript syncing and rendering. |
| [web/src/features/settings](../web/src/features/settings) | Preferences, account and instance configuration, SSH servers, and project sandbox management. |
| [web/src/features/workspace](../web/src/features/workspace), [terminal](../web/src/features/terminal) | Workspace files and Git panels, and terminal tabs, input, and output polling. |
| [web/src/features/workbench](../web/src/features/workbench) | Layout and panel state for chat, workspace, and terminals. |
| [web/src/features/pin-agents](../web/src/features/pin-agents), [auth](../web/src/features/auth) | Pin Agent configuration and integrations, and login, profile, and user administration. |

A turn begins with one user submission and can include multiple model requests and tool calls. Each conversation can have up to eight active turns, including one running turn, and a running turn can hold up to 16 pending steering messages. Workers preserve order within a conversation.

Shinona serves HTTP and runs embedded step workers in one process. `SHINONA_AGENT_WORKERS` controls worker concurrency
(default 64, range 1–64). `SHINONA_STEP_LEASE_TTL` sets the renewable lease duration (default 45 seconds). Set
`SHINONA_STEP_BUDGET` to a positive Go duration to limit step execution. The budget defaults to `0` (disabled).

Turn submission and retry read current session, sandbox, and account settings for admission. They validate model configuration before
enqueueing. Workers load MCP settings when preparing to execute an admitted turn.

Each worker claim uses a renewable database lease to execute one Pi `RunStep`. A step advances one model iteration and its tool calls, resumes pending tool calls, or finishes the turn. The database stores progress at checkpoints in `step_index`, `agent_messages`, `checkpoint_parts`, and `compacted_context`. It also stores steering in `run_steering_messages` and stop requests in `stop_requested_at`. A step with work remaining yields its lease for another step. After shutdown or lease expiry, a worker can resume from the last saved checkpoint. A lease sweep recovers expired claims and dispatches eligible runs whose events were lost. If a run's lease expires with a stop request pending, the sweep marks it stopped.

The demo agent saves steering text in a step checkpoint in the same transaction that marks those messages delivered. An interrupted demo turn can recover the text from that checkpoint.

On E2B and SSH Docker, `bash` jobs are stored in the sandbox and keyed by run ID and `tool_call_id`. When a worker yields, a later step can reattach to the same command or read its saved result while the sandbox and job state remain available.

Shinona shows current activity and completed steps as Pi runs. The completed steps remain available in the conversation. Preview text and tool output can use up to 8 KiB each, and tool input can use up to 4 KiB.

Pi prepares the conversation for the selected model and compacts long histories when the model's context window is known. The database saves Pi's compacted context alongside the turn. Later requests resume from the latest applicable compacted context and replay the messages after it. When another compaction is needed, Pi updates the saved summary with newer history. Reverted turns and submissions cancelled before processing stay out of model history. The conversation list returns up to 30 sessions in the selected scope, ordered by pin status and then recency.

A model request fails after three minutes without progress. For event streams, new text, reasoning, tool call activity, or a higher completion-token count resets the idle timer. For JSON completions, incoming non-whitespace data resets it. Each request accepts up to 32 MiB of event-stream data, 8 MiB of JSON completion data, or 64 KiB of HTTP error details. If a stream exceeds its limit, text already received stays in the conversation. Model endpoints enforce their own context windows, output defaults, and quotas.

Tools with object schemas accept an optional positive integer `timeout` in seconds. Without a tool deadline, the tool inherits the step's cancellation context. MCP tools with a native timeout parameter use their own schema. Tool errors are sent to the assistant with any captured output. Workspace cleanup and result persistence keep separate deadlines.

The database stores conversations, thinking previews, and tool previews. Prompts are limited to 8,000 Unicode code points, image attachments to four images totaling 4 MiB per submission, and REST JSON request bodies to 6 MiB. The built-in workspace tools are text read, text write, and the `bash` command tool. The command tool uses Bash when available and falls back to `sh`. File tool operations are capped at 64 KiB and command output at 16 KiB per stream.

The API listens on `SHINONA_ADDR`. Each interactive terminal runs inside its project sandbox, which retains up to 256 KiB of output history
per terminal. The browser uses adaptive HTTP short polling (`GET /api/terminal/v1/poll`) for output and also receives available output with
input replies (`/api/terminal/v1/input`). After authentication, warm polls read a per-instance rolling in-memory output buffer without
database or sandbox exec calls. A background worker feeds the buffer and stops after 30 seconds without a poll. Any Shinona instance
sharing the database can serve terminal requests. A cold poll, including after a switch to an instance without a cached entry, verifies
session ownership and returns `starting` without waiting for the local worker to fetch output. OIDC sign-in throttling uses per-process state.

Existing pre-login runs stay private until an operator assigns them. Stop the server, use the same database, and run `go run ./cmd/shinona adopt-legacy USER_ID`. Each old run becomes its own conversation. Old unfinished runs are imported as failed. The command preserves completed prompts and results.

Tests exercise OIDC sign-in and conversation flows, signed OpenID Connect responses, automatic MCP client registration and token refresh, and local HTTP fixtures for both E2B endpoints.

Shinona uses the [Apache License 2.0](../LICENSE). See [Contributing](../CONTRIBUTING.md) for lint policies and local checks.

## Deploy

Use the [Dockerfile](../Dockerfile) to build the image and [docker-compose.ab.yml](../docker-compose.ab.yml) to deploy it with router-ab
v2 on Linux amd64. The multi-stage build loads the pinned center-common checkout, builds and compresses `web/dist` with Node.js 24,
and compiles a SQLite-enabled Linux amd64 binary with `CGO_ENABLED=1` and `-tags embedweb`. The Bookworm-based runtime provides the
matching glibc for the CGO build, serves the embedded web app, and runs the HTTP server and step workers in one process.

Build the image with Docker BuildKit using the Compose file.

```sh
docker compose -f docker-compose.ab.yml build
```

Configure router-ab to route traffic to the `shinona` service on port `8780`. Supply the following startup values in the deployment's
container environment for both slots. The Compose file does not publish host ports or load the checkout's `.env` into the container.

| Setting | Value |
| --- | --- |
| `SHINONA_DATABASE` | Defaults to the SQLite file `/data/shinona.db`. Also accepts external MySQL or PostgreSQL URLs, such as `mysql://user:password@host:3306/shinona` or `postgres://user:password@host:5432/shinona`. |
| `SHINONA_WEB_ORIGIN` | The exact public HTTPS origin users open in their browser, such as `https://shinona.example.com`. |
| `SHINONA_ADDR` | Defaults to `0.0.0.0:8780` in the image. Keep the listener on port `8780` for routing and health checks. |
| `SHINONA_TRUSTED_PROXIES` | The CIDR networks of the trusted reverse proxies. Have the proxy append the client address to `X-Forwarded-For`. |
| `SHINONA_OAUTH_ISSUER`, `SHINONA_OAUTH_CLIENT_ID`, `SHINONA_OAUTH_CLIENT_SECRET` | OIDC startup values for sign-in. Register the callback at `SHINONA_WEB_ORIGIN` + `/auth/oauth/callback`. |
| `E2B_API_KEY`, `SHINONA_E2B_TEMPLATE` | E2B startup values when using the E2B sandbox provider. For self-hosted E2B, also configure the control-plane and proxy URLs with `SHINONA_E2B_BASE_URL` and `SHINONA_E2B_PROXY_URL` as needed. |
| `TZ` | Defaults to `Asia/Shanghai` (UTC+8) in the image. |

Keep the public origin and runtime configuration consistent across slots, and preserve the public request host at the reverse proxy.
See [.env.example](../.env.example) for optional startup values. Administrators can also configure OIDC and sandbox settings in the web app.

By default, SQLite runs in WAL mode and stores its database and sidecar files in the `shinona-data:/data` named volume. router-ab manages
a separate volume directory for each A/B slot. Ensure the mounted `/data` directory is writable by UID and GID `10001`.
Configure the following router-ab project snapshot settings (not Compose keys):

```json
{
  "volumeCopies": ["shinona-data"],
  "sqliteCopies": ["/data/shinona.db"]
}
```

During a rollout, router-ab copies the selected volume to the stopped target slot, excluding the SQLite database and its sidecars from
the regular file copy. It uses SQLite's online backup API to take a consistent database snapshot, including uncheckpointed WAL changes,
while the source slot is running. The two slots do not share a live SQLite database; writes after the snapshot are not replicated.
Plan the traffic cutover and background work accordingly to avoid losing post-snapshot changes.

When using an external MySQL or PostgreSQL URL instead, omit the SQLite snapshot entry. The database must be reachable from both slots,
and the database account needs privileges to create tables and apply migrations. The two slots share that external database. During a
rollout, both instances can run at the same time; step workers use renewable [database leases](#architecture-and-limits) to claim work
and resume from saved checkpoints. For either database configuration, keep Telegram long polling disabled
(`SHINONA_CHATOPS_ENABLE_LONG_POLL=false`) and use webhooks instead. Share `SHINONA_PREVIEW_SIGNING_SECRET` when using isolated previews,
and use the same VAPID keys on both slots when enabling Web Push.

Both the Docker image and the Compose service check `GET /auth/session` at `http://127.0.0.1:8780/auth/session` every 10 seconds.
The endpoint returns HTTP `200` without signing in. Let the new slot become healthy before switching traffic to it.

The Compose service runs as UID and GID `10001`, drops all Linux capabilities, prevents privilege escalation, and uses a read-only root
filesystem with a 128 MiB temporary filesystem at `/tmp` and a writable named volume at `/data`. It has no fixed container name,
published host ports, host network mode, or host bind mounts in the Compose file. router-ab manages the routing, slot lifecycle, and
volume mappings. Durable application state stays in the SQLite volume or configured external database, and project workspaces stay in
their configured sandbox providers, not in the application container.
