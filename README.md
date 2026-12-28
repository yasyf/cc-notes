# ![cc-notes](docs/assets/readme-banner.webp)

**Delete your HANDOFF.md.** cc-notes keeps agent tasks, notes, and docs as a CRDT op-log on `refs/cc-notes/*`, synced over your existing git remote and invisible to checkout and diff.

[![CI](https://github.com/yasyf/cc-notes/actions/workflows/ci.yml/badge.svg)](https://github.com/yasyf/cc-notes/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/yasyf/cc-notes)](https://github.com/yasyf/cc-notes/releases)
[![License: PolyForm Noncommercial 1.0.0](https://img.shields.io/badge/license-PolyForm--Noncommercial--1.0.0-blue.svg)](LICENSE)

## Get started

Requires Git 2.45 or newer on `PATH`. With Git 2.54 or newer, a sync's fetch reads only the refs it syncs; older Git reads every local ref.

```bash
brew install yasyf/tap/cc-notes
cc-notes package install # macOS: install and activate the signed helper
cc-notes init
```

In a repository without a managed authority (after an upgrade, or in a fresh clone), a read answers at once from the Git refs, with the output the authority would give, and imports nothing; while `cc-notes reindex` rebuilds an existing authority, reads answer from that authority until the rebuild swaps in, so a list and a show agree. The first write, or a read only the authority can answer, imports the Git records and waits for the import, printing its progress every 10 seconds; a command that arrives while it runs waits for the same import. `CCN_LOCK_WAIT` caps that wait for a caller that would rather fail fast and leave the import running. Updated CLI writes stay current automatically. A write or `cc-notes sync` adopts refs that older binaries or direct Git commands extended, and re-points a ref a direct Git command deleted or rewound, such as a pruning forced fetch of `refs/cc-notes/*`, at the authority's tip. A ref moved onto a commit unrelated to its authority tip refuses with both tips named, and a damaged authority still needs an explicit `cc-notes reindex`. Your Git history remains unchanged.

On macOS, `package install` verifies Homebrew's signed helper resource, atomically publishes it at `~/Applications/CCNotesHelper.app`, and activates its global FuseKit service. The native catalog is visible at `~/CCNotes`. `init` then provisions that repository through the already-installed service; it never installs or upgrades the helper. It also installs the `refs/cc-notes/*` refspecs and wires up whatever the repo is ready for: the Claude Code plugin and capt-hook pack when `.claude/` exists, the reconcile CI workflow when `.github/` does (`--no-ci` to skip). From then on `cc-notes status` is the board — here it is in a fresh session, everything on it served from hidden refs with zero files in the checkout:

<img src="docs/assets/demo.png" alt="Terminal running 'cc-notes status' — a backlog of open tasks, an in-progress claim with a fresh lease, and note and doc counters, all served from git refs" width="700">

Driving with an agent? Paste this:

```text
/plugin marketplace add yasyf/cc-notes
/plugin install cc-notes@cc-notes
```

The plugin auto-installs the binary on its first session, and with the capt-hook pack enabled the agent keeps refs shared on its own — `cc-notes sync` after a commit or a claim, `cc-notes reconcile` then a sync after a merge or pull.

<details>
<summary>Not on Claude Code? Paste this prompt instead.</summary>

```text
Install cc-notes with `brew install yasyf/tap/cc-notes`. On macOS run `cc-notes package install`, then run `cc-notes init` in this repo.
Record each open work item with `cc-notes task add "<title>" --criterion "<how to verify it is done>" --backlog`, then `cc-notes sync` to share.
Run `cc-notes status` at the start of every session to orient; `cc-notes --help` covers the rest.
```

</details>

<details>
<summary>No Homebrew? Install script and platform binaries.</summary>

The install script picks the right binary for your platform, drops it in `~/.local/bin`, and verifies it against the release's `SHA256SUMS.txt`. On macOS it also verifies, installs, and activates the matching signed helper:

```sh
curl -fsSL https://raw.githubusercontent.com/yasyf/cc-notes/main/scripts/install.sh | sh
```

Both installers also install a `ccn` shorthand for `cc-notes`.

| Platform | Binary |
|---|---|
| macOS Apple Silicon | `cc-notes_darwin_arm64` |
| macOS Intel | `cc-notes_darwin_amd64` |
| Linux x86-64 | `cc-notes_linux_amd64` |
| Linux arm64 | `cc-notes_linux_arm64` |

</details>

---

## Use cases

### Hand off to the next session without a HANDOFF.md

The brief you leave in a loose file clutters every diff, and the next agent never opens it. Store it as a doc with a `--when` trigger naming the moment it matters — check out a prefilled buffer, write the brief in, and apply:

```bash
p=$(cc-notes doc add "Rollout order for the JWT swap" --checkout --when "picking up the auth migration")
# write the rollout steps into $p below the frontmatter, then:
cc-notes doc add --apply "$p"
```

When that moment arrives, `cc-notes relevant <path>` ranks the doc alongside notes and the read-time hooks float its pointer — title, trigger, and a `doc show` hint — while the long body stays out of the context window. Nothing touches the working tree.

### Run parallel agents on one backlog without double-claiming

Two agents grab the same backlog item and burn an afternoon on duplicate work. Claiming goes through a deterministic first-wins rule instead:

```bash
cc-notes task start 1662ec5
```

The winner holds the claim on its branch plus a lease that any edit refreshes; the loser gets `conflict: 1662ec5 already claimed by ada <ada@example.com> (in_progress)`. When a claimant dies, `cc-notes task stale` lists leases idle past the TTL (`cc-notes.leaseTTL` in git config) so another agent can reclaim.

### Keep recorded design facts from silently going stale

A fact written down in month one is confidently wrong by month three. Notes carry a freshness lifecycle, so ask for the ones needing attention:

```bash
cc-notes note review
```

Each hit comes back with a verdict:

```text
74408f8	2026-07-03	design	Auth tokens expire after 15 minutes	STALE
```

`note verify` re-attests a fact that still holds; `note supersede` replaces one that doesn't, keeping the lineage. Docs share the same lifecycle (`doc verify`, `doc supersede`, `doc expire`, `doc review`), so a handoff drifts loudly instead of silently.

### Land a verdict on a debugging hunch, not just a fix

A hunch chased across three sessions ends as a vague "fixed it" commit message, and the next regression starts the whole hunt over. An investigation holds the arc structurally: the premise is immutable, evidence appends to a timeline, and the status — never the title — carries the verdict:

```bash
cc-notes investigation open "TestPool deadlock on CI" "Hangs began after 3d55ae2e landed; suspect the pool rewrite."
cc-notes investigation append a1b2 "Bisect: hang reproduces at 3d55ae2e~4 too."
cc-notes investigation root-cause a1b2 "Unbuffered results chan leaks a blocked send on ctx cancel."
cc-notes investigation fix a1b2 --commit 5e3c9ce4
cc-notes investigation confirm a1b2 "20 green CI runs since the fix; no recurrence."
```

Status moves `open → root_caused → fixed → confirmed`; `exonerate` closes an arc whose premise turned out wrong — that is a verdict too — and `reopen` returns any closed one when it regresses. Findings (`investigation finding add`, then `clear` or `confirm --why`) hold each suspect hypothesis with its disposition, so a cleared suspect stays cleared, and a verdict is gated on them. `confirm` and `exonerate` list the still-open suspects and refuse to close over them unless you pass `--force`; `abandon`, which records no verdict, stays ungated.

### Keep the approved plan on the record while agents execute it

The plan a human signs off on evaporates with the session: the tasks that implement it carry no pointer back, and nobody can later say whether the approach was executed or dropped. A plan holds the approved text verbatim, the tasks point at it, and typed status tracks what became of it:

```bash
cc-notes plan add "Fix monorepo read performance" --body-file plan.md --approved --path internal/gitobj
cc-notes task add "Memoize ancestor checks" --plan 8d2ed23 --criterion "status under 2.5s" --backlog
cc-notes plan start 8d2ed23
cc-notes plan done 8d2ed23 --outcome "status 19.8s -> 2.1s on the monorepo"
```

`plan show` reads the arc back whole — the text as approved, the derived task roll-up, and the outcome. A plan revised and re-approved before work starts is still that plan — the body is last-writer-wins and each earlier draft stays readable through `cc-notes history` — while a genuine replan once execution has started becomes its own plan, linked with `plan supersede`. With the capt-hook pack enabled, exiting Claude Code's plan mode records the approved plan for you and revises it in place on every later round.

---

## Share one records store across checkouts

Bind a thin or shallow checkout to a full source repository to share its notes, tasks, and other records:

```bash
cc-notes -R /work/thin storage bind --source /work/full
```

Entities, sync, Git Large File Storage (LFS) attachments, and the fold cache use the source repository. HEAD, branches, anchor resolution, ancestry, path and tree witness checks, author identity, and the relevance cache use the checkout. Binding stores only `cc-notes.storage` in the checkout's git config; it does not fetch, copy records, install hooks or refspecs, or start services.

An invalid binding or an unavailable or replaced source produces an error instead of an empty corpus. See [`storage bind`](plugin/skills/using-cc-notes/references/cli-reference.md#cc-notes-storage-bind) for validation and refusal cases.

## Commands

| Command | What it does |
|---|---|
| `cc-notes package install` | macOS: verify and atomically install the delivered helper, then activate its global FuseKit service at `~/CCNotes` |
| `cc-notes package uninstall` | macOS: deactivate the service and remove the fixed helper app |
| `cc-notes service install` | macOS: activate or exactly reconcile the already-installed helper generation |
| `cc-notes service uninstall` | macOS: durably deactivate the global FuseKit service while retaining the verified signed app for later reactivation |
| `cc-notes init` | Provision through the installed macOS service; install refspecs and register ready plugin/CI surfaces; never install or upgrade the service |
| `cc-notes storage bind --source PATH` | Share a local repository's records while keeping the current checkout's context |
| `cc-notes status` | Read-only board: backlog, your branch's tasks, in-progress claims, notes needing review |
| `cc-notes task add` | Create a task (`--backlog` for the shared queue, `--criterion` for a validation gate) |
| `cc-notes task start` / `done` | Claim a task onto your branch; close it and link the commit that implemented it |
| `cc-notes task validate` | Run a task's stored criterion scripts and record each as met or failed; `task done` gates on the criteria |
| `cc-notes note add` | Add a note, optionally anchored to a path, directory, commit, or branch |
| `cc-notes note review` | Report freshness verdicts, including `HISTORY-UNAVAILABLE` when shallow history prevents a commit reachability decision |
| `cc-notes answer add` | Record a user's reply with its verbatim question; the capt-hook pack captures `AskUserQuestion` replies and recalls durable answers |
| `cc-notes doc add` | Store a long-form handoff with a `--when` trigger, surfaced to the next agent by `cc-notes relevant` |
| `cc-notes log add` | Start an append-only journal, surfaced by `cc-notes relevant`; logs skip the review lifecycle since they never drift |
| `cc-notes papercut` | File a one-paragraph friction complaint to the repo-wide papercuts journal (`papercut list` reads it back) |
| `cc-notes investigation open` | Open a debugging arc on a falsifiable premise; findings, an evidence timeline, and status verbs carry it to a verdict |
| `cc-notes runbook add` | Store a repeatable procedure as ordered steps; `runbook run start` tracks each execution with per-step outcomes |
| `cc-notes plan add` | Record an approved plan verbatim; status tracks it from draft through execution to an outcome, and `task add --plan` links the work |
| `cc-notes sprint` / `project` | Roll tasks up into the optional grouping layer: time-boxed sprints, long-lived projects |
| `cc-notes relevant` | Rank the anchored records — notes, answers, docs, logs, runbooks, investigations, plans — most relevant to a path, with the reasons each matched |
| `cc-notes reconcile` | Carry merged branches' open tasks onto a target branch |
| `cc-notes blame` | Name the task(s) a commit implemented |
| `cc-notes attachment get` | Stream an attachment's content from the local LFS store (`path` prints its object path) |
| `cc-notes sync` | Push and pull `refs/cc-notes/*`, union-merging concurrent edits and transferring attachment content |
| `cc-notes viz` | Watch branch flow and note/task/doc lifecycles live in a browser |

Each noun carries a fuller verb set — `cc-notes <noun> --help` lists it, and the [CLI reference](plugin/skills/using-cc-notes/references/cli-reference.md) covers every flag. Docs and notes also edit as checked-out plain files: `doc edit <id> --checkout` (or `note edit`) renders the entity to Markdown and prints its path, and `--apply` commits your edits back. `doc edit <id> --append <text>` adds a paragraph to a doc's body without rewriting it. Tasks, sprints, projects, runbooks, and plans carry threaded discussion via `<noun> comment`. Every mutation echoes a lean tab-separated line, and every command takes `--json` — where listings and mutation acknowledgements return a compact summary, and `<noun> show <id> --json` returns the record whole, its bulkiest append-only histories capped at the 20 most recent with an elided count beside them. A global `--repo PATH` (`-R`) selects the context checkout and uses its binding (if any) to select the records store from any cwd — pass any path inside it, while file-path arguments still resolve against the invocation cwd. `$CCN_REPO` does the same when the flag is absent, for every command and for `cc-notes mcp`.

## MCP server

`cc-notes mcp` runs a stdio [Model Context Protocol](https://modelcontextprotocol.io) (MCP) server that exposes the 18 high-frequency agent tools (`status`, `relevant`, `search`, `show`, `note_add`, `task_add`, `log_add`, `log_append`, `plan_add`, `plan_comment`, `answer_add`, `answer_list`, `answer_show`, `answer_search`, `ledger_show`, `ledger_row_list`, `ledger_row_set`, and `papercut`), keeping session tool lists compact. Every other operation stays reachable through the `ccn` / `cc-notes` CLI (`ccn --help`). Each tool drives the real CLI in-process, so it validates and returns exactly what the command does — a tool result is the command's `--json`, a summary from a listing or a write, the whole record from `show`, `answer_show`, or `ledger_show`. A long note or plan body rides the `body` parameter, so an agent records it in one call with no scratch file and no stdin.

The Claude Code plugin wires the server for you: it ships a bundled `.mcp.json` pointed at the `cc-notes` on your `PATH`, and the tools surface as `mcp__plugin_cc-notes_cc-notes__<tool>`. Nothing to install or configure. The plugin also auto-approves cc-notes CLI and MCP calls, so agents are never permission-prompted for them. A session started outside a repository, such as one in `$HOME`, still gets the server, and each tool call names its repository with the optional `repo` property, the tool form of `--repo`. Recording a note is one tool call:

```json
{
  "tool": "mcp__plugin_cc-notes_cc-notes__note_add",
  "arguments": {
    "title": "Rollout order for the JWT swap",
    "body": "Ship the issuer first, then rotate refresh tokens.",
    "paths": ["internal/auth/issuer.go"]
  }
}
```

Everything outside the 18 exposed tools — edits, lifecycle transitions, docs, investigations, runbooks, sprints, projects, sync/reconcile, attachments, setup, `gc`/`compact`, `viz`, `version`, and `--checkout`/`--apply` file mode — runs through the `ccn` CLI (`ccn --help`). If the binary is missing or predates this release, the server shows `failed` in `/mcp`, the session carries on, and the capt-hook nudges keep their CLI wording. To keep those hooks but switch the server off, add it to `deniedMcpServers` in your personal settings.

## Attachments

Notes, docs, and logs carry files — a profiler trace, a screenshot, a core dump — without bloating the repo's object database. `--attach` stores the reference (name, sha256, size) on the entity and the bytes in the standard git-lfs local store under `.git/lfs`; `cc-notes sync` then moves content through your host's LFS API in-process, so the `git-lfs` binary is never required. Attaching is fully offline; sync is the only network step.

```console
$ cc-notes log add "Perf investigation" --attach flamegraph.svg
f3ab90c	2026-07-02	-	Perf investigation

$ cc-notes attachment get f3ab90c flamegraph.svg -o /tmp/flamegraph.svg

$ cc-notes attachment path f3ab90c flamegraph.svg
/work/repo/.git/lfs/objects/9f/86/9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
```

`log append --attach` adds files to an existing log, and `--attach` on `note edit` or `doc edit` attaches to a note or doc that already exists; a name that collides with a live attachment needs `--replace`. `--rm-attachment` on `note|doc|log edit` drops one, and `show` lists each attachment with a missing-locally marker until a sync fetches its bytes.

> [!WARNING]
> A plain `git push` publishes `refs/cc-notes/*` through the installed wildcard refspec **without** uploading attachment content — a fresh clone then holds references whose bytes 404 at sync. Only `cc-notes sync` holds the objects-before-refs invariant, uploading content before it pushes refs. In an attachment-carrying repo, share with `cc-notes sync`, never a bare `git push`.

Attachment content lives on your git host's LFS endpoint and counts against its LFS quotas — on GitHub, storage and bandwidth are [metered per repository owner](https://docs.github.com/en/repositories/working-with-files/managing-large-files/about-storage-and-bandwidth-usage). Removing the last reference (`--rm-attachment`, then sync) stops cc-notes from re-uploading an object, but GitHub only reclaims already-uploaded LFS storage when you delete the objects or the repository.

## Visualize

`cc-notes viz` opens a live web view of the current repo. Every branch draws as a swimlane with its fork and merge points, and every entity's lifecycle events — including investigations, runbooks, and plans — pin to the commits that produced them. Three tabs: the swimlane timeline, a commit DAG, and Browse — a faceted entity table with a task kanban, global search, and a markdown detail sidebar. All of them stream updates over SSE, so the view moves as agents claim, edit, and close work.

```bash
cc-notes viz
```

The command binds a loopback port, prints the URL, and opens your browser. `--port` pins the port, `--no-open` skips the browser, and `--poll` sets how often the server checks the refs for changes (default 2s). Release binaries ship the UI.

## How it works

Each entity is an event-log CRDT (conflict-free replicated data type) riding git as its transport — an approach pioneered by [git-bug](https://github.com/git-bug/git-bug). Mutations append kind-tagged ops to a per-entity op-log on a hidden ref; readers linearize and deterministically fold the log into the current snapshot, so concurrent edits union-merge instead of conflicting. Syncing rides plain git, and works under jj, where `cc-notes sync` drives git directly.

Release history lives in [CHANGELOG.md](CHANGELOG.md). Licensed under [PolyForm Noncommercial 1.0.0](LICENSE) — free for noncommercial use.
