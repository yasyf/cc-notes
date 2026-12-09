---
name: using-cc-notes
description: >-
  Use cc-notes to record durable tasks, notes, docs, answers, logs, ledgers,
  runbooks, investigations, approved plans, and papercuts on refs/cc-notes/*.
  Triggers when an agent stores work or knowledge that outlives a session,
  attaches run evidence or dumps via git-lfs instead of committing them to the
  tree, initializes cc-notes in a repo, orients with status, claims or reclaims
  task leases, verifies or supersedes facts, tracks external-system rows in a
  ledger, executes runbooks, records investigations or approved plans, recalls
  or supersedes user answers, syncs or reconciles across branches, or links
  commits with blame.
allowed-tools: Bash(cc-notes:*), Read
---

# Using cc-notes

cc-notes stores durable agent records as append-only event-log CRDTs on hidden
`refs/cc-notes/*` refs inside git's object database — versioned, synced, and
invisible in checkouts and diffs. Plain `git push` publishes refs; `cc-notes sync`
union-merges incoming refs and covers both directions under jj (whose git bridge
skips `refs/cc-notes/*`). Use cc-notes for anything that outlives this session
or reaches another agent; keep in-session steps in native todos. Writes sign as
`CC_NOTES_ACTOR` (`"Name <email>"`), else git `user.name`/`user.email`.

## MCP tools first

Prefer the `cc-notes` MCP server's `noun_verb` tools (`note_add`, `task_start`,
`ledger_sync`, `runbook_run_done`, … — prefixed `mcp__plugin_cc-notes_cc-notes__`
in Claude Code, `MCP:cc-notes:` / `user-cc-notes-` in Cursor); shell out to
`cc-notes` only when no server is live. Each MCP tool drives the CLI in-process
and returns the command's `--json`:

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

## Choosing the right record

| Kind | Lifecycle / shape | Use for |
|------|-------------------|---------|
| Native todos | Ephemeral, private | In-session steps for the current task |
| `task_*` | Global flat ref, mutable `branch` (`backlog: true` = shared), lease, deps, criteria | Durable work across sessions or agents |
| `plan_*` | Repo-global, anchored, `draft → approved → executing → done \| abandoned` | Approved approach held verbatim, with task roll-up (`plan` on tasks) |
| `note_*` | Repo-global, anchored, born verified (`verify`/`expire`/`supersede`) | Concise design decisions and present-tense facts |
| `answer_*` | Repo-global, anchored, `scope:durable` or `scope:ephemeral`, freshness lifecycle | User's reply with question as title (256-byte cap; full `Question:` in body if clamped) |
| `doc_*` | Repo-global, anchored, `when` trigger, freshness lifecycle | Multi-paragraph guidance for the next agent (never cram into title or link `/tmp`) |
| `log_*` | Repo-global, anchored, append-only, no freshness lifecycle | Chronologies with no verdict coming (rollout logs, run evidence with `attach`) |
| `investigation_*` | Immutable premise, append-only timeline, gated findings, verdict status | Debugging arcs (`open → root_caused → fixed → confirmed`, `exonerated`, `abandoned`) |
| `ledger_*` | Keyed row table merged field-by-field (`ledger_sync` with optional `prune`) | Many like units refreshed from an external system (PRs, packages, stacks) |
| `runbook_*` | Ordered positioned steps, tracked per-step runs (`done`/`failed`/`skipped`) | Repeatable procedures executed again and again |
| `papercut` | Single repo-wide append-only journal (`papercut_list`, `papercut_show`) | One-paragraph friction complaints filed instead of pushed through |

Tasks resolve globally by id with no branch qualifier. `task_list` and
`task_ready` default to the current branch (jj-aware when HEAD is detached,
degrading to the backlog when no branch resolves); `task_start` atomically
claims a task (first-wins), moves it to your branch, and opens a lease.

## Daily workflow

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

## Automatic hooks

When the cc-notes capt-hook pack is enabled, four behaviors run automatically:
`AskUserQuestion`/`AskQuestion` answers capture and float on prompts; `feedback`,
`project`, and `reference` harness memories mirror to `memory:<slug>` notes;
git/jj/cc-notes writes trigger background auto-sync (plus auto-reconcile on
git merges/fetches and a `SessionEnd` sweep); and open session commitments, the
owner's answers and touched entities restore after context compaction. See [references/hooks.md](references/hooks.md).

## Read a reference when you need it

| When | Read |
|------|------|
| Looking up any MCP tool schema, CLI flag, default, JSON shape, `init`, `storage bind`, `ledger`, or macOS `package`/`service` | [references/cli-reference.md](references/cli-reference.md) |
| Choosing among todos, tasks, plans, notes, docs, logs, investigations, and papercuts (with examples and anti-patterns) | [references/tasks-vs-notes.md](references/tasks-vs-notes.md) |
| Coordinating across branches/agents: backlog, claims, first-wins races, deps, reconcile-on-merge, union-merge sync, `blame` | [references/coordination.md](references/coordination.md) |
| Attaching run logs/dumps via git-lfs (`attach`, `replace`, `rm_attachments`, `attachment_get`/`_path`, sync & LFS quota) | [references/attachments.md](references/attachments.md) |
| Checking automatic capt-hook behaviors: memory mirror, auto-sync/reconcile, `SessionEnd` backstop, compact survival | [references/hooks.md](references/hooks.md) |
| Recording, recalling, superseding, or expiring user answers (`scope:durable` vs `scope:ephemeral`, file surfacing) | [references/answers.md](references/answers.md) |
| Running a debugging investigation: premise, timeline, gated findings, and verdict transitions | [references/investigations.md](references/investigations.md) |
| Recording approved plans verbatim, status transitions, task roll-up, and `plan_edit` vs `plan_supersede` | [references/plans.md](references/plans.md) |
| Authoring repeatable runbooks, positioning steps, and executing tracked runs | [references/runbooks.md](references/runbooks.md) |
| Grouping tasks into repo-wide sprints and projects | [references/sprints-and-projects.md](references/sprints-and-projects.md) |
| Defining task acceptance criteria, gated `task_done`, and confirmation-gated `task_validate` | [references/validation-criteria.md](references/validation-criteria.md) |
| Managing note/doc verification, drift, `HISTORY-UNAVAILABLE`, lease TTLs, archival, fold caches, compaction, and GC | [references/lifecycle-and-hygiene.md](references/lifecycle-and-hygiene.md) |
