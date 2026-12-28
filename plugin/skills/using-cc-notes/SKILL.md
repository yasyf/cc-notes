---
name: using-cc-notes
description: >-
  Record durable tasks, notes, docs, answers, logs, ledgers, runbooks,
  investigations, plans and papercuts on refs/cc-notes/*. Use to store work
  outliving a session, attach evidence via git-lfs, init, orient, claim leases,
  verify facts, recall answers, run runbooks, sync, reconcile or blame commits.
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

## MCP tools and CLI

Prefer the `cc-notes` MCP server for the 18 high-frequency tools (`status`,
`relevant`, `search`, `show`, `note_add`, `task_add`, `log_add`, `log_append`,
`plan_add`, `plan_comment`, `answer_add`, `answer_list`, `answer_show`,
`answer_search`, `ledger_show`, `ledger_row_list`, `ledger_row_set`, `papercut`
— prefixed `mcp__plugin_cc-notes_cc-notes__` in Claude Code,
`MCP:cc-notes:` / `user-cc-notes-` in Cursor). Use the `ccn` / `cc-notes` CLI
(`ccn --help`) for every other operation (docs, investigations, runbooks,
sprints, projects, edits, lifecycle transitions, sync, and reconcile). Each MCP
tool drives the CLI in-process and returns the command's `--json`:

- [references/mcp-tools.md](references/mcp-tools.md) covers summaries versus
  full records, anchor and label properties, and CLI-only commands.

## Common commands

`status` to orient · `task_add` / `ccn task start` / `ccn task done` for work ·
`note_add`, `ccn doc add`, `answer_add`, `log_add`, `papercut` for knowledge ·
`ccn ledger row set --session` for commitments · `ccn reconcile` and `ccn sync`
after merges. The "Read a reference" table says which file holds each in full.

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
| Reading a listing, write ack, or `show` result; passing anchor or label properties; or reaching for a command with no MCP tool | [references/mcp-tools.md](references/mcp-tools.md) |
| Picking which record kind to write, and how tasks resolve across branches | [references/record-kinds.md](references/record-kinds.md) |
| Running the end-to-end sequence: init, orient, claim, close and link, record knowledge, investigations, ledgers and session commitments, plans, runbooks, reconcile and maintain | [references/daily-workflow.md](references/daily-workflow.md) |
| Looking up any MCP tool schema, CLI flag, default, JSON shape, `init`, `storage bind`, `ledger`, or macOS `package`/`service` | [references/cli-reference.md](references/cli-reference.md) |
| Choosing among todos, tasks, plans, notes, docs, logs, investigations, and papercuts (with examples and anti-patterns) | [references/tasks-vs-notes.md](references/tasks-vs-notes.md) |
| Coordinating across branches/agents: backlog, claims, first-wins races, deps, reconcile-on-merge, union-merge sync, `blame` | [references/coordination.md](references/coordination.md) |
| Attaching run logs/dumps via git-lfs (`--attach`, `--replace`, `--rm-attachment`, `ccn attachment get`/`path`, sync & LFS quota) | [references/attachments.md](references/attachments.md) |
| Checking automatic capt-hook behaviors: memory mirror, auto-sync/reconcile, `SessionEnd` backstop, compact survival | [references/hooks.md](references/hooks.md) |
| Recording, recalling, superseding, or expiring user answers (`scope:durable` vs `scope:ephemeral`, file surfacing) | [references/answers.md](references/answers.md) |
| Running a debugging investigation: premise, timeline, gated findings, and verdict transitions | [references/investigations.md](references/investigations.md) |
| Recording approved plans verbatim, status transitions, task roll-up, and `plan edit` vs `plan supersede` | [references/plans.md](references/plans.md) |
| Authoring repeatable runbooks, positioning steps, and executing tracked runs | [references/runbooks.md](references/runbooks.md) |
| Grouping tasks into repo-wide sprints and projects | [references/sprints-and-projects.md](references/sprints-and-projects.md) |
| Defining task acceptance criteria, gated `task done`, and confirmation-gated `task validate` | [references/validation-criteria.md](references/validation-criteria.md) |
| Managing note/doc verification, drift, `HISTORY-UNAVAILABLE`, lease TTLs, archival, fold caches, compaction, and GC | [references/lifecycle-and-hygiene.md](references/lifecycle-and-hygiene.md) |
