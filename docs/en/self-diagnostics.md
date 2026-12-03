# Private self-diagnostics

Diagnostics distinguish the operation outcome, whether a request was sent, its possible external effect, and the postcondition actually checked. A returned string, a generated answer or a healthy connection does not prove that the original task succeeded. Missing history is explicitly incomplete.

The `diagnose` tool supports `summary`, `operation`, `recent` and `capabilities`. `/doctor` reads available history in the authenticated private conversation. These readers do not contact providers or make paid model calls. The dashboard shows reviewed coverage and limitations for each built-in action. External tools retain technical lifecycle coverage unless a reviewed native adapter exists.

The `diagnostic_plan` tool and dashboard can propose a plan, show its status, execute it after confirmation, or cancel future dispatch. The server selects checks for an existing authorized resource. Clients cannot supply executable steps, credentials, URLs, prices or another owner. Execution consent binds the exact plan hash and resource revision. Plans expire after ten minutes; execution is limited to 120 seconds, five steps, two external checks and six reserved upstream sends including refresh and retries. The displayed send count is a conservative reservation, not a provider invoice or an exact packet count. Unknown pricing makes an external check unavailable. SSH probes require the matching worker release and one canonical numeric hop; hostname/multihop probes are explicitly unsupported. Generic MCP external checks require a reviewed host cost contract.

Reviewed recovery is limited to existing-grant OAuth refresh, reconnecting an idle existing connection, a reviewed safe read, or reconciling an existing operation. Each repair has a separate verifier. An uncertain mutation is fenced against replay, including after restart or history deletion. No repair changes models, keys, permissions, host keys, TLS, infrastructure or application code. Cancellation prevents later dispatch; it does not prove an already sent remote operation stopped.

Observation and explanations work by default. Encrypted history, active plans
and recovery become available automatically when a vault is configured. An
explicit configuration for an encrypted installation is:

```toml
[diagnostics.observe]
enabled = true
[diagnostics.persist]
enabled = true
[diagnostics.explain]
enabled = true
[diagnostics.active]
enabled = true
[diagnostics.recovery]
enabled = true
```

Explicit false settings are respected; flag changes require restart. Without a vault, automatic mode keeps observation/explanation and leaves durable history/actions unavailable. Explicitly requiring durable features without encryption fails closed. Available checks/repairs do not start without a requested, authorized plan. Active checks and recovery require observation, encrypted persistence and explanation. Deployment and feature activation are separate operational actions. The ordinary `--doctor` CLI has its existing broader operator checks; it is distinct from the private history reader.

Journal and plan payloads are encrypted. Access is checked against the current owner, conversation, resource and native generation. Clearing or deleting the source invalidates later reads, exports and queued writes. Secretary account and peer histories have separate native scopes; mobile history is isolated from ordinary chat history. Administrators receive finite operational aggregates, not another owner's private history.

Export requires an owner preview and a matching current snapshot hash and generation. It contains sanitized diagnostic records and version metadata, without original messages, files, commands, credentials or executable instructions. Downloaded copies are controlled by their recipient.

When application metrics are enabled, administrators can scrape `/api/diagnostics/metrics` with a current bearer token. It uses a separate registry with finite family/category labels, queue pressure, dropped records, write failures and retention health. Scraping, alerts, storage headroom, backup and rollback must be rehearsed for the actual deployment. A provider outage must not make process liveness fail.

A cached local free-space guard reserves 256 MiB by default. Low space, probe failures or stale evidence pause optional diagnostic writes and new plan/dispatch admission. Existing status, cancellation, terminal recording and cleanup remain available; ordinary native writes keep their existing behavior.
