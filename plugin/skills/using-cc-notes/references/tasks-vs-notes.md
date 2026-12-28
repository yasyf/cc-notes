# Choosing native todos, cc-notes tasks, plans, notes, docs, logs, investigations, and papercuts

Eight tools record "things to remember," and picking the wrong one is the most common mistake. The native todo tool, `cc-notes task`, `cc-notes plan`, `cc-notes note`, `cc-notes doc`, `cc-notes log`, `cc-notes investigation`, and `cc-notes papercut` differ along two axes — how long the record lives, and who can see it — plus, for the five durable knowledge records, the *form* the knowledge takes. Tasks and plans are the two work-shaped records: a task is a unit of work, a plan the approved approach a set of tasks executes. Get those right and the choice is mechanical.

## The two axes

**Lifetime.** Native todos are ephemeral — they live for one session and vanish when it ends. cc-notes tasks, plans, notes, docs, logs, and papercuts are durable git objects on `refs/cc-notes/*`, so they persist across sessions, machines, and agents; `git push` carries them out, and `cc-notes sync` folds in what other agents pushed.

**Scope.** Native todos are private to the current agent. A `cc-notes task` is global: it lives at a single flat ref, and any agent who syncs the repo sees it. Its branch is a mutable attribute, not its identity — `task list` and `task ready` default to tasks on your current branch, but the shared backlog (tasks with no branch) is visible to every agent on every branch. cc-notes plans, notes, docs, and logs are repo-global, shared the same way; papercuts share one repo-wide journal.

| Tool | Lifetime | Scope | Records |
|------|----------|-------|---------|
| Native todos | Session only | This agent, private | The steps of the task I am doing right now |
| `cc-notes task` | Durable, synced | Global; a branch attribute plus a shared backlog | A unit of work that outlives the session or coordinates agents |
| `cc-notes plan` | Durable, synced | Repo-global, shared | An approved plan held verbatim, with a typed lifecycle from draft through execution to an outcome and a roll-up of the tasks executing it |
| `cc-notes note` | Durable, synced | Repo-global, shared | A one-line decision or fact worth remembering |
| `cc-notes doc` | Durable, synced | Repo-global, shared | Long-form guidance written for the next agent, with a when-to-read trigger |
| `cc-notes log` | Durable, synced | Repo-global, shared | An append-only chronology with no verdict coming — each entry an immutable timestamped fact, never edited, optionally carrying attached evidence files |
| `cc-notes investigation` | Durable, synced | Repo-global, shared | A debugging arc: an immutable premise, an append-only evidence timeline, findings with dispositions, and a typed status that closes on a verdict |
| `cc-notes papercut` | Durable, synced | Repo-wide, shared — one journal for the whole repo | A one-paragraph friction complaint — a dead-end tool call, a broken link, a misleading doc — filed instead of silently pushed through |

## The decision

Ask, in order:

1. **Will this matter after the session ends?** No: native todo. Yes: cc-notes.
2. **Is it work to do, knowledge to remember, or friction you observed?** Work is a `cc-notes task` — and when the work executes an approach a human approved, record that approach first as a `cc-notes plan`, verbatim, and point each task at it with `--plan`. Knowledge — a fact, a guide, or a running record — is a note, a doc, or a log (next question). Friction is neither: something slowed you down, you are not fixing it, and it is not a fact worth keeping — file it as a `cc-notes papercut "<complaint>"`, one paragraph, fire and forget, and move on.
3. **A standing fact, living guidance, a growing chronology, or an arc heading for a verdict?** A single verified fact or decision is a `cc-notes note`. Multi-paragraph guidance written *for the next agent* — a handoff, a current-state brief, a *read this before you touch X* — is a `cc-notes doc`, carrying a free-text `--when` trigger that says when the next agent should read it. A chronology you keep adding to with no verdict coming — a rollout log, a migration diary — is a `cc-notes log`: each `log append` is an immutable timestamped entry, and the log never drifts because it never claims to be current truth. A chronology that *opens on a suspicion and closes on a verdict* — a bug hunt, a CI-failure triage, an incident — is a `cc-notes investigation`: the same append-only timeline, plus an immutable premise, findings with evidence-backed dispositions, and a status that records how the arc ended. Machine-generated evidence from a run — logs, panic dumps, repro archives — rides log entries and investigation entries alike as `--attach` files; only a human-facing, publishable report belongs in the repo tree.
4. **If it is work, who picks it up?** Anyone — drop it in the shared backlog with `cc-notes task add --backlog`. Only this line of work — file it on your current branch with a plain `cc-notes task add`.

Native todos and cc-notes tasks are not exclusive. Decompose a durable task into in-session native todos while you execute it: the cc-notes task is the durable unit of work, the native todos are your private scratchpad for finishing it.

## Worked examples

**Implementing a function across three files, this session.** Native todos. The breakdown — edit the model, wire the CLI, add a test — is scaffolding for *how* you do the current task right now. None of it should outlive the session, and no other agent needs to see it.

**A bug you found but will not fix today.** `cc-notes task --backlog`. It must survive the session, and another agent (or you, next week) should find it in the shared queue and pick it up — so it belongs in the backlog, not pinned to whatever branch you happen to be on.

```console
$ cc-notes task add "Login retries ignore the backoff ceiling" --type bug --priority 1 --label auth --backlog --criterion "login retries honor the backoff ceiling"
3f9a1c2	open	P1	-	Login retries ignore the backoff ceiling
```

**Why the API client retries the way it does.** `cc-notes note`. It is a decision, not a unit of work — a fact about the codebase future readers need. Anchor it to the file with `--path` so the note is born verified against current content and drift is computed for you later.

```console
$ cc-notes note add "Retry backoff caps at 30s" --path internal/api/client.go --label design --body "The server drops connections past 30s, so exponential backoff is clamped. Do not raise the ceiling without checking the gateway timeout."
b71e0d4	2026-06-16	design	Retry backoff caps at 30s
```

**Handing off a half-finished migration.** `cc-notes doc`. It is durable knowledge, not a unit of work, but it is paragraphs of guidance written *for whoever resumes the cutover* — too long for a note's one line. Store it as a doc with a `--when` trigger so the next agent surfaces it exactly when they pick the work back up, and anchor it to the directory so drift is computed against the real code. The body is long, so check out a prefilled buffer, write the guidance into it, and apply:

```console
$ p=$(cc-notes doc add "Auth migration handoff" --checkout \
    --when "resuming the auth cutover" --dir internal/api --label handoff)
$ # write the guidance into "$p" below the frontmatter with your file tools
$ cc-notes doc add --apply "$p"
5c7d279	2026-06-23	handoff	Auth migration handoff	resuming the auth cutover
```

The anti-pattern is inverting that shape: the handoff prose crammed into the title with an empty
body, or a body that says "full detail in `/tmp/.../handoff.md`". The title is a handle — the CLI
caps it at 256 bytes and rejects a body-less doc — and `/tmp` and session scratchpads are purged
before the next agent ever reads the doc. Carry the content in the record: the `--checkout`/`--apply`
buffer above for a long body, `--body -` for a short one, and `--attach <file>` for artifacts.

**An approved plan about to fan out into tasks.** `cc-notes plan`, then tasks pointing at it. The plan text a human signed off on is neither a fact (note) nor guidance kept fresh (doc) — it is the approved approach, and the record must hold it word for word while typed status tracks what became of it. Record it at approval, link the work, and close it on what actually happened:

```console
$ cc-notes plan add "Fix large-repo read performance" --body-file plan.md --approved --path internal/gitobj
8d2ed23	approved	Fix large-repo read performance
$ cc-notes task add "Memoize ancestor checks" --plan 8d2ed23 --criterion "status under 2.5s" --backlog
9a31718	open	P2	-	Memoize ancestor checks
$ cc-notes plan start 8d2ed23
8d2ed23	executing	Fix large-repo read performance
$ cc-notes plan done 8d2ed23 --outcome "status 19.8s -> 2.1s on a large repo"
8d2ed23	done	Fix large-repo read performance
```

`plan show` then reads the whole arc back — the approved text, the tasks that executed it, and the outcome. A revision re-approved before work starts is edited into that same plan; a genuine replan once execution has started is its own plan, linked with `plan supersede`. A repeatable procedure you will run again is a runbook, not a plan.

**Recording a production incident as it unfolds.** `cc-notes investigation`. The value is the chronology *and* the verdict: timestamped entries appended as the incident develops, candidate causes ruled in or out with evidence, and a status that records how it ended. A note would flatten the sequence into one line; a log would keep the timeline but never say whether the cause was found. Open it on the incident statement, anchor it to the affected code, append as you learn, and close it through the transition verbs.

```console
$ cc-notes investigation open "Checkout 500s spike 2026-06-23" "Error rate hit 12% at 16:02, right after the pricing deploy — suspect the deploy." --dir internal/checkout --label incident
9f2c0e1	open	Checkout 500s spike 2026-06-23
$ cc-notes investigation append 9f2c0e1 "16:31 — rolled back the deploy; error rate back to baseline"
9f2c0e1	open	Checkout 500s spike 2026-06-23
$ cc-notes investigation root-cause 9f2c0e1 "Pricing deploy dropped the fallback for a null discount tier."
9f2c0e1	root_caused	Checkout 500s spike 2026-06-23
$ cc-notes investigation fix 9f2c0e1 --commit 8d1f4a2
9f2c0e1	fixed	Checkout 500s spike 2026-06-23
$ cc-notes investigation confirm 9f2c0e1 "48h at baseline error rate since the fix deployed."
9f2c0e1	confirmed	Checkout 500s spike 2026-06-23
```

Each entry carries the author and timestamp of the commit that wrote it, the premise stays exactly as written even when the first theory is wrong, and the status column — not the title — says how it ended. A chronology with no verdict coming (a rollout log, a migration diary) stays a `cc-notes log`.

**A dead-end you hit mid-task and worked around.** `cc-notes papercut`. A misleading doc sent you down the wrong path for ten minutes, but you found the real answer and moved on. Nobody is committing to fix it (no task), and a note would saddle a passing observation with a verification lifecycle it never earns. One command files the friction into the repo-wide journal and you carry on:

```console
$ cc-notes papercut "README points at scripts/setup.sh, which was replaced by task bootstrap two releases ago"
7c31b2e	2026-06-23	papercut	papercuts
```

If the same friction bites again and deserves a fix, promote it: file a `cc-notes task --backlog` and cite the papercut.

**Decomposing that bug fix once you pick it up.** Both. The bug is a durable task in the backlog. `task start` atomically claims it (deterministic first-wins), moves it onto your current branch, and opens a lease:

```console
$ cc-notes task start 3f9a1c2
3f9a1c2	in_progress	P1	ada <ada@example.com>	Login retries ignore the backoff ceiling
```

Track the in-session steps (reproduce, patch, test) privately in your session. When the fix lands, `cc-notes task done 3f9a1c2` closes the durable record and anchors your HEAD commit onto it; the transient steps vanish with the session.

**A multi-agent feature with dependencies.** `cc-notes task --backlog`, with `dep` for ordering. The tasks are durable and shared, so several agents draw ready work from one backlog; the dependency keeps the schema migration ahead of the code that reads it.

```console
$ cc-notes task add "Migrate sessions table" --label db --backlog --no-validation-criteria
9c4e2a1	open	P2	-	Migrate sessions table
$ cc-notes task add "Read sessions from the new schema" --label api --backlog --no-validation-criteria
e0b8f73	open	P2	-	Read sessions from the new schema
$ cc-notes task dep e0b8f73 9c4e2a1
e0b8f73	open	P2	-	Read sessions from the new schema
```

`cc-notes task ready --backlog` now surfaces the migration but hides the dependent task until the migration closes. The agent that grabs ready work with `task start 9c4e2a1` takes the migration onto its branch; the reader stays parked in the backlog until the blocker is done. No agent can start the reader early.

## Anti-patterns

- **Native todos for cross-session work.** The session ends and the work is lost. If it must survive, it is a `cc-notes task`.
- **A cc-notes note for an action item.** Notes are facts, not a queue — they have no claim, lease, status, or ready-list. Track work as a `cc-notes task`.
- **A cc-notes task for in-session steps.** A durable, synced task for "edit this file next" clutters the shared view with one agent's transient scaffolding. Keep those in native todos.
- **Shared work filed on your branch instead of the backlog.** A plain `task add` lands the task on your current branch, where it stays out of other agents' default view until you re-home it (`task edit --branch`) or merge. If anyone could pick it up, use `--backlog` so it is visible to every agent from the start.
- **A cc-notes note no one can place.** An unanchored note about a specific file rots silently. Anchor decisions to a `--path` or `--commit` so the note is born verified and drift is computed against the real code.
- **A note wholesale-edited into a verdict.** Recording "suspected X" as a note and later rewriting the body to "RESOLVED: actually Y" destroys the arc — the wrong first theory, the evidence, and the reversal all vanish from the live record. That arc is a `cc-notes investigation`: the premise is immutable, evidence appends, and the verdict lands in the status through `root-cause`/`fix`/`confirm` — never in a rewritten body or a shouting title.
- **Run evidence committed to the repo tree.** Copying VM or CI run output — scenario logs, panic dumps, repro archives — under `docs/` or an `assets/` directory bakes megabytes of one-shot evidence into git history that every clone downloads forever. The chronology is a `cc-notes log`; each run's files ride `log append --attach`, stored in git-lfs and carried by `cc-notes sync`. Repo files are for the human-facing report, not the evidence behind it.
- **An approved plan left in the transcript.** The plan a human signed off on lives only in the session (or a `/tmp` file the next agent never sees), the tasks carry no pointer back, and nobody can later tell whether the approach was executed or abandoned. Record it as a `cc-notes plan` at approval — verbatim, `--approved` — and point the implementing tasks at it.
- **A loose `HANDOFF.md` for the next agent.** Nothing surfaces a loose markdown file — the next agent never opens it, it drifts unchecked, and it clutters the human-facing tree. Store the same guidance as a `cc-notes doc` with a `--when` trigger: born verified, drift-checked, and floated into the next agent's context the moment the trigger matches.
