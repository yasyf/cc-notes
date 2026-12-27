# cc-notes CLI reference

The command surface, grouped by noun: package, service, storage, repo, task, sprint, project, runbook, investigation, plan,
note, answer, doc, log, papercut, kg. Every command takes `-h`/`--help`. Commands outside the `service` group also accept
a global `--repo PATH` (`-R`) that selects the context checkout from any cwd — pass any path
inside it, while file-path arguments still resolve against the invocation cwd. Without the flag,
`$CCN_REPO` selects the checkout the same way; the flag wins when both are set. Cobra displays the
inherited repository flag in package and service help, but those machine operations reject it before doing work.
Every note, answer, doc, log, papercut, task, sprint, project,
runbook, investigation, plan, sync, and reconcile command takes `--json` for a machine-readable record; without it,
mutations echo a lean tab-separated line and listings print one lean line per entity.

`--json` speaks two shapes. A listing or a mutation acknowledgement returns a *summary* — the
identity, the lifecycle status, and a count wherever the entity carries an append-only history —
with `body` included for answers. Other bodies, entries, comments, criteria, steps, and runs live behind `show`:
`cc-notes <noun> show <id> --json`, or the kind-agnostic `cc-notes show <id> --json`. Sub-entity
listings are their own payload and return every member — `task criterion list`,
`runbook step list`, `runbook run list`, `investigation finding list`, and the uncapped history
readers `log entry list`, `investigation entry list`, and `task comment list`. Each per-kind JSON
block below gives the summary and the full record separately.

Each command block opens with a machine-readable `MCP:` line — the MCP tool that carries the
command, with the tool's property names in parentheses, or `MCP: —` plus the reason a command is
CLI-only. Where the cc-notes MCP server is live (the Claude Code plugin launches it), call the
tool instead of shelling out: a tool result is the command's `--json`, and the properties map
one-to-one onto the flags documented below.

Sprints and projects are an optional grouping layer over tasks — batch work into a time-boxed
sprint or a long-lived project without touching the canonical task and note flow. A task that
joins neither behaves exactly as a task does today. Runbooks are the layer's third noun: a
repeatable procedure of ordered steps whose every execution is a tracked run. A plan is the
record of one approved approach, held verbatim and executed once; the tasks that implement it
point back at it with `--plan`.

## Machine package and service

### `cc-notes package install`

MCP: — (CLI-only: one-time macOS machine administration)

Submit the exact signed helper delivered beside the current CLI to daemonkit. Daemonkit owns
candidate copying, attestation, canonical replacement at `~/Applications/CCNotesHelper.app`,
activation, and rollback of a failed generation. The native catalog is presented at
`~/CCNotes`.

```console
$ cc-notes package install
installed: CCNotesHelper package
```

### `cc-notes package uninstall`

MCP: — (CLI-only: macOS machine administration)

Durably deactivate the exact installed generation, withdraw the fixed app from its canonical
path, and remove it. This command takes no arguments and rejects `--repo`.

```console
$ cc-notes package uninstall
uninstalled: CCNotesHelper package
```

### `cc-notes service install`

MCP: — (CLI-only: one-time macOS machine administration)

Activate or exactly reconcile the current signed `~/Applications/CCNotesHelper.app` generation and its
global FuseKit service. This command never installs an app; run `package install` first. It takes no arguments and rejects the global `--repo`
flag because it does not open, initialize, or provision a repository or tenant. A repeat
run is an idempotent repair of the same release and service plan. Live invocation is
macOS-only and requires the FUSE-T provider.

```console
$ cc-notes service install
installed: CCNotesHelper service
```

### `cc-notes service uninstall`

MCP: — (CLI-only: macOS machine administration)

Durably deactivate the global FuseKit service through daemonkit's fenced deployment
controller. This takes no arguments, rejects `--repo`, retains the verified signed app,
and is idempotent when the service is already inactive or was never installed. A later
`service install` reactivates the retained generation.

```console
$ cc-notes service uninstall
uninstalled: CCNotesHelper service
```

## The model in one screen

- **Tasks are global.** A task lives at a flat `refs/cc-notes/tasks/<id>` — one ref per task,
  like a note. Its branch is a mutable last-write-wins attribute (the `Branch` field), not part
  of its identity.
- **Your branch's tasks** are the ones whose `Branch` equals your current `HEAD`. `task list`
  and `task ready` default to that scope.
- **The current branch resolves jj-aware.** An attached HEAD uses the branch it points at. A
  detached HEAD — the colocated-jj norm, parked at the working-copy parent — resolves to the
  nearest local branch on `trunk..HEAD` not yet merged into the trunk (the exported jj bookmark
  you advanced past), else the trunk itself (`origin/HEAD`, else a local `main`, else `master`;
  with no trunk, a sole branch pointing at HEAD still resolves). When even that fails,
  branch-scoped commands degrade instead of erroring — each command's entry says how — and an
  explicit empty `--branch=` / `--into=` is a usage error, rejected before any mutation.
- **The backlog** is the shared queue of work pinned to no branch (`Branch == ""`), visible to
  every agent on every branch. Create one with `task add --backlog`; pull from it with
  `task backlog`.
- **Moving a task to a branch** is an attribute write: `task edit <id> --branch <branch>`
  (or `--backlog`), or automatically when you `task start` it.
- **Ids are global.** Every id-addressed command (`show`, `claim`, `start`, `done`, `edit`,
  `comment`, `dep`, `renew`, …) resolves by id alone, with no branch qualifier. On
  `list`/`ready`, `--branch`, `--backlog`, and `--all-branches` filter what you read; on
  `add`/`edit` they set the task's placement.
- **Notes are repo-global** with optional commit, path, directory, and branch anchors pointing at
  the code they describe. A directory anchor covers a subtree and drifts on any change beneath it. A
  note records when it was last verified true; a superseded note points at its replacement and drops
  out of default listings.
- **Answers are repo-global.** An answer keeps a user's reply with its question under
  `refs/cc-notes/answers/<id>`. It has a note's fields, anchors, and freshness lifecycle. The
  title is the question, clamped to 256 bytes; the body keeps the full question on a `Question:`
  line when clamped, after the chosen reply on the first line.
- **Identity.** Writes are signed by `CC_NOTES_ACTOR` (`"Name <email>"`) when set, else by git
  `user.name`/`user.email`. The claim and lease primitives key on this actor.
- **Sprints and projects are repo-wide.** A task carries an independent sprint pointer and
  project pointer — both optional, both last-write-wins, both applied across the whole
  repository, not per branch. A sprint carries an optional project pointer. Membership is always
  an upward pointer; "tasks in a sprint", "sprints in a project", and "tasks in a project"
  (direct ∪ via-sprint, deduplicated) are derived reverse indexes, never stored. Sprint ids,
  project ids, and criterion ids resolve by id prefix like tasks — an ambiguous prefix exits 5,
  no match exits 3.
- **Runbooks are repo-wide.** A runbook is an ordered procedure — steps carrying an instruction,
  an optional command, and a position that lets `step add --after`/`step move` insert and reorder
  without renumbering — plus the record of its runs. A run stamps its runner and start time,
  records a per-step outcome (`done`, `failed`, or `skipped`; a step with no recorded outcome is
  pending), and closes `succeeded`, `failed`, or `abandoned`. Step and run ids are nonces that
  resolve by prefix like criterion ids. A runbook is `active` or `archived`; every mutating verb
  conflicts (exit 4) on an archived runbook until `activate` restores it.
- **Investigations are repo-global.** An investigation records one debugging arc: an immutable
  premise set at open, an append-only evidence timeline, findings with per-finding dispositions
  (`open`, `confirmed`, `cleared` — each disposition carries its evidence), and a typed status
  (`open → root_caused → fixed → confirmed`, with `exonerated` and `abandoned` terminals) that
  holds the verdict instead of the title. It anchors like a note but never drifts — a chronicle
  has no freshness lifecycle. Finding ids are nonces that resolve by prefix like criterion ids.
- **Plans are repo-global.** A plan holds one approved approach verbatim in its markdown body —
  context, approach, pitfalls, verification — with a typed status (`draft → approved → executing
  → done | abandoned`, plus a reopen from either terminal back to `executing`) instead of a
  freshness lifecycle: a plan goes out of date through its status machine, so it anchors like a
  note but carries no witness and never drifts. Membership is the task's upward `--plan` pointer,
  which `plan show` inverts into the task roll-up; a draft re-approved under the same title
  before work starts is edited into that same plan, and `plan supersede` links the replacement
  only for a genuine replan once execution has started — an edge, never a status.

This reference describes cc-notes v0.22.0 and later — one flag vocabulary across every noun:
`--body` for the long text, `--label` for labels. An unknown or renamed flag exits 2 with a hint
naming the replacement (`unknown flag: --desc (did you mean --body?)`), as does a removed command
(`task move` points to `task edit --branch`). Output speaks the storage schema: `--body` on a task,
sprint, or project writes the `description` field, and `--label` on a note, answer, doc, or log writes
the `tags` field — in `--json` and in `show` headers alike.

## Output formats

| Entity | Lean line, fields tab-separated |
|--------|------------------------|
| Task | `<short7-id>` `<status>` `P<priority>` `<assignee\|->` `<title>` |
| Sprint | `<short7-id>` `<status>` `<title>` |
| Project | `<short7-id>` `<status>` `<title>` |
| Runbook | `<short7-id>` `<status>` `<title>` |
| Investigation | `<short7-id>` `<status>` `<title>` |
| Plan | `<short7-id>` `<status>` `<title>` |
| Note | `<short7-id>` `<YYYY-MM-DD updated, UTC>` `<labels csv\|->` `<title>` |
| Answer | `<short7-id>` `<YYYY-MM-DD updated, UTC>` `<labels csv\|->` `<title>` |
| Doc | `<short7-id>` `<YYYY-MM-DD updated, UTC>` `<labels csv\|->` `<title>` `<when trigger\|->` |
| Log | `<short7-id>` `<YYYY-MM-DD updated, UTC>` `<labels csv\|->` `<title>` |

Short ids are the first 7 hex chars; `-` stands in for an empty field. A criterion's short id is
the first 7 hex chars of its 32-hex nonce; `task criterion list` and the validation logs print
`<short7-crit-id>` `<status>` `<text>`. Runbook step and run ids are nonces with the same short
form: `runbook step list` prints `<short7-step-id>` `<n>` `<text>` `<command|->` (n is the
1-based position), and `runbook run list` prints `<short7-run-id>` `<status>` `<runner>`
`<YYYY-MM-DD started>` `<done+skipped>/<total>` (steps progressed over the step count). `task stale` appends a trailing idle marker to the task
line; `note review`, `answer review`, and `doc review` append a verdict to the entity's line. `cc-notes papercut` echoes
the Log line of the journal it appended to — a papercut is a log entry, not its own entity.

JSON output uses full 40-hex ids, RFC3339 UTC timestamps, and sorted set slices. A field at its
zero value is absent, and absence means the zero value: no `drift` key is a fresh entity, no `tags`
key is no labels, no `priority` key is priority 0, no `entry_count` key is an empty log. Each shape
below marks the few fields that survive their zero value and are always present. `papercut list` is
the one holdout — its `model` stays an explicit `null` when no model was recorded.

A write acknowledgement is the entity's summary plus at most two per-write facts, each subject to
the same omission: `"reused": true` when the create's duplicate guard returned an existing entity
instead of writing a twin, and `"branch_set": false` when `task start` won its claim from a
detached HEAD without setting a branch. An ordinary ack carries neither.

A `show` returns the entity whole, with one bound: five append-only collections cap at their 20
most recent members, and the count of older ones elided rides beside them as `entries_omitted`,
`findings_omitted`, `comments_omitted`, or `runs_omitted`. The cap applies to a log's `entries`, an
investigation's `findings` and `entries`, a task's `comments`, and a runbook's `runs` — sprint,
project, runbook, and plan comments come back whole — and each omitted count is itself absent when
nothing was elided. Past the cap, `log entry list`, `investigation entry list`, and `task comment
list` return the complete timeline or thread, `investigation finding list` every finding, and
`runbook run list` every run (then `runbook run show` for one run's steps).

## Repo commands

### `cc-notes storage bind`

MCP: — (CLI-only: binds a checkout to shared records storage, an operator step)

Bind the current checkout, or the checkout selected by `--repo` (`-R`), to another local
repository's cc-notes records. Takes no positional arguments.

| Flag | Default | Meaning |
|------|---------|---------|
| `--source <path>` | required | Directory inside the repository whose records this checkout shares; a subdirectory or linked worktree is accepted |

The binding is one `cc-notes.storage` value in the checkout's own git config, at
`<context-common-dir>/config`. Linked worktrees sharing that common directory share the
binding. Its JSON fields are `version`, `commonDir`, `device`, and `inode`. Version `1` records
the backend's canonical absolute common directory and its file system device/inode identity.
Only the inode is checked: macOS renumbers volume devices across reboots, and rerunning
`storage bind` with the same source republishes a binding whose device went stale.
Reads use that exact config file, without includes, global config, or environment overrides.

If the source is already bound, the command validates its backend and stores that direct
binding. The backend must not itself be bound. Binding writes nothing into the source:
it does not fetch, copy records, install hooks or refspecs, or start services.

An identical parsed binding succeeds without rewriting config, after validating the
backend. Whitespace in the stored JSON does not affect equality. A different binding,
including a different identity at the same path, is refused; there is no force flag or
`storage unbind` command. A new binding is also refused if the checkout holds any
`refs/cc-notes/` refs. If records appear during publication, the binding stays published
and the command fails, naming every context ref the binding hides.

The command prints `bound <context-common-dir> to records at <backend-common-dir>` after
publication, or `already bound <context-common-dir> to records at <backend-common-dir>`
for an identical binding.

| Exit code | Meaning |
|-----------|---------|
| 0 | Bound successfully, or already bound to the same validated backend |
| 1 | Binding refused, or repository, config, or file system operation failed |
| 2 | Usage error, including missing `--source`, positional arguments, or `--source <path>: not a directory` |

Binding errors name the config and, when available, the source:
`storage binding cc-notes.storage in <config> (source <source>): <reason>`.
The CLI prefixes binding errors with `error:` and omits `(source <source>)` when the source
cannot be resolved. Each refusal includes one of these reasons and its details:

| Reason | Condition |
|--------|-----------|
| `malformed storage binding` | Invalid JSON, unknown fields, trailing data, a version other than 1, a non-absolute or unclean `commonDir`, zero inode, or multiple values; config read failures and a non-regular context config also fail with this reason |
| `context bound to a different backend: bound to <existing>, asked to bind <requested>` | An existing binding differs from the requested binding |
| `context already holds cc-notes records: <ref>` | A new binding would hide an existing checkout record |
| `context already holds cc-notes records: binding to <backend> was published and stays; it hides <refs>` | Records appeared during publication; the binding stays, and `<refs>` lists every hidden context ref, separated by commas |
| `storage binding cycle: <backend> is the context repository` | The resolved backend is the checkout's own repository |
| `storage backend unavailable` | The backend is missing, unreadable, not a git common directory, or uses an unsupported repository layout; the message includes the specific failure |
| `storage backend identity changed: bound inode <n>, found inode <n>` | A source's recorded backend identity no longer matches the directory |
| `storage backend redirects to another repository: <backend> is bound to <target>` | The resolved backend has another binding |
| `storage backend redirects to another repository: <backend> carries a cc-notes.storage value that does not parse: <detail>` | The resolved backend has a malformed binding |
| `storage backend redirects to another repository: <backend> is a linked worktree's git directory, not a git common directory` | The backend carries a `commondir` file; bind and open refuse it |
| `storage backend redirects to another repository: <backend> now carries a commondir file` | The backend gained a `commondir` file after the store opened; later records operations report this error |
| `storage backend redirects to another repository: <path> is a symlink` | The backend's `objects`, `refs`, or `HEAD` entry is a symlink |

A config lock refusal is reported as `<config>.lock exists: another process is writing the
context config; retry once it finishes`. An existing lock causes an immediate error and remains
untouched.

Later records operations report invalid bindings as errors instead of returning an empty corpus.
A client opened before a binding was added, removed, or changed reports
`storage binding changed since open`, with a `reopen the store` instruction.
If a records writer publishes refs after its binding changed, it fails with
`published <refs>: <binding-error>`, naming every ref it wrote as a comma-separated list.
The binding error includes `storage binding changed since open: now bound to <backend>; reopen
the store`, or `storage binding changed since open: binding removed; reopen the store`.

Do not use a bound checkout as a remote for other clones to push cc-notes refs into.
The binding hides records pushed into the context's `refs/cc-notes/` namespace.

In a bound checkout, the policy that keeps local entities off sync reads
`cc-notes.localLabel`, `cc-notes.localAttachBytes`, and `cc-notes.localAttachGlob` from the
records repository's config.

For a checkout at `/work/thin` and a source repository at `/work/full`:

```console
$ cc-notes -R /work/thin storage bind --source /work/full
```

### `cc-notes init`

MCP: — (CLI-only: one-time repo adoption, a human-operator step)

Set up cc-notes in a repository — run once per repo. Installs the cc-notes fetch and push
refspecs, then does everything the repo is ready for. After init, plain `git push`
publishes the cc-notes refs alongside your branches; a plain `git fetch`/`git pull` stages
incoming refs in a tracking namespace (`refs/cc-notes-sync/<remote>/*`), and `cc-notes sync`
folds them into the canonical refs — the capt-hook pack and the reconcile CI workflow run
sync for you.

On macOS, init provisions the repository tenant through the already-installed signed
service. It never installs or upgrades the service; run `cc-notes package install` first
when the helper is absent.

init also records the repository in the per-user root, at
`~/.cc-notes/repos/<key>/repo.json`, holding the git common directory plus the worktrees
pointing at it, so a process with only a working directory can tell which repository it is in.
The key derives from the resolved common directory, so linked worktrees share one entry.
Nothing reads this registry yet and nothing prunes it, so an entry outlives the clone it
names.

When a `.claude/` directory exists, init registers the cc-notes plugin in
`.claude/settings.json`, enables the captain-hook plugin (via `uvx capt-hook skills install`,
the dispatcher that runs every pack's hooks), and enables the cc-notes capt-hook pack (via
`capt-hook pack add`). When a `.cursor/` directory exists, init registers the `cc-notes` MCP
server in `.cursor/mcp.json`. When a `.github/` directory exists, it installs the reconcile CI
workflow. Under `--harness auto` (the default), init never creates `.claude/` or `.cursor/` —
it wires each harness only when the repo already uses it; pass `--harness claude`,
`--harness cursor`, or `--harness both` to configure explicitly.

Under jj, `jj git push`/`jj git fetch` bridge only `refs/heads/*` and leave the
`refs/cc-notes/*` refs behind; the capt-hook pack syncs after each of those commands and
sweeps anything unpushed at session end. Outside a hook-managed session, run `cc-notes sync`
(it drives the git binary directly, carrying the refs both ways regardless of front-end).

| Flag | Default | Meaning |
|------|---------|---------|
| `--remote <name>` | `origin` | Remote to wire |
| `--harness <mode>` | `auto` | Which harness to wire: `auto`, `claude`, `cursor`, or `both` |
| `--ci` | auto | Force-install the reconcile workflow even without a `.github/` directory (installed by default when `.github/` exists); mutually exclusive with `--no-ci` |
| `--no-ci` | off | Skip the reconcile workflow even when a `.github/` directory exists |
| `--hook` | off | Also install a git post-merge hook running `cc-notes reconcile` (git-only; skipped by jj, rebase, and server-side squash) |

```console
$ cc-notes init
initialized: refs/cc-notes/* refspecs installed for origin
registered: cc-notes plugin in .claude/settings.json
```

### `cc-notes sync`

MCP: sync (remote, full)

Converge `refs/cc-notes/*` with a remote and push. Fetches, union-merges divergent event logs
(never clobbers), and pushes, looping until stable. The lean report prints only nonzero verbs
followed by the round count.

Before it fetches, an unscoped sync re-points every record ref a plain Git command deleted or
rewound, such as a `git fetch --prune` with a forced `+refs/cc-notes/*:refs/cc-notes/*`
refspec, at cc-notes' own copy, and reports it as `restored (deleted or rewound outside
cc-notes): N`. Every write does the same for the records it touches.

Sync also carries each long ledger's checkpoint, `refs/cc-notes-checkpoints/ledgers/<id>`: the
ledger's folded state at a recent commit, so a fold reads only the commits above it instead of
the whole chain. A fold from the root writes one every 2,000 lamports, and sync pushes it. A
fold that cannot prove a checkpoint covers the start of its history folds from the root.
Releases without checkpoints never fetch or push the namespace, and fold from the root.

| Flag | Default | Meaning |
|------|---------|---------|
| `--remote <name>` | every cc-notes-wired remote, else `origin` | Remote to sync with |
| `--full` | off | Force a whole-namespace reconcile scan instead of the changed-refs-only pass |
| `--json` | off | Emit JSON |

```console
$ cc-notes sync
pushed: 2
rounds: 1
```

JSON shape: `{"created":int,"fast_forwarded":int,"merged":int,"pushed":int,"uploaded":int,"withheld":int,"held":int,"deferred":int,"restored":int,"rounds":int}`, plus `defaulted` when a local default kept a record off every remote.

### `cc-notes status` (alias `cc-notes board`)

MCP: status

A sectioned, read-only view to orient before picking up work:

1. the shared backlog (`Branch == ""`), each row flagged `ready` or `blocked` — `ready` means
   claimable right now: open, unheld, and every blocker done or cancelled,
2. your current branch's open and in-progress tasks,
3. every in-progress task across all branches, grouped by assignee, each flagged `fresh` or
   `STALE` by its lease,
4. every runbook run still in flight, with the same lease-style flag measured from its last
   recorded step,
5. the note, answer, doc, log, papercut, investigation, and plan counts, including how many notes,
   answers, and docs need review, how many investigation findings are still undecided, and how many plans are in
   flight (draft, approved, or executing).

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |
| `--tasks` | off | Report only sections 1–3, skipping the other folds and the review behind the counts; the JSON keeps `branch`, `backlog`, `your_branch`, `in_progress`, and a `skipped_ops` over tasks alone |

```console
$ cc-notes status
backlog
  08118da	open	P1	-	build the widget	ready
  b932fd9	open	P2	-	test the widget	blocked
your branch (feature/auth)
  d82c087	in_progress	P1	ada <ada@example.com>	Add retry backoff to the API client
in progress across branches
  ada <ada@example.com>	d82c087	fresh
  ben <ben@example.com>	7c1e3f0	STALE
runs in flight
  4f2a91c	a3d1	Deploy the gateway	ada <ada@example.com>	fresh
notes: 14 total, 3 need review
answers: 8 total, 0 need review
docs: 6 total, 0 need review
logs: 2 total
papercuts: 5 total
investigations: 2 open, 1 awaiting confirmation, 3 open findings
plans: 1 in flight
```

A `blocked` row carries its `blocked_by` ids in `--json`, so the reason is one field away. Steal
an expired lease with `task claim <id> --steal`; the run rows are the runbook's, addressed as
`runbook run show <runbook> <run>`.

JSON shape:
`{"branch":string,"backlog":[<task summary>+"ready":bool,…],"your_branch":[<task summary>,…],"in_progress":[{"assignee":string,"tasks":[<task summary>+"stale":bool,…]}],"runs":[{"runbook":id,"title":string,"run":string,"runner":string,"started_at":rfc3339,"stale":bool}],"notes":{"total":int,"needs_review":int},"answers":{"total":int,"needs_review":int},"docs":{"total":int,"needs_review":int},"logs":{"total":int},"papercuts":{"total":int},"investigations":{"open":int,"awaiting_confirm":int,"open_findings":int},"plans":{"in_flight":int}}`.
`papercuts` counts complaint entries, not journals, and the journal counts under `logs` too.
Every task is a summary; `task show` reads one back in full.

### `cc-notes reconcile`

MCP: reconcile (into, from, force, dry_run)

Carry merged branches' open and in-progress tasks onto a target branch by setting their
`Branch` to the target. After a git or jj merge, a branch's still-open tasks keep their old
`Branch` and stay off the target until reconcile re-homes them. Run it after merging.

Reconcile auto-discovers branches fully merged into the target — a branch whose tip is an
ancestor of the target tip. `--from` narrows to named branches for a deterministic CI run;
`--force` (only with `--from`) skips the ancestry test so squash-merged or already-deleted
branches still carry over. It is idempotent — safe to re-run and to run in CI — and works under
both git and jj; jj never fires git hooks, which is why this is an explicit command.

`--into` defaults to the current branch, resolved jj-aware even on a detached HEAD (the nearest
unmerged bookmark, else the trunk). Reconcile needs a real target, so it errors — pass `--into` —
only when nothing resolves; an explicit empty `--into=` is a usage error, rejected before any
write.

| Flag | Default | Meaning |
|------|---------|---------|
| `--into <branch>` | current branch, resolved jj-aware | Target branch to carry tasks onto |
| `--from <branch>` | (auto-discover) | Restrict to named source branches; repeatable. Deterministic — use in CI |
| `--force` | off | Skip the ancestry test; only valid with `--from`. For squash-merges and deleted branches |
| `--dry-run` | off | Report what would change without writing. The preview reads canonical state only — data staged by a plain fetch is folded only by a real run |
| `--json` | off | Emit JSON |

```console
$ cc-notes reconcile --into main
scanned: 1
merged: 1
carried: 2
into: main
feature/x:
08118da	open	P1	-	build the widget
b932fd9	open	P2	-	test the widget
```

JSON shape:
`{"into":string,"scanned":int,"merged":int,"carried":int,"branches":[{"branch":string,"merged":bool,"reason":string,"tasks":[full-id,…]}]}`.
`reason` is empty when the branch's tasks were carried over and names the skip cause otherwise.

### `cc-notes relevant PATH`

MCP: relevant (path, branch, base, limit, attached, worktree)

Surface the notes most relevant to a file an agent is about to edit, ranked by a summed score with
the matched reasons attached. It reads the live note set, scores every note against `PATH`, the
current branch, and `HEAD`, drops zero-score notes, and orders by score descending, then `updated`
descending, then id ascending. The lean line is the note line followed by a tab, the matched
reasons as a comma-separated list, and — when the note has a verdict — a final tab and the drift
verdict.

Answers, docs, logs, runbooks, investigations, and plans rank in the same pass: `relevant` scores each
against `PATH` by the same path, directory, and branch anchor signals as a note and floats the
matches inline. An answer line carries the note's fields and a drift verdict when present.

A doc line
carries its free-text `when` trigger as the final lean field, then a bracketed drift verdict (e.g.
`[drifted]`) when the doc is not fresh, and a trailing `doc show <short-id>` hint in place of the
long body. A log, runbook, investigation, or plan line carries no `when` and no drift verdict —
none of them ever drifts — and ends with that kind's `show <short-id>` hint in place of its
content.

The `--json` form tags each entry with a `kind` discriminator (`note`, `answer`, `doc`, `log`, `runbook`,
`investigation`, or `plan`) and nests that kind's *summary* under the matching key, beside the
`score` and the `reasons`. Answer summaries include `body`, keeping the question and reply
together. Other bodies require that kind's `show`.

| Signal | Reason | Fires when |
|--------|--------|------------|
| path | `path` | A path anchor equals `PATH` |
| dir | `dir` | A directory anchor covers `PATH` (the deepest covering anchor only, so overlapping dir anchors do not stack) |
| branch | `branch` | A branch anchor names the weighed branch |
| merged commit | `merged-commit` | A commit anchor is an ancestor of `HEAD` — its work has merged into the current history |
| merged branch | `merged-branch` | A branch anchor names another branch whose tip has merged into `HEAD` |
| sibling | `sibling` | A path anchor names a different file in `PATH`'s directory |
| cross-author | `cross-author` | A note already matched near `PATH` is anchored to a file a teammate edited in `base..HEAD` but you have not; it never creates a match on its own |

Reasons render in that fixed priority order. The cross-author boost only fires on a note already
matched via a path, dir, or sibling anchor, so it sharpens an existing match and never opens a new
one.

| Flag | Default | Meaning |
|------|---------|---------|
| `--branch <branch>` | current branch, resolved jj-aware | Branch to weigh against; a detached HEAD with no resolvable branch skips branch signals |
| `--base <ref>` | remote default branch, else `main` | Merge-base reference for the cross-author range |
| `--limit <N>` | `10` | Maximum results; 0 = all |
| `--attached` | off | Keep only notes anchored to `PATH` or a parent directory (a `path` or `dir` reason) |
| `--worktree` | off | Drift-check path anchors against the on-disk working-tree blob, surfacing uncommitted edits |
| `--json` | off | Emit JSON |

```console
$ cc-notes relevant services/auth/login.go
ebba9fb	2026-06-12	design	Auth tokens expire after 15 minutes	path,branch	DRIFTED
```

JSON shape:
`[{"kind":string,"note":{<note summary>},"answer":{<answer summary>},"doc":{<doc summary>},"log":{<log summary>},"runbook":{<runbook summary>},"investigation":{<investigation summary>},"plan":{<plan summary>},"score":int,"reasons":[string,…]}]`.
`kind` is `note`, `answer`, `doc`, `log`, `runbook`, `investigation`, or `plan` and selects which entity key
is present (the others are omitted). The value is that kind's summary, with a computed `drift`
verdict for a note, answer, or doc. Answers also carry `body`; docs carry their `when` trigger.
Logs, runbooks, investigations, and plans carry no drift verdict or `when` trigger.

`score` is the summed signal weight; `reasons` are the
matched reason labels in fixed priority order. Read a match back in full with its kind's `show`.

### `cc-notes blame <sha>`

MCP: blame (sha)

List the task(s) a commit implemented, resolved from the commit's `cc-task:` trailer and from
task commit-anchors. This is the reverse of the commit list `task show` prints.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes blame 4f1c2ab
d82c087	done	P1	ada <ada@example.com>	Add retry backoff to the API client
```

JSON shape:
`[{"kind":string,"task":{<task summary>},"investigation":{<investigation summary>}}]`.
`kind` is `task` or `investigation` and selects which key is present; the other is omitted.

### `cc-notes show <id>`

MCP: show (id)

Show any entity by id — note, answer, doc, log, task, sprint, project, runbook, investigation, or plan.
The id resolves across every kind, and the output is exactly what the entity's noun-scoped `show`
prints. The id-addressed read verbs are kind-agnostic: `show`, `history`, and `compact` take any
entity id with no noun (`blame` does the same for a commit sha).

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes history <id>`

MCP: history (id, reverse, limit, full)

Show an entity's edit trail: one entry per commit in the chain, with the fields that commit
changed. The id resolves across every kind. Each entry computes its delta by folding the chain
up to that point, so you see `status: open → in_progress`, not a raw op dump. Commits whose only
effect was on bookkeeping (a lease heartbeat) or that were idempotent are skipped; a checkpoint
shows as a `compacted` marker. Entries run newest-first by default.

Under `--json`, every change value clips at 300 characters — `from` and `to`, plus each `added` or
`removed` element on its own — carrying the clip in-band as `…(300 of 1237 chars; --full)`. A
revised body, a long comment, and a bulky log entry are summarized instead of echoed once per
revision. `--full` emits the exact historical values. They live nowhere else, since `show` reports
only the current state.

| Flag | Default | Meaning |
|------|---------|---------|
| `--reverse` | off | Oldest first (chronological) |
| `--limit N` | 0 (all) | Show at most the N most recent entries |
| `--full` | off | Emit untruncated change values in `--json` |
| `--json` | off | Emit JSON |

```console
$ cc-notes history 0914cfb
478fb4e  ada <ada@example.com>  2026-06-24T01:47:53Z
    closed_at: 2026-06-24T01:47:53Z
    status: in_progress → done
1c33968  ada <ada@example.com>  2026-06-24T01:47:53Z
    assignee: ada <ada@example.com>
    status: open → in_progress
0914cfb  ada <ada@example.com>  2026-06-24T01:47:53Z  created task
    status: open
    title: ship the thing
```

### `cc-notes search QUERY`

MCP: search (query, labels, limit, path, commit, dir, branch)

One ranked search fanned out across every note, answer, doc, log, task, runbook, investigation, and plan,
merged kind-tagged — the kind-agnostic sibling of the per-noun `search` commands, which remain for
a
single-kind search with that kind's full filter set (e.g. `--author`). Each lean line is the
entity's own lean line prefixed with a kind tag column.

Each kind matches on its title, its labels, and its own body text. Notes, answers, and docs
search their bodies; docs also search their `when` triggers. Tasks search their descriptions,
logs their entries, and runbooks their descriptions and steps. Investigations search their
premises, bodies, root causes, entries, and findings; plans search their recorded text and
outcomes. The query's words count apart: a record holding any of them is found, and one holding
more of them ranks first; among those, a title match outranks a label match, which outranks a
body match. Stop words and words under three letters count only when the query has no other.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--path <path>` | none | Require path anchor |
| `--commit <sha>` | none | Require commit anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--json` | off | Emit JSON |

```console
$ cc-notes search "deploy"
runbook	2b808c6	active	Deploy hotfix
task	d82c087	open	P1	-	Deploy the gateway behind a flag
```

JSON shape:
`[{"kind":string,"note":{<note summary>},"answer":{<answer summary>},"doc":{<doc summary>},"log":{<log summary>},"task":{<task summary>},"runbook":{<runbook summary>},"investigation":{<investigation summary>},"plan":{<plan summary>}}]`.
`kind` selects which entity key is present per hit; the others are omitted. A hit is a summary, and
`search` computes no drift verdict, so no hit carries `drift`. Answer hits include `body`; read
any match back in full with its kind's `show`.

### `cc-notes attachment get ID NAME`

MCP: attachment_get (id, name, output)

Stream an attachment's bytes from the local git-lfs store to stdout, or write them to a file with
`-o PATH`. `ID` is the owning note, answer, doc, or log; `NAME` is the attachment's per-entity name, as
listed by `show`. Content this clone lacks downloads from the sync remote on read. Over MCP the
`output` path is required — binary never flows through the tool result.

| Flag | Default | Meaning |
|------|---------|---------|
| `--output <path>` / `-o` | stdout | Write to `PATH` instead of stdout |

### `cc-notes attachment path ID NAME`

MCP: attachment_path (id, name)

Print the attachment's absolute object path in the local store, for a zero-copy read with your
file tools. Takes no flags.

### `cc-notes local list`

MCP: local_list ()

List every entity this clone keeps to itself, with the reason: the `local` label, a label in
`cc-notes.localLabel` (default `lane-brief`, `raw-capture`), or an attachment over
`cc-notes.localAttachBytes` (default 10485760) or matching a `cc-notes.localAttachGlob` (default
`*.log`, `*.out`, `*.jsonl`). The `synced` label overrides every default; `local` overrides
`synced`. Sync withholds local entities and the attachment content only they reference, and every
write records a negative push refspec for each in `.git/cc-notes/local-push.config`, which
`.git/config` includes, so a plain `git push` withholds them too. Every add verb takes `--local` and
`--sync` (MCP `local`, `sync`), which add the `local` or `synced` label at creation. A write that a
default keeps local prints `cc-notes: kept local by default: <kind> <id>, <reason>; ...` on stderr
(over MCP, a notice block) once per entity, naming `cc-notes local unmark` as the way to publish
it. A default never
withholds an entity a remote already has, so attaching a file a default covers to a published
entity fails and names the remedies: attach it to a local entity, `cc-notes local mark` this one,
or label this one `synced`.

JSON shape: `[{"id":string,"kind":string,"title":string,"reason":string,"secluded":bool}]`.
`secluded` is false for an entity a default covers that no write or sync has guarded yet.

### `cc-notes local mark ID...`

MCP: local_mark (ids)

Add the `local` label to each entity, of any kind, and print `<id7> <kind> local: <reason>`.
Takes no flags.

### `cc-notes local unmark ID...`

MCP: local_unmark (ids)

Remove the `local` label from each entity and add `synced`, so the next sync publishes it even when
a default would keep it local. Prints `<id7> <kind> synced`. Takes no flags.

### `cc-notes compact <id>`

MCP: — (CLI-only: op-log checkpoint maintenance, an operator task)

Collapse any entity's op-log — note, answer, doc, log, task, sprint, project, runbook, investigation, or
plan — into a checkpoint so future folds are cheap; the id and the full folded state are preserved
and objects stay in the ODB.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes gc`

MCP: — (CLI-only: destructive object-store maintenance)

Local maintenance. By default it tidies local state: it erases fold-cache entries whose tip is no
longer any entity ref tip, trims the fold and relevance caches to their byte budgets, deletes cache
generations and object indexes nothing has written for a day, and removes the per-user state of
deleted clones. Every sync that moves a ref runs the same tidy. With `--prune-remote` it also
physically deletes tombstoned entity refs on the remote via `git push --delete`. Pruning is
best-effort and non-convergent — a stale clone can re-advertise a pruned ref — so it is opt-in and
never part of normal sync.

| Flag | Default | Meaning |
|------|---------|---------|
| `--prune-remote` | off | Physically delete tombstoned refs on the remote |
| `--json` | off | Emit JSON |

### `cc-notes viz`

MCP: — (CLI-only: launches a local visualization web server or emits a JSON snapshot)

Serve a live localhost web view of branch flow and note, answer, task, and doc lifecycles (`--port`, `--no-open`, `--poll`); it is a human-facing visualization, so tell the user about it or open it for them.

Use `cc-notes viz snapshot --json` (`--since`, `--max-lanes`, `--build-timeout`) in headless environments or Cursor Canvas apps to emit the branch lanes, lifecycle events, entity legend, dependency DAG (`dag.nodes` / `dag.edges`), and file/directory anchors (`anchors`) as a single JSON snapshot without starting a web server.

### `cc-notes mcp [--dir <path>]`

MCP: — (CLI-only: the MCP server's own launch command)

Run the stdio [Model Context Protocol](https://modelcontextprotocol.io) server that exposes the
agent-facing command surface across all ten entity kinds as MCP tools — one `noun_verb` tool per
command (`doc_add`, `answer_add`, `note_edit`, `task_claim`, `runbook_run_done`, …), with the kind-agnostic `show`, `history`, and
`search` standing in for per-kind wrappers. Every command block in this reference names its tool
on the `MCP:` line. Each tool drives the CLI in-process, so a call validates and behaves
exactly like the command; the result carries the command's `--json` as its primary content block,
with any stderr notices as a separate block. The Claude Code and Cursor plugins launch this for you (see the
README's MCP-server section); run it by hand only to drive cc-notes from another MCP client.

| Flag | Default | Meaning |
|------|---------|---------|
| `--dir <path>` | `--repo`, else `$CCN_REPO`, else `$CC_NOTES_PROJECT_DIR`, else `$CURSOR_PROJECT_DIR`, else `$PI_PROJECT_DIR`, else `$CLAUDE_PROJECT_DIR`, else cwd | Repository the server operates on |

Every tool also takes an optional `repo` property, the tool form of `--repo`. A server whose
directory is not inside a repository, as when Claude Code starts a session in `$HOME`, still
connects: a call that names its repository through `repo` runs against it, and a call that names
none returns the repository open error.

Two tools depart from their lean CLI shape: `attachment_get` requires an `output` file path and
writes the bytes there (never inline), and `task_validate` takes a `yes` boolean in place of the
interactive confirmation. Free text is passed directly — the literal `-` (the CLI's stdin form) is
rejected over MCP. Excluded from the tool surface are the operator-only commands — `init`, `mcp`
itself, `gc`/`compact`, `viz`, `version`, and the skills/hooks/workflows installers — and
the CLI-only `--checkout`/`--apply`/`--abort` file mode, since an agent passes a long body through
the `body` tool parameter instead.

### `cc-notes version`

MCP: — (CLI-only: prints the binary version)

Print the cc-notes version.

```console
$ cc-notes version
v0.5.0 (dd02f2d)
```

## Setup commands

Wire the Claude Code integration into a repository. Most repos get all of this from
`cc-notes init`; these are the granular pieces.

### `cc-notes skills install`

MCP: — (CLI-only: installs the plugin skill into the checkout)

Register the cc-notes plugin in `.claude/settings.json` — shallow-merge the cc-notes marketplace
(`yasyf/cc-notes`) and the `cc-notes@cc-notes` plugin into the committed settings, preserving
every other key. The `using-cc-notes` skill then loads from the plugin (tracking the repository)
on folder-trust instead of being copied into `.claude/skills/`. Pass `--global` to enable the
plugin in the user-global `~/.claude/settings.json` instead of the repo.

### `cc-notes hooks install`

MCP: — (CLI-only: installs Claude Code hooks into the checkout)

Enable the cc-notes capt-hook pack. Runs `uvx capt-hook pack add
github:yasyf/cc-notes@latest`, which caches the pack tarball and records `[packs.cc-notes]` in
`.claude/hooks/packs.toml` — the only file it writes; event wiring ships in the captain-hook
plugin's own hooks.json, and that plugin is enabled by `uvx capt-hook skills install` (which
`cc-notes init` runs). The source tracks `@latest` (unpinned) so `uvx capt-hook pack update`
carries pack fixes without re-running install. The pack manifest lives at
`.claude/capt-hook.toml`. Takes no flags.

### `cc-notes workflows install`

MCP: — (CLI-only: installs workflow templates into the checkout)

Install the cc-notes CI workflow — a GitHub Actions job that runs `cc-notes reconcile` against
the default branch on every push to it, using the release binary. This is what `cc-notes init`
writes when `.github/` exists (or `cc-notes init --ci` forces); install it standalone here.
Requires cc-notes >= 0.3.0.

| Flag | Default | Meaning |
|------|---------|---------|
| `--dest <path>` | `.github/workflows` | Destination directory, relative to the repo root |

## Task commands

Tasks are global, addressed by id. Id-addressed commands take no `--branch` qualifier.
`--branch`, `--backlog`, and `--all-branches` are reader filters on `list`/`ready` and setters
on `add`/`move`/`edit` — and on `start`, where `--branch` names the branch the claimed task
lands on.

### `cc-notes task add TITLE [BODY]`

MCP: task_add (title, body, type, priority, labels, criteria, no_validation_criteria, parent, sprint, project, plan, blocked_by, branch, backlog, commits, paths, dirs)

Create a task. `Branch` defaults to your current branch; `--backlog` sets it to `""`; `--branch`
sets it explicitly. The default resolves jj-aware on a detached HEAD; when no branch resolves,
the task lands on the backlog and a stderr note says so — pass `--branch` to place it. An
explicit empty `--branch=` is a usage error, rejected before anything is written.

Tasks carry anchors like notes, answers, and docs do, so `--path internal/sync` says where the work lives
and `cc-notes relevant` style path queries have something to match on. A task spends `--branch` on
its branch attribute, so the add verb takes only `--commit`, `--path`, and `--dir`; branch anchors
go through `task edit --add-branch`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--priority <0-3>` | `2` | Priority; 0 is most urgent |
| `--type <type>` | `task` | One of `task`, `bug`, `epic`, `question` |
| `--label <label>` | none | Label; repeatable |
| `--body <text>` | empty | Description; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--criterion <text>` | none | Acceptance criterion; repeatable, optional (see below) |
| `--no-validation-criteria` | off | Create with no criteria (the default without `--criterion`); mutually exclusive with `--criterion` |
| `--parent <id>` | none | Parent task id |
| `--sprint <id>` | none | Join a sprint (id prefix) |
| `--project <id>` | none | Join a project directly (id prefix) |
| `--plan <id>` | none | Point at the plan this task executes (id prefix) |
| `--blocked-by <id>` | none | Blocker task id; repeatable, resolved globally |
| `--branch <branch>` | current branch | Set the task's branch explicitly |
| `--backlog` | off | Set `Branch=""` (shared, branch-less) |
| `--commit <rev>` | none | Commit anchor; repeatable, resolved to a full sha |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor; repeatable |
| `--json` | off | Emit JSON |

Acceptance criteria are optional: a `task add` with no `--criterion` creates the task with none, and
the `--json` ack carries `"criteria_omitted": true`. Pass `--criterion` to record what "done" means
up front; `--no-validation-criteria` states the same opt-out explicitly and cannot be combined with
`--criterion`. Each criterion starts `pending`; it gates `task done` and is driven by the
`task criterion` subgroup below.

`--sprint` and `--project` are independent: a task may join a sprint, a project, both, or
neither. Joining a sprint leaves the project pointer untouched; `project show` still counts the
task through its sprint. `--plan` is a third independent pointer, at the plan whose approach this
task implements; `plan show` inverts it into the plan's task roll-up.

```console
$ cc-notes task add "Add retry backoff to the API client" --priority 1 --label api \
    --sprint afd8362 --criterion "go test ./... passes" --criterion "p99 latency under 200ms"
286d87c	open	P1	-	Add retry backoff to the API client
$ cc-notes task add "Spike: evaluate gRPC" --no-validation-criteria --project 07daf88
94c0917	open	P2	-	Spike: evaluate gRPC
$ cc-notes task add "Rotate signing keys quarterly" --backlog --no-validation-criteria
5d3e9c1	open	P2	-	Rotate signing keys quarterly
```

### `cc-notes task list`

MCP: task_list (status, all, labels, assignee, type, branch, all_branches, backlog, include_archived)

List tasks. Defaults to open and in-progress on your current branch. `--all-branches` and
`--backlog` group output by branch. The current-branch default resolves jj-aware on a detached
HEAD; when no branch resolves, the listing degrades to the backlog view instead of erroring.

| Flag | Default | Meaning |
|------|---------|---------|
| `--status <csv>` | `open,in_progress` | Status filter, comma-separated |
| `--all` | off | Every status |
| `--include-archived` | off | Include archived (old done/cancelled) tasks |
| `--assignee <user>` | none | Require assignee |
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--type <type>` | none | Require type |
| `--branch <branch>` | current branch | List a named branch |
| `--backlog` | off | List the shared backlog (`Branch==""`) |
| `--all-branches` | off | List every branch, grouped |
| `--json` | off | Emit JSON |

```console
$ cc-notes task list
d82c087	in_progress	P1	ada <ada@example.com>	Add retry backoff to the API client
```

### `cc-notes task ready`

MCP: task_ready (branch, all_branches, backlog)

List open, unassigned, unblocked tasks — the pickup queue. The current-branch default resolves
and degrades exactly like `task list`: jj-aware on a detached HEAD, falling back to the backlog
view when no branch resolves.

| Flag | Default | Meaning |
|------|---------|---------|
| `--branch <branch>` | current branch | Ready set for a named branch |
| `--backlog` | off | Ready set from the shared backlog |
| `--all-branches` | off | Ready set across every branch, grouped |
| `--json` | off | Emit JSON |

### `cc-notes task backlog`

MCP: task_backlog

Shorthand for `task list --backlog --status open` — the open, branch-less queue.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes task backlog
5d3e9c1	open	P2	-	Rotate signing keys quarterly
```

### `cc-notes task show ID`

MCP: task_show (id)

Show one task: a fixed-order header block (id, branch, title, type, status, priority, assignee,
labels, blocked_by, blocks, parent, created, updated, started, closed), the description after a
blank line, each comment as a `-- <author> <rfc3339>` block, then the list of commits that
implemented it.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes task start ID`

MCP: task_start (id, branch)

Claim the task (deterministic first-wins) and, once the claim is won, set its `Branch` to your
current branch, opening a lease. The one-step "I'm taking this and pulling it onto my branch" — a
lost claim leaves the task on its original branch.

The branch resolves jj-aware on a detached HEAD; `--branch` sets one explicitly. When no branch
resolves and no `--branch` is given, start still claims the task — without setting a branch — and
warns on stderr; under `--json` the acknowledgement carries `"branch_set": false`, and a claim
that set a branch stamps nothing. An explicit empty `--branch=` is a usage error, rejected before
any mutation.

| Flag | Default | Meaning |
|------|---------|---------|
| `--branch <branch>` | current branch, resolved jj-aware | Branch to set on the claimed task; with no resolvable branch, the claim proceeds branch-less with a stderr warning |
| `--json` | off | Emit JSON |

```console
$ cc-notes task start 5d3e9c1
5d3e9c1	in_progress	P2	ada <ada@example.com>	Rotate signing keys quarterly
```

### `cc-notes task claim ID`

MCP: task_claim (id, steal, sync)

Claim an open, unassigned task and move it to in-progress, opening a lease. The fold's claim rule
resolves a race deterministically: first-writer wins on every replica.

| Flag | Default | Meaning |
|------|---------|---------|
| `--steal` | off | Reclaim an in-progress task whose lease has expired; a holder who renewed in time keeps it |
| `--sync` | off | Claim, then sync and re-check, yielding if another agent won the race |
| `--json` | off | Emit JSON |

```console
$ cc-notes task claim d82c087
d82c087	in_progress	P1	ada <ada@example.com>	Add retry backoff to the API client
```

### `cc-notes task renew ID`

MCP: task_renew (id)

Refresh the lease heartbeat on a task you hold. Use it during long silent stretches so the claim
does not look stale.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes task done ID`

MCP: task_done (id, note, force, commits, no_commit)

Close a task as done and link the commit that implemented it, so `task show` can list the
commits that implemented it. Each `--commit` names one; without any, `done` links the `HEAD` of
the checkout the working directory is in. When `--repo` names a checkout the working directory
is outside, that checkout's `HEAD` is not where the work lives, so `done` links nothing unless
`--commit` says what to link. `--no-commit` links nothing, for work that landed in another
repository; name it in `--note`.

`done` is gated on acceptance criteria. While any criterion is `pending` or `failed`, `done`
lists the unmet ones and refuses to close (exit 2). Mark them `met` (by hand or via
`task validate`), or pass `--force` to close anyway — a force-close sets the derived
`closed_forced` flag in the task's `--json` so the override stays visible. `--note` records a
closing note as a task comment in the same commit as the close.

| Flag | Default | Meaning |
|------|---------|---------|
| `--note <text>` | none | Closing note, recorded as a task comment |
| `--force` | off | Close even with unmet criteria |
| `--commit <rev>` | `HEAD` of the working directory's checkout | Commit that implements the task (repeatable) |
| `--no-commit` | off | Link no commit; exclusive with `--commit` |
| `--json` | off | Emit JSON |

```console
$ cc-notes task done 286d87c
usage: 286d87c has 2 unmet criterion/criteria (pass --force to close anyway):
  c5144db [pending] go test ./... passes
  f06100e [pending] p99 latency under 200ms
$ cc-notes task criterion met 286d87c c5144db
286d87c	open	P1	-	Add retry backoff to the API client
$ cc-notes task done 286d87c --force
286d87c	done	P1	-	Add retry backoff to the API client
```

### `cc-notes task cancel ID`

MCP: task_cancel (id)

Close a task as cancelled.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes task comment ID [BODY]`

MCP: task_comment (id, body)

Append a comment from the positional `BODY`, `--body`, or `-` (stdin) — exactly one source. Any
comment refreshes the task's lease.

| Flag | Default | Meaning |
|------|---------|---------|
| `--body <text>` | none | Comment text; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--json` | off | Emit JSON |

### `cc-notes task comment list TASK`

MCP: task_comment_list (id)

List every comment on a task, uncapped and oldest-first — the read past `task show --json`'s
20-comment cap. Comments print as the same `-- <author> <rfc3339>` blocks a show prints.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

`--json` emits the comments as an array — `[{"author":string,"ts":rfc3339,"body":string}]` — and
`[]` when there are none.

### `cc-notes task dep ID BLOCKER`

MCP: task_dep (id, blocker)

Mark `ID` blocked by `BLOCKER`; blocker ids resolve globally. A task with any open blocker drops
out of `ready`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes task undep ID BLOCKER`

MCP: task_undep (id, blocker)

Remove a blocked-by edge.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes task link ID [COMMIT]` · `unlink`

MCP: task_link (id, commit)

MCP: task_unlink (id, commit)

Attribute a commit to the task it implemented, or drop that attribution. `COMMIT` is a sha or any
revision and defaults to `HEAD`. `task done` already links HEAD, so reach for `link` when the
commit landed before the task closed, when several commits implement one task, or when the task is
already closed. Linked commits fold as a set, so re-linking the same commit changes nothing, and
`cc-notes blame COMMIT` reads the edge back in the other direction.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes task edit ID`

MCP: task_edit (id, title, body, type, priority, status, assignee, no_assignee, add_labels, rm_labels, parent, no_parent, sprint, no_sprint, project, no_project, plan, no_plan, branch, backlog, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches)

Edit a task without lifecycle transition checks — the escape hatch when the guided verbs do not
fit. It also re-homes a task: setting `--branch` is a plain attribute write on the `Branch`
field — no ref moves, the same CRDT append as editing a title — and `--backlog` clears the
branch, sending the task back to the shared backlog. `--branch` and `--backlog` are mutually
exclusive.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New description; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--status <status>` | One of `open`, `in_progress`, `done`, `cancelled` |
| `--priority <0-3>` | New priority |
| `--type <type>` | One of `task`, `bug`, `epic`, `question` |
| `--assignee <user>` | Set assignee |
| `--no-assignee` | Clear the assignee |
| `--branch <branch>` | Set the task's branch — handoff or re-home; mutually exclusive with `--backlog` |
| `--backlog` | Move to the backlog (clear the branch) |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--parent <id>` | Set parent |
| `--no-parent` | Clear the parent |
| `--sprint <id>` | Join a sprint (id prefix); mutually exclusive with `--no-sprint` |
| `--no-sprint` | Clear the sprint |
| `--project <id>` | Join a project (id prefix); mutually exclusive with `--no-project` |
| `--no-project` | Clear the project |
| `--plan <id>` | Point at a plan (id prefix); mutually exclusive with `--no-plan` |
| `--no-plan` | Clear the plan pointer |
| `--add-commit` / `--rm-commit` | Commit anchor edits; repeatable |
| `--add-path` / `--rm-path` | Path anchor edits; repeatable |
| `--add-dir` / `--rm-dir` | Directory anchor edits; repeatable |
| `--add-branch` / `--rm-branch` | Branch anchor edits; repeatable — the only way to set one on a task |
| `--json` | Emit JSON |

Removals match verbatim, so `--rm-commit` takes the stored full sha, not `HEAD`. Anchors here are
the where-this-work-lives edge: distinct from `commits` (what the work produced, via `task link`)
and from `--branch` (the task's LWW branch attribute).

```console
$ cc-notes task edit 5d3e9c1 --branch main
5d3e9c1	open	P2	-	Rotate signing keys quarterly
```

### `cc-notes task criterion`

MCP: task_criterion_add (id, text, script)

MCP: task_criterion_rm (id, criterion)

MCP: task_criterion_met (id, criterion, note)

MCP: task_criterion_failed (id, criterion, note)

MCP: task_criterion_pending (id, criterion, note)

MCP: task_criterion_script (id, criterion, file, clear)

MCP: task_criterion_list (id)

The criterion subgroup manages a task's structured acceptance criteria — the `pending` / `met` /
`failed` checks that gate `task done`. Every verb addresses a criterion by an id prefix (`CRIT`,
case-insensitive): no match exits 3, an ambiguous prefix exits 5. Criteria are also editable by
id through `task criterion` commands. Every verb takes `--json`; the lean `list` line is
`<short7-crit-id>` `<status>` `<text>`.

| Verb | Args | Meaning |
|------|------|---------|
| `add` | `TASK [TEXT]` | Add a criterion (`pending`); text via positional, `--body`, or stdin `-`; `--script FILE` stores a file's contents as its check command |
| `rm` | `TASK CRIT` | Remove a criterion |
| `met` | `TASK CRIT [--note TEXT]` | Mark a criterion `met`; `--note` records evidence with the verdict |
| `failed` | `TASK CRIT [--note TEXT]` | Mark a criterion `failed`; `--note` records evidence with the verdict |
| `pending` | `TASK CRIT` | Return a criterion to `pending` (a status change clears any recorded note) |
| `script` | `TASK CRIT FILE` \| `TASK CRIT --clear` | Set or clear a criterion's validation script |
| `list` | `TASK [--json]` | List a task's criteria |

```console
$ cc-notes task criterion add 286d87c "build succeeds" --script ./scripts/check-build.sh
286d87c	open	P1	-	Add retry backoff to the API client
$ cc-notes task criterion list 286d87c
c5144db	met	go test ./... passes
f06100e	pending	p99 latency under 200ms
40ddcd3	pending	build succeeds
```

### `cc-notes task validate ID`

MCP: task_validate (id, yes, timeout)

Run a task's criterion validation scripts locally and record each verdict. This is the only
command that executes stored criterion scripts, and it is explicit and confirmation-gated on
purpose: scripts arrive over git sync from other agents and remotes, so running one runs
untrusted code in your working tree. It never runs during `sync`, `list`, fold, `done`, or any
render.

Validate collects the criteria that carry a script, prints each script to stderr first, then
requires consent before running anything: `--yes`, or a `y`/`yes` answer to the interactive
`[y/N]` prompt. A non-terminal stdin without `--yes` is a hard error — a piped or automated
invocation can never run a script silently. Each script runs under `sh -c` in the repo root; exit
0 marks the criterion `met`, a non-zero exit or a timeout marks it `failed`. A task with no
scripted criteria prints `no criteria have validation scripts` and exits 0.

| Flag | Default | Meaning |
|------|---------|---------|
| `--yes` | off | Run without the interactive confirmation prompt |
| `--timeout <dur>` | `5m` | Per-script timeout |
| `--json` | off | Emit JSON |

```console
$ cc-notes task validate 286d87c --yes
criterion 40ddcd3 build succeeds:
go build ./...

40ddcd3 met build succeeds
286d87c	open	P1	-	Add retry backoff to the API client
```

The `criterion …` preview and the per-script verdict lines go to stderr; the final task line or
`--json` document is stdout.

### `cc-notes task stale`

MCP: task_stale (idle_after)

List in-progress tasks whose lease has exceeded the threshold — a crashed agent's abandoned
claim. The lean line gains a trailing idle marker. Reclaim one with `task claim <id> --steal`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--idle-after <dur>` | `cc-notes.leaseTTL` / `CC_NOTES_LEASE_TTL` (default 1h) | Idle threshold |
| `--json` | off | Emit JSON |

```console
$ cc-notes task stale
b932fd9	in_progress	P2	ben <ben@example.com>	test the widget	idle 2h13m
```

### `cc-notes task archived`

MCP: task_archived (closed_before)

List done and cancelled tasks older than the threshold. Archived tasks stay out of default and
`--all` views unless `--include-archived` is passed there.

| Flag | Default | Meaning |
|------|---------|---------|
| `--closed-before <when>` | (TTL default) | Archive cutoff |
| `--json` | off | Emit JSON |

### Lease model

A claim opens a lease. The heartbeat is the `AuthorTime` of the assignee's latest op, so any
edit, comment, or `renew` refreshes it. Staleness is judged by the reader against the TTL
threshold — never inside the fold — so it stays deterministic across replicas. Pin
`CC_NOTES_LEASE_TTL` (or `cc-notes.leaseTTL` in git config) per-repo so every agent agrees, and
keep it larger than your sync interval, or a healthy holder behind a slow sync looks stale.

### JSON task shapes

Summary — `task list`, `ready`, `backlog`, `stale`, `archived`, `blame`, `status`, and every task
mutation's acknowledgement:

`{"id":string,"title":string,"type":string,"status":string,"priority":int,"assignee":string,"branch":string,"blocked_by":[id,…],"blocks":[id,…],"parent":id,"sprint":id,"project":id,"plan":id,"criteria_met":int,"criteria_total":int,"updated_at":rfc3339}`.
`id`, `title`, `status`, and `updated_at` are always present; the rest follow the zero-value
omission rule, so an unclaimed backlog task at priority 0 carries none of `priority`, `assignee`,
or `branch`. `blocks` is the derived reverse index of `blocked_by`, resolved for a whole listing in
one pass; `criteria_met` and `criteria_total` tally the task's acceptance criteria without carrying
them, and both vanish at zero. `task stale` adds an always-present `idle_seconds` int per task, and
the `in_progress` groups of `status --json` add an always-present `stale` bool.

Full — `task show ID --json` (and `show ID --json` on a task id):

`{"id":string,"branch":string,"title":string,"description":string,"type":string,"status":string,"priority":int,"assignee":string,"labels":[…],"blocked_by":[id,…],"blocks":[id,…],"parent":string,"children":[id,…],"comments":[{"author":string,"ts":rfc3339,"body":string}],"comments_omitted":int,"commits":[sha,…],"runs":[{"runbook":id,"run":string,"status":string,"started_at":rfc3339,"finished_at":rfc3339}],"lease":{"holder":string,"heartbeat":rfc3339},"created_at":rfc3339,"updated_at":rfc3339,"started_at":rfc3339,"closed_at":rfc3339,"sprint":id,"project":id,"plan":id,"criteria":[{"id":string,"text":string,"script":string,"status":string,"note":string}],"closed_forced":bool}`.
`id`, `title`, `status`, `priority`, `created_at`, and `updated_at` are always present. `blocks` is
the derived reverse index of `blocked_by` and `children` the reverse index of `parent`; `runs`
lists the tracked runbook runs citing this task, oldest start first, each naming the runbook that
owns it because a run id is unique only within its runbook. An absent `branch` is a backlog task.
`sprint`, `project`, and `plan` are the task's independent membership pointers; each criterion's
`status` is `pending`,
`met`, or `failed`, with `note` carrying the evidence recorded with that verdict; `closed_forced`
is `true` only for a `done` task closed with at least one criterion still unmet. `comments` holds
the 20 most recent, with `comments_omitted` counting the older ones; `task comment list` reads the
complete thread back.

`task criterion list` returns criterion summaries of its own —
`{"id":string,"text":string,"status":string,"note":string,"has_script":bool}` — reporting whether a
validation script is attached rather than carrying its body. Read the scripts back from the
`criteria` of `task show`.

## Project commands

Projects are long-lived, repo-wide, branch-less groupings of sprints and tasks. A task joins a
project directly with `--project`, or inherits one through its sprint; a project never points
down — `project show` derives both reverse indexes. Status advances from `active` to one of
`completed`, `archived`, or `cancelled`, and the lifecycle verbs fire only from `active`;
`archived` alone reverses, via `activate`. Projects resolve by id prefix like tasks. Every
command takes `--json`.

### `cc-notes project add TITLE [BODY]`

MCP: project_add (title, body, labels)

Create a project. It is born `active`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | empty | Description; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--label <label>` | none | Label; repeatable |
| `--json` | off | Emit JSON |

```console
$ cc-notes project add "Billing platform" --body "Revenue and invoicing" --label infra
07daf88	active	Billing platform
```

### `cc-notes project list`

MCP: project_list (status)

List projects, each as its current folded state. Default lists every status.

| Flag | Default | Meaning |
|------|---------|---------|
| `--status <csv>` | all | Status filter, comma-separated |
| `--json` | off | Emit JSON |

```console
$ cc-notes project list
07daf88	active	Billing platform
```

### `cc-notes project show ID`

MCP: project_show (id)

Show one project: a fixed-order header block (id, title, status, labels, created, updated,
closed, commits), the description after a blank line, each comment as a `-- <author> <rfc3339>`
block, then a `sprints:` line and a `tasks:` line of short ids. `sprints` is the sprints pointed
at this project; `tasks` is the union of tasks pointed directly at the project and tasks reached
through one of its sprints, deduplicated.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes project show 07daf88
id: 07daf88299b3418c4067425e9e6ce336602eb729
title: Billing platform
status: active
labels: infra
created: 2026-06-16T19:14:07Z
updated: 2026-06-16T19:14:07Z
closed: -
commits: -

Revenue and invoicing
sprints: afd8362
tasks: 286d87c,94c0917
```

### `cc-notes project activate ID`

MCP: project_activate (id)

Un-archive a project: an `archived` project returns to `active` and rejoins the default planning
views. Only an archived project reactivates — `activate` on an already-active project, or on a
terminal (`completed` or `cancelled`) one, is a conflict (exit 4) naming the actual status.

```console
$ cc-notes project activate 07daf88
07daf88	active	Billing platform
```

### `cc-notes project complete ID` · `archive ID` · `cancel ID`

MCP: project_complete (id)

MCP: project_archive (id)

MCP: project_cancel (id)

Move a project out of `active`. Each fires only from `active`; a project already `completed`,
`archived`, or `cancelled` is a conflict (exit 4). `archive` is the reversible one — `activate`
restores it.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes project complete 07daf88
07daf88	completed	Billing platform
```

### `cc-notes project edit ID`

MCP: project_edit (id, title, body, add_labels, rm_labels)

Edit a project without transition checks — at least one flag is required.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New description; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--json` | Emit JSON |

### `cc-notes project comment ID [BODY]`

MCP: project_comment (id, body)

Append a comment from the positional `BODY`, `--body`, or `-` (stdin) — exactly one source.

| Flag | Default | Meaning |
|------|---------|---------|
| `--body <text>` | none | Comment text; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--json` | off | Emit JSON |

### JSON project shapes

Summary — `project list` and every project mutation's acknowledgement:

`{"id":string,"title":string,"status":string,"updated_at":rfc3339}`. All four are always present.

Full — `project show ID --json`:

`{"id":string,"title":string,"description":string,"status":string,"labels":[…],"commits":[sha,…],"comments":[{"author":string,"ts":rfc3339,"body":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"closed_at":rfc3339,"sprints":[id,…],"tasks":[id,…]}`.
`id`, `title`, `status`, `created_at`, and `updated_at` are always present. `status` is `active`,
`completed`, `archived`, or `cancelled`; `sprints` and `tasks` are the derived reverse indexes as
full-hex ids, and they are computed only for a `show` — no listing carries them.

## Sprint commands

Sprints are time-boxed, repo-wide groupings of tasks, optionally within a project. A task joins a
sprint with `--sprint`; a sprint points at an optional project with `--project`. `sprint show`
derives the task reverse index. Status advances from `planned` to `active` to `completed`, or to
`cancelled` from either open state; `activate`, `complete`, and `cancel` fire only from `planned`
or `active`. Sprints resolve by id prefix like tasks. Every command takes `--json`.

### `cc-notes sprint add TITLE [BODY]`

MCP: sprint_add (title, body, project, labels, start, end)

Create a sprint. It is born `planned`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | empty | Description; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--project <id>` | none | Owning project (id prefix) |
| `--label <label>` | none | Label; repeatable |
| `--start <YYYY-MM-DD>` | none | Start date |
| `--end <YYYY-MM-DD>` | none | End date |
| `--json` | off | Emit JSON |

```console
$ cc-notes sprint add "Sprint 7" --project 07daf88 --start 2026-06-15 --end 2026-06-29
afd8362	planned	Sprint 7
```

### `cc-notes sprint list`

MCP: sprint_list (project, status)

List sprints, each as its current folded state. Default lists every status.

| Flag | Default | Meaning |
|------|---------|---------|
| `--project <id>` | none | Filter to a project (id prefix) |
| `--status <csv>` | all | Status filter, comma-separated |
| `--json` | off | Emit JSON |

```console
$ cc-notes sprint list --project 07daf88
afd8362	planned	Sprint 7
```

### `cc-notes sprint show ID`

MCP: sprint_show (id)

Show one sprint: a fixed-order header block (id, project short id, title, status, start_date,
end_date, labels, created, updated, started, closed, commits), the description after a blank
line, each comment as a `-- <author> <rfc3339>` block, then a `tasks:` line of the short ids of
the tasks pointed at this sprint.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes sprint show afd8362
id: afd8362cc6e5a816b3987e9cc7ccd2bca775d397
project: 07daf88
title: Sprint 7
status: planned
start_date: 2026-06-15T00:00:00Z
end_date: 2026-06-29T00:00:00Z
labels: -
created: 2026-06-16T19:14:58Z
updated: 2026-06-16T19:14:58Z
started: -
closed: -
commits: -

Invoicing polish
tasks: 286d87c
```

### `cc-notes sprint activate ID` · `complete ID` · `cancel ID`

MCP: sprint_activate (id)

MCP: sprint_complete (id)

MCP: sprint_cancel (id)

Advance a sprint's status: `activate` sets it `active`, `complete` sets it `completed`, `cancel`
sets it `cancelled`. Each fires only from `planned` or `active`; a sprint already `completed` or
`cancelled` is a conflict (exit 4).

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes sprint activate afd8362
afd8362	active	Sprint 7
```

### `cc-notes sprint edit ID`

MCP: sprint_edit (id, title, body, project, no_project, start, no_start, end, no_end, add_labels, rm_labels)

Edit a sprint without transition checks — at least one flag is required. The `--project`,
`--start`, and `--end` setters each pair with a `--no-*` clearer, and the two are mutually
exclusive.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New description; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--project <id>` | Set the owning project (id prefix) |
| `--no-project` | Clear the project |
| `--start <YYYY-MM-DD>` | Set the start date |
| `--no-start` | Clear the start date |
| `--end <YYYY-MM-DD>` | Set the end date |
| `--no-end` | Clear the end date |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--json` | Emit JSON |

### `cc-notes sprint comment ID [BODY]`

MCP: sprint_comment (id, body)

Append a comment from the positional `BODY`, `--body`, or `-` (stdin) — exactly one source.

| Flag | Default | Meaning |
|------|---------|---------|
| `--body <text>` | none | Comment text; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--json` | off | Emit JSON |

### JSON sprint shapes

Summary — `sprint list` and every sprint mutation's acknowledgement:

`{"id":string,"title":string,"status":string,"updated_at":rfc3339}`. All four are always present.

Full — `sprint show ID --json`:

`{"id":string,"project":id,"title":string,"description":string,"status":string,"start_date":rfc3339,"end_date":rfc3339,"labels":[…],"commits":[sha,…],"comments":[{"author":string,"ts":rfc3339,"body":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"started_at":rfc3339,"closed_at":rfc3339,"tasks":[id,…]}`.
`id`, `title`, `status`, `created_at`, and `updated_at` are always present. `status` is `planned`,
`active`, `completed`, or `cancelled`; `start_date`/`end_date` are the user-set dates; `tasks` is
the derived reverse index as full-hex ids, computed only for a `show`.

## Runbook commands

A runbook is a repeatable procedure: ordered steps (instruction text plus an optional shell
command) and the tracked record of its runs. Runbooks are repo-wide and resolve by id prefix like
sprints; step and run ids are nonces that resolve by prefix within their runbook. A runbook
carries the same optional commit, path, directory, and branch anchors as a note — `relevant`
surfaces it near the code it operates on — but no witness and no freshness lifecycle, so its
anchors never drift. A runbook is born `active`; `archive` retires it, and every mutating verb on
an archived runbook is a conflict (exit 4) until `activate` restores it. Every command takes
`--json`.

### `cc-notes runbook add TITLE [BODY]`

MCP: runbook_add (title, body, labels, commits, paths, dirs, branches, steps)

Create a runbook. `--step` repeats, in order; the anchor flags point it at the code it operates
on, exactly as on `note add`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | empty | Description; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--label <label>` | none | Label; repeatable |
| `--step <text>` | none | Initial step; repeatable, kept in flag order |
| `--commit <sha>` | none | Commit anchor; repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--json` | off | Emit JSON |

```console
$ cc-notes runbook add "Deploy hotfix" --path scripts/deploy.sh --step "drain traffic" --step "deploy" --step "verify health"
2b808c6	active	Deploy hotfix
```

### `cc-notes runbook list`

MCP: runbook_list (labels, path, commit, dir, branch, all)

List runbooks, one lean line each. Default hides archived.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--all` | off | Include archived runbooks |
| `--json` | off | Emit JSON |

### `cc-notes runbook show ID`

MCP: runbook_show (id)

Show one runbook: a fixed-order header block (id, title, status, labels, commits, paths, dirs,
branches, created, updated, archived), the description after a blank line, each comment as a
`-- <author> <rfc3339>` block,
the numbered steps in position order (each step's short id in brackets, its command on an
indented `$` line), then the five most recent runs, newest first, with a `(+N older — use run
list)` tail when truncated.

```console
$ cc-notes runbook show 2b808c6
id: 2b808c69e1f0a4d2c8b7365e9a01f4b2d6c81e57
title: Deploy hotfix
status: active
labels: -
commits: -
paths: scripts/deploy.sh
dirs: -
branches: -
created: 2026-07-10T16:02:11Z
updated: 2026-07-10T16:40:09Z
archived: -

steps:
1. [6ec7607] drain traffic
2. [6af6dff] deploy
   $ ./scripts/deploy.sh
3. [03c14b6] verify health

runs:
-- ad53687 succeeded by ada <ada@example.com> 2026-07-10T16:31:02Z → 2026-07-10T16:40:09Z (2 done, 1 skipped, 0 failed / 3) task d82c087
```

### `cc-notes runbook activate ID` · `archive ID`

MCP: runbook_activate (id)

MCP: runbook_archive (id)

Move a runbook between `active` and `archived`. Archiving an archived runbook (or activating an
active one) is a conflict (exit 4).

```console
$ cc-notes runbook archive 2b808c6
2b808c6	archived	Deploy hotfix
```

### `cc-notes runbook edit ID`

MCP: runbook_edit (id, title, body, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches)

Edit title, description, labels, or anchors — at least one flag is required.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New description; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--add-commit` / `--rm-commit <sha>` | Add or remove a commit anchor; repeatable |
| `--add-path` / `--rm-path <path>` | Add or remove a path anchor; repeatable |
| `--add-dir` / `--rm-dir <dir>` | Add or remove a directory anchor; repeatable |
| `--add-branch` / `--rm-branch <branch>` | Add or remove a branch anchor; repeatable |
| `--json` | Emit JSON |

### `cc-notes runbook rm ID`

MCP: runbook_rm (id)

Tombstone a runbook. It drops out of listings; history survives.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes runbook search QUERY`

MCP: runbook_search (query, labels, limit, author, path, commit, dir, branch)

Ranked search across runbook titles, labels, descriptions, and step text, bounded and scopable
like `note search`. The kind-agnostic `cc-notes search` ranks runbooks in the same pass as every
other kind.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--author <user>` | none | Require author |
| `--path <path>` | none | Require path anchor |
| `--commit <sha>` | none | Require commit anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--json` | off | Emit JSON |

```console
$ cc-notes runbook search "deploy"
2b808c6	active	Deploy hotfix
```

### `cc-notes runbook comment ID [BODY]`

MCP: runbook_comment (id, body)

Append a comment from the positional `BODY`, `--body`, or `-` (stdin) — exactly one source.

### `cc-notes runbook history ID`

MCP: — (CLI-only: covered by the kind-agnostic history tool)

The runbook's edit trail — who changed which fields, when. Takes `--reverse`, `--limit`, and
`--json` like `cc-notes history`.

### `cc-notes runbook step add RUNBOOK [TEXT]`

MCP: runbook_step_add (id, text, command, first, last, before, after)

Append or insert a step. Placement flags are mutually exclusive; the default is `--last`. Steps
carry positions, so an insert never renumbers its neighbors.

| Flag | Default | Meaning |
|------|---------|---------|
| `--text <text>` | none | Step text; positional `TEXT` and `-` (stdin) are equivalent |
| `--text-file <file>` | none | Read `--text` from this file; `-` reads stdin; mutually exclusive with `--text` |
| `--command <cmd>` | none | Shell command the step canonically runs |
| `--first` / `--last` | `--last` | Place at the start or end |
| `--before <step>` / `--after <step>` | none | Place next to a step (id prefix) |
| `--json` | off | Emit JSON |

```console
$ cc-notes runbook step add 2b808c6 "warm caches" --after 6af6dff
2b808c6	active	Deploy hotfix
```

### `cc-notes runbook step rm RUNBOOK STEP` · `edit` · `move` · `list`

MCP: runbook_step_rm (id, step)

MCP: runbook_step_edit (id, step, text, command, no_command)

MCP: runbook_step_move (id, step, first, last, before, after)

MCP: runbook_step_list (id)

`step rm` deletes a step — recorded run results that reference it survive as history. `step edit`
takes `--text`, `--command`, or `--no-command` (at least one; the last two are mutually
exclusive). `step move` takes exactly one placement flag (`--first`/`--last`/`--before`/`--after`).
`step list` prints `<short7-step-id>` `<n>` `<text>` `<command|->` per step in position order.

### `cc-notes runbook run start RUNBOOK`

MCP: runbook_run_start (id, task)

Begin a tracked run. The run stamps your actor identity and start time; concurrent runs by
different agents are allowed and merge cleanly.

| Flag | Default | Meaning |
|------|---------|---------|
| `--task <id>` | none | Task this run serves (id prefix) — a loose citation on the run |
| `--json` | off | Emit JSON |

### `cc-notes runbook run done RUNBOOK STEP` · `skip` · `fail`

MCP: runbook_run_done (id, step, note, run)

MCP: runbook_run_skip (id, step, note, run)

MCP: runbook_run_fail (id, step, note, run)

Record one step's outcome in a run. With `--run` omitted, the sole running run is used — zero
running runs is a conflict (exit 4), several is ambiguous (exit 5). `--run` accepts a run id
prefix and may target a finished run to correct its record. Re-recording a step overwrites its
outcome; there is no reset — a step with no recorded outcome is pending.

| Flag | Default | Meaning |
|------|---------|---------|
| `--note <text>` | none | Context for the outcome (error output, a skip reason) |
| `--run <id>` | sole running run | Target run (id prefix) |
| `--json` | off | Emit JSON |

```console
$ cc-notes runbook run done 2b808c6 6ec7607 --note "connections drained in 40s"
2b808c6	active	Deploy hotfix
```

### `cc-notes runbook run finish RUNBOOK`

MCP: runbook_run_finish (id, run, failed, abandoned)

Close a run. With no flag the status is `succeeded`, or `failed` when any step recorded `failed`;
`--failed` and `--abandoned` (mutually exclusive) force a terminal status.

| Flag | Default | Meaning |
|------|---------|---------|
| `--run <id>` | sole running run | Target run (id prefix) |
| `--failed` | off | Close as `failed` |
| `--abandoned` | off | Close as `abandoned` |
| `--json` | off | Emit JSON |

### `cc-notes runbook run list RUNBOOK` · `run show RUNBOOK RUN`

MCP: runbook_run_list (id)

MCP: runbook_run_show (id, run)

`run list` prints `<short7-run-id>` `<status>` `<runner>` `<YYYY-MM-DD started>`
`<done+skipped>/<total>` per run. `run show` prints the run header, then one line per step in
runbook order — `<short7-step-id>` `<status>` `<text>`, with an indented `note:` line where one
was recorded.

### JSON runbook shapes

Summary — `runbook list`, `runbook search`, and every runbook mutation's acknowledgement, the step
and run verbs included:

`{"id":string,"title":string,"status":string,"updated_at":rfc3339,"step_count":int,"run_count":int}`.
`id`, `title`, `status`, and `updated_at` are always present; the two tallies vanish at zero.

Full — `runbook show ID --json`:

`{"id":string,"title":string,"description":string,"status":string,"steps":[{"id":string,"text":string,"command":string,"position":string}],"runs":[{"id":string,"task":id,"runner":string,"status":string,"started_at":rfc3339,"finished_at":rfc3339,"steps":[{"step":string,"command":string,"status":string,"note":string}]}],"runs_omitted":int,"labels":[…],"anchors":[{"kind":string,"value":string}],"comments":[{"author":string,"ts":rfc3339,"body":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"archived_at":rfc3339,"deleted":bool}`.
`id`, `title`, `status`, `created_at`, and `updated_at` are always present, as are a step's `id`,
`text`, and `position` and a run's `id`, `status`, and `started_at`. `status` is `active` or
`archived`; a run's `status` is `running`, `succeeded`, `failed`, or `abandoned`. A run's `steps`
lists every current step in position order with a `status` of `done`, `failed`, `skipped`, or
`pending` (no outcome recorded), each carrying the step's current `command` so the run reads back
copy-pasteable; results for since-removed steps are historical and not shown.
`position` is an opaque ordering key — compare, never parse. A runbook anchor never carries a
`witness` — runbooks have no freshness lifecycle to witness. `runs` holds the 20 most recent, with
`runs_omitted` counting the older ones.

Two sub-entity verbs have shapes of their own. `runbook step list` returns the steps in full,
`[{"id":string,"text":string,"command":string,"position":string}]` — the steps *are* the payload
there. `runbook run list` returns run summaries,
`{"id":string,"status":string,"runner":string,"started_at":rfc3339,"steps_done":int,"steps_total":int}`,
with `steps_done` counting the `done` and `skipped` steps; `runbook run show RUNBOOK RUN --json`
returns one run whole, per-step results included.

## Investigation commands

An investigation is the durable record of one debugging arc: an immutable **premise** (the
falsifiable suspicion under test), an append-only evidence **timeline**, structured
**findings** each carrying its own disposition, and a **status** that holds the verdict
structurally — never in the title. Investigations are repo-global, resolve by id prefix, and
carry the same optional commit, path, directory, and branch anchors as a note. Like a log they
have no freshness lifecycle — no verify, no drift, no supersede-on-review — because a chronicle
never claims current truth; `relevant` surfaces them by anchor with the status as the signal.
Status moves `open → root_caused → fixed → confirmed`; `exonerated` (the premise was falsified —
that is a verdict) and `abandoned` (walked away without one) are the other terminals. `reopen`
returns any terminal investigation to `open`, and the pre-terminal edges also walk backward
(`fixed → root_caused`, `fixed → open`, `root_caused → open`) when a verdict unravels
mid-flight. Every transition verb records its evidence as a timeline entry and flips the status
in the same commit, so the record self-documents; an illegal transition is a conflict (exit 4)
naming the current and requested status, then every status the record can still reach with the
command that performs each — so a refused verdict states its own way forward. Titles stay
verdict-free — a title containing
RESOLVED, FIXED, FALSIFIED, or CONFIRMED draws a warning, since the status column already says
it. Every command takes `--json`.

### `cc-notes investigation open TITLE [BODY]`

MCP: investigation_open (title, premise, findings, labels, commits, paths, dirs, branches, attach)

Open an investigation (alias: `add`). `BODY` is the premise — positional, `--body`, or `-`
(stdin) — and it is immutable after create: the wrong initial suspicion stays on the record as
the arc's starting point. Title and premise are both required and non-empty. An open whose
title, premise, labels, anchors, and attachments all match a live non-terminal investigation is
a duplicate — the existing record is returned with a warning — but an open carrying `--finding`
always roots a fresh investigation.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | none | The premise; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--finding <text>` | none | Initial finding, born `open`; repeatable, kept in flag order |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor (the suspect commit, say); repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--attach <file>` | none | Attach a file's content via git-lfs; repeatable, uploads on sync |
| `--json` | off | Emit JSON |

```console
$ cc-notes investigation open "TestPool deadlock on CI" "Hangs began after 3d55ae2e landed; suspect the pool rewrite." --finding "commit 3d55ae2e (pool rewrite)" --path internal/pool --label ci
a1b2c3d	open	TestPool deadlock on CI
```

### `cc-notes investigation list`

MCP: investigation_list (status, all, labels, path, commit, dir, branch)

List investigations, one lean line each. The default scope is the in-flight set — `open`,
`root_caused`, and `fixed` — so terminals drop out of view once the arc closes.

| Flag | Default | Meaning |
|------|---------|---------|
| `--status <csv>` | `open,root_caused,fixed` | Status filter, comma-separated; mutually exclusive with `--all` |
| `--all` | off | Every status, terminals included |
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--json` | off | Emit JSON |

### `cc-notes investigation show ID`

MCP: investigation_show (id)

Show one investigation: a fixed-order header block (id, status, title, labels, the four anchor
kinds, fix_commits, follow_ups, author, created, updated, closed, closed_by, and — once closed —
a one-line resolution, so the verdict reads without scrolling), the premise, the findings with
their dispositions, the timeline in strict chronological order (evidence entries interleaved
with transition events, each entry's attachments named beneath it), then the root cause and
resolution blocks.

```console
$ cc-notes investigation show a1b2c3d
id: a1b2c3d9e1f0a4d2c8b7365e9a01f4b2d6c81e57
status: confirmed
title: TestPool deadlock on CI
labels: ci
commits: -
paths: internal/pool
dirs: -
branches: -
fix_commits: 5e3c9ce
follow_ups: -
author: ada <ada@example.com>
created: 2026-07-18T01:39:02Z
updated: 2026-07-18T09:12:44Z
closed: 2026-07-18T09:12:44Z
closed_by: ada <ada@example.com>
resolution: 20 green CI runs on main since the fix; no recurrence.
attachment: goroutine-stacks.txt (2841 bytes, oid a7ad957)

premise:
Hangs began after 3d55ae2e landed; suspect the pool rewrite.

findings:
  f3a91c2 cleared commit 3d55ae2e (pool rewrite)
     why: bisect reproduces 4 commits earlier

timeline:

-- ada <ada@example.com> 2026-07-18T02:10:31Z
Bisect: hang reproduces at 3d55ae2e~4 too.
  attachment: goroutine-stacks.txt

-- ada <ada@example.com> 2026-07-18T02:41:12Z
finding f3a91c2 → cleared: bisect reproduces 4 commits earlier

-- ada <ada@example.com> 2026-07-18T05:58:47Z
Unbuffered results chan + early return on ctx cancel leaks a blocked send.

-- ada <ada@example.com> 2026-07-18T05:58:47Z
status: open → root_caused

-- ada <ada@example.com> 2026-07-18T08:44:01Z
status: root_caused → fixed

-- ada <ada@example.com> 2026-07-18T09:12:44Z
20 green CI runs on main since the fix; no recurrence.

-- ada <ada@example.com> 2026-07-18T09:12:44Z
status: fixed → confirmed

root cause:
Unbuffered results chan + early return on ctx cancel leaks a blocked send.

resolution:
20 green CI runs on main since the fix; no recurrence.
```

The `resolution` header and block show the resolution summary (`edit --body`) when one was
written, else the latest closing evidence — above, the confirm proof.

### `cc-notes investigation append ID [TEXT]`

MCP: investigation_append (id, text, attach)

Append one evidence entry to the timeline — timestamped, authored, immutable. Entry text comes
from exactly one of the positional `TEXT`, `--body`, `--body-file`, or `-` (stdin); text or at
least one `--attach` is required. An attach that reuses a live attachment name is refused.

| Flag | Default | Meaning |
|------|---------|---------|
| `--body <text>` | none | Evidence text; positional `TEXT` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--attach <file>` | none | Attach a file's content via git-lfs; repeatable, uploads on sync |
| `--json` | off | Emit JSON |

```console
$ cc-notes investigation append a1b2 "Reproduced locally: -race -count=50 hangs 3/50." --attach /tmp/goroutine-stacks.txt
a1b2c3d	open	TestPool deadlock on CI
```

### `cc-notes investigation entry list INVESTIGATION`

MCP: investigation_entry_list (id)

List every evidence entry of an investigation, uncapped and oldest-first — the read past
`investigation show --json`'s 20-entry cap. Entries print as the same `-- <author> <rfc3339>`
blocks a show prints; unlike the show timeline, no transition events are interleaved — this is
the append-only evidence alone.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

`--json` emits the entries as an array —
`[{"author":string,"ts":rfc3339,"text":string,"model":string}]` — and `[]` when the timeline is
empty.

### `cc-notes investigation finding add INVESTIGATION [TEXT]`

MCP: investigation_finding_add (id, text)

Add a finding — a suspect hypothesis or review finding under test, born `open`. Text comes from
the positional `TEXT`, `--body`, or `-` (stdin), and is required non-empty. Finding ids are
nonces that resolve by prefix within their investigation, like criterion ids.

### `cc-notes investigation finding clear INVESTIGATION FINDING` · `confirm`

MCP: investigation_finding_clear (id, finding, note)

MCP: investigation_finding_confirm (id, finding, note)

Record a finding's disposition: `clear` rules it out (the exoneration move), `confirm` marks it
as the cause. `--why` is required — the disposition carries its evidence.

| Flag | Default | Meaning |
|------|---------|---------|
| `--why <text>` | none | Evidence supporting the disposition; required |
| `--json` | off | Emit JSON |

```console
$ cc-notes investigation finding clear a1b2 f3a --why "bisect reproduces 4 commits earlier"
a1b2c3d	open	TestPool deadlock on CI
```

### `cc-notes investigation finding edit INVESTIGATION FINDING [TEXT]` · `rm` · `list`

MCP: investigation_finding_edit (id, finding, text)

MCP: investigation_finding_rm (id, finding)

MCP: investigation_finding_list (id)

`finding edit` rewrites a finding's text (positional `TEXT`, `--body`, or `-`; required
non-empty). `finding rm` removes one — an empty finding prefix is refused rather than matching
a sole finding. `finding list` prints `<short7-finding-id>` `<status>` `<text>` per finding,
with an indented `why:` line where a disposition recorded evidence.

### `cc-notes investigation root-cause ID TEXT`

MCP: investigation_root_cause (id, note)

Record the root cause and move to `root_caused`. `TEXT` is a required positional (or `-` for
stdin) — the cause statement lands as both the `root_cause` field and a timeline entry, in one
commit. Legal from `open` (and backward from `fixed` when the fix theory unravels).

```console
$ cc-notes investigation root-cause a1b2 "Unbuffered results chan + early return on ctx cancel leaks a blocked send."
a1b2c3d	root_caused	TestPool deadlock on CI
```

### `cc-notes investigation fix ID [TEXT]`

MCP: investigation_fix (id, note, commits)

Record the fixing commits and move to `fixed`. At least one `--commit` is required; shas
resolve strictly against the local object database, so fetch first for a commit that only
exists on the remote. The optional `TEXT` is a fix summary appended to the timeline.

| Flag | Default | Meaning |
|------|---------|---------|
| `--commit <sha>` | none | Fixing commit; repeatable, at least one required |
| `--json` | off | Emit JSON |

```console
$ cc-notes investigation fix a1b2 --commit 5e3c9ce4
a1b2c3d	fixed	TestPool deadlock on CI
```

### `cc-notes investigation confirm ID TEXT` · `exonerate` · `abandon` · `reopen`

MCP: investigation_confirm (id, note, force)

MCP: investigation_exonerate (id, note, force)

MCP: investigation_abandon (id, note)

MCP: investigation_reopen (id, note)

The closing and reversal verbs. `confirm` (from `fixed`) records the proof — CI green, no
recurrence — and closes the arc. `exonerate` falsifies the premise from `open` or
`root_caused`; its `TEXT` says what actually held. `abandon` closes without a verdict from any
non-terminal status; its `TEXT` is optional. `reopen` returns any terminal investigation to
`open`; its `TEXT` (the regression, the new evidence) is required. `confirm`, `exonerate`, and
`reopen` require `TEXT` as a positional — a bare id is a usage error before the store opens.
Each verb appends its text to the timeline and flips the status in the same commit; the
closing verbs stamp `closed`/`closed_by`, and `reopen` clears them.

The two verdicts are gated on findings, the way `task done` is gated on criteria. While any
finding is still `open`, `confirm` and `exonerate` list the undispositioned ones and refuse to
close (exit 2). Rule each one in or out with `finding confirm` / `finding clear`, or pass
`--force` to record the verdict anyway. A forced verdict leaves the findings untouched, so the
`open_finding_count` a summary carries stays non-zero and the override is visible in the
`--json`. `abandon` is ungated on purpose. It records no verdict, so it remains the way out of
a record whose suspects were never ruled on.

| Flag | Default | Meaning |
|------|---------|---------|
| `--force` | off | Record the verdict even with open findings; `confirm` and `exonerate` only |
| `--json` | off | Emit JSON |

```console
$ cc-notes investigation confirm c8ba4d1 "20 green CI runs on main since 5e3c9ce4; no recurrence."
usage: c8ba4d1 has 1 open finding/findings blocking confirmed (pass --force to record the verdict anyway):
  34a83ec the scheduler change
$ cc-notes investigation finding clear c8ba4d1 34a83ec --why "unrelated; the hang predates it"
c8ba4d1	fixed	TestPool deadlock on CI
$ cc-notes investigation confirm c8ba4d1 "20 green CI runs on main since 5e3c9ce4; no recurrence."
c8ba4d1	confirmed	TestPool deadlock on CI
```

### `cc-notes investigation follow-up ID TARGET`

MCP: investigation_follow_up (id, target, clear)

Record what the investigation spawned: a task it filed, a note graduating its finding into a
durable fact, or a second investigation picking up where it stopped. `TARGET` resolves across
every kind, so the same verb serves all three. `--clear` removes the edge. The edges read back as
`follow_ups` on `investigation show`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--clear` | off | Remove the edge instead of adding it |
| `--json` | off | Emit JSON |

### `cc-notes investigation supersede OLD --by NEW`

MCP: investigation_supersede (id, by, clear)

Record that a newer investigation replaces this one, the way `note supersede` does for notes — the
re-run of an inquiry whose premise was right but whose evidence went stale. `NEW` must resolve to a
live investigation, and the superseded record then drops out of `investigation list` the way a
superseded note drops out of `note list`. `--clear` removes the edge.

| Flag | Default | Meaning |
|------|---------|---------|
| `--by <id>` | — | The investigation that replaces `OLD` (required) |
| `--clear` | off | Remove the edge instead of adding it |
| `--json` | off | Emit JSON |

### `cc-notes investigation edit ID`

MCP: investigation_edit (id, title, body, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches)

Edit the mutable header: title, resolution summary (`--body`), labels, and anchors — at least
one flag is required. The premise has no edit path, and timeline entries are immutable; the
evolving story belongs in `append` and the transition verbs.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title (the verdict-free rule still applies) |
| `--body <text>` | New resolution summary; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--add-label` / `--rm-label` | Label edits; repeatable |
| `--add-commit` / `--rm-commit` | Commit anchor edits; repeatable |
| `--add-path` / `--rm-path` | Path anchor edits; repeatable |
| `--add-dir` / `--rm-dir` | Directory anchor edits; repeatable |
| `--add-branch` / `--rm-branch` | Branch anchor edits; repeatable |
| `--json` | Emit JSON |

### `cc-notes investigation search QUERY`

MCP: investigation_search (query, labels, limit, author, path, commit, dir, branch)

Ranked search across titles, premises, timeline entries, finding texts, root causes, and
resolution summaries. One lean line per hit — the status column travels with every result.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <n>` | 20 | Maximum results; 0 = all |
| `--author <actor>` | none | Require author |
| `--commit <sha>` / `--path <path>` / `--dir <dir>` / `--branch <branch>` | none | Require an anchor |
| `--json` | off | Emit JSON |

### `cc-notes investigation history ID`

MCP: — (CLI-only: covered by the kind-agnostic history tool)

The investigation's edit trail — who changed which fields, when. Takes `--reverse`, `--limit`,
and `--json` like `cc-notes history`.

### `cc-notes investigation rm ID`

MCP: investigation_rm (id)

Tombstone an investigation. The ref survives until `gc` prunes it.

### JSON investigation shapes

Summary — `investigation list`, `investigation search`, the top-level `search` and `relevant`,
`blame`, and every investigation mutation's acknowledgement, the finding verbs included:

`{"id":string,"title":string,"status":string,"updated_at":rfc3339,"finding_count":int,"open_finding_count":int,"entry_count":int}`.
`id`, `title`, `status`, and `updated_at` are always present; the tallies vanish at zero.
`finding_count` counts every finding and `open_finding_count` only those still `open` — neither
confirmed nor cleared — so a listing shows how many suspects are live without pulling the
findings. The premise, the findings, and the evidence timeline never ride a summary.

Full — `investigation show ID --json`:

`{"id":string,"title":string,"premise":string,"body":string,"status":string,"root_cause":string,"findings":[{"id":string,"text":string,"status":string,"note":string}],"findings_omitted":int,"entries":[{"author":string,"ts":rfc3339,"text":string,"model":string}],"entries_omitted":int,"follow_ups":[id…],"fix_commits":[sha…],"commits":[sha…],"labels":[…],"anchors":[{"kind":string,"value":string}],"superseded_by":[id…],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"closed_at":rfc3339,"closed_by":string,"deleted":bool,"attachments":[…]}`.
`id`, `title`, `status`, `created_at`, and `updated_at` are always present, as are a finding's
`id`, `text`, and `status`. `status` is `open`, `root_caused`, `fixed`, `confirmed`, `exonerated`,
or `abandoned`; a finding's `status` is `open`, `confirmed`, or `cleared`, with `note` carrying the
disposition evidence. `body` is the resolution summary. `fix_commits` names the commits recorded by
`fix`; `commits` is the general commit-link set `blame` unions with `cc-investigation:` trailers.
An investigation anchor never carries a `witness` — investigations have no freshness lifecycle to
witness. `findings` and `entries` each hold their 20 most recent, with `findings_omitted` and
`entries_omitted` counting the older ones; `investigation entry list` reads the complete evidence
timeline back.

`investigation finding list` returns the findings in full,
`[{"id":string,"text":string,"status":string,"note":string}]` — uncapped, and the way to read past
a `show`'s finding cap.

## Plan commands

A plan is the durable record of one approved approach, held **verbatim** in a markdown body —
context, approach, pitfalls, verification — and executed once. Plans are repo-global, resolve by
id prefix, and carry the same optional commit, path, directory, and branch anchors as a note, but
no witness and no freshness lifecycle: a plan is work-shaped, not fact-shaped, and it goes out of
date through its typed status — `draft → approved → executing → done | abandoned`, with `reopen`
returning either terminal to `executing`. `approve` fires only from `draft`, `done` only from
`executing`, and `abandon` from any non-terminal status; `start` and `reopen` are one move into
`executing` under two names, so either accepts `approved`, `done`, or `abandoned`. An illegal
transition is a conflict (exit 4) naming the current and requested status. The tasks that
implement a plan point at it (`task add --plan`, `task edit --plan`), and `plan show` inverts
those pointers into the task roll-up — no downward list is stored. A draft re-approved under the
same title before work starts is edited into that same plan (`plan edit --body`); a genuine
replan once execution has started is its own plan, linked with `plan supersede`: supersession is
an edge, never a status, so a superseded plan keeps the lifecycle status it closed with while
dropping out of `plan list` and `plan search` (tombstoned plans drop out the same way;
`plan show` still reads either back). Every command takes `--json`.

### `cc-notes plan add TITLE [BODY]`

MCP: plan_add (title, body, body_file, approved, labels, commits, paths, dirs, branches)

Record a plan. `BODY` is the plan text, verbatim — positional, `--body`, `--body-file`, or `-`
(stdin) — and it is required: a plan is its body, so an empty body (or an empty `--body-file`) is
a usage error. The plan is born `draft` unless `--approved` records it already approved — the
usual capture, since the text lands at the moment a human approves it. An add whose title, body,
born status, labels, and anchors all match a live non-terminal plan is a duplicate — the existing
record is returned with a warning.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | none | The plan text, verbatim; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--approved` | off | Record the plan already approved instead of draft |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor; repeatable, resolved to a full sha |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--json` | off | Emit JSON |

```console
$ cc-notes plan add "Fix monorepo read performance" --body-file plan.md --path internal/gitobj --label perf
8d2ed23	draft	Fix monorepo read performance
```

### `cc-notes plan list`

MCP: plan_list (status, all, labels, path, commit, dir, branch)

List plans, one lean line each. The default scope is the in-flight set — `draft`, `approved`, and
`executing` — so closed plans drop out of view; superseded and tombstoned plans stay hidden even
under `--all`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--status <csv>` | `draft,approved,executing` | Status filter, comma-separated; mutually exclusive with `--all` |
| `--all` | off | Every status, terminals included |
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--json` | off | Emit JSON |

### `cc-notes plan show ID`

MCP: plan_show (id)

Show one plan: a fixed-order header block (id, status, title, labels, the four anchor kinds,
superseded_by, author, created, updated, started, closed, closed_by, and the derived task
roll-up), then the recorded text verbatim, then the outcome block.

```console
$ cc-notes plan show 8d2ed23
id: 8d2ed23de71b3373fe7e9927a3146dacb4ff7334
status: executing
title: Fix monorepo read performance
labels: perf
commits: -
paths: internal/gitobj
dirs: -
branches: -
superseded_by: -
author: ada <ada@example.com>
created: 2026-07-31T08:29:08Z
updated: 2026-07-31T08:29:19Z
started: 2026-07-31T08:29:19Z
closed: -
closed_by: -
tasks: 9a31718

## Context
status takes 19.8s in the monorepo.

## Approach
1. Memoize ancestor checks in gitobj.
2. Reuse the store across sync rounds.

## Verification
/usr/bin/time -p cc-notes status

outcome:
-
```

### `cc-notes plan edit ID`

MCP: plan_edit (id, title, body, outcome, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches)

Edit a plan's title, recorded text, outcome, labels, or anchors. `--body` is last-writer-wins:
re-approving a revised draft under the same title lands here, overwriting the recorded text, and
every earlier draft survives in `plan history`. That is the revision path — `plan supersede` is
reserved for a genuine replan once execution has started. Passing an empty `--body` is a usage
error (exit 2): a plan is its body, so there is no way to blank it.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New plan text, verbatim; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--outcome <text>` | What executing the plan produced; `-` reads stdin |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--add-commit` / `--rm-commit` | Commit anchor edits; repeatable |
| `--add-path` / `--rm-path` | Path anchor edits; repeatable |
| `--add-dir` / `--rm-dir` | Directory anchor edits; repeatable |
| `--add-branch` / `--rm-branch` | Branch anchor edits; repeatable |
| `--json` | Emit JSON |

### `cc-notes plan approve ID` · `start` · `reopen`

MCP: plan_approve (id)

MCP: plan_start (id)

MCP: plan_reopen (id)

The outcome-free lifecycle verbs. `approve` moves a draft to `approved`; `start` moves an
approved plan to `executing` and stamps `started_at`; `reopen` returns a `done` or `abandoned`
plan to `executing` — the same edge as `start`, from the other side — and clears the close
stamps. Each is legal from exactly the statuses named above; anything else is a conflict (exit
4).

```console
$ cc-notes plan approve 8d2ed23
8d2ed23	approved	Fix monorepo read performance
$ cc-notes plan start 8d2ed23
8d2ed23	executing	Fix monorepo read performance
$ cc-notes plan start 8d2ed23
conflict: illegal status transition: 8d2ed23 cannot go executing→executing
```

### `cc-notes plan done ID` · `abandon`

MCP: plan_done (id, note)

MCP: plan_abandon (id, note)

Close a plan. `done` closes an `executing` plan as done; `abandon` closes from any non-terminal
status — a draft nobody approved, an approved plan overtaken by events, an execution walked away
from. Both stamp `closed_at`/`closed_by` and take an optional `--outcome` recording what
executing the plan actually produced, written in the same commit as the status flip.

| Flag | Default | Meaning |
|------|---------|---------|
| `--outcome <text>` | none | What executing the plan produced; `-` reads stdin |
| `--json` | off | Emit JSON |

```console
$ cc-notes plan done 8d2ed23 --outcome "status 19.8s -> 2.1s on the monorepo"
8d2ed23	done	Fix monorepo read performance
```

### `cc-notes plan comment ID [BODY]`

MCP: plan_comment (id, body)

Append a threaded comment — positional `BODY`, `--body`, or `-` (stdin).

### `cc-notes plan supersede OLD --by NEW`

MCP: plan_supersede (id, by, clear)

Record that plan NEW replaces OLD after a genuine replan, the way `note supersede` does for
notes — a plan revised and re-approved before work starts is edited in place instead, with no
edge. The superseded plan keeps whatever lifecycle status it holds — supersession is an edge, not
a sixth status — and drops out of `plan list` and `plan search`; `plan show` still reads it back,
pointing at its replacement. `--clear` removes the edge.

| Flag | Default | Meaning |
|------|---------|---------|
| `--by <id>` | required | The plan that replaces OLD |
| `--clear` | off | Remove the supersede edge instead of adding it |
| `--json` | off | Emit JSON |

### `cc-notes plan search QUERY`

MCP: plan_search (query, labels, limit, author, path, commit, dir, branch)

Ranked search across plan titles, recorded text, and outcomes. A plan holding more of the query's
words ranks first; then a title match outranks a label match, which outranks a body or outcome match; superseded and tombstoned plans never rank.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--author <actor>` | none | Require author |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--json` | off | Emit JSON |

### `cc-notes plan history ID`

MCP: — (CLI-only: covered by the kind-agnostic history tool)

The plan's edit trail — who changed which fields, when, every earlier body draft included. This is
the only way back to a draft a revision round overwrote. Takes `--reverse`, `--limit`, and
`--json` like `cc-notes history`.

### `cc-notes plan rm ID`

MCP: plan_rm (id)

Tombstone a plan. The ref survives until `gc` prunes it.

### JSON plan shapes

Summary — `plan list`, `plan search`, the top-level `search` and `relevant`, and every plan
mutation's acknowledgement:

`{"id":string,"title":string,"status":string,"updated_at":rfc3339}`.
All four fields are always present. The recorded text, the outcome, and the task roll-up never
ride a summary.

Full — `plan show ID --json`:

`{"id":string,"title":string,"body":string,"status":string,"outcome":string,"labels":[…],"anchors":[{"kind":string,"value":string}],"superseded_by":[id…],"tasks":[id…],"comments":[{"author":string,"ts":rfc3339,"body":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"started_at":rfc3339,"closed_at":rfc3339,"closed_by":string,"deleted":bool}`.
`id`, `title`, `body`, `status`, `created_at`, and `updated_at` are always present. `status` is
`draft`, `approved`, `executing`, `done`, or `abandoned`; `tasks` is the derived roll-up of the
tasks pointing at this plan — inverted at read time, never stored; `started_at` stamps the latest
entry into `executing`, and `closed_at`/`closed_by` are set only while the plan sits in a
terminal status. A plan anchor never carries a `witness` — a plan goes out of date through its
status machine, not a freshness lifecycle.

## Ledger commands

A ledger is a keyed row set an agent refreshes in place from an external system: one row per
tracked unit, keyed by a string the external system already owns — a pull-request number, a
package name, a stack slug. Each row carries a flat map of string fields, resolved field by field
last-write-wins, so two agents writing different fields of one row converge on the union instead
of clobbering each other. Columns are the advisory display order; a row may carry a field no
column names. Ledgers are repo-wide and resolve by id prefix like runbooks, carry the same
optional anchors as a note with no witness and no freshness lifecycle, and are born `active`;
`archive` retires one and every mutating verb on an archived ledger is a conflict (exit 4) until
`activate` restores it. Every command takes `--json`.

`sync` is the refresh path and the reason the kind exists: it writes a whole row set in one
commit, merging each row's named fields into the row already keyed by it, so a field the refresh
does not name — a hold reason an operator typed, the head sha a triage pass last graded — keeps
its value across every refresh that follows. `--prune` removes the rows the set omits, which is
how a unit that left the external system leaves the ledger.

### `cc-notes ledger add TITLE [BODY]`

MCP: ledger_add (title, body, columns, labels, commits, paths, dirs, branches)

Create a ledger. `--column` repeats, in display order; the anchor flags point it at the code it
tracks, exactly as on `note add`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | empty | Description; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--column <name>` | none | Field name in display order; repeatable |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor; repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--json` | off | Emit JSON |

```console
$ cc-notes ledger add "Open PR ledger" --column head --column test_state --column hold_reason
4f1c9ad	active	0	Open PR ledger
```

### `cc-notes ledger list`

MCP: ledger_list (labels, path, commit, dir, branch, all)

List ledgers, one lean line each: short id, status, row count, title. Default hides archived.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--all` | off | Include archived ledgers |
| `--json` | off | Emit JSON |

### `cc-notes ledger show ID`

MCP: ledger_show (id)

Show one ledger: a fixed-order header block (id, title, status, row count, labels, the four anchor
kinds, created, updated, archived), the description, then the rows as a column-aligned table under
the effective column order. `--where` narrows the table to the rows whose fields hold every pair.

| Flag | Default | Meaning |
|------|---------|---------|
| `--where <name>=<value>` | none | Keep only rows holding the pair; repeatable, ANDed |
| `--json` | off | Emit JSON |

```console
$ cc-notes ledger show 4f1c9ad --where test_state=failure
id: 4f1c9ad4e21b3373fe7e9927a3146dacb4ff7334
title: Open PR ledger
status: active
rows: 1
labels: landing
commits: -
paths: -
dirs: -
branches: -
created: 2026-09-16T05:39:12Z
updated: 2026-09-16T05:59:40Z
archived: -

rows:
  key    head       test_state  hold_reason
  21052  e8ad88696  failure     -
```

### `cc-notes ledger activate ID` · `archive ID`

MCP: ledger_activate (id)

MCP: ledger_archive (id)

Move a ledger between `active` and `archived`. Archiving a completed drive's ledger keeps the
record without leaving it in the active listing. Re-running either verb on a ledger already in
that status is a conflict (exit 4).

### `cc-notes ledger edit ID`

MCP: ledger_edit (id, title, body, columns, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches)

Edit a ledger's title, description, column order, labels, or anchors. `--column` replaces the
whole column list. At least one flag is required.

### `cc-notes ledger rm ID`

MCP: ledger_rm (id)

Tombstone a ledger.

### `cc-notes ledger search QUERY`

MCP: ledger_search (query, labels, limit, author, path, commit, dir, branch)

Ranked search across ledger titles, labels, descriptions, row keys, and field values. Returns one
lean line per ledger, same flags as `runbook search`.

### `cc-notes ledger comment ID [BODY]`

MCP: ledger_comment (id, body)

Append a comment to a ledger — the place a hold decision or a routing ruling goes when it is about
the whole register rather than one row.

### `cc-notes ledger history ID`

The op-log of one ledger, newest first, exactly as `runbook history`.

### `cc-notes ledger sync ID`

MCP: ledger_sync (id, rows, prune)

Write a whole row set in one commit. `--file` reads a JSON array of `{"key":string,"fields":{name:
value}}`; `-` reads stdin. Each row's fields merge into the row already keyed by it, so the fields
the call omits keep their value; rows the ledger has never seen are appended in slice order. A
pass that would change nothing writes nothing. A key repeated within one set is refused before
anything is written.

| Flag | Default | Meaning |
|------|---------|---------|
| `--file <path>` | `-` | JSON row array; `-` reads stdin |
| `--prune` | off | Remove every row the set omits |
| `--json` | off | Emit JSON |

```console
$ cc-notes ledger refresh-rows | cc-notes ledger sync 4f1c9ad --prune
4f1c9ad	+3 ~11 -2	92 rows
```

### `cc-notes ledger row set ID|--session` · `row rm ID` · `row list ID`

MCP: ledger_row_set (id, key, fields, replace)

MCP: ledger_row_rm (id, key)

MCP: ledger_row_list (id, where)

The one-row verbs. `row set` writes `--field NAME=VALUE` pairs into the row `--key` names,
inserting the row when the ledger has none; `--replace` drops the fields the call omits instead of
leaving them standing. `row rm` removes one row, and a key the ledger does not carry is not-found
(exit 3). `row list` prints one tab-separated line per row — the key then one cell per column —
narrowed by repeatable `--where NAME=VALUE`.

```console
$ cc-notes ledger row set 4f1c9ad --key 21052 --field hold_reason="waiting on #21020" --field hold_since=2026-09-16T04:10:00Z
4f1c9ad	active	92	Open PR ledger
```

`row set --session` takes no ID: it writes to this agent session's commitments ledger, the active
ledger labelled `session:<id>` for the session id writes stamp (`CC_NOTES_SESSION_ID`, else
`GROK_SESSION_ID`, else `PI_SESSION_ID`, else `CLAUDE_CODE_SESSION_ID`), created as a local ledger on first use. Record a
row whenever you promise something or delegate work; the compaction restore shows every row whose
`status` is not `done` or `dropped`, and a done row's `answers` field names the answer ids it
settles, which then stop restoring too. Close a row only on an observation that proves its `done`
check, never on a merge or a report alone.

```console
$ ccn ledger row set --session --key reply-speed --field item="make side-chat replies fast" --field words='Dec 9 00:20 PT: "test both"' --field owner=side-chat --field done="a reply in under 30 s, measured"
$ ccn ledger row set --session --key reply-speed --field status=done --field answers=f68e697
```

### JSON ledger shapes

Summary — `ledger add`, `ledger edit`, `ledger row set`, and every `ledger list` element:

`{"id":string,"title":string,"status":string,"updated_at":rfc3339,"row_count":int}`.

`ledger sync --json` adds `"added":int,"updated":int,"removed":int` to that summary, so one call
reports what the pass moved without diffing the rows.

Full — `ledger show ID --json`:

`{"id":string,"title":string,"description":string,"status":string,"columns":[string…],"rows":[{"key":string,"fields":{name:value},"position":string,"updated_at":rfc3339,"updated_by":string}],"labels":[…],"anchors":[{"kind":string,"value":string}],"comments":[{"author":string,"ts":rfc3339,"body":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"archived_at":rfc3339,"deleted":bool}`.
`columns` is the effective order — the declared list, or the sorted union of the field names the
rows carry when none was declared. `position` is the fractional index rows sort by; `updated_at`
and `updated_by` on a row are the stamp of that row's most recent write, which is how a row on
hold since a named time is read back. A ledger anchor never carries a `witness`.

## Note commands

Notes are repo-global with optional commit, path, directory, and branch anchors. The `*-label` and
anchor flags are repeatable arrays. Drift, verification, and supersession are first-class: drift is
computed against the recorded witness, and supersession is recorded structurally — a real edge on
the note, not a naming convention you maintain by hand.

A directory anchor covers a subtree: it matches `PATH` in `relevant` for the directory itself or
any file under it, and its witness is the directory's git tree oid, so it drifts when anything in
the subtree changes — a file added, removed, or edited anywhere beneath it.

### `cc-notes note add TITLE [BODY]`

MCP: note_add (title, body, labels, commits, paths, dirs, branches, attach)

Create a note. A note is born verified against `HEAD`: its anchors get a content witness at
creation. `TITLE` is capped at 256 bytes — the title is the one-line fact; anything longer
belongs in `--body`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | empty | Note body; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor; repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--attach <file>` | none | Attach a file (git-lfs); repeatable; valid in flag mode and with `--apply`, rejected with `--checkout` |
| `--checkout` | off | Write a prefilled note buffer (from `TITLE` + anchor flags) to an editable file and print its path |
| `--apply <path>` | off | Create the note from the checked-out file; takes `--attach` |
| `--abort <path>` | off | Discard the checked-out file |
| `--json` | off | Emit JSON |

```console
$ cc-notes note add "Auth tokens expire after 15 minutes" --path services/auth/login.go --label design --body "Refresh client-side before expiry; the API returns 401 with no Retry-After header."
ebba9fb	2026-06-12	design	Auth tokens expire after 15 minutes
```

To draft a longer note as a file, run `cc-notes note add --checkout` — it writes a buffer prefilled
from `TITLE` and the anchor flags you pass alongside it and prints its path — fill in the body, then
`cc-notes note add --apply <path>`. `TITLE` is optional with `--checkout`; the buffer's `title`
field or a leading `# ` heading supplies it. `--body` and `--attach` are rejected with `--checkout`
(the buffer is the body), but `--apply` takes `--attach <file>` to ingest artifacts in the same
create transaction. The created note is born verified, the same as a flag-driven `note add`.

### `cc-notes note edit ID`

MCP: note_edit (id, title, body, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches, attach, replace, rm_attachments)

Edit a note. Title and body replace; anchors, labels, and attachments add or remove individually.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New body; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--add-commit` / `--rm-commit <sha>` | Add or remove a commit anchor; repeatable |
| `--add-path` / `--rm-path <path>` | Add or remove a path anchor; repeatable |
| `--add-dir` / `--rm-dir <dir>` | Add or remove a directory anchor; repeatable |
| `--add-branch` / `--rm-branch <branch>` | Add or remove a branch anchor; repeatable |
| `--attach <file>` | Attach a file to the existing note (git-lfs); repeatable |
| `--replace` | Allow `--attach` to overwrite a live attachment of the same name |
| `--rm-attachment <name>` | Drop an attachment by name; repeatable |
| `--checkout` | Write the note to an editable Markdown file and print its path |
| `--apply` | Apply the edits from the checked-out file |
| `--abort` | Discard the checked-out file |
| `--json` | Emit JSON |

Editing as a file is the natural path when you want to revise the body with your normal file
tools instead of passing `--body`: `--checkout` renders the note to a Markdown+frontmatter file
and prints its path, you edit that file, then `--apply` diffs it against the checked-out version
and commits only what changed. `--checkout` / `--apply` / `--abort` are mutually exclusive and
cannot be combined with the content flags above. `--attach` attaches to a note that already exists;
a name that collides with a live attachment needs `--replace`.

```console
$ path=$(cc-notes note edit ebba9fb --checkout)
$ $EDITOR "$path"          # or any Read/Write tooling
$ cc-notes note edit ebba9fb --apply
```

### `cc-notes note verify ID`

MCP: note_verify (id)

Record that the note is still true as of now, refreshing the witness against the current content
of its anchors. This is how a note re-earns "fresh" after `note review` flags it.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes note verify ebba9fb
ebba9fb	2026-06-16	design	Auth tokens expire after 15 minutes
```

### `cc-notes note supersede OLD --by NEW`

MCP: note_supersede (id, by, clear)

Record that `NEW` replaces `OLD`. `OLD` drops from default listings and points at `NEW`; history
is preserved. `--clear` undoes the edge.

| Flag | Default | Meaning |
|------|---------|---------|
| `--by <id>` | (required) | The replacement note |
| `--clear` | off | Remove the supersede edge |
| `--json` | off | Emit JSON |

```console
$ cc-notes note supersede ebba9fb --by 7a3f10c
ebba9fb	2026-06-16	design	Auth tokens expire after 15 minutes
```

### `cc-notes note expire ID`

MCP: note_expire (id, note, clear)

Flag a note out-of-date by hand — an agent-asserted verdict for a note you know is no longer
accurate but have no replacement for yet. The note surfaces in `note review` as `EXPIRED`, which
takes precedence over every computed verdict. It stays in `note list`; clear the flag with
`note verify` (which re-confirms it true) or `note expire --clear`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--reason <text>` | empty | Why it is out-of-date; `-` reads stdin |
| `--clear` | off | Remove the expired flag |
| `--json` | off | Emit JSON |

```console
$ cc-notes note expire ebba9fb --reason "tokens now live 30 minutes"
ebba9fb	2026-06-16	design	Auth tokens expire after 15 minutes
```

### `cc-notes note review`

MCP: note_review (stale_after, drift, unverified, expired)

Surface notes needing attention, each with a verdict appended to the lean line. Precedence is
`EXPIRED > UNVERIFIED > DRIFTED > HISTORY-UNAVAILABLE > STALE`: manually expired, never verified,
proven anchor drift, commit reachability unknown because the checkout's history is shallow,
or verified too long ago. Broken supersede edges report `DANGLING` separately.
The `--drift` filter omits `HISTORY-UNAVAILABLE`; `status` omits it from `needs_review` totals.
Proven path or directory drift still takes precedence over missing history.

| Flag | Default | Meaning |
|------|---------|---------|
| `--stale-after <dur>` | (config default) | Staleness threshold |
| `--drift` | off | Limit to drifted notes |
| `--unverified` | off | Limit to never-verified notes |
| `--expired` | off | Limit to expired notes |
| `--json` | off | Emit JSON |

```console
$ cc-notes note review
ebba9fb	2026-06-12	design	Auth tokens expire after 15 minutes	DRIFTED
```

### `cc-notes note list`

MCP: note_list (labels, path, commit, dir, branch, all, include_superseded, full, limit)

List notes, most recently updated first. Default drops superseded and tombstoned notes.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--all` | off | Include tombstoned notes |
| `--include-superseded` | off | Include superseded notes |
| `--full` | off | Emit each stored note (body, `created_at`, forward `superseded_by`) instead of its summary, from the same single listing; requires `--json`. Omits the reverse `supersedes`, `live_head`, `drift`, and attachments that `show` derives |
| `--limit N` | `0` (all) | Keep the N most recently updated matches |
| `--json` | off | Emit JSON |

### `cc-notes note search QUERY`

MCP: note_search (query, labels, limit, author, path, dir, branch, commit)

Ranked full-text search (more of the query's words first, then title > labels > body, with a recency boost), bounded and scopable.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--author <user>` | none | Require author |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--commit <sha>` | none | Require commit anchor |
| `--json` | off | Emit JSON |

```console
$ cc-notes note search "token expiry" --label design
ebba9fb	2026-06-12	design	Auth tokens expire after 15 minutes
```

### `cc-notes note show ID`

MCP: note_show (id)

Show one note: a fixed-order header block (id, title, tags, anchors, author, created, updated,
verified_at/by, superseded_by, supersedes, drift verdict) then the body after a blank line.
`supersedes` is the computed reverse index of `superseded_by`; `--json` carries it too, alongside
`live_head`, the transitive end of the supersede chain.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### `cc-notes note rm ID`

MCP: note_rm (id)

Tombstone a note. It drops out of listings; history survives.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### JSON note shapes

Summary — `note list`, `note search`, `note review`, the top-level `search` and `relevant`, and
every note mutation's acknowledgement:

`{"id":string,"title":string,"tags":[…],"author":string,"updated_at":rfc3339,"verified_commit":sha,"drift":string,"stale_reason":string}`.
`id`, `title`, and `updated_at` are always present. `stale_reason` is the reason recorded by
`note expire`, absent until then, so a listing says why a note was retired without a second call.
`verified_commit` is the HEAD the note was last checked against — the diff base for what changed
under a drifted note, so a drift warning names it without a second call.
`drift` is the computed verdict and is absent
when the note is fresh — or when the command computed no verdict at all, which is the case for
`note list`, `note search`, and the top-level `search`. `note review`, `relevant`, and every
mutation's acknowledgement do compute it. The body never rides a summary.

Full — `note show ID --json`:

`{"id":string,"title":string,"body":string,"tags":[…],"anchors":[{"kind":string,"value":string,"witness":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"verified_at":rfc3339,"verified_by":string,"verified_commit":sha,"superseded_by":[id,…],"supersedes":[id,…],"live_head":[id,…],"drift":string,"deleted":bool,"stale_at":rfc3339,"stale_by":string,"stale_reason":string,"attachments":[{"name":string,"oid":string,"size":int,"present":bool}]}`.
`id`, `title`, `created_at`, and `updated_at` are always present, as are an attachment's `name`,
`oid`, and `present`. `drift` is the computed verdict, absent when fresh; `verified_commit` is the
HEAD the note was last checked against; an anchor carrying no content witness omits `witness`. A
note's history is not append-only, so a `show` caps nothing.

The three supersede fields are all id arrays. `superseded_by` lists every replacement — a note can
be superseded by more than one — `supersedes` is its reverse index, and `live_head` walks the
chain transitively to the notes that terminate it, which is what a reader of a superseded note
should read instead. `live_head` is absent when the note is current, and also when the chain
cycles or ends at a tombstone, which `drift` reports as `DANGLING`.

## Answer commands

An answer keeps a user's reply with its question. It carries the same optional commit, path,
directory, and branch anchors as a note, with the same drift, verification, supersession, and
expiry lifecycle. The `--label` and anchor flags are repeatable arrays.

The title is the question, clamped to the CLI's 256-byte title cap. The body holds the chosen
reply on its first line; for `multiSelect`, join the selected labels with `, `. If the title was
clamped, add `Question: <full question text>` on a later body line. Optional `Options: a | b | c`
and `Notes: <user annotation text>` lines preserve the offered labels and annotation. Supply
exactly one `scope:durable` or `scope:ephemeral` label, plus `header:<text>` when present. Capture
anchors include the current branch and up to 10 repo-relative paths the session read or edited.

A directory anchor covers a subtree exactly as it does for a note. It matches `PATH` in
`relevant` for the directory or any file under it. Its witness is the directory's git tree oid,
so it drifts when anything beneath it changes. The lean line has the note's fields:
`<short7-id>` `<YYYY-MM-DD updated, UTC>` `<labels csv|->` `<title>`, tab-separated.

### `cc-notes answer add TITLE [BODY]`

MCP: answer_add (title, body, retrieval_text, labels, commits, paths, dirs, branches, attach)

Create an answer. Like a note, an answer is born verified against `HEAD`: its anchors get a
content witness at creation. Use the question as `TITLE`, clamped to 256 bytes, and retain its
full text on a `Question:` body line when clamped. The same cap applies to `edit --title`.

A long body is easier to write as a file than to pass through `--body`. `--checkout` writes a
prefilled frontmatter buffer under `<git-common-dir>/cc-notes/edit/`, seeded with the `TITLE`
and the anchor flags you pass alongside it (commit anchors resolved to full SHAs), and prints
its path. Write the body into that buffer below the frontmatter, then `--apply <path>` creates
the answer, born verified. `TITLE` is optional with `--checkout`; the buffer's `title` field or
a leading `# ` heading supplies it. `--body` and `--attach` are rejected with `--checkout`
(the buffer is the body), but `--apply` takes `--attach <file>` to attach artifacts in the same
create transaction.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | empty | Answer body; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--retrieval-text <text>` | empty | Typo-fixed restatement of the question and answer used for matching |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor; repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--attach <file>` | none | Attach a file (git-lfs); repeatable; valid in flag mode and with `--apply`, rejected with `--checkout` |
| `--checkout` | off | Write a prefilled answer buffer (from `TITLE` and anchor flags) to an editable file and print its path |
| `--apply <path>` | off | Create the answer from the checked-out file; takes `--attach` |
| `--abort <path>` | off | Discard the checked-out file |
| `--json` | off | Emit JSON |

Check out an answer, write its body, and apply it, attaching an artifact in the same step:

```console
$ p=$(cc-notes answer add "Which callers must future changes support?" --checkout \
    --branch main --path internal/api/client.go --label scope:durable)
$ $EDITOR "$p"
$ cc-notes answer add --apply "$p" --attach caller-inventory.txt
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?
```

A short body goes inline instead, straight through `--body` (`-` reads stdin):

```console
$ cc-notes answer add --branch main --path internal/api/client.go --label scope:durable \
    --body "Current callers only" -- "Which callers must future changes support?"
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?
```

### `cc-notes answer edit ID`

MCP: answer_edit (id, title, body, retrieval_text, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches, attach, replace, rm_attachments)

Edit an answer; at least one flag is required. Title and body replace; anchors, labels, and
attachments add or remove individually. The 256-byte title cap applies to `--title`. Use `edit`
to correct the record; a changed user choice gets a new answer and a supersession edge.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New body; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--retrieval-text <text>` | New typo-fixed restatement of the question and answer used for matching |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--add-commit` / `--rm-commit <sha>` | Add or remove a commit anchor; repeatable |
| `--add-path` / `--rm-path <path>` | Add or remove a path anchor; repeatable |
| `--add-dir` / `--rm-dir <dir>` | Add or remove a directory anchor; repeatable |
| `--add-branch` / `--rm-branch <branch>` | Add or remove a branch anchor; repeatable |
| `--attach <file>` | Attach a file to the existing answer (git-lfs); repeatable |
| `--replace` | Allow `--attach` to overwrite a live attachment of the same name |
| `--rm-attachment <name>` | Drop an attachment by name; repeatable |
| `--checkout` | Write the answer to an editable Markdown file and print its path |
| `--apply` | Apply the edits from the checked-out file |
| `--abort` | Discard the checked-out file |
| `--json` | Emit JSON |

For file-based edits, `--checkout` renders the answer to a Markdown+frontmatter file and prints
its path. Edit that file with your normal tools, then `--apply` diffs it against the checked-out
version and commits only what changed, including concurrent edits to fields you left alone.
`--checkout` / `--apply` / `--abort` are mutually exclusive and cannot be combined with the
content flags above. `--attach` attaches to an answer that already exists; a name that collides
with a live attachment needs `--replace`.

```console
$ answer_path=$(cc-notes answer edit 8d2ed23 --checkout)
$ $EDITOR "$answer_path"
$ cc-notes answer edit 8d2ed23 --apply
```

### `cc-notes answer verify ID`

MCP: answer_verify (id)

Record that the answer still holds, refreshing the witness against the current content of its
anchors at `HEAD`. This restores freshness after `answer review` flags it.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes answer verify 8d2ed23
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?
```

### `cc-notes answer supersede OLD --by NEW`

MCP: answer_supersede (id, by, clear)

Record that `NEW` replaces `OLD`. `OLD` drops from default listings and points at `NEW`; history
is preserved. `--clear` undoes the edge.

| Flag | Default | Meaning |
|------|---------|---------|
| `--by <id>` | (required) | The replacement answer |
| `--clear` | off | Remove the supersede edge |
| `--json` | off | Emit JSON |

```console
$ cc-notes answer supersede 8d2ed23 --by 357f361
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?
```

### `cc-notes answer expire ID`

MCP: answer_expire (id, note, clear)

Flag an answer out-of-date by hand when its premise fails and no replacement exists.
The answer surfaces in `answer review` as `EXPIRED`, which takes precedence over every computed
verdict. It stays in `answer list`; clear the flag with `answer verify` (which re-confirms it)
or `answer expire --clear`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--reason <text>` | empty | Why it is out-of-date |
| `--clear` | off | Remove the expired flag |
| `--json` | off | Emit JSON |

```console
$ cc-notes answer expire 8d2ed23 --reason "The caller set has changed"
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?
```

### `cc-notes answer review`

MCP: answer_review (stale_after, drift, unverified, expired)

Surface answers needing attention, each with a verdict appended to the lean line. Precedence is
`EXPIRED > UNVERIFIED > DRIFTED > HISTORY-UNAVAILABLE > STALE`: manually expired, never verified,
proven anchor drift, commit reachability unknown because the checkout's history is shallow,
or verified too long ago. Broken supersede edges report `DANGLING` separately.
The `--drift` filter omits `HISTORY-UNAVAILABLE`; `status` omits it from `needs_review` totals.

| Flag | Default | Meaning |
|------|---------|---------|
| `--stale-after <dur>` | (config default) | Staleness threshold |
| `--drift` | off | Limit to drifted answers |
| `--unverified` | off | Limit to never-verified answers |
| `--expired` | off | Limit to expired answers |
| `--json` | off | Emit JSON |

```console
$ cc-notes answer review
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?	DRIFTED
```

### `cc-notes answer list`

MCP: answer_list (labels, path, commit, dir, branch, all, include_superseded, full, limit)

List answers, most recently updated first. Default drops superseded and tombstoned answers.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--all` | off | Include tombstoned answers |
| `--include-superseded` | off | Include superseded answers |
| `--full` | off | Emit each stored answer (body, `created_at`, forward `superseded_by`) instead of its summary, from the same single listing; requires `--json`. Omits the reverse `supersedes`, `live_head`, `drift`, and attachments that `show` derives |
| `--limit N` | `0` (all) | Keep the N most recently updated matches |
| `--json` | off | Emit JSON |

### `cc-notes answer match TEXT`

MCP: answer_match (text, labels, limit)

Rank live, unexpired answers against TEXT with Okapi BM25 over each answer's question, labels, and
body; `-` reads stdin. Answers with score 0 never appear, and ties break deterministically by
newest update then id. Answers that are expired or superseded never match.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit N` | `5` | Maximum results |
| `--json` | off | Emit JSON: the answer summary plus `score` |

### `cc-notes answer search QUERY`

MCP: answer_search (query, labels, limit, author, path, dir, branch, commit, phrase)

Ranked search across answer titles, labels, and bodies (more of the query's words first, then
title > labels > body, ties broken by
recency). The flags below set the scope and result limit.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--author <user>` | none | Require author |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--commit <sha>` | none | Require commit anchor |
| `--phrase` | off | Match query as a single literal substring |
| `--json` | off | Emit JSON |

```console
$ cc-notes answer search "callers" --label scope:durable
8d2ed23	2026-06-23	scope:durable	Which callers must future changes support?
```

### `cc-notes answer show ID`

MCP: answer_show (id)

Show one answer: a fixed-order header block (id, title, tags, anchors, author, created, updated,
`verified_at`/`verified_by`, `superseded_by`, `supersedes`, drift verdict) then the body after a blank line.
`supersedes` is the computed reverse index of `superseded_by`; `--json` carries it too, alongside
`live_head`, the transitive end of the supersede chain.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes answer show 8d2ed23
id: 8d2ed236cdfff653f6879fb31183f53087457120
title: Which callers must future changes support?
tags: scope:durable
commits: -
paths: internal/api/client.go
dirs: -
branches: main
author: ada <ada@example.com>
created: 2026-06-23T09:48:55Z
updated: 2026-06-23T09:48:55Z
verified_at: 2026-06-23T09:48:55Z
verified_by: ada <ada@example.com>
superseded_by: -
supersedes: -
drift: -

Current callers only
```

### `cc-notes answer rm ID`

MCP: answer_rm (id)

Tombstone an answer. It drops out of listings; history survives.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### JSON answer shapes

The full record has the note's shape. The summary adds `body` after `title`, so a listing
includes the question and reply together. Neither shape has a `when` property.

Summary — `answer list`, `answer search`, `answer review`, the top-level `search` and `relevant`,
and every answer mutation's acknowledgement:

`{"id":string,"title":string,"body":string,"retrieval_text":string,"tags":[…],"author":string,"updated_at":rfc3339,"verified_commit":sha,"superseded_by":[id,…],"drift":string,"stale_at":rfc3339,"stale_reason":string}`.
The summary keeps the chosen reply and any `Question:`, `Options:`, and `Notes:` lines in `body`.
`id`, `title`, and `updated_at` are always present. `verified_commit`, `drift`, and `stale_reason`
follow the note-summary rules: `answer list`, `answer search`, and the top-level `search` compute
no drift verdict; `answer review`, `relevant`, and mutation acknowledgements do.
`stale_at` is present on every summary of an expired answer, including `answer list` rows.

Full — `answer show ID --json`:

`{"id":string,"title":string,"body":string,"retrieval_text":string,"tags":[…],"anchors":[{"kind":string,"value":string,"witness":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"verified_at":rfc3339,"verified_by":string,"verified_commit":sha,"superseded_by":[id,…],"supersedes":[id,…],"live_head":[id,…],"drift":string,"deleted":bool,"stale_at":rfc3339,"stale_by":string,"stale_reason":string,"attachments":[{"name":string,"oid":string,"size":int,"present":bool}]}`.
`retrieval_text` is omitted when unset and never replaces `body` in plain `answer show`.
The always-present fields, the `drift` rules, the `witness` rule, and the three supersede arrays
match the note shape. The expiry fields `stale_at`/`stale_by`/`stale_reason` stay absent until
`answer expire` sets them, and `answer verify` or `answer expire --clear` clears them again.

## Doc commands

Docs are the long-form sibling of notes: a multi-paragraph internal write-up or agent handoff —
the prose that would otherwise sit in a loose `.md` — addressed and kept fresh the same way a note
is. A doc carries the same optional commit, path, directory, and branch anchors and the same
first-class drift, verification, supersession, and expiry lifecycle, plus one extra field: a
free-text `when` trigger that records the situation in which the doc is worth reading. The `--label`
and anchor flags are repeatable arrays.

A directory anchor covers a subtree exactly as it does for a note: it matches `PATH` in `relevant`
for the directory or any file under it, and its witness is the directory's git tree oid, so it
drifts when anything beneath it changes. The `when` trigger is surfaced verbatim — on the lean
line, in `relevant`, and in `--json` — so an agent can scan it without opening the body.

### `cc-notes doc add TITLE [BODY]`

MCP: doc_add (title, body, when, labels, commits, paths, dirs, branches, attach)

Create a doc. Like a note, a doc is born verified against `HEAD`: its anchors get a content
witness at creation. `TITLE` is a short handle, capped at 256 bytes (the same cap applies to every
`add` and `edit --title`); the content goes in `--body`, the `--checkout` file, or an attachment.
A doc with no body and no attachment is rejected — a doc *is* its body.

A long body is easier to write as a file than to pass through `--body`. `--checkout` writes a
**prefilled** frontmatter buffer under `<git-common-dir>/cc-notes/edit/` — seeded with the `TITLE`,
the `--when` trigger, and the anchor flags you pass alongside it (commit anchors resolved to full
SHAs) — and prints its path. Write the body into that buffer below the frontmatter, then
`--apply <path>` creates the doc, born verified. `TITLE` is optional with `--checkout`; the buffer's
`title` field or a leading `# ` heading supplies it. `--body` and `--attach` are rejected with
`--checkout` (the buffer is the body), but `--apply` takes `--attach <file>` to ingest artifacts in
the same create transaction.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--body <text>` | required unless `--attach` is given | Doc body; positional `BODY` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--when <text>` | empty | Free-text "read this when…" trigger, surfaced verbatim |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor; repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--attach <file>` | none | Attach a file (git-lfs); repeatable; valid in flag mode and with `--apply`, rejected with `--checkout` |
| `--checkout` | off | Write a prefilled doc buffer (from `TITLE` + `--when`/anchor flags) to an editable file and print its path |
| `--apply <path>` | off | Create the doc from the checked-out file; takes `--attach` |
| `--abort <path>` | off | Discard the checked-out file |
| `--json` | off | Emit JSON |

Check out a long doc, write its body, and apply it — attaching an artifact in the same step:

```console
$ p=$(cc-notes doc add "How auth token refresh works" --checkout \
    --when "before touching token refresh or the 401 retry path" --dir internal/auth --label design)
$ # write the body into "$p" below the frontmatter with your file tools
$ cc-notes doc add --apply "$p" --attach refresh-sequence.svg
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path
```

A short body goes inline instead, straight through `--body` (`-` reads stdin):

```console
$ cc-notes doc add "How auth token refresh works" --dir internal/auth --label design \
    --when "before touching token refresh or the 401 retry path" \
    --body "Refresh client-side before expiry; the API returns 401 with no Retry-After header."
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path
```

### `cc-notes doc edit ID`

MCP: doc_edit (id, title, body, append, when, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches, attach, replace, rm_attachments)

Edit a doc — at least one flag is required. Title, body, and the `when` trigger replace; anchors,
labels, and attachments add or remove individually. The 256-byte title cap applies to `--title`. A
doc is its body, so `--body ""` is rejected on its own — but an edit that also carries `--attach`
may blank it, leaving an attach-only doc, mirroring a flag-mode `add`. `--append` adds a paragraph
to the end of the body as it stands when the edit lands, so two agents appending at once both keep
their text; it excludes `--body` and records an ordinary body edit in `history`.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--body <text>` | New body; `-` reads stdin |
| `--body-file <file>` | Read `--body` from this file; `-` reads stdin |
| `--append <text>` | Add a paragraph to the end of the body; `-` reads stdin |
| `--append-file <file>` | Read `--append` from this file; `-` reads stdin |
| `--when <text>` | New "read this when…" trigger |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--add-commit` / `--rm-commit <sha>` | Add or remove a commit anchor; repeatable |
| `--add-path` / `--rm-path <path>` | Add or remove a path anchor; repeatable |
| `--add-dir` / `--rm-dir <dir>` | Add or remove a directory anchor; repeatable |
| `--add-branch` / `--rm-branch <branch>` | Add or remove a branch anchor; repeatable |
| `--attach <file>` | Attach a file to the existing doc (git-lfs); repeatable |
| `--replace` | Allow `--attach` to overwrite a live attachment of the same name |
| `--rm-attachment <name>` | Drop an attachment by name; repeatable |
| `--checkout` | Write the doc to an editable Markdown file and print its path |
| `--apply` | Apply the edits from the checked-out file |
| `--abort` | Discard the checked-out file |
| `--json` | Emit JSON |

A doc's body is usually long, so editing it as a file is often easier than `--body`: `--checkout`
renders the doc to a Markdown+frontmatter file and prints its path, you edit that file with your
normal tools, then `--apply` diffs it against the checked-out version and commits only what
changed — including concurrent edits to fields you left alone. `--checkout` / `--apply` /
`--abort` are mutually exclusive and cannot be combined with the content flags above. `--attach`
attaches to a doc that already exists; a name that collides with a live attachment needs
`--replace`.

```console
$ path=$(cc-notes doc edit 62208d7 --checkout)
$ $EDITOR "$path"          # or any Read/Write tooling
$ cc-notes doc edit 62208d7 --apply
```

### `cc-notes doc verify ID`

MCP: doc_verify (id)

Record that the doc is still true as of now, refreshing the witness against the current content of
its anchors at `HEAD`. This is how a doc re-earns "fresh" after `doc review` flags it.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes doc verify 62208d7
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path
```

### `cc-notes doc supersede OLD --by NEW`

MCP: doc_supersede (id, by, clear)

Record that `NEW` replaces `OLD`. `OLD` drops from default listings and points at `NEW`; history
is preserved. `--clear` undoes the edge.

| Flag | Default | Meaning |
|------|---------|---------|
| `--by <id>` | (required) | The replacement doc |
| `--clear` | off | Remove the supersede edge |
| `--json` | off | Emit JSON |

```console
$ cc-notes doc supersede 62208d7 --by 7a3f10c
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path
```

### `cc-notes doc expire ID`

MCP: doc_expire (id, note, clear)

Flag a doc out-of-date by hand — an agent-asserted verdict for a doc you know is no longer accurate
but have no replacement for yet. The doc surfaces in `doc review` as `EXPIRED`, which takes
precedence over every computed verdict. It stays in `doc list`; clear the flag with `doc verify`
(which re-confirms it true) or `doc expire --clear`.

| Flag | Default | Meaning |
|------|---------|---------|
| `--reason <text>` | empty | Why it is out-of-date |
| `--clear` | off | Remove the expired flag |
| `--json` | off | Emit JSON |

```console
$ cc-notes doc expire 62208d7 --reason "tokens now live 30 minutes"
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path
```

### `cc-notes doc review`

MCP: doc_review (stale_after, drift, unverified, expired)

Surface docs needing attention, each with a verdict appended to the lean line. Precedence is
`EXPIRED > UNVERIFIED > DRIFTED > HISTORY-UNAVAILABLE > STALE`: manually expired, never verified,
proven anchor drift, commit reachability unknown because the checkout's history is shallow,
or verified too long ago. Broken supersede edges report `DANGLING` separately.
The `--drift` filter omits `HISTORY-UNAVAILABLE`; `status` omits it from `needs_review` totals.

| Flag | Default | Meaning |
|------|---------|---------|
| `--stale-after <dur>` | (config default) | Staleness threshold |
| `--drift` | off | Limit to drifted docs |
| `--unverified` | off | Limit to never-verified docs |
| `--expired` | off | Limit to expired docs |
| `--json` | off | Emit JSON |

```console
$ cc-notes doc review
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path	DRIFTED
```

### `cc-notes doc list`

MCP: doc_list (labels, path, commit, dir, branch, all, include_superseded, full, limit)

List docs, most recently updated first. Default drops superseded and tombstoned docs.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--all` | off | Include tombstoned docs |
| `--include-superseded` | off | Include superseded docs |
| `--full` | off | Emit each stored doc (body, `created_at`, forward `superseded_by`) instead of its summary, from the same single listing; requires `--json`. Omits the reverse `supersedes`, `live_head`, `drift`, and attachments that `show` derives |
| `--limit N` | `0` (all) | Keep the N most recently updated matches |
| `--json` | off | Emit JSON |

### `cc-notes doc search QUERY`

MCP: doc_search (query, labels, limit, author, path, dir, branch, commit)

Ranked search across doc titles, labels, and bodies (more of the query's words first, then
title > labels > body, ties broken by
recency), bounded and scopable.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--author <user>` | none | Require author |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--commit <sha>` | none | Require commit anchor |
| `--json` | off | Emit JSON |

```console
$ cc-notes doc search "token refresh" --label design
62208d7	2026-06-23	design	How auth token refresh works	before touching token refresh or the 401 retry path
```

### `cc-notes doc show ID`

MCP: doc_show (id)

Show one doc: a fixed-order header block (id, title, when, tags, anchors, author, created, updated,
verified_at/by, superseded_by, supersedes, drift verdict) then the body after a blank line. The
`when` trigger sits on its own line right after the title. `supersedes` is the computed reverse
index of `superseded_by`; `--json` carries it too, alongside `live_head`, the transitive end of
the supersede chain.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes doc show 62208d7
id: 62208d76cdfff653f6879fb31183f53087457120
title: How auth token refresh works
when: before touching token refresh or the 401 retry path
tags: design
commits: -
paths: -
dirs: internal/auth
branches: -
author: ada <ada@example.com>
created: 2026-06-23T09:48:55Z
updated: 2026-06-23T09:48:55Z
verified_at: 2026-06-23T09:48:55Z
verified_by: ada <ada@example.com>
superseded_by: -
supersedes: -
drift: -

Refresh client-side before expiry; the API returns 401 with no Retry-After header.
```

### `cc-notes doc rm ID`

MCP: doc_rm (id)

Tombstone a doc. It drops out of listings; history survives.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### JSON doc shapes

Both shapes are the note's plus `when`, the free-text trigger, placed right after `title` in the
summary and right after `body` in the full record. `when` is absent when unset.

Summary — `doc list`, `doc search`, `doc review`, the top-level `search` and `relevant`, and every
doc mutation's acknowledgement:

`{"id":string,"title":string,"when":string,"tags":[…],"author":string,"updated_at":rfc3339,"verified_commit":sha,"drift":string,"stale_reason":string}`.
The summary keeps `when` — the field a reader selects on — so a listing settles whether a doc
applies without a second call, and `stale_reason` the same way for a retired one. The body still
needs `doc show`.

Full — `doc show ID --json`:

`{"id":string,"title":string,"body":string,"when":string,"tags":[…],"anchors":[{"kind":string,"value":string,"witness":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"verified_at":rfc3339,"verified_by":string,"verified_commit":sha,"superseded_by":[id,…],"supersedes":[id,…],"live_head":[id,…],"drift":string,"deleted":bool,"stale_at":rfc3339,"stale_by":string,"stale_reason":string,"attachments":[{"name":string,"oid":string,"size":int,"present":bool}]}`.
The always-present fields, the `drift` rules, the `witness` rule, and the three supersede arrays
match the note shape. The
agent-asserted expiry fields `stale_at`/`stale_by`/`stale_reason` stay absent until `doc expire`
sets them, and `doc verify` or `doc expire --clear` clears them again.

## Log commands

Logs are append-only chronological journals — an incident timeline, a rollout log, a debugging
session — addressed and anchored the same way a doc is, but with no freshness lifecycle. A log
carries the same optional commit, path, directory, and branch anchors and floats into `relevant`
exactly like a doc, but it has no verify, supersede, expire, or review machinery: an append-only
record never claims current truth, so it never drifts. Each entry is appended once and is then
immutable — its author and timestamp come from the carrying commit, and nothing ever edits or
reorders it. The `--label` and anchor flags are repeatable arrays.

A directory anchor covers a subtree exactly as it does for a note, answer, or doc: it matches `PATH` in
`relevant` for the directory or any file under it.

### `cc-notes log add TITLE [BODY]`

MCP: log_add (title, text, labels, commits, paths, dirs, branches, attach)

Create a log. A log has no witness and no drift to track, so it is not born verified the way a note
or doc is. Seed an optional first entry from the positional `BODY`, `--entry`, or `-` (stdin);
the entry is recorded as a separate append so its author and timestamp are honest.

| Flag | Default | Meaning |
|------|---------|---------|
| `--title <text>` | none | `TITLE` as a flag; a different positional `TITLE` alongside it is a usage error |
| `--entry <text>` | none | Record a first entry; positional `BODY` and `-` (stdin) are equivalent |
| `--entry-file <file>` | none | Read `--entry` from this file; `-` reads stdin; mutually exclusive with `--entry` |
| `--attach <file>` | none | Attach a file (git-lfs); repeatable |
| `--label <label>` | none | Label; repeatable |
| `--commit <sha>` | none | Commit anchor; repeatable |
| `--path <path>` | none | Path anchor; repeatable |
| `--dir <dir>` | none | Directory anchor covering a subtree; repeatable |
| `--branch <branch>` | none | Branch anchor; repeatable |
| `--json` | off | Emit JSON |

```console
$ cc-notes log add "Auth rollout" --dir internal/auth --label ops --entry "flipped to 5%"
3d91f0a	2026-06-23	ops	Auth rollout
```

### `cc-notes log append ID [TEXT]`

MCP: log_append (id, text, attach, replace)

Append one entry to a log. The text comes from the positional `TEXT`, `--entry`, or `-` (stdin) —
exactly one source, matching `log add --entry`. The author and timestamp are taken from the
commit, and existing entries stay immutable; this is the only way an entry is ever added.

| Flag | Default | Meaning |
|------|---------|---------|
| `--entry <text>` | none | Entry text; mutually exclusive with the positional and `-` |
| `--entry-file <file>` | none | Read `--entry` from this file; `-` reads stdin; mutually exclusive with `--entry` |
| `--attach <file>` | none | Attach a file to the log (git-lfs); repeatable |
| `--replace` | off | Allow `--attach` to overwrite a live attachment of the same name |
| `--json` | off | Emit JSON |

```console
$ cc-notes log append 3d91f0a "ramped to 50%"
3d91f0a	2026-06-23	ops	Auth rollout
$ echo "ramped to 100%" | cc-notes log append 3d91f0a -
3d91f0a	2026-06-23	ops	Auth rollout
```

### `cc-notes log edit ID`

MCP: log_edit (id, title, add_labels, rm_labels, add_paths, rm_paths, add_dirs, rm_dirs, add_commits, rm_commits, add_branches, rm_branches, rm_attachments)

Edit a log's title, labels, anchors, and attachments — at least one flag is required. Entries are
never editable here; append a new entry with `log append` instead.

| Flag | Meaning |
|------|---------|
| `--title <text>` | New title |
| `--add-label` / `--rm-label <label>` | Add or remove a label; repeatable |
| `--add-commit` / `--rm-commit <sha>` | Add or remove a commit anchor; repeatable |
| `--add-path` / `--rm-path <path>` | Add or remove a path anchor; repeatable |
| `--add-dir` / `--rm-dir <dir>` | Add or remove a directory anchor; repeatable |
| `--add-branch` / `--rm-branch <branch>` | Add or remove a branch anchor; repeatable |
| `--rm-attachment <name>` | Remove an attachment by name; repeatable |
| `--json` | Emit JSON |

### `cc-notes log list`

MCP: log_list (labels, path, commit, dir, branch, all)

List logs. Default drops tombstoned logs.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--commit <sha>` | none | Require commit anchor |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--all` | off | Include tombstoned logs |
| `--json` | off | Emit JSON |

### `cc-notes log search QUERY`

MCP: log_search (query, labels, limit, author, path, dir, branch, commit)

Ranked search across log titles, labels, and entry text (more of the query's words first, then
title > labels > entries, ties broken by
recency), bounded and scopable.

| Flag | Default | Meaning |
|------|---------|---------|
| `--label <label>` | none | Require label; repeatable, ANDed |
| `--limit <N>` | `20` | Maximum results; 0 = all |
| `--author <user>` | none | Require author |
| `--path <path>` | none | Require path anchor |
| `--dir <dir>` | none | Require directory anchor |
| `--branch <branch>` | none | Require branch anchor |
| `--commit <sha>` | none | Require commit anchor |
| `--json` | off | Emit JSON |

```console
$ cc-notes log search "rollout" --label ops
3d91f0a	2026-06-23	ops	Auth rollout
```

### `cc-notes log show ID`

MCP: log_show (id, since)

Show one log: a fixed-order header block (id, title, tags, anchors, author, created, updated) then
each entry as a `-- <author> <rfc3339>` block in chronological order, after a blank line. An entry
that carries a model identity (recorded by `cc-notes papercut --model`) renders as
`-- <model> — <author> <rfc3339>`. `--since 24h` keeps the last
day's entries.

| Flag | Default | Meaning |
|------|---------|---------|
| `--since <when>` | (all) | Only entries at or after this time: a Go duration back from now, or an RFC3339 timestamp |
| `--json` | off | Emit JSON |

```console
$ cc-notes log show 3d91f0a
id: 3d91f0ab2c4d5e6f70819a2b3c4d5e6f70819a2b
title: Auth rollout
tags: ops
commits: -
paths: -
dirs: internal/auth
branches: -
author: ada <ada@example.com>
created: 2026-06-23T16:00:00Z
updated: 2026-06-23T16:42:00Z

-- ada <ada@example.com> 2026-06-23T16:00:00Z
flipped to 5%

-- ada <ada@example.com> 2026-06-23T16:42:00Z
ramped to 50%
```

### `cc-notes log entry list LOG`

MCP: log_entry_list (id, since)

List every entry of a log, uncapped and oldest-first — the read past `log show --json`'s 20-entry
cap. Entries print as the same `-- <author> <rfc3339>` blocks a show prints. `--since 24h` keeps
the last day's entries.

| Flag | Default | Meaning |
|------|---------|---------|
| `--since <when>` | (all) | Only entries at or after this time: a Go duration back from now, or an RFC3339 timestamp |
| `--json` | off | Emit JSON |

`--json` emits the entries as an array —
`[{"author":string,"ts":rfc3339,"text":string,"model":string}]` — and `[]` when the log is empty.

### `cc-notes log rm ID`

MCP: log_rm (id)

Tombstone a log. It drops out of listings; history survives.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

### JSON log shapes

Summary — `log list`, `log search`, the top-level `search` and `relevant`, and every log mutation's
acknowledgement, `log append` included:

`{"id":string,"title":string,"tags":[…],"author":string,"updated_at":rfc3339,"entry_count":int}`.
`id`, `title`, and `updated_at` are always present; `entry_count` is the tally standing in for the
entries, absent on an empty log. Appending an entry acknowledges with this shape, so the appended
text does not come back — `log show` reads it.

Full — `log show ID --json`:

`{"id":string,"title":string,"entries":[{"author":string,"ts":rfc3339,"text":string,"model":string}],"entries_omitted":int,"tags":[…],"anchors":[{"kind":string,"value":string,"witness":string}],"author":string,"created_at":rfc3339,"updated_at":rfc3339,"deleted":bool,"attachments":[{"name":string,"oid":string,"size":int,"present":bool}]}`.
`id`, `title`, `created_at`, and `updated_at` are always present, as are an entry's `ts` and
`text`. `entries` is the append-only list in chronological order, each carrying the author and
timestamp of the commit that appended it plus an optional `model` identity (recorded by `cc-notes
papercut`, absent otherwise); it holds the 20 most recent, with `entries_omitted` counting the
older ones, and `log entry list` reads the complete timeline back. A log has none of the doc's
freshness fields — no `when`, `verified_at`,
`superseded_by`, `drift`, or expiry — because it never drifts.

## Papercut commands

A papercut is a friction complaint stored as a log entry: every complaint appends one entry to the
repo-wide `papercuts` journal — an ordinary log titled `papercuts`, tagged `papercut`, auto-created
on the first `cc-notes papercut`. The tag is the journal's identity (retitling never forks it), and
because the journal is a log, `show`, `log show`, `history`, and `relevant` all take its id — the
`relevant`/`show` kind stays `log`.

### `cc-notes papercut [TEXT]`

MCP: papercut (body, model)

File one complaint — the one-paragraph text comes from the positional `TEXT`, `--body`, or `-`
(stdin), exactly one source. Whitespace-only text exits 2. On success the command echoes the
journal's Log lean line.

| Flag | Default | Meaning |
|------|---------|---------|
| `--body <text>` | none | Complaint text; positional `TEXT` and `-` (stdin) are equivalent |
| `--body-file <file>` | none | Read `--body` from this file; `-` reads stdin; mutually exclusive with `--body` |
| `--model <id>` | `CC_NOTES_MODEL` | Model identity recorded on the entry; the flag wins over the environment variable |
| `--json` | off | Emit the journal's JSON summary |

```console
$ cc-notes papercut "log search --json drops entry text, so I re-ran log show per hit" --model claude-fable-5
9b40c7d	2026-06-23	papercut	papercuts
```

Because `list` is a subcommand, a complaint whose text is literally `list` needs an escape:
`cc-notes papercut --body list`, `cc-notes papercut -- list`, or stdin
(`echo list | cc-notes papercut -`).

### `cc-notes papercut list`

MCP: papercut_list (limit)

List complaints newest-first across all live papercut-tagged journals as one chronology (entry
timestamp, ties broken by journal creation time, journal id, then entry index), capped at
`--limit` and with each complaint's text clipped to a 300-character preview whose in-band marker
names the exact `papercut show` call that reads it back whole. Each complaint prints as a
`-- <model> — <author> <rfc3339>` block — the `<model> — ` segment drops when no model was
recorded — with a blank line between blocks; an empty journal prints nothing.

| Flag | Default | Meaning |
|------|---------|---------|
| `--limit <N>` | `20` | Maximum complaints, newest first; 0 = all |
| `--json` | off | Emit JSON |

```console
$ cc-notes papercut list
-- claude-fable-5 — ada <ada@example.com> 2026-06-23T16:02:00Z
log search --json drops entry text, so I re-ran log show per hit
```

`--json` emits the complaints as an array —
`[{"log_id":string,"index":int,"model":string|null,"author":string,"ts":rfc3339,"text":string}]` —
and `[]` when there are none. `index` is the complaint's position within its own journal, stable
under any `--limit`; `log_id` and `index` together address the complaint for `papercut show`.

### `cc-notes papercut show LOG_ID INDEX`

MCP: papercut_show (id, index)

Read one complaint back in full — the untruncated text a `papercut list` row previews — addressed
by that row's `log_id` and `index`. A non-numeric index, a log carrying no `papercut` tag, and an
index no entry occupies all exit 2.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

`--json` emits one complaint object in the `papercut list` row shape, with `text` untruncated.

## Knowledge-graph commands

`cc-notes kg` is the derived retrieval layer over `refs/cc-notes/*`: one graph node per entity,
per anchor target, and per writing session; one edge per declared relation, anchor, containment
step, and co-occurrence; and the staleness verdict a ranker gates and demotes records with.

The graph is derived state, not synced state. It is folded out of the entity refs and stored under
the per-user root at `~/.cc-notes/repos/<key>/graph-v1` (`CC_NOTES_HOME` overrides the root), keyed
by the repository's git common directory — so every linked worktree shares one index, and nothing
lands in the checkout, on `refs/cc-notes/*`, or inside the git directory. Each stored graph carries
the digest of the ref tips it was folded from, so a read either matches the repository's current
tips exactly (`index hit`) or misses. There is no staleness heuristic and no partial reuse.

A miss is never papered over. `kg stat` and `kg query` name it in their `index` field, say so on
stderr, fold a graph in process to answer, and discard it; `kg build` is the only writer.

Nothing in this group calls a language model. Every score is read from the record text, the graph's
shape, or git.

### `cc-notes kg build`

MCP: — (CLI-only: derived retrieval index with no agent-facing surface yet)

Fold every live entity under `refs/cc-notes/` into the graph and persist it, then print the same
report `kg stat` does with `index` reading `written`. The write is verified by reading the stored
index back, so a persistence that silently failed is an error rather than a false success.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes kg build
index	written	~/.cc-notes/repos/baa8ec66e5eb510b775a59fa669b5418/graph-v1
built	2026-07-28T08:16:28Z
nodes
  branch	1
  dir	3
  doc	1
  note	1
  path	1
  session	1
  tag	1
  task	1
edges
  anchor	2
  branch	1
  cooccur	3
  session	3
  tag	1
  within	3
nodes: 10 total across 8 kinds
edges: 13 total across 6 kinds
events: 5 total
```

### `cc-notes kg stat`

MCP: — (CLI-only: derived retrieval index with no agent-facing surface yet)

Report the graph: node counts per node kind, edge counts per edge kind, the lifecycle-event total,
and when the graph was built. The `index` field reads `hit` when the stored graph answered and
`miss` when none matched the current ref tips.

| Flag | Default | Meaning |
|------|---------|---------|
| `--json` | off | Emit JSON |

```console
$ cc-notes kg stat
index	hit	~/.cc-notes/repos/baa8ec66e5eb510b775a59fa669b5418/graph-v1
built	2026-07-28T08:16:28Z
nodes
  branch	1
  dir	3
  doc	1
  note	1
  path	1
  session	1
  tag	1
  task	1
edges
  anchor	2
  branch	1
  cooccur	3
  session	3
  tag	1
  within	3
nodes: 10 total across 8 kinds
edges: 13 total across 6 kinds
events: 5 total
```

`--json` emits
`{"index":"hit"|"miss"|"written","path":string,"built_at":rfc3339,"nodes":[{"kind":string,"count":int}],"edges":[…],"totals":{"nodes":int,"edges":int,"events":int}}`.
`kg build` emits the same object.

### `cc-notes kg query QUERY`

MCP: — (CLI-only: derived retrieval index with no agent-facing surface yet)

Rank every cc-notes record against `QUERY` over two lanes — BM25 across the anchor-enriched record
text, and a personalized walk over the graph — fused by weighted reciprocal rank, gated by the
staleness assessment, and diversified. Each lean line is
`<short7>\t<kind>\t<score>\t<lane>\t<title>`.

The `lane` column is the attribution: `lex`, `graph`, or `lex+graph` for the lanes that produced
the hit, suffixed `/SIGNAL` when the surfaced record carries a staleness signal. The graph lane
runs from where the query is asked — the current branch by default, plus every `--path` — so a
query naming nothing structural still walks out from the agent's position; a session that seeds
nothing the graph holds leaves the lane silent and the attribution reads `lex`.

A query that reaches neither lane returns nothing at all. Reaching a lane means the query's own
words did it: a term the corpus holds, or a path, branch, tag, or commit the graph holds. Where
the agent is standing reaches the same neighbourhood whatever is asked, so `--branch` and
`--path` reorder a ranking and never conjure one — ask about something the corpus has no record
of and the answer is no records, not the top of an arbitrary list.

| Flag | Default | Meaning |
|------|---------|---------|
| `--branch <name>` | current HEAD branch | Branch the query is asked from, seeding the graph lane |
| `--path <path>` | none | Repository path the query is asked from, seeding the graph lane (repeatable) |
| `--limit <N>` | `10` | Maximum results; 0 = all |
| `--explain` | off | Each lane's raw score and the cause behind the staleness signal, inserted before the title |
| `--json` | off | Emit JSON |

`--explain` puts its columns before the title rather than after it, so the title stays the
trailing field: a title carrying a tab then widens only itself, and `lex=` is still the fifth
column.

```console
$ cc-notes kg query "whitespace tokenizing"
1ee2fc4	note	1.000	lex+graph/DECAY	The lexer collapses whitespace before tokenizing
ee819d5	doc	0.978	lex+graph/DECAY	Parser conventions
4fd888f	task	0.950	lex+graph	Rewrite the lexer for unicode

$ cc-notes kg query "whitespace tokenizing" --explain --path internal/parser/lex.go
1ee2fc4	note	1.000	lex+graph/DECAY	lex=1.843	graph=0.146	last attested 0 days ago	The lexer collapses whitespace before tokenizing
ee819d5	doc	0.978	lex+graph/DECAY	lex=0.000	graph=0.191	last attested 0 days ago	Parser conventions
4fd888f	task	0.950	lex+graph	lex=0.000	graph=0.904	-	Rewrite the lexer for unicode

$ cc-notes kg query "kubernetes ingress annotations"
$
```

`--json` emits an array of
`{"id":string,"kind":string,"title":string,"score":float,"lane":string}`, each carrying
`"explain":{"lexical":float,"graph":float,"signal":string,"detail":string}` under `--explain`, and
`[]` when the ranking abstains.

### `cc-notes kg stale`

MCP: — (CLI-only: derived retrieval index with no agent-facing surface yet)

Assess every record against the staleness signals a retrieval ranker gates and demotes with, and
report the distribution: per kind how many records are gated, fresh, penalized, queued for
re-verification, or promoted, plus each signal's count and its role. A `gate` signal (`DRIFT`,
`SUPERSEDED`, `EXPIRED`, `EXONERATED`, `CLOSED`, `RECONCILED`) withholds a record from injection
outright at weight zero; a `penalty` signal (`CHURN`, `DEAD_REF`, `DECAY`) only costs it rank. The
verdict composes the freshness verdict `note review`, `answer review`, and `doc review` already compute
rather than recomputing it.

`--explain` adds one row per record a signal fired on —
`<short7>\t<kind>\tgated|kept\t<weight>\t<signal>\t<cause>` — naming the gate signal when the
record is gated and its heaviest penalty otherwise.

| Flag | Default | Meaning |
|------|---------|---------|
| `--explain` | off | List every record a signal fired on, with the signal and its cause |
| `--json` | off | Emit JSON |

```console
$ cc-notes kg stale --explain
kinds
  note	1 total	0 gated	0 fresh	1 penalized	0 reverify	0 promoted	1.00 weight
  doc	1 total	0 gated	0 fresh	1 penalized	0 reverify	0 promoted	1.00 weight
  task	1 total	0 gated	1 fresh	0 penalized	0 reverify	0 promoted	1.00 weight
signals
  DECAY	2	penalty
records
  1ee2fc4	note	kept	1.00	DECAY	last attested 0 days ago
  ee819d5	doc	kept	1.00	DECAY	last attested 0 days ago
records: 3 total, 0 gated, 2 penalized, 1 fresh
re-verify queue: 0 records
```

`--json` emits
`{"total":int,"gated":int,"fresh":int,"penalized":int,"reverify":int,"promoted":int,"kinds":[…],"signals":[{"signal":string,"count":int,"role":"gate"|"penalty"}]}`,
with an `explain` array of
`{"id":string,"kind":string,"gated":bool,"weight":float,"signal":string,"detail":string,"verdict":string,"reverify":bool,"promoted":bool,"penalties":[{"signal":string,"weight":float,"detail":string}]}`
under `--explain`.
