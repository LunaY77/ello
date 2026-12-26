# Workflows, Waits & Events Reference

Schedule recurring or event-driven automations (`ello workflow`), register one-shot persistent waits (`ello wait`), and stream real-time control-plane deltas (`ello events`).

## 1. Automated Workflows (`ello workflow`)

Check harness cadence constraints before creating scheduled rules:

```sh
# Inspect harness guardrails (subscription CLIs enforce >=15m interval and forbid parallel overlap)
ello workflow constraints --bot-id bot_01ABC

# List and inspect workflows (defaults: --limit 50; filters: --bot-id, --enabled-only, --trigger-kind)
ello workflow list --enabled-only --fields id,name,trigger_kind,schedule_expr,enabled,last_run_at
ello workflow show wf_01ABC

# Create a scheduled, event, or manual workflow (trigger kinds: cron | interval | event | manual)
ello workflow create \
  --name 'Daily repo hygiene patrol' \
  --trigger-kind cron \
  --schedule-expr '0 9 * * *' \
  --timezone 'Asia/Shanghai' \
  --overlap-policy skip \
  --precheck-cmd 'git status --porcelain' \
  --prompt-file '/tmp/patrol-prompt.md' \
  --delivery-policy on_alert \
  --idempotency-key 'wf-create-1'

# Toggle, update, trigger immediately, inspect runs, or delete
ello workflow enable wf_01ABC
ello workflow disable wf_01ABC
ello workflow update wf_01ABC --schedule-expr '30 9 * * *' --expected-revision 2
ello workflow run wf_01ABC --idempotency-key 'wf-run-1'
ello workflow runs wf_01ABC --limit 20
ello workflow run-show wf_01ABC wfr_01XYZ
ello workflow delete wf_01ABC
```

- **Guardrails**:
  - Subscription CLI harnesses (`claude`, `codex`, `agy`) reject intervals `< 900s` or `--overlap-policy parallel` with `422 WORKFLOW_CLI_COMPLIANCE_VIOLATION`.
  - Prefer `--prompt-file` for multiline prompts. `--precheck-cmd` executes as shell-free pure argv (no shell pipes/redirects).
  - Pass `--once` (with optional `--deadline-at <RFC3339>`) for one-shot auto-disabling workflows.
  - On standalone host shells, `--bot-id` is required on `workflow create`.

## 2. Persistent Event & Deadline Waits (`ello wait`)

Use `ello wait` instead of shell `sleep` loops whenever a Bot must wake once a delegation settles, a mail reply arrives, a timer fires, or an external event occurs:

```sh
# Wait kinds: delegate_settled | mail_reply | timer | external_event
ello wait create --kind delegate_settled --ref del_01ABC --item witem_01ABC \
  --timeout 3600 --note 'Review finished worker branch' --idempotency-key 'wait-1'

ello wait create --kind timer --timeout 1800 --note 'Check deployment metrics'

# List active or historical waits (default --limit 50; states: active|resolved_by_event|timed_out|cancelled)
ello wait list --state active

# Cancel a wait no longer needed
ello wait cancel wait_01ABC
```

- `--timeout` accepts `1–604800` seconds (up to 7 days); alternatively pass an explicit ISO-8601 `--deadline`.
- Standalone host callers pass `--bot <bot_id>` and `--session <session_id>`.

<!-- capability: host-admin -->
## 3. Host-Only Real-Time Events, Devices & Token

These commands require host operator credentials and fail with exit `3` (`HOST_TOKEN_REQUIRED`) inside Agent Runs:

### Real-Time Global Event Stream (`ello events watch`)

Subscribe to live control-plane deltas as NDJSON instead of polling list endpoints:

```sh
# Stream all events indefinitely, or exit 0 on the first matching event with --once
ello events watch --filter work_item --once --timeout 60
ello events watch --after 120 --filter bot --filter session
```

- `ello events watch` never sends `client=gui` (it does not affect `desktop_online`).
- If the server emits `resync_required`, re-fetch state via list endpoints and resume from the new `latest_seq`.

### Paired Devices & Host Token (`ello devices`, `ello token`)

```sh
ello devices list
ello devices list --all
ello devices revoke dev_01ABC --dry-run
ello token --data-dir ~/.ello
```

- **Never** echo, log, commit, or paste `ello token` output into replies, PRs, issues, or memory.
<!-- /capability -->
