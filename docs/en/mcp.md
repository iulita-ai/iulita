# Remote MCP connections

Iulita can act as a client of remote MCP servers over HTTPS. Configure connections
in **MCP** in the dashboard. Local processes, stdio servers and a Podman MCP worker
are not enabled by the application.

## Deployment configuration

MCP is enabled by default for public HTTPS servers on port 443. Owners can
add a new server without a deployment change. The following example sets the
default policy and an OAuth callback.

```toml
[skills.mcp]
enabled = true
allowed_origins = ["*"]
oauth_redirect = "https://assistant.example.org/api/mcp/oauth/callback"
```

To restrict a deployment, replace `["*"]` with exact lowercase HTTPS origins
such as `["https://mcp.example.org", "https://auth.example.org"]`. Include
the OAuth provider when it uses a different origin. Omit paths, queries and
trailing slashes. The wildcard must be the only entry. An explicit `[]` denies
all servers. Existing restrictions and administrator opt-outs remain in effect.

`IULITA_SKILLS_MCP_ALLOWED_ORIGINS` accepts a JSON array, including `["*"]`.
`IULITA_SKILLS_MCP_ENABLED` and `IULITA_SKILLS_MCP_OAUTH_REDIRECT` override
the other settings.

Encrypted credential storage and the deployment-owned `[proxy].url` are required.
MCP traffic, including OAuth network requests, uses that proxy with no direct
fallback. DNS answers must all be public addresses. Iulita pins the numeric proxy
destination while preserving the server's TLS name and HTTP host. Private,
loopback and link-local destinations are rejected. OAuth providers may use public
origins different from the MCP server; these requests retain the same network
restrictions. Configure proxy access controls for other applications separately.

The administrator controls whether MCP execution is enabled. Connection settings,
credentials, permissions, execution results and audit views belong to the owner;
administrator status does not grant access to another owner's private connections.

Personal/work labels guide the owner and assistant; they are not automatic
content classification or data-loss prevention. Check the selected server and
arguments when approving each operation.

## Fastmail

Use the exact endpoint `https://api.fastmail.com/mcp`. Open **Access** or
follow the **Authorize MCP** button in a private Telegram chat.

1. In Fastmail, go to **Settings → Privacy & Security → Manage API tokens**.
   Select **New API token** and choose **MCP** as the type. Select only the
   permissions you need. See [Fastmail's API token guide](https://www.fastmail.help/hc/en-us/articles/5254602856719-API-tokens).
2. Paste the token alone into the Fastmail token field in Iulita and select
   **Save access**. Keep the token out of chat.
3. Choose **Connect** to verify access and load the catalog. Saving a token
   does not verify it with Fastmail.

For OAuth with a public HTTPS callback, [Fastmail requires prior client
registration](https://www.fastmail.com/dev/#oauth). Register the dedicated
callback at `https://assistant.example.org/api/mcp/oauth/fastmail/callback`,
using your own dashboard origin and any deployment path prefix. Iulita derives
this address from the configured MCP callback. Use the assigned client ID in
the Fastmail OAuth settings. The issuer is `https://api.fastmail.com` and the
requested scope is `https://www.fastmail.com/dev/mcp`.

## OAuth sign-in

For OAuth, open **Access** and choose **Sign in**. If the MCP server names a
single issuer that supports OAuth Client ID Metadata Documents, Iulita can
start sign-in without a manually registered client ID when the provider
accepts your public callback. Review the permissions at the provider, then
choose **Connect** in Iulita to load the catalog.

The provider must be able to fetch `/api/mcp/oauth/client.json` over public
HTTPS at the configured callback origin. This public document identifies the
installation and its callback. It contains no account data or credentials.
For a provider that requires prior registration, use the manual OAuth settings
to supply the issuer URL, public client ID and scopes.

## Connect and use a server

1. Add a connection with its HTTPS endpoint and personal or work data domain.
   Saving a draft does not contact the remote server.
2. Configure credentials in authenticated MCP settings. Never paste tokens into
   a chat tool call. OAuth requires the public callback URL above to match the
   provider registration. In a private Telegram chat, you can also ask for the
   [OAuth link](telegram.md#sign-in-to-mcp-with-oauth) to open the form for
   an existing connection.
3. Connect to load the catalog. All supported tools, resources and prompts in
   the first catalog are enabled by default. You can disable individual items.
   Refreshing preserves your choices for unchanged items. New or changed items
   require your review. Unsupported items stay disabled.
4. By default, approve each exact request. When you enable **Full access** in
   a [web chat](dashboard.md) or [Telegram](telegram.md), the agent can approve
   requests automatically in that scope. Each decision remains bound to one
   request, connection and descriptor revision. Chat uses the same owner-scoped
   control plane as the dashboard. Returned metadata and content are untrusted.

Disconnecting prevents further dispatch but cannot prove that work already
received by a remote server has stopped. Cancellation has the same limitation.
If an execution reports `unknown_outcome`, investigate the remote server before
repeating it: the original operation may have completed. Iulita does not
silently replay such operations. Results are private by default.

An expired, cancelled or declined confirmation means the operation was not
executed; it does not revoke connection permissions or OAuth authorization.
Request a fresh confirmation to try again. Chat stops on these outcomes rather
than automatically retrying or asking you to broaden access.

For an explicit MCP execution request, chat requires an actual invocation result
from the current turn. Connection and catalog reads do not count as execution.
Private results are reported as execution metadata; their contents are not
invented or summarized by the model. Allow bounded text in the connection's
result visibility setting if you want the assistant to analyze returned content.

## Upgrade and rollback

Back up the application database and encryption key before upgrading. Keep the
key available when restoring the database. Existing SSH worker configuration and
mobile contracts are separate from MCP and remain required where already used.
No MCP worker service or image needs to be deployed.

For a conservative application rollback, first disable MCP execution and stop the
application, then restore a matching database backup with the previous binary.
Do not delete encrypted records or keys to troubleshoot connectivity. Preserve
execution records when investigating uncertain remote outcomes.
