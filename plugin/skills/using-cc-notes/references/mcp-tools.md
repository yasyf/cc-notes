# MCP tool results, properties, and CLI-only commands

MCP exposes the frequent operations directly:

- Orient and read: status, relevant (run on a path before editing unfamiliar code), search (ranked across every kind), show (full record for any id prefix).
- User answers and decisions: answer_add (question verbatim as title, chosen answer in body), answer_list, answer_search, answer_show.
- Notes, tasks, plans: note_add, task_add (backlog: true for the shared backlog), plan_add (whole plan verbatim in body; approved: true when signed off), plan_comment.
- Ledgers and logs: ledger_show, ledger_row_list, ledger_row_set; log_add, log_append; papercut (one-paragraph friction complaint).

The full surface — docs, investigations, runbooks, sprints, projects, sync, reconcile, history, blame, attachments, and edits/transitions not listed above — is available through the ccn CLI; run `ccn --help` (or `ccn <noun> --help`).

- **Summaries vs. full records:** Listings and write acks return compact
  summaries without bodies/entries/comments/criteria/steps/runs (answer
  summaries include `body`). `show`, `answer_show`, and `ledger_show` return
  the full record, capping five histories at the 20 most recent items with
  `*_omitted` (`log` entries, `investigation` entries and findings, `task`
  comments, `runbook` runs); fetch uncapped on the CLI with `ccn log entry
  list`, `ccn investigation entry list`, `ccn task comment list`,
  `ccn investigation finding list`, or `ccn runbook run list`. Write acks add
  `reused: true`, `branch_set: false`, or `criteria_omitted` when applicable.
- **Properties:** Anchored kinds take `commits`, `paths`, `dirs`, `branches` on
  add; `--label` is `labels`. Pass long text inline in `body` (literal `"-"` is
  rejected over MCP).
- **CLI-only commands:** Every other operation — docs, investigations,
  runbooks, sprints, projects, edits, lifecycle transitions, deletes, `sync`,
  `reconcile`, `blame`, `history`, attachments, machine/repo setup (`package
  install`, `service install`/`uninstall`, `init`, `storage bind`,
  `skills`/`hooks`/`workflows install`), `gc`, `compact`, `viz`, `version`, and
  `--checkout`/`--apply` buffer edits — stays on the `ccn` / `cc-notes` CLI.
  Use `-R`/`--repo PATH` (or `$CCN_REPO`) on the CLI to target another repo
  from any cwd.
