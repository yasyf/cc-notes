# Daily workflow

1. **Initialize (once per repo, CLI-only):** On macOS, a human runs
   `cc-notes package install` once per machine first. Then `cc-notes init`
   (`--harness auto|claude|cursor|both`) installs refspecs, harness wiring, and
   the reconcile CI workflow.
2. **Orient:** `status` shows the shared backlog (`ready`/`blocked`), your
   branch's tasks, cross-branch in-progress tasks with fresh/`STALE` leases,
   in-flight runbook runs, and review/investigation/plan counts. Use `relevant`
   (`path`) or `search` (`query`) to locate anchored records.
3. **Plan & claim:** Create shared work with `task_add` (`backlog: true`,
   `criteria`, optional `plan`). Grab work with `ccn task start`; refresh long
   silent stretches with `ccn task renew`; reclaim expired leases found by
   `ccn task stale` via `ccn task claim --steal`.
4. **Work & link:** Add a `cc-task: <id>` git trailer to implementing commits,
   then close with `ccn task done` (anchors HEAD, named `--commit`, or
   `--no-commit` + `--note`). `ccn blame` maps a commit SHA back to its task(s).
5. **Record knowledge & evidence:** Capture facts with `note_add`, guidance
   with `ccn doc add` (`--when` + `--body`), plain-chat user rulings with
   `answer_add` (`labels: ["scope:durable"]`), friction with `papercut`, and
   machine run evidence with `log_add` / `log_append` + `attach` (stored in
   git-lfs; only `ccn sync` uploads attachment bytes).
6. **Debug & track structured state:** Open falsifiable suspicions with
   `ccn investigation open` → `ccn investigation append` →
   `ccn investigation finding clear`/`confirm` →
   `ccn investigation root-cause`/`fix`/`confirm`/`exonerate`. Refresh external
   row sets with `ccn ledger add` / `ccn ledger sync` and MCP `ledger_row_set` /
   `ledger_row_list` / `ledger_show`. Record each promise or delegation in the
   session's commitments ledger with `ccn ledger row set --session --key <slug>`
   (fields `item`, `words`, `owner`, `done`), and close it with
   `--field status=done` once an observation proves the check; every open row
   restores after a compaction. Record approved plans with `plan_add`
   (`approved: true`) and run repeatable procedures with
   `ccn runbook run start` → `done`/`skip`/`fail` → `finish`.
7. **Reconcile & maintain:** After merges, run `ccn reconcile --into <branch>`
   then `ccn sync`. Review drifted/stale records with `ccn note review`,
   `ccn doc review`, and `ccn answer review`. Use `ccn task archived` for old
   closed work and `cc-notes gc --prune-remote` (opt-in) to prune tombstoned
   refs.
