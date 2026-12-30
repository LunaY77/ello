# Automations, Waits & Events Reference

Schedule recurring or event-driven automations (`ello automation`), arm bounded GitHub PR watches (`ello automation watch-pr`), register one-shot persistent waits (`ello wait`), and stream real-time control-plane deltas (`ello events`).

## 1. Automations & PR Watches (`ello automation`)

Check harness cadence constraints before creating scheduled rules:

```sh
# Inspect harness guardrails (subscription CLIs enforce >=15m interval and forbid parallel overlap)
ello automation constraints --bot-id bot_01ABC

# List and inspect automations (defaults: --limit 50; filters: --bot-id, --enabled-only, --trigger-kind)
ello automation list --enabled-only --fields id,name,trigger_kind,schedule_expr,enabled,last_run_at
ello automation show auto_01ABC

# Create a scheduled, event, or manual automation (trigger kinds: cron | interval | event | manual)
ello automation create \
  --name 'Daily repo hygiene patrol' \
  --trigger-kind cron \
  --schedule-expr '0 9 * * *' \
  --timezone 'Asia/Shanghai' \
  --overlap-policy skip \
  --precheck-cmd 'git status --porcelain' \
  --prompt-file '/tmp/patrol-prompt.md' \
  --delivery-policy on_alert \
  --idempotency-key 'auto-create-1'

# Toggle, update, trigger immediately, inspect runs, or delete
ello automation enable auto_01ABC
ello automation disable auto_01ABC
ello automation update auto_01ABC --schedule-expr '30 9 * * *' --expected-revision 2
ello automation run auto_01ABC --idempotency-key 'auto-run-1'
ello automation runs auto_01ABC --limit 20
ello automation run-show auto_01ABC arun_01XYZ
ello automation delete auto_01ABC

# Register or cancel a bounded one-shot GitHub PR watch (defaults: --for 2h, --max-fix 2, --attempt 1)
ello automation watch-pr 'owner/repo#450' --bot developer --item witem_01ABC --for 2h --prompt 'Report CI status'
ello automation unwatch wait_01ABC
```

- **Guardrails**:
  - Subscription CLI harnesses (`claude`, `codex`, `agy`) reject intervals `< 900s` or `--overlap-policy parallel` with `422`.
  - Prefer `--prompt-file` for multiline prompts. `--precheck-cmd` executes as shell-free pure argv (no shell pipes/redirects).
  - Pass `--once` (with optional `--deadline-at <RFC3339>`) for one-shot auto-disabling automations.
  - On standalone host shells, `--bot-id` is required on `automation create`.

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
- **AGY background command rule**: If any `ello` command is moved into a background task by the host command runner due to duration, **end the current turn immediately (stop calling tools)** and wait for the system completion notification. **Never** create a `schedule` timer or loop `manage_task` to poll a running background command (doing so inflates tool steps and produces empty wakeups across turns).

<!-- capability: host-admin -->
## 3. Host-Only Real-Time Events, Devices & Token

These commands require host operator credentials and fail with exit `3` (`auth.host_token_required`) inside Agent Runs:

### Real-Time Global Event Stream (`ello events watch`)

Subscribe to live control-plane deltas as NDJSON instead of polling list endpoints:

```sh
# Stream all events indefinitely, or exit 0 on the first matching event with --once
ello events watch --filter work_item --once --timeout 60
ello events watch --after 120 --filter bot --filter session
```

- `ello events watch` never sends `client=gui` (it does not affect `desktop_online`).
- If the server emits `resync_required`, re-fetch state via list endpoints and resume from the new `latest_seq`.

### Paired Devices, Offline Logs & Host Token (`ello devices`, `ello logs`, `ello token`)

```sh
ello devices list
ello devices list --all
ello devices revoke dev_01ABC --dry-run
ello logs --errors --since 15m
ello logs --trace-id <32-hex-trace-id>
ello token --data-dir ~/.ello
```

- `ello logs` reads `$ELLO_DATA_DIR/logs/` (or `ELLO_LOG_DIR`) offline, supports `--errors`, `--trace-id`, `--request`, `--run`, `--session`, `--level`, `--event`, `--since`, `--limit` (alias `--tail`), and `--cursor`, and works even when `ello-server` is stopped.
- **Never** echo, log, commit, or paste `ello token` output into replies, PRs, issues, or memory.
<!-- /capability -->
