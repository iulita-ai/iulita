# Runtime self-diagnostics

Runtime diagnostics keep private, structured evidence about tool and model calls.
Outcome, request dispatch, possible side effects and verification are separate
fields. A missing error, a shell exit code of zero or a generated answer alone
does not prove a user's business goal or message delivery.

This release provides passive inspection. It includes a shared invocation path
for the assistant, delegated agents and native mobile tools; native SSH, HTTP,
MCP and LLM classifications; full-result duplicate-call preservation; scheduled
computation/delivery separation; and a bounded encrypted SQLite journal.
Tools without a reviewed semantic adapter are explicitly unverified.

All new features default to **disabled**. Enable in order, then restart:

```toml
[diagnostics.observe]
enabled = true
[diagnostics.persist]
enabled = true
[diagnostics.explain]
enabled = true
```

Environment equivalents are `IULITA_DIAGNOSTICS_OBSERVE_ENABLED`,
`IULITA_DIAGNOSTICS_PERSIST_ENABLED` and `IULITA_DIAGNOSTICS_EXPLAIN_ENABLED`.
Dashboard-saved flags take effect after restart. Persistence requires the
application encryption key; it fails closed without one. Observation alone
does not retain history. Active checks and automatic repairs are unavailable
in the application until their native adapters pass separate authorization,
budget, replay and verification tests. Setting either corresponding flag is
rejected at startup. The durable plan library is preparation for those stages.

Use `/doctor`, `/doctor last` or `/doctor <attempt-id>` in the authenticated
private Telegram chat or topic, or open **Diagnostics** in the dashboard.
The `diagnose` tool reads only evidence in its current authenticated context.
The direct command/API/UI and execution of `diagnose` make no LLM, upstream
health or paid diagnostic calls. A natural-language chat request may use a model
to select the tool; its native response is returned without another synthesis.

Authenticated API endpoints:

- `GET /api/diagnostics?conversation_id=...&domain=personal|mobile&cursor=...`
- `GET /api/diagnostics/<attempt-id>` with the same scope selectors
- `GET /api/diagnostic-status` for administrator aggregate counters only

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
WAL space require separate operational headroom. Cleanup runs independently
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
