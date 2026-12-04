# Release guide

This guide summarizes versions v0.38.0 through v0.58.5. Follow the linked release for its
exact changelog. A source feature is not automatically available in an older
container or binary.



## v0.58.5: Formatted SSH summaries and accurate private-output replies

[v0.58.5](https://github.com/iulita-ai/iulita/releases/tag/v0.58.5) restores Telegram formatting for completed SSH summaries, including headings, emphasis, code and tables. These replies retain their immutable handling and do not enter enrichment, learning or bookmark paths.

Private-only command results now report known process completion without claiming that model analysis failed. Russian and English SSH receipts follow the current user message where its language is clear, with the configured locale as fallback. Private command output remains unavailable to the model, and a process exit does not verify its intended postcondition.

## v0.58.4: Human summaries of completed SSH commands

[v0.58.4](https://github.com/iulita-ai/iulita/releases/tag/v0.58.4) analyzes explicitly released SSH output after a known process exit without treating an unverified business postcondition as a failed connection. The final model call has no tools, streaming, provider handoff or retry. It cannot execute the rest of a planned tool batch. Current owner scope and the original output-sharing authorization are checked before sending and before publishing the reply; unknown or partial operations remain fenced.

Internal execution DTOs are removed from the analysis input, and successful local catalog reads no longer label a later command as undispatched. When model analysis was requested, raw stdout/stderr is not also pushed into chat; the encrypted original remains owner-private in Remote Access. Private-only delivery is unchanged. Known process completion, output availability and verified cluster health remain separate facts.

## v0.58.3: SSH replies backed by current evidence

[v0.58.3](https://github.com/iulita-ai/iulita/releases/tag/v0.58.3) requires host-owned evidence from the current request before an explicit SSH execution or fresh cluster check can finish with an execution claim. A route catalog or old conversation result is insufficient. One additional model round is allowed only before any action attempt and after safe verified metadata reads; missing, private or uncertain evidence produces a deterministic explanation. Commands and unknown outcomes are never automatically replayed by this guard.

A missing tool invocation is recorded as a known local diagnostic cause. Released SSH output keeps its native execution reference even when its JSON projection shadows a metadata field. A closed boolean records whether nonempty sanitized output was actually released; it does not retain content or prove command postconditions or cluster health. Existing grants, confirmation, owner scope and output consent remain enforced.

## v0.58.2: Reliable, actionable self-diagnostics

[v0.58.2](https://github.com/iulita-ai/iulita/releases/tag/v0.58.2) retains encrypted diagnostic events during temporary SQLite writer contention. A bounded background queue retries only projection writes, isolates conversation scopes and reduces batch size when the existing write deadline is reached. Tool execution and recovery actions are not replayed. Queue item/byte limits, per-attempt deadlines and current authority checks remain enforced; finite failure and retry counters explain journal degradation.

Pre-dispatch SSH refusals now carry safe source-owned causes for route, grant, credential, vault, request and local storage checks. Earlier executed chain steps retain their effect uncertainty. `diagnose.recent` returns a human explanation of the previous relevant operation, excludes its own tracing frames and does not infer a provider failure from an unverified result.

## v0.58.1: Actionable timezone diagnostics

[v0.58.1](https://github.com/iulita-ai/iulita/releases/tag/v0.58.1) identifies an unrecognized or unavailable `datetime` timezone as a local validation refusal and explains it without retaining the supplied value or raw error. The failure is classified under local tools, with no external dispatch or automatic retry.

## v0.58.0: Private diagnostics and bounded recovery

[v0.58.0](https://github.com/iulita-ai/iulita/releases/tag/v0.58.0) adds private diagnostic history, typed failure/outcome evidence and reviewed contracts for 64 built-in tools and 161 actions. `/doctor`, `diagnose` and the dashboard distinguish request dispatch, possible external effect and the exact postcondition checked. Missing evidence remains incomplete; a returned string or a healthy connection does not establish that the user's goal succeeded.

Server-selected plans support explicit preview/confirmation, durable idempotency, cancellation and separate recovery verification. Repairs are limited to existing-grant OAuth refresh, idle connection reconnect, reviewed safe reads and reconciliation of existing operations. Unknown mutations are not automatically replayed. The owner can preview and export sanitized diagnostic metadata without originals or executable code.

Observation and explanations are enabled by default; encrypted history, active plans and recovery become available automatically with a configured vault. Explicit disabled flags are respected and flag changes require restart. A cached 256 MiB free-space guard pauses optional persistence/new action admission under low or uncertain disk headroom. Current owner/conversation/resource authority is required for plans; disabling active checks preserves authorized status/cancellation. SSH probes require the matching worker release and support one canonical numeric hop without a remote command. Generic MCP external checks stay unavailable without a reviewed cost contract. Existing model selection is unchanged. See [self-diagnostics](self-diagnostics.md) for flags, bounds and deployment activation requirements.

## v0.57.1: GLM 5.4

[v0.57.1](https://github.com/iulita-ai/iulita/releases/tag/v0.57.1) adds GLM 5.4 to the Z.ai catalog with text, image and tool support, documented limits and token prices. The main Z.ai preset now selects GLM 5.4. Existing profiles remain supported; changing a saved model still requires verification and activation. See [model profiles and routing](../model-routing.md).

## v0.57.0: Telegram Secretary

[PR #44](https://github.com/iulita-ai/iulita/pull/44) adds an owner-only `/secretary` workspace for observed connected-account conversations, private manual/model drafts, exact approval and separate Telegram execution. Twenty-seven typed operations cover fourteen Telegram rights; Telegram grants and local account/chat policies remain independent. Optional automatic text replies require explicit rules and consent at both scopes.

Processing is opt-in and requires encrypted storage. External account writes default **off**. Media analysis has separate consent and finite image/PDF/text/audio limits; outgoing uploads are encrypted and scope-bound. Retained context stays separate from personal memory/tools, supports compaction and follows source edits/deletions. There is no import or search of the whole Telegram account, and incoming video analysis is unsupported. See the [Secretary guide](telegram-secretary.md) for setup, rights, budgets, retention and restore controls.

The [v0.57.0 release](https://github.com/iulita-ai/iulita/releases/tag/v0.57.0) provides the versioned artifacts; image publication and deployment have separate verification. Bounded development tests covered one explicitly approved API text reply and one incoming-greeting auto-reply; dashboard approval-button clicks and the other native action methods were not live-validated.

The mobile gateway pins official unprivileged NGINX 1.30.8 by its multi-architecture image digest, preserving UID 101 and the existing security gates. See the [NGINX advisories](https://nginx.org/en/security_advisories.html).

## v0.56.4: Telegram memory and weather fixes

[v0.56.4](https://github.com/iulita-ai/iulita/releases/tag/v0.56.4) separates account-wide facts/active insights from current-chat message/reminder counts in `/status`; unavailable counters are no longer reported as zero. `/weather` prefers an explicit city, then a recent direct place assertion/shared place in this topic, then saved account location, with a labelled application default. Newer retractions and ambiguous places block stale location reuse. Context/location selection is bounded, not a full-history search; existing card styling and text fallback remain unchanged. See the [Telegram guide](telegram.md).

## v0.56.3: official JOSE v4 and credential continuity

[v0.56.3](https://github.com/iulita-ai/iulita/releases/tag/v0.56.3) moves the shipped application to official go-jose v4.1.9 and rejects JOSE v3 in executable/image inventories. A narrowly maintained canonical Fosite migration preserves provenance, licensing and upstream tests. Cross-version synthetic credential tests cover existing code/PKCE, RS256 access/refresh credentials and revocation with the same stored keys/SQLite. Issuer, signing keys and token formats are preserved; full scan findings remain available rather than a blanket vulnerability-free claim. See the [security guide](security.md).

## v0.56.2: checked container publication and mobile write admission

[v0.56.2](https://github.com/iulita-ai/iulita/releases/tag/v0.56.2) refreshes app/worker system packages and Go, plus the mobile gateway runtime. Release publication requires exact-image runtime checks, vulnerability scans and SBOMs for five image/platform combinations, then publishes the same checked archives. Mobile SQLite writes use cancellable admission without replaying transaction callbacks/external effects or reviving expired leases. Existing users, paths and TLS/HMAC/OAuth contracts are preserved. Separately pinned worker/gateway deployments require their own image updates.

## v0.56.1: complete topic context under concurrent writes

[v0.56.1](https://github.com/iulita-ai/iulita/releases/tag/v0.56.1) retains both sides of a Telegram topic turn when concurrent background SQLite writes occur. Short lifecycle-fenced writes reserve write authority before deletion checks; cancellation and owner/deletion safeguards remain enforced. Model/Telegram/provider requests are not repeated as database retries. Previously missing history is not reconstructed or replayed; no new schema migration is introduced.

## v0.56.0: Telegram topics and Bot API 10.4 cards

[v0.56.0](https://github.com/iulita-ai/iulita/releases/tag/v0.56.0) adds full persisted private-topic context, explicit `/clear` and `/compact`, committed compression-size notices, confirmed lifecycle operations and scoped cleanup of bound reminders/background work. Day and weather cards share a theme-aware visual system; actions retain exact owner confirmation and durable uncertain-outcome handling. Verified extra usernames, rich quotes, private callback replies and read-only identity checks complete the integration.

Day widgets/actions default on when upgrading configs that omit the keys; explicit false remains effective. Ordinary replies are buffered for final privacy classification. Production widgets are private-only; inline/shared/public exports remain test-server-only. See the [Telegram guide](telegram.md) for commands, setup, compatibility limits, deletion scope and English previews.

## v0.55.1–v0.55.3: MCP chat fixes and private attachments

- [v0.55.1](https://github.com/iulita-ai/iulita/releases/tag/v0.55.1) clarifies discovered/allowed MCP catalog counts and whether descriptors were included. It distinguishes server origins from full endpoints; private endpoint details still require an owner detail read.
- [v0.55.2](https://github.com/iulita-ai/iulita/releases/tag/v0.55.2) grounds MCP chat claims in actual operation results and distinguishes an expired confirmation from a completed request.
- [v0.55.3](https://github.com/iulita-ai/iulita/releases/tag/v0.55.3) accepts Telegram `.torrent` files as opaque attachments and supports forwarding private current-message attachments through the controlled HTTP path. This does not itself start a torrent download or grant unrestricted file access; see the [HTTP skill](skills.md).

## v0.55.0: remote MCP client

[v0.55.0](https://github.com/iulita-ai/iulita/releases/tag/v0.55.0) publishes owner-managed remote HTTPS MCP connections for chat and the dashboard. Owners review discovered tools, resources and prompts and approve exact one-use requests. Credentials and private results are encrypted and owner-scoped; an uncertain execution is not automatically repeated.

Execution defaults off. Deployment setup must explicitly enable MCP, allow exact HTTPS origins, configure its deployment-owned proxy and provide the public OAuth callback. Local stdio servers and MCP Podman workers remain disabled in the application. Existing SSH behavior/worker packaging and mobile contracts are retained. Back up the database and encryption key before upgrading; see the [remote MCP guide](mcp.md).

## v0.54.0: consent-bound SSH output analysis

[v0.54.0](https://github.com/iulita-ai/iulita/releases/tag/v0.54.0) permits analysis of SSH command output with explicit consent. Command execution and permission to send the output for analysis remain separate decisions.

## v0.53.0–v0.53.2: managed SSH access

[v0.53.0](https://github.com/iulita-ai/iulita/releases/tag/v0.53.0) adds native SSH access, SFTP, runbooks, background jobs and a terminal, with an isolated SSH worker packaged for releases. [v0.53.1](https://github.com/iulita-ai/iulita/releases/tag/v0.53.1) preserves SSH catalog IDs across HTTP requests. [v0.53.2](https://github.com/iulita-ai/iulita/releases/tag/v0.53.2) adds permanent SSH access grants and private command-result delivery. These features do not silently authorize access to a host; configure the connection and review the applicable grants.

## v0.52.0: translation through the managed Z.ai connection

[v0.52.0](https://github.com/iulita-ai/iulita/releases/tag/v0.52.0) adds the `translate` skill using Z.ai Translation Agent and the existing managed Z.ai connection, without an additional API key or provider profile. It is disabled by default in new installations and can be enabled by an administrator in Skills settings. Finished translations are delivered directly in WebChat, Telegram and Slack. Inputs/concurrency are bounded, with a single upstream attempt; unavailable usage/pricing remains unknown rather than invented.

## v0.51.1: PDF log privacy

[v0.51.1](https://github.com/iulita-ai/iulita/releases/tag/v0.51.1) keeps extracted PDF text and document summaries out of INFO logs.

## v0.51.0: Telegram PDF summaries and saved facts

[v0.51.0](https://github.com/iulita-ai/iulita/releases/tag/v0.51.0) adds
`pdf_read` for local text extraction with page references and `file_summarize`
for bounded document summaries. Sending a PDF to Telegram without a caption
summarizes it and saves the summary as an owner-scoped fact. Explicit captions
can request extraction only or no saving. Saved summaries include source
filename and SHA-256; repeated saved uploads reuse the existing fact.

The Docker image includes Poppler. Limits are 20 MiB, 200 pages and 512 KiB of
extracted text. Scanned documents require a text layer/OCR; password-protected
files must be unlocked. Document content is treated as untrusted source claims.

## v0.50.1: explicit city and timezone fallbacks

[v0.50.1](https://github.com/iulita-ai/iulita/releases/tag/v0.50.1) uses Irkutsk,
Russia and `Asia/Irkutsk` (UTC+08:00) when a chat's city or timezone is unknown.
The defaults are implemented in weather, date/time and reminder tools, and shared
assistant instructions. Explicit locations, timezones (including `UTC`) and
RFC3339 offsets take precedence. Account profiles and OAuth grants are unchanged;
mobile weather never infers a city from server IP. The legacy clock now respects
explicit `UTC` profiles. No Android release is included.

## v0.50.0: account assistant services in mobile chats

[v0.50.0](https://github.com/iulita-ai/iulita/releases/tag/v0.50.0) shares saved
account facts and instructions with Telegram while preserving each mobile chat's
history. A live catalog adds owner-bound Google, Slack, Craft and Todoist tools,
one-time durable chat reminders, typed questions/confirmations and strict HTTP
requests with owned file retrieval. Service actions require explicit OAuth scopes
and configured owner connections; native registrations can be restricted to one
account. Existing registrations and grants are never silently widened.

Security fixes invalidate queued Slack work after reconnect, count persisted HTTP
files in owner quotas, preserve reminders during temporary storage failures and
prevent a full account from starving other deliveries. HTTP mutation approval
shows each resolved destination and bounded redacted inputs before dispatch.
Native reminder lists support continuation after the first ten entries.

This is a backend release. Compatible prompt/file UI, new-client PKCE consent and
external service connections remain separate requirements. It does not publish
Android or enable arbitrary plugins, recurring jobs or phone UI automation.
See the [mobile API guide](mobile-api.md).

## v0.49.7: internet tools for native chats

[v0.49.7](https://github.com/iulita-ai/iulita/releases/tag/v0.49.7) connects native
chats to the configured weather, date/time, web search and page-reading tools.
They work independently of phone permissions and retain SSRF/proxy protections.

## v0.49.6: photos and explicit account facts in mobile chats

[v0.49.6](https://github.com/iulita-ai/iulita/releases/tag/v0.49.6) adds
`ChatExtrasService`: verified model choices, up to four compressed photos per
message, owned photo retrieval and explicit export of an assistant answer to
account facts. Photo admission is atomic and idempotent; images are encrypted
with a dedicated persistent key and retained until chat history is cleared.
Only the current message's images are sent for visual analysis. Missing or
changed image bodies fail closed instead of producing a text-only request.

Saving a fact requires explicit user confirmation, checks the source message's
owner and generation, and preserves legacy mobile-history isolation. Service
principals cannot export facts. Saved facts are shared within the account and
survive clearing the source chat. Telemetry keeps its separate 24-hour retention.

Before upgrading an existing mobile server, stop its runtime, run the new
binary's `mobile-init --settings …`, and include `mobile-chat-media-v1.key` in
backups together with the account/OAuth databases. Normal startup does not
regenerate missing keys. See the [API guide](mobile-api.md#rich-chat-extension-v0-49-6).
This release publishes the backend only; Android distribution remains separate.

## v0.49.5: deferred telemetry history

[v0.49.5](https://github.com/iulita-ai/iulita/releases/tag/v0.49.5) adds
`DeviceTelemetryService.UploadBatch` and `ListHistory` for selected device status,
location and notification history captured offline. Records have immutable IDs;
identical retries are safe, changed duplicates fail and retention remains limited
to 24 hours from capture. Owner/device/current-family checks, method-specific
OAuth scopes and feature flags apply to every request.

Raw history uses separate bounded encrypted process memory; SQLite contains only
metadata and replay digests. A client can reupload retained records after server
restart. History is not added to chat transcripts or sent to models automatically.
Passive-only native grants can renew short execution leases across transport and
token refresh with unchanged sources; UI authority and explicit Stop cannot be
inherited this way. Existing task/model TTLs and consent checks remain unchanged.
See the [API guide](mobile-api.md#deferred-telemetry-history) for limits.

This backend release does not publish an Android application or automatically
enable device access.

## v0.49.4: mobile stream keepalive

[v0.49.4](https://github.com/iulita-ai/iulita/releases/tag/v0.49.4) permits HTTP/2
keepalive pings at intervals of at least 30 seconds while an RPC is active.
Native clients can use 45 seconds to keep idle streams alive across network
proxies. Pings without active RPCs remain disallowed. Authentication expiry,
revocation, local-consent deadlines and stream capacity limits still apply.

## v0.49.3: explicit phone data requests

[v0.49.3](https://github.com/iulita-ai/iulita/releases/tag/v0.49.3) handles
`/phone status`, `/phone location` and `/phone notifications` as fixed requests
to the selected phone. They retain the normal turn journal, authority, consent
and native-session checks without relying on a model to invoke a tool.
Acknowledgements come from actual tool results; raw content remains in private
views. Ambiguous operations are never automatically repeated.

## v0.49.2: OAuth response contract compatibility

[v0.49.2](https://github.com/iulita-ai/iulita/releases/tag/v0.49.2) normalizes
Fosite browser/refresh replies to the published OpenAPI `token_type: Bearer`.
Device Flow and service replies already use this spelling. Token authority,
lifetimes, rotation and revocation remain unchanged.

## v0.49.1: chat refresh and browser OAuth

[v0.49.1](https://github.com/iulita-ai/iulita/releases/tag/v0.49.1) fixes mobile
snapshot cache exhaustion during chat refresh. The owner limit remains32
snapshots: a fresh snapshot replaces the oldest entry, whose cursors then
require resynchronization. Other owners and persisted messages are unaffected.

Login and consent forms use `Referrer-Policy: same-origin` so browser form
POSTs retain Origin. Exact Origin and CSRF checks remain mandatory; OAuth
redirect responses retain `no-referrer`.

## v0.49.0: explicit phone targets and runtime time samples

[v0.49.0](https://github.com/iulita-ai/iulita/releases/tag/v0.49.0) adds
`SendMessage.target_device_id`: the selected owned phone is frozen with the
accepted turn and enforced independently of model tool arguments. Reusing a
message ID with a different target is a conflict. Omitted targets bind to the
original caller device; they cannot select another owned phone implicitly.

The independent OAuth listener provides nonce-bound `/oauth2/time` samples.
Clock IDs are shared with gRPC server information, device commands, leases and
native session mirrors. Runtime restart or a detected wall-clock step changes
the clock ID and fences sessions tied to the old clock. Clients must still
account for round-trip delay, resolution, clock error, drift and sample age.

Account security reservations now queue before competing for the SQLite writer.
Waiting requests respect cancellation without entering the business operation;
transactional account and token revocation checks remain in place.

All mobile defaults remain off. UI/Vision remain behind the joint native
acceptance gate; this backend release does not ship an Android application or
automatically enable phone access. See [the integration guide](mobile-api.md).

## v0.48.1: HTTP approval management

[v0.48.1](https://github.com/iulita-ai/iulita/releases/tag/v0.48.1) connects the
standing-approval store to the production dashboard. The authenticated
`/api/http-standing-grants` API now lists and revokes approvals, instead of
falling through to the SPA. Users remain limited to their own grants;
administrators can inspect and revoke another owner's grants.

## v0.48.0: mobile and remote-client backend

[v0.48.0](https://github.com/iulita-ai/iulita/releases/tag/v0.48.0) adds isolated OAuth2 and gRPC, owner-scoped multiple chats,
device tasks, consent-bound private model processing and constrained UI leases.
CLI clients have Device Flow; unattended services have separate registrations
and chat-only Client Credentials. Registrations support disable, secret rotation
and access revocation. All flags default off.

Read the [API and operator guide](mobile-api.md) before enabling this subsystem.
No native mobile application or remote CLI is included. Simulator checks do not
establish Android/GrapheneOS or iOS compatibility.

## v0.46–v0.47: structured HTTP and consent

[`v0.46.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.46.0) introduced
`http_request`: structured requests, credential references, bounded chains,
downloads and an explicit mandatory proxy. There is no direct-connection
fallback. [`v0.46.1`](https://github.com/iulita-ai/iulita/releases/tag/v0.46.1)
connected channel confirmations through the manager.

[`v0.47.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.47.0) added
standing mutation approvals: an exact origin for 30 days or all origins for
7 days, with revocation through `/api/http-standing-grants`. Downloads above
100 MB always require a fresh confirmation. Credential-origin grants are
separate from mutation approval. See [Skills](skills.md#http-client-http-request-on-by-default)
and [Configuration](configuration.md#skillshttp).

## v0.44–v0.45: voice input

[`v0.44.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.44.0) added
Whisper-compatible transcription, endpoint overrides and a 24 MB input guard.
v0.44.1–v0.44.4 added dashboard configuration, hot reload and reuse of the Z.ai
model connection for GLM-ASR. With no explicit transcription provider or key,
an available Z.ai connection is used automatically.

[`v0.45.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.45.0) bundled
ffmpeg and converts non-MP3/WAV formats to 16 kHz mono MP3 when the transcoding
wrapper is active. Missing ffmpeg or failed conversion passes the original bytes
to the endpoint; a strict endpoint can still reject them. The documented
`glm-asr-2512` limit is 30 seconds; automatic segmentation is not included.
See [voice input](channels.md#voice-input).

## v0.40–v0.43: Telegram

- [`v0.40.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.40.0): location
  pins and venue cards, with explicit approval for venue sends.
- [`v0.40.2`](https://github.com/iulita-ai/iulita/releases/tag/v0.40.2) through
  v0.40.4: HTML rendering, nested formatting, quotes, spoilers and aligned
  monospace tables with emoji-aware display widths.
- [`v0.41.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.41.0): processing
  reactions, reaction bookmarks, copy buttons and native message deletion with
  `/clear`, subject to Telegram limits.
- [`v0.42.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.42.0): migration
  to `go-telegram/bot` and native Todoist checklists. The checklist is a one-way
  mirror; checking it in Telegram does not complete the Todoist task.
- [`v0.43.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.43.0): ephemeral
  delivery for detected secret replies and optional `telegram.draft_streaming`.
  Draft streaming defaults off and falls back to classic edits. Ephemeral send
  failure can fall back to a regular message; this is not a guaranteed privacy
  boundary.

This paragraph records historical v0.43 behavior. The unreleased Telegram update supersedes it: responses are buffered for final privacy classification and sensitive-delivery failure does not publish the original text through an ordinary send. See the [Telegram guide](telegram.md#privacy-and-publication) for current source behavior.

## v0.39: model profiles and browser sessions

[`v0.39.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.39.0) introduced
DeepSeek/GLM profiles, encrypted connections, task roles, explicit probes,
credential revocation and per-attempt accounting. v0.39.1–v0.39.2 protected browser
WebSockets and bound WebChat identity to the authenticated account.
[`v0.39.3`](https://github.com/iulita-ai/iulita/releases/tag/v0.39.3) added opt-in
paid classification with quality evaluation and verified backup profiles.

New connections and role changes require explicit verification and activation.
Probe and classifier evaluation calls can incur provider charges. Read
[model profiles and routing](../model-routing.md).

Before upgrading from v0.38 or earlier, retain a consistent SQLite backup and its
configuration encryption key. The usage index now includes provider identity;
rollback requires the matching pre-upgrade database, not just an older binary.

## v0.38: Slack

[`v0.38.0`](https://github.com/iulita-ai/iulita/releases/tag/v0.38.0) introduced
independently selectable Socket Mode bot and owner-only personal read/search
integration. Posting uses channel allowlists, approval/auto policy, quiet hours,
hourly limits and a secret filter. Personal OAuth rejects write scopes. Search
results cannot silently authorize autonomous posting. Audit views retain
metadata, not searched text or message bodies.
