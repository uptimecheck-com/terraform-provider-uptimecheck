# Changelog

## Unreleased

- `uptimecheck_project` and `uptimecheck_alert_channel`: a `name` with spaces or a newline around it no longer gives
  "Provider produced inconsistent result after apply".

## 0.2.2 (2026-12-26)

Fixes "Provider produced inconsistent result after apply" for values the API stores in its own form. The state now
keeps them as you wrote them, and a change made in the app still shows up in the plan.

- `uptimecheck_monitor`: a `target` without a path (`https://example.com`), and a `name` with spaces or a newline around it.
- `uptimecheck_monitor`: objects inside `config` that leave out optional keys or hold secrets, such as flow steps, a cron
  `schedule` without `timeZone`, `assertions` without `value`, server `logs` and `performancePages`.
- `uptimecheck_monitor`: a new cron `schedule` also plans a new `interval_seconds` when you haven't set one.
- `uptimecheck_status_page`: texts that end with a newline, as heredocs do.

Existing state keeps working and needs no changes. If an earlier version failed while creating a monitor or status page,
Terraform marked it as tainted and will replace it on the next apply; run `terraform untaint <address>` first to keep it.
After an import, the first plan may show an in-place update to the value as you wrote it.
