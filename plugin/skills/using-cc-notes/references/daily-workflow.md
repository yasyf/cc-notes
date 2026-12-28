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
   `criteria`, optional `plan`). Grab work with `task_start`; refresh long
   silent stretches with `task_renew`; reclaim expired leases found by
   `task_stale` via `task_claim` (`steal: true`).
4. **Work & link:** Add a `cc-task: <id>` git trailer to implementing commits,
   then close with `task_done` (anchors HEAD, named `commits`, or `no_commit` +
   `note`). `blame` maps a commit SHA back to its task(s).
5. **Record knowledge & evidence:** Capture facts with `note_add`, guidance
   with `doc_add` (`when` + `body`), plain-chat user rulings with `answer_add`
   (`labels: ["scope:durable"]`), friction with `papercut`, and machine run
   evidence with `log_add` / `log_append` + `attach` (stored in git-lfs; only
   `sync` uploads attachment bytes).
6. **Debug & track structured state:** Open falsifiable suspicions with
   `investigation_open` → `investigation_append` →
   `investigation_finding_clear`/`_confirm` →
   `investigation_root_cause`/`_fix`/`_confirm`/`_exonerate`. Refresh external
   row sets with `ledger_add` / `ledger_sync` / `ledger_row_set` /
   `ledger_row_list`. Record each promise or delegation in the session's
   commitments ledger with `ccn ledger row set --session --key <slug>` (fields
   `item`, `words`, `owner`, `done`), and close it with `--field status=done`
   once an observation proves the check; every open row restores after a
   compaction. Record approved plans with `plan_add` (`approved: true`)
   and run repeatable procedures with `runbook_run_start` →
   `runbook_run_done`/`_skip`/`_fail` → `runbook_run_finish`.
7. **Reconcile & maintain:** After merges, run `reconcile` (`into`) then `sync`.
   Review drifted/stale records with `note_review`, `doc_review`, and
   `answer_review`. Use `task_archived` for old closed work and
   `cc-notes gc --prune-remote` (CLI-only, opt-in) to prune tombstoned refs.
