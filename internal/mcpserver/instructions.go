package mcpserver

const instructions = `cc-notes stores durable records as git objects on refs/cc-notes/* — synced with the repo and shared across agents, branches, and sessions, unlike ephemeral session todos. MCP exposes the frequent operations directly:

- Orient and read: status, relevant (run on a path before editing unfamiliar code), search (ranked across every kind), show (full record for any id prefix).
- User answers and decisions: answer_add (question verbatim as title, chosen answer in body), answer_list, answer_search, answer_show.
- Notes, tasks, plans: note_add, task_add (backlog: true for the shared backlog), plan_add (whole plan verbatim in body; approved: true when signed off), plan_comment.
- Ledgers and logs: ledger_show, ledger_row_list, ledger_row_set; log_add, log_append; papercut (one-paragraph friction complaint).

The full surface — docs, investigations, runbooks, sprints, projects, sync, reconcile, history, blame, attachments, and edits/transitions not listed above — is available through the ccn CLI; run ` + "`ccn --help`" + ` (or ` + "`ccn <noun> --help`" + `). IDs accept short prefixes. Prefer durable records over loose handoff files in the tree.`
