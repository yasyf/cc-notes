# Choosing the right record

| Kind | Lifecycle / shape | Use for |
|------|-------------------|---------|
| Native todos | Ephemeral, private | In-session steps for the current task |
| `task` | Global flat ref, mutable `branch` (`--backlog` = shared), lease, deps, criteria | Durable work across sessions or agents |
| `plan` | Repo-global, anchored, `draft → approved → executing → done \| abandoned` | Approved approach held verbatim, with task roll-up (`--plan` on tasks) |
| `note` | Repo-global, anchored, born verified (`verify`/`expire`/`supersede`) | Concise design decisions and present-tense facts |
| `answer` | Repo-global, anchored, `scope:durable` or `scope:ephemeral`, freshness lifecycle | User's reply with question as title (256-byte cap; full `Question:` in body if clamped) |
| `doc` | Repo-global, anchored, `when` trigger, freshness lifecycle | Multi-paragraph guidance for the next agent (never cram into title or link `/tmp`) |
| `log` | Repo-global, anchored, append-only, no freshness lifecycle | Chronologies with no verdict coming (rollout logs, run evidence with `--attach`) |
| `investigation` | Immutable premise, append-only timeline, gated findings, verdict status | Debugging arcs (`open → root_caused → fixed → confirmed`, `exonerated`, `abandoned`) |
| `ledger` | Keyed row table merged field-by-field (`ledger sync` with optional `--prune`) | Many like units refreshed from an external system (PRs, packages, stacks) |
| `runbook` | Ordered positioned steps, tracked per-step runs (`done`/`failed`/`skipped`) | Repeatable procedures executed again and again |
| `papercut` | Single repo-wide append-only journal (`papercut list`, `papercut show`) | One-paragraph friction complaints filed instead of pushed through |

Tasks resolve globally by id with no branch qualifier. `ccn task list` and
`ccn task ready` default to the current branch (jj-aware when HEAD is detached,
degrading to the backlog when no branch resolves); `ccn task start` atomically
claims a task (first-wins), moves it to your branch, and opens a lease.
