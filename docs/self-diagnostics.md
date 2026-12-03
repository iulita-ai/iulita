# Runtime self-diagnostics

Runtime diagnostics keep private, structured evidence about tool and model calls.
Outcome, request dispatch, possible side effects and verification are separate
fields. A missing error, a shell exit code of zero or a generated answer alone
does not prove a user's business goal or message delivery.

This release provides private inspection, reviewed active checks and bounded recovery plans. It includes a shared invocation path
for the assistant, delegated agents and native mobile tools; native SSH, HTTP,
MCP and LLM classifications; full-result duplicate-call preservation; scheduled
computation/delivery separation; and a bounded encrypted SQLite journal.
Tools without a reviewed semantic adapter are explicitly unverified.

Observation and explanations are enabled by default. With configured encryption,
persistence, active plans and recovery become available automatically. Explicit
configuration for an encrypted installation is:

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

Environment equivalents are `IULITA_DIAGNOSTICS_OBSERVE_ENABLED`,
`IULITA_DIAGNOSTICS_PERSIST_ENABLED`, `IULITA_DIAGNOSTICS_EXPLAIN_ENABLED`,
`IULITA_DIAGNOSTICS_ACTIVE_ENABLED` and `IULITA_DIAGNOSTICS_RECOVERY_ENABLED`.
These flags require restart; the runtime configuration editor rejects live
changes. Persistence requires the application encryption key and fails closed
without one. Observation alone does not retain history. Active checks require
observe, persist and explain; recovery also requires active. Invalid flag
combinations are rejected. Explicit false settings are preserved. Without encryption, automatic mode keeps
observation/explanation and disables durable history/actions; explicitly requiring
durable features without a vault fails closed. No check or repair starts merely
because its capability is available.

`diagnostic_plan` and the dashboard propose server-selected steps for an existing
native resource. Review the exact target, binding, plan hash, expiry and bounds
before execution. Native confirmation is one-shot. Plans last ten minutes;
execution lasts at most 120 seconds plus bounded local cleanup. Limits are five
steps, two external checks and six reserved upstream sends including refresh,
retries and control calls. Unknown costs make an external check unavailable.

Recovery uses only existing-grant OAuth refresh, idle connection reconnect,
reviewed safe reads and reconciliation of an existing native operation. Every
repair has a separate verifier. An unknown mutation is never automatically
replayed. Cancellation prevents future sends and cannot prove a remote stop.
It does not change models, credentials, permissions, infrastructure or code.

SSH connectivity uses the matching worker release, pinned trust and existing
grant, without a remote command. Its supported active subset is one canonical
numeric hop, with fresh stage permits before TCP and authentication and five
reservations. Hostname/multihop probes are explicitly unsupported. Generic MCP
external checks remain unavailable unless a reviewed host cost contract exists;
read-only metadata is still available. Opaque external tool semantics remain
unverified. Coverage inventories describe reviewed contracts, not live health.

Use `/doctor`, `/doctor last` or `/doctor <attempt-id>` in the authenticated
private Telegram chat or topic, or open **Diagnostics** in the dashboard.
The `diagnose` tool reads only evidence in its current authenticated context.
The direct command/API/UI and execution of `diagnose` make no LLM, upstream
health or paid diagnostic calls. A natural-language chat request may use a model
to select the tool; its native response is returned without another synthesis.

Authenticated API endpoints:

- `GET /api/diagnostics?conversation_id=...&domain=personal|mobile|secretary&cursor=...`
- `GET /api/diagnostics/<attempt-id>` with the same scope selectors
- `GET /api/diagnostics/summary`, `/operations`, `/operations/<attempt-id>`
- `GET /api/diagnostics/capabilities` and `/plans/<plan-id>`
- `POST /api/diagnostics/plans`, `/plans/<plan-id>/execute`, `/plans/<plan-id>/cancel`
- `POST /api/diagnostics/exports/preview` then `/exports` with matching snapshot hash/generation
- `GET /api/diagnostics/metrics` for a current authenticated administrator
- `GET /api/diagnostic-status` for administrator aggregate counters only

Secretary scope also requires its native connection `resource_id`; peer and
account conversation IDs have distinct generations. Export contains sanitized
metadata and version information, without original content or executable code.
POST requests require current bearer authentication, JSON and browser origin
checks. Limits are 30 requests/minute per owner, with plan admission 5/minute per
owner and 20/minute per process.

Ownership always comes from authentication. Administrator status cannot read
another owner's diagnostics. Cursors are encrypted, scope-bound and expire
after five minutes. Responses use `no-store` and `nosniff`. Private originals,
commands, addresses, prompt text, response bodies and raw exceptions are not
part of the journal.

The journal uses a separate connection to the same SQLite database with a
25 ms busy timeout and nonblocking acquisition of the normal writer reservation.
Diagnostic SQL and cleanup each have a 50 ms budget; ordinary SQLite settings
are unchanged. The queue is bounded by 512 records and 4 MiB. Records are at
most 8 KiB before encryption. Retention is 14 days with 100,000 rows/128 MiB
logical global limits and 10,000 rows/16 MiB per owner. Physical database and
WAL space have a cached filesystem admission guard, with a default 256 MiB reserve.
Low, unavailable or stale free-space evidence pauses optional projection writes
and new plan/dispatch admission; existing status, cancellation, terminal fences
and cleanup remain available. Native ordinary writes are unaffected. Cleanup runs independently
of persistence being enabled.

Clearing a conversation advances its durable generation and deletes its
projection in the same writer transaction. Late completions cannot recreate
cleared history. Topic deletion, account deletion and native mobile clear
also invalidate old scopes. Encrypted records without a final event are
shown as unknown after a process restart.

Before enabling persistence on a deployment, rehearse migrations, deletion,
driver contention and rollback on a synthetic database. Use the existing
singleton SQLite writer and online backup workflow. Disable the feature
flags and restart to stop observation/history access/explanations; additive
tables may remain. Full-result preservation and explicit unknown-outcome safety
guards are code fixes and remain in effect until a binary rollback.
The diagnostic projection is lossy and never authorizes retries or replaces
native operation journals. Unknown external outcomes require reconciliation.
