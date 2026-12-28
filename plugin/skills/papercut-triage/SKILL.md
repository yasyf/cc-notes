---
name: papercut-triage
description: >-
  Triage a repo's cc-notes papercut journal by clustering its entries on root
  cause and refreshing a ledger that holds the triage state a papercut record has
  no field for, then routing each recurring cluster to a backlog task carrying the
  fix or to the exact doc file and line that should have carried the workaround.
  Covers the row shape and key scheme, the overlap rule for a papercut reporting
  two independent failures, the re-run rule that updates a cluster instead of
  duplicating it and never clobbers a disposition, and the partition check a
  correct run passes. Triggers when an agent is asked to triage, cluster, sweep,
  or act on papercuts; decides what recurring friction to fix next; marks a
  papercut resolved or stale; or asks which papercuts are already closed.
allowed-tools: Bash(cc-notes:*), Read
---

# Papercut Triage

A papercut record carries `log_id`, `index`, `ts`, `author`, `model` and `text`.
There is no state field, so no papercut can be marked triaged, resolved or stale
in place. The cost shows up as soon as a journal outgrows a handful of entries.
Nothing is ever closed, every sweep re-reads entries an earlier sweep already
dispatched, and the only way to record that one was fixed is to file another
papercut saying so.

A cc-notes ledger supplies that state. The ledger is the deliverable; the journal
stays append-only and is never mutated.

## Procedure

**1. Read the whole journal.** `papercut_list` with `limit: 0` returns every
entry, each clipped to a preview, which is not enough to cluster on root cause.
Read the full text:

```sh
for i in $(seq 0 <max-index>); do cc-notes papercut show <log-id> $i --json; done > /tmp/pc.jsonl
```

**2. Cluster on root cause, not wording.** Two entries share a cluster when the
same change would close both. A test runner that matches no packages and a
path-scoped test command that ignores its argument read nothing alike and are one
cause: a check that exits 0 having checked nothing.

A papercut belongs to more than one cluster only when its text reports two
independent failures — one complaint naming both a broken cleanliness check and
an unrelated submit abort is a member of both clusters. Everything else gets
exactly one, so the counts stay a partition of the journal and step 5 can test
them.

**3. Refresh the ledger.** Find it with `ledger_list` filtered to labels
`papercut` and `triage`. Create it once, with `ledger_add`, only when that
returns nothing:

```sh
cc-notes ledger add "papercut triage" --label papercut --label triage \
  --column cluster --column count --column indices --column newest \
  --column state --column root_cause --column disposition --column evidence
```

Write one row per cluster with `ledger_row_set`.

**4. Route every cluster at five or more members.** Where the fix is a code
change, open a backlog task carrying it: `task_add` with `backlog: true`, label
`papercut-triage`, and a body naming the concrete asks the papercuts already
made, each with its index. Where the papercut documents a workaround a doc should
have carried, name the exact file and line to change instead. Every disposition
is one of those two. Write the task id or the `file:line` into the row's
`disposition` and set `state` to `triaged`.

Clusters below the threshold stay `open` with an empty disposition. They are
still rows, because the count is what crosses the threshold later.

**5. Falsify the run before reporting it.** The rules are in § Self-check.

**6. Re-run.** The rules are in § Re-running.

## References

| When | Read |
|------|------|
| Step 3, writing any row: field meanings and the `cluster:` / `entry:` key prefixes (§ Row shape) | [references/row-shape.md](references/row-shape.md) |
| Step 3 when the ledger already holds rows, and step 6 (§ Re-running) | [references/re-running.md](references/re-running.md) |
| Step 5, before reporting any run (§ Self-check) | [references/self-check.md](references/self-check.md) |
| Step 4, before routing any cluster: checking for an entry that was already fixed | [references/worked-example.md](references/worked-example.md) |
