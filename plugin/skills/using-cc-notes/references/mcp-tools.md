# MCP tool results, properties, and CLI-only commands

- **Summaries vs. full records:** Listings and write acks return compact
  summaries without bodies/entries/comments/criteria/steps/runs (answer
  summaries include `body`). `show` and `<kind>_show` return the full record,
  capping five histories at the 20 most recent items with `*_omitted` (`log`
  entries, `investigation` entries and findings, `task` comments, `runbook`
  runs); fetch uncapped with `log_entry_list`, `investigation_entry_list`,
  `task_comment_list`, `investigation_finding_list`, or `runbook_run_list`.
  Write acks add `reused: true`, `branch_set: false`, or `criteria_omitted`
  when applicable.
- **Properties:** Anchored kinds take `commits`, `paths`, `dirs`, `branches` on
  add and `add_*`/`rm_*` on edit; `--label` is `labels`. Pass long text inline
  in `body` (literal `"-"` is rejected over MCP).
- **CLI-only commands:** Machine/repo setup (`package install`, `service
  install`/`uninstall`, `init`, `storage bind`, `skills`/`hooks`/`workflows
  install`), `gc`, `compact`, `viz`, `version`, and `--checkout`/`--apply`
  buffer edits stay CLI-only. Use `-R`/`--repo PATH` (or `$CCN_REPO`) on the
  CLI to target another repo from any cwd.
