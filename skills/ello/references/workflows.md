# Automated Workflows (`ello workflow`)

Use this reference to inspect harness cadence constraints, create/update/enable/disable/delete scheduled (`cron`, `interval`), event-driven (`event`), or manual (`manual`) workflows, trigger on-demand test runs, and inspect run history, delivery reasons, and full redacted model output summaries.

All 11 `ello workflow` subcommands (`constraints`, `list`, `show`, `create`, `update`, `enable`, `disable`, `run`, `runs`, `run-show`, `delete`) support **dual-channel auto-routing**:

- **Inside an active Agent session** (scoped `ELLO_RUN_TOKEN` / `ELLO_INTERNAL_URL`, `ELLO_RUN_AUTH_FILE`, or AGY `ELLO_ACP_SESSION_ENV_DIR` + `ANTIGRAVITY_CONVERSATION_ID`, without explicit public credentials; or whenever `--internal-url` / `--internal-token` is passed): `ello workflow` automatically calls the **Bot-scoped Internal Agent Bridge** (`/internal/v1/workflows/*`). Bots manage their own workflows directly without needing or reading host `api.token`:
  - `ello workflow create` **allows omitting `--bot-id`** (the server binds the workflow automatically to the authenticated `scope.BotID`); passing another Bot's ID returns `403 FORBIDDEN`.
  - `ello workflow list` defaults to the active Bot's own workflows; querying another Bot's workflows or operating (`show`, `update`, `enable`, `disable`, `run`, `runs`, `run-show`, `delete`) on another Bot's `wf_id` returns `403 FORBIDDEN`.
  - Binding `--project-id`, `--worktree-id`, `--work-item-id`, or `--target-connector-id` (and `--target-peer-id`) enforces strict Bot ACL / project binding / work-item visibility / connector ACL & whitelist checks (`403 FORBIDDEN` when unauthorized), and the `900s` safety guardrail applies identically.
- **Standalone human host terminals** (or callers passing `--token` / `ELLO_API_TOKEN` without `--internal-*` flags): `ello workflow` routes over the **Public Control-Plane** (`/v1/workflows/*`), where `--bot-id` remains required on `ello workflow create`.

---

## 1. Trigger Kinds vs. Run Trigger Sources

Ello separates the **definition-layer `trigger_kind`** (how a workflow is configured) from the **run-layer `trigger_source`** (what actually started a specific `workflow_runs` execution):

| Definition `trigger_kind` (4 values) | Required `schedule_expr` | Runtime `trigger_source` (3 values) | Behavior |
| --- | --- | --- | --- |
| `cron` | Standard 5-field cron (e.g. `'*/15 * * * *'`, `'0 9 * * 1-5'`) | `schedule` (timer) or `manual` (`ello workflow run`) | Runs on the cron schedule in `--timezone` (IANA, default `UTC`). |
| `interval` | Positive duration string (e.g. `'15m'`, `'1h'`, `'900s'`) | `schedule` (timer) or `manual` (`ello workflow run`) | Runs repeatedly at the fixed interval. |
| `event` | Event name or prefix glob (e.g. `'github.ci_failed'`, `'github.*'`, `'connector.message'`) | `event` (event match) or `manual` (`ello workflow run`) | Runs whenever a matching system or connector event fires (and matches optional `--event-filter-json`). |
| `manual` | Omitted / `null` | `manual` (`ello workflow run`) | Runs only when explicitly triggered on demand. |

> **Invalid enum hints**: Passing an invalid `trigger_kind`, `overlap_policy` (`skip|queue|parallel`), or `delivery_policy` (`always|on_non_empty|on_alert|never`) returns HTTP `422` listing every legal enum value verbatim.

---

## 2. Harness Constraints & the `900s` Safety Guardrail

Before creating a high-frequency `cron` or `interval` workflow, inspect live harness auth modes and limits:

```bash
ello workflow constraints --json
ello workflow constraints --harness-id claude --json
ello workflow constraints --bot-id '<bot_id>' --json
```

`ello-server` queries each harness adapter's real authentication probe (`api_key`, `enterprise_adc`, `personal_subscription`, or `unknown`):

- **`native`, `api_key`, or `enterprise_adc`**: `subscription_guardrail_active` is `false`; `min_interval_seconds` is `1`; `allowed_overlap_policies` includes `skip|queue|parallel`.
- **Personal OAuth subscriptions (`personal_subscription`) or unprobed/unknown external CLIs (`unknown`, fail-closed)**:
  - `subscription_guardrail_active` is `true` (**Ello workflow safety guardrail**);
  - Minimum recurring cadence is **`900` seconds (15 minutes)**;
  - `overlap_policy="parallel"` is disallowed (`skip|queue` remain allowed).
- **Three remediation paths if blocked by the safety guardrail**:
  1. Use a schedule with interval `>= 15m` (for example `'*/15 * * * *'` or `'15m'`);
  2. Switch the Bot to API-key / enterprise-ADC auth or the `native` harness;
  3. Trigger immediate verification runs on demand with `ello workflow run <wf_id>`.

### Testing a `*/15 * * * *` Workflow Immediately Without Waiting 15 Minutes

Creating a scheduled workflow with `'*/15 * * * *'` and immediately invoking `ello workflow run <wf_id>` executes the **exact same runtime pipeline** (optional `precheck_cmd`, prompt rendering, real Bot session run, `SecretRedactor` scrubbing, `output_summary` persistence, `workflows.last_run_at` update, and outbound connector delivery evaluation):

```bash
# 1. Create a 15-minute cron workflow compliant with the 900s safety guardrail
#    (--bot-id may be omitted inside an Agent session; required on standalone host terminals)
ello workflow create \
  --name 'Repo health check' \
  --trigger-kind cron \
  --schedule-expr '*/15 * * * *' \
  --timezone 'Asia/Shanghai' \
  --prompt 'Check repo status and summarize any pending blockers.' \
  --json

# 2. Exercise the exact same execution pipeline immediately (no 15-minute wait)
ello workflow run '<wf_id>' --json

# 3. Inspect run list (delivery_reason + 200-rune output_preview) and full redacted summary
ello workflow runs '<wf_id>' --limit 10 --json
ello workflow run-show '<wf_id>' '<wfr_id>' --json
ello workflow show '<wf_id>' --json
```

---

## 3. Outbound Delivery Semantics (`delivery_policy` & `delivery_reason`)

Workflow execution and external connector delivery are decoupled:

- A workflow **always** runs its Bot session, scrubs `outcome.Summary` through `SecretRedactor`, persists up to `4000` UTF-8 runes in `workflow_runs.output_summary`, exposes the first `200` UTF-8 runes as `output_preview` in `ello workflow runs`, and updates `workflows.last_run_at` to `ended_at`.
- Outbound connector delivery is evaluated afterward according to `delivery_policy` (`always|on_non_empty|on_alert|never`) and whether `target_connector_id` + `target_peer_id` are configured:

| `delivery_status` | `delivery_reason` | Meaning |
| --- | --- | --- |
| `sent` | `null` (omitted) | Outbound message was enqueued/delivered to the target connector successfully. |
| `skipped` | `no_target` | **Normal for local-only workflows.** The workflow completed and saved `output_summary`, and skipped external IM push solely because no `target_connector_id` / `target_peer_id` is configured. Read the output via `ello workflow run-show <wf_id> <wfr_id>`. |
| `skipped` | `policy_never` | `delivery_policy` is explicitly set to `never`. |
| `skipped` | `empty_output` | Model summary was empty under `on_non_empty` (`on_alert` reports `not_alert` instead). |
| `skipped` | `not_alert` | `delivery_policy` is `on_alert` and the run was not flagged as an alert. |
| `skipped` | `precheck_skipped` | `precheck_cmd` exited with a non-zero exit code (zero-token short-circuit; exit code `0` proceeds even with empty stdout). |
| `skipped` | `run_failed` | The workflow run failed before delivery. |
| `failed` | `delivery_error` | Connector outbox delivery returned an error (see `error_message` or outbox logs). |

---

## 4. Command Reference (`ello workflow *`)

### `ello workflow constraints`

Inspect live harness auth modes, `900s` guardrail status, and allowed workflow enums.

```bash
ello workflow constraints [--harness-id native|claude|codex|agy] [--bot-id '<bot_id>'] [--json|--text]
```

### `ello workflow list`

List workflow definitions ordered by `updated_at DESC`.

```bash
ello workflow list [--bot-id '<bot_id>'] [--enabled-only] [--trigger-kind cron|interval|event|manual] [--limit 50] [--cursor '<cursor>'] [--json|--text]
```

### `ello workflow show <wf_id>`

Show a single workflow definition and runtime summary (`last_status`, `last_run_id`, `last_run_at`, `next_fire_at`, `revision`).

```bash
ello workflow show '<wf_id>' [--json|--text]
```

### `ello workflow create`

Create a `cron`, `interval`, `event`, or `manual` workflow.

```bash
# Inside an Agent session (--bot-id omitted -> binds automatically to current Bot)
ello workflow create \
  --name 'Morning digest' \
  --trigger-kind cron \
  --schedule-expr '0 9 * * *' \
  --timezone 'Asia/Shanghai' \
  --overlap-policy skip \
  --delivery-policy on_non_empty \
  --prompt 'Summarize open Work Items and recent failures.' \
  --json

# On a standalone host terminal (--bot-id required)
ello workflow create \
  --name 'Morning digest' \
  --bot-id '<bot_id>' \
  --trigger-kind cron \
  --schedule-expr '0 9 * * *' \
  --timezone 'Asia/Shanghai' \
  --overlap-policy skip \
  --delivery-policy on_non_empty \
  --prompt 'Summarize open Work Items and recent failures.' \
  --json
```

| Flag | Default | Description |
| --- | --- | --- |
| `--name` | `""` | **Required.** Workflow name (`1`–`120` chars) |
| `--bot-id` | `""` | **Optional in Agent Bridge mode** (auto-bound to current `scope.BotID`); **required** on standalone public control-plane terminals |
| `--trigger-kind` | `""` | **Required.** `cron`, `interval`, `event`, or `manual` |
| `--schedule-expr` / `--schedule` | `""` | 5-field cron expression, interval duration (`15m`, `900s`), or event pattern |
| `--timezone` | `UTC` | IANA timezone name |
| `--overlap-policy` | `skip` | `skip`, `queue`, or `parallel` |
| `--precheck-cmd` | `""` | Optional shell-free pure-argv precheck pipeline |
| `--precheck-timeout` | `15` | Precheck timeout in seconds (`1`–`300`) |
| `--prompt` / `--prompt-file` | `""` | **Required** (mutually exclusive). Prompt text or local file path |
| `--delivery-policy` | `on_non_empty` | `always`, `on_non_empty`, `on_alert`, or `never` |
| `--target-connector-id` | `""` | Optional outbound connector ID |
| `--target-peer-id` | `""` | Optional outbound connector peer/chat ID |
| `--project-id` / `--worktree-id` | `""` | Optional project or worktree binding |
| `--enabled` | `true` | Enable or disable scheduling immediately (`--enabled=false`) |
| `--once` / `--deadline-at` | `false` / `""` | One-shot auto-disabling workflow and optional RFC3339 deadline |
| `--work-item-id` | `""` | Optional associated Work Item ID |
| `--event-filter-json` | `""` | Optional JSON object filter for `event` workflows |

### `ello workflow update <wf_id>`

Partially update a workflow definition (automatically fetches current `revision` when `--expected-revision` is omitted). Supports `--clear-*` flags to clear nullable fields (`--clear-project-id`, `--clear-worktree-id`, `--clear-schedule-expr`, `--clear-precheck-cmd`, `--clear-target-connector-id`, `--clear-target-peer-id`).

```bash
ello workflow update '<wf_id>' --schedule-expr '*/30 * * * *' --delivery-policy always --json
```

### `ello workflow enable <wf_id>` & `ello workflow disable <wf_id>`

Enable or disable a workflow (auto-fetches `expected_revision` if omitted).

```bash
ello workflow disable '<wf_id>' --json
ello workflow enable '<wf_id>' --json
```

### `ello workflow run <wf_id>`

Trigger an immediate manual run over the workflow's full execution pipeline.

```bash
ello workflow run '<wf_id>' [--override-prompt '<text>' | --override-prompt-file '<path>'] [--event-payload-json '{...}'] [--json|--text]
```

### `ello workflow runs <wf_id>`

List execution history ordered newest-first, returning `delivery_status`, `delivery_reason`, `duration_ms`, and `output_preview` (first `200` UTF-8 runes).

```bash
ello workflow runs '<wf_id>' [--limit 50] [--cursor '<cursor>'] [--json|--text]
```

### `ello workflow run-show <wf_id> <wfr_id>`

Fetch full execution details for a single run, including redacted `output_summary` (up to `4000` UTF-8 runes), `output_preview`, `delivery_reason`, `error_message`, `session_id`, `run_id`, `precheck_exit`, and `precheck_output`. Returns JSON `404 RESOURCE_NOT_FOUND` if `wfr_id` does not exist or belongs to a different workflow.

```bash
ello workflow run-show '<wf_id>' '<wfr_id>' [--json|--text]
```

### `ello workflow delete <wf_id>`

Delete a workflow definition.

```bash
ello workflow delete '<wf_id>' [--json|--text]
```
