# cc-notes nudge hooks

This directory is a [capt-hook](https://pypi.org/project/capt-hook/) pack whose
hooks nudge agents to keep cc-notes in step with the git work they do. It is
enabled in a repo by `cc-notes hooks install`, and the Claude Code plugin's own
`hooks.json` session-attaches it wherever the cc-notes plugin is enabled. A
same-named `packs.toml` pin takes precedence over the attached copy, so a repo
carrying both never double-loads the pack.

These are **nudges plus allow-only approvers** — no hook ever blocks or
rewrites a tool call. The nudges only warn; the approvers in `approval.py`
answer a would-be permission dialog with *allow* for cc-notes' own surface and
stay silent on everything else.

## What the hooks teach

The whole module exists to make one distinction reflexive: when to reach for
native task tracking versus durable, git-synced cc-notes entities.

| Tool | Lifetime | Scope | Use for |
|------|----------|-------|---------|
| Native `TaskCreate`/`TaskUpdate` | This session only | This agent, private | In-session steps of the task you're doing right now |
| `cc-notes task add --backlog` | Durable, git-synced | The shared backlog (`Branch == ""`), visible to every agent on every branch | Unassigned work any agent can claim and start |
| `cc-notes task add` | Durable, git-synced | Your current branch | Branch-specific work that outlives the session, with claim, deps, and lifecycle |
| `cc-notes note add` | Durable, git-synced | Repo-global | Design decisions and durable facts |
| `cc-notes doc add` | Durable, git-synced | Repo-global, anchored like a note, plus a `--when` read-trigger | Long-form guidance written for the next agent, verified and floated on read |
| `cc-notes log add` | Durable, git-synced | Repo-global, anchored like a doc | An append-only chronological journal — entries are immutable, never edited or reordered |
| `cc-notes papercut` | Durable, git-synced | Repo-global, the shared `papercuts` journal | A one-paragraph complaint about friction hit during work — a dead-end tool call, a broken link, a misleading doc |
| `cc-notes runbook add` | Durable, git-synced | Repo-global, anchored like a note | A repeatable procedure as ordered steps, each optionally carrying a command; every execution is a tracked run with per-step outcomes |
| `cc-notes investigation open` | Durable, git-synced | Repo-global, anchored like a note | One debugging arc: an immutable premise, findings with dispositions, an append-only evidence timeline, and a status that holds the verdict |
| `cc-notes plan add` | Durable, git-synced | Repo-global, anchored like a note | One approved plan held verbatim — context, approach, pitfalls, verification — moving draft → approved → executing → done/abandoned, with tasks pointing back at it via `task add --plan <id>`. The pack records this one for you on `ExitPlanMode` |
| `cc-notes answer add` | Durable, git-synced | Repo-global, anchored to the branch and the files the session touched | One answer the user gave to an `AskUserQuestion` (`from:owner`, `source:askuserquestion`, `scope:durable` or `scope:ephemeral`), or an owner order/permission/prohibition typed or queued in chat (`from:owner`, `source:chat`, `scope:durable`, with its local time). The pack records both for you |

Tasks are global. The id addresses a task no matter which branch it lives on, and
its branch is a mutable attribute. `cc-notes task add --backlog` parks work in the
shared queue; `cc-notes task start <id>` claims it and pulls it onto your branch.

## The framework

Every nudge is one shape — **static recall → LLM precision → act** — running in one of
two directions.

**Surface (pull)** takes a file you just touched and recalls the durable records anchored
to it. On a Read the top-ranked records surface directly without a model call, so a read
never waits on a model. On an edit a small LLM keeps the drift worth acting on. The filter
fails *open* and shows every recalled record if the model call errors.

**Record (push)** takes a write or a copy, recalls a candidate
over a cheap glob, and a small LLM confirms the content is durable and routes it to
exactly one primitive — note, doc, log, task, papercut, runbook, investigation, or plan — or to nothing. It fails *closed* to
silence.

**Neither direction holds a tool call.** A recall is a `cc-notes` subprocess and a precision
gate is a model call, and captain-hook holds the tool result or the prompt until a synchronous
hook returns — which is how a slow model route turned into seconds of latency on every event,
and then into nothing at all once the hook was abandoned at the collection cutoff. Every one of
these handlers is registered `async_=True` and runs after that result has gone back. Because
Claude Code never reads a background hook's output, each stages its advisory in session state
through `deferred.defer`, and `float_deferred_notices` — the one hook still on the synchronous
path — floats the queue on the next `PostToolUse`, `PostToolUseFailure`, or `UserPromptSubmit`
and clears it. Every staged advisory floats: each deferring hook already dedups its own subject
through the `unseen` scopes below, so a second fire about the same file carries only what was
new. So an advisory arrives one event after the event that earned it, and a hook that is still
thinking costs that event nothing.

Three things do not travel this way. A `max_fires`-capped hook cannot: captain-hook reserves a
fire before the handler runs and releases it unless the handler returns a result, so a capped
hook that defers instead of returning would never consume its cap — which is why the
internal-write router still runs synchronously. The answer record cannot either. Captain-hook
drops a background group whose evidence lease goes stale, and in a large session that lost every
answer. The record therefore runs in the foreground, skipping the model and the transcript, and
only its refinement runs in the background. And a refinement that reads shared state before
writing it needs its own serialization: it holds a session-scoped lock across
list-triage-supersede, because two background refinements interleaving there would each list
candidates before either superseded and leave a superseded answer live.

The cheap layer (a path glob or the `cc-notes relevant` ranker) over-selects
on purpose; a model is the precision gate in both directions. The prompt-answer pick, the
answer scope and the stale-record filter ask TypeSafe Jev through `evt.decide`, and the
durable-write router asks OpenAI Decisions through the same call. Only the supersede pass still asks the small model through `call_llm`. The only deterministic hooks
are the ones with no "which" to pick: the memory mirror, where the file already declares
its type, the evidence-archive router, where the kind is always a log with attachments,
the plan capture, where an approved plan is always a plan, and the pure workflow reminders,
where the action is fixed.

### Surface — pull durable records into context

| Trigger | Recall | The LLM picks |
|---------|--------|---------------|
| `Read` a file (PostToolUse), in the background | the notes, docs, logs, runbooks, and investigations `cc-notes relevant <path>` ranks, plus answers once `git config cc-notes.answers.fileSurfacing true` is set (answers are dropped from both file triggers while it is unset or false) | nothing — the top ten by rank, with no model call, staged for the next event to float |
| `Edit` / `Write` / `MultiEdit` a file (PostToolUse), in the background | anchored records with a non-null drift verdict (`relevant --attached --worktree`) | which drift actually warrants a `verify` / `edit` / `supersede` / `expire`, named per kind, staged for the next event to float |
| Session start, first `UserPromptSubmit` (once) | your branch's open/in-progress tasks topped up from the backlog | nothing — rendered straight as orientation, capped at seven with a `+K more` → `cc-notes status` |
| Session start, first `UserPromptSubmit` (once) | the most recently updated live `scope:durable` answers anchored to the current branch, not yet captured or surfaced this session, plus the answers `cc-notes answer match` ranks for the prompt; no branch answers on a detached HEAD or on the trunk (`origin/HEAD`, else `main` or `master`), and no matched answers when the prompt is a template: at least half of its four-word runs appear in one of the 20 newest other sessions' first prompts, which the hook keeps as hashes under the captain-hook state dir | the one matched answer the prompt bears on, by the same pick as the row below, made before the prompt runs; branch answers are not judged. Rendered as `<short id> <question> → <answer>`, the pick first, capped at eight with a `+K more` → `cc-notes answer list --label scope:durable --branch <branch>` |
| Every `UserPromptSubmit`, in the background | the unseen live `scope:durable` answers anchored to the current branch and those `cc-notes answer match` ranks for the prompt (no model call when there are none, on a template prompt, or with no branch answers on a detached HEAD or the trunk) | the one answer, judged from its question and chosen answer, that the prompt clearly bears on or would violate; a shared topic word is not enough. The pick is staged in session state and floats on the first prompt after it lands, so the prompt itself never waits on the model. The float carries `<short id> <Pacific time> <question> → <answer>` lines (a chat order drops the question) under a header, within 600 bytes total. Recording an answer, from `AskUserQuestion` or from chat, never marks it seen, so a later prompt it bears on can still float it. Only lines that fit are marked seen, keyed by answer id; unfit picks stay candidates and a floated id never floats again this session. An answer another trigger surfaced meanwhile drops out of the float, and a failed pick stages nothing and records a captain-hook fault |
| A root session's `SendMessage` string, `AskUserQuestion`, `ccu steer`, `ccu ask`, `ccu decide`, `ccu task`, `cc-present ask` or `cc-present push` (PreToolUse), synchronous, never from a subagent | of the ten live `scope:durable` answers `cc-notes answer match` ranks for the outgoing text (pooled across `HOOKS_CCN_REPOS` when set), the one answer a single Jev pick says bears directly on it, or none (the message, the questions and option labels, the longest literal or `$(cat <path>)` operand resolved from an earlier same-command heredoc or file, with a JSON doc read as its string values, or the card file or heredoc), seen or not, within a 2 s timeout | one Jev call: the call goes through, and a header (naming `--repo <path>` when the pick came from `HOOKS_CCN_REPOS`) plus `<short id> <Pacific time> <question> → <answer>` lines (chat orders drop the question) in a fenced block reach the agent with its result, so its next message relays his words instead of its own framing. An empty text, no match, no answer Jev says bears on it, or a timeout adds nothing |
| `gh pr close <number or URL>` (PreToolUse), synchronous | every live `from:owner` answer whose title or body names that pull request as `#N`, `/pull/N` or `PR N` | nothing — never calls a model; the close goes through, and a header plus `<short id> <Pacific time> <words>` lines newest first in a fenced block reach the agent, so a close that overrides one of his decisions is caught before it lands. No matching answer adds nothing |
| Compaction (`SessionStart`, source `compact`, pending `UserPromptSubmit`, or the next `PostToolUse` when `SessionStart` was skipped; parts drain on `PostToolUse`) | the `.md` files recorded in session state (`WrittenNotes`) as the root session's own `Write`, `Edit`, and `Bash` calls succeed — subagent writes excluded — plus a one-time async backfill across the root transcript history (`tree_lines`, root only, sidechains excluded) and every other `.md` file directly in those directories modified since the earliest recorded write, the session's commitments ledger (`ledger list --label session:<id>` and `ledger show`), this agent's `from:owner` answers from `SessionAnswers` (resolved to current heads), any in-force transcript owner orders selected by the async `PreCompact` pass, the compaction summary (`UserEvent` with `isCompactSummary`), and the cc-notes entities this agent created, edited or explicitly showed | nothing synchronously — never calls a model; emits one fenced block in order: (1) for the root, the record and close commands and every open commitment row on one line, or a line naming the failed read, (2) for the root agent, the `.md` files recorded as the root session writes them (only the session's own successful `Write` or `Edit`, or literal absolute or `~` targets of `>`, `>>` or `tee` in successful `Bash` calls, plus earlier root writes recovered once in the background from the root transcript history via `tree_lines`, sidechains excluded), plus every other `.md` file directly in those directories modified since the earliest recorded write, grouped under each directory newest first as `<name> | <MM-DD HH:MM zone> | <first non-empty line, clipped to 40 chars>`, unreadable files skipped, within one restore part (6,000 bytes less the header) ending with `+N older; ls -t the directories above for the rest.` when cut (after the commitments, so it may spill into the next part), (3) every `from:owner` answer newest first as `<id> <time> <words, whole>`, minus the ids a done row's `answers` field settles, (4) selected in-force owner orders from the session transcript newest first as `<local time with zone> <message verbatim>` (skipping any pick whose normalized text matches a recorded `from:owner` answer's body; deferred to the next `UserPromptSubmit` if the async pass had not finished by `SessionStart`), (5) every compaction-summary line containing `never`, `do not`, `must not`, `until`, or `gated` with no cc-notes answer id, `cci <seq>`, `path:line`, quote of a recorded owner answer or picked order, or cited parent bullet flagged as an unsourced restriction to verify against the records (deferred to the next `UserPromptSubmit` when Claude Code flushes the summary after `SessionStart` or when reading the transcript snapshot fails, while the rest of the restore still lands), and (6) the touched-records digest within 1200 bytes ending with "`cc-notes show <id>` re-opens one." When `SessionStart` is skipped, the next tool call (`PostToolUse`) or prompt (`UserPromptSubmit`) runs the restore (summary-only retries stay on `UserPromptSubmit`). A restore over 6,000 bytes goes out in numbered parts, one per following `UserPromptSubmit` or `PostToolUse`, because Claude Code shows only a 2 KB preview of hook context over 10,000 characters. |
| `PreCompact` — synchronous (`mark_pending_compact_restore`) + background (`select_compact_owner_orders`, `async_=True`) | this session's owner messages from the transcript (`evt.ctx.t`): typed prompts, human queued messages, and `AskUserQuestion` / `AskQuestion` picks, filtered by provenance (`isMeta`, `promptSource`, `is_agent_injected`, queued `origin`) and the same `extract_owner_text` rules as `stage_chat_orders` (excluding pasted content, `Stop hook feedback:`, slash-command expansions, tool output, and secrets), plus surrounding assistant text bounded to 6000 chars keeping the newest | synchronous pass marks pending compact restore state (a per-compaction generation and an armed summary-scan slot, without reading the transcript) and writes plain-stdout instructions telling the compactor to carry owner orders/permissions verbatim with time and answer id, keep only sourced restrictions, and avoid boilerplate constraint claims; background pass asks TypeSafe Jev (`evt.decide`) which owner messages remain in force (standing orders, rulings, corrections, permissions, and constraints not already answered, visibly completed, or superseded by a later message) and stages the verbatim picks with their timestamps in session state for the synchronous restore |

Each record surfaces at most once per session per trigger: a Read floats it as context once,
an edit asks about its staleness once, tracked in two separate per-session sets. The
staleness notice itself speaks at most once per agent. The edit
filter marks every recalled record judged before it picks, so an unpicked one is not
re-weighed later. The session-start float is deterministic orientation, not a filtered surface.

### Record — route new durable content to a primitive

| Trigger | Candidate | The LLM picks |
|---------|-----------|---------------|
| `Write` / `Edit` / `MultiEdit` of an internal-looking file (PostToolUse) | a status/handoff/notes/runbook/`memory/` file the static `DurableInternalWrite` gate flags | note / doc / log / task / papercut / runbook / investigation / plan — or none; the subtle calls are doc (living guidance) vs log (append-only chronology), doc (describes) vs runbook (a procedure you re-execute, tracked per run), log (a finished chronology) vs investigation (a debugging arc still moving toward a verdict), and plan (one approved approach, executed once and closed) vs runbook (a standing procedure) or doc (guidance kept fresh), while papercut is a one-off friction gripe with nothing to curate or do |
| Bash `cp`/`mv`/`rsync` landing run output in a durable tree, or a `Write`/`Edit` of an evidence-suffixed file (`.log`, `.panic`, `.dump`, …) anywhere in it, `docs/**` included (PostToolUse) | the transfer the static `EvidenceArchive` gate flags — temp/scratchpad, `testdata/` fixtures, `.git` internals, and relative in-repo bulk copies stay exempt | (static, no model) a log entry carrying the artifacts as `--attach` git-lfs attachments; only `cc-notes sync` uploads their content (plain `git push` moves refs without it), and a >1MB payload strengthens the wording |
| Bash `cc-notes note`/`doc`/`log` `add`/`edit`/`append` (or `cc-notes papercut`), or the matching MCP record writer, whose title or body text names a purge-bound path (`/tmp`, `/var`, a session scratchpad) the static `EphemeralRecordReference` gate flags — an `--attach` value is exempt (PostToolUse) | the record command the gate flags | (static, no model) carry the content in the record itself — `--body -` (or `--checkout` file mode) for text, `--attach <file>` for artifacts, whose bytes land in the ODB and sync with the repo |
| `ExitPlanMode` (PostToolUse) | the approved plan's text (`planFilePath`, else inline) | (static, no model) the plan text is recorded verbatim as an approved `cc-notes plan`, or edited into the plan this session already holds for that file when the title is unchanged |
| `Write` / `Edit` / `Bash` writing a `.md` file (`record_written_notes`, PostToolUse, synchronous, root only) | any `.md` path written by `Write` or `Edit`, or any literal absolute or `~` target of `>`, `>>`, or `tee` in a parsed `Bash` command | (static, no model) records unique target paths and the earliest write time in per-session state (`WrittenNotes`) without reading the transcript, for the root session's compaction restore |
| First root `PostToolUse` while `WrittenNotes.backfilled` is false (`backfill_written_notes`, PostToolUse, `async_=True`, uncapped, root only) | every non-sidechain `AssistantEvent` `ToolUseBlock` in the root transcript whose raw line holds `"tool_use"` and `.md`, scanned once via `tree_lines` (root only, never reading `subagents/` lanes) | (static, no model) unions earlier `.md` write targets into `WrittenNotes`, lowers `started` to the earliest write timestamp, and sets `backfilled = True` so sessions started before the release keep their earlier writes |
| `UserPromptSubmit` — foreground staging (`stage_chat_orders`) + background classify/record (`record_chat_orders`, `async_=True` on `UserPromptSubmit`, `PostToolUse`, and `SessionEnd`, including queued human messages scanned from the transcript since `scanned_count`) + non-blocking `Stop` handoff (`record_chat_orders_on_stop`, returning at once when nothing is staged and handing non-empty stages to `capt-hook`'s background pool) | owner chat messages: `<system-reminder>` and `<pasted_content>` blocks are stripped; secrets, `Stop hook feedback:`, slash-command expansions (`<command-name>`/`<command-message>`), background-job/agent launch prompts, subagents, headless sessions, and prompts without a `prompt_id` (Cursor and Codex carry no human-vs-daemon prompt origin field, so they record nothing) are excluded; injected messages (`<channel>`, `<teammate-message>`, `<agent-message>`, `<task-notification>`, `<cross-session-message>`) are told apart from owner-quoted markers by transcript provenance, not text — a staged prompt records only when its own transcript row, matched on `prompt_id` and text, shows a person typed or queued it (`promptSource` `typed` or `queued`, not `isMeta`) | foreground stages surviving candidates with their `prompt_id` in session state without calling a model, `cc-notes`, or the transcript; Claude Code writes a prompt's row only after its `UserPromptSubmit` hooks return, so staged candidates wait until a later `PostToolUse`, `Stop`, `SessionEnd`, or `UserPromptSubmit` reads the row (`PostToolUse` returns at once when nothing is staged, and `Stop` never waits on the lock or drain — it returns at once after handing any non-empty stage to `capt-hook`'s background pool); a candidate retires only on positive evidence (its row exists and is not human, or a later human row supersedes it), so an interleaved earlier callback never deletes a newer staged prompt; verified candidates (including `queued_command` attachments) keep their `verified` flag across mid-batch retries; the pass serializes under `ChatOrderLock`, runs `evt.decide` to check whether each candidate orders, permits, or forbids something, records matches verbatim with local time and zone as `from:owner`, `source:chat`, `scope:durable` cc-notes answers (repeats within 10 minutes edit in place) into `SessionAnswers`, retires each candidate only after a successful write or a negative classification (keeping verified candidates staged across failed writes or classifier failures), and stages the notice through `deferred.defer` for `float_deferred_notices` |

The internal-write, evidence-archive, and purge-bound-path nudges each speak at most once per
agent; the plan capture fires
once per distinct plan *text*, so a revised plan lands and re-approving unchanged text
stays quiet. Every record nudge falls *closed* to silence on any classifier or git
error, never invents a record on a degenerate parse (`record` and the kind both default
empty), and only ever suggests — it never blocks.

### Workflow reminders — fixed action, no model

| Trigger | Reminder |
|---------|----------|
| `git merge` / `git pull` / `jj git fetch` (PostToolUse) | the pack runs `cc-notes reconcile --into <current branch>` in the background (carrying the merged branch's still-open tasks onto your branch), then syncs; a failed push surfaces its retry hint on your next event, and a detached HEAD (the colocated-jj norm) or a failed reconcile still syncs, so the fetched refs ship |
| `git push` / `jj git push` (PostToolUse) | the pack runs `cc-notes sync` so the cc-notes refs follow the branch push — jj's git bridge carries only `refs/heads/*`, so under jj this sync is the only thing that moves them |
| a cc-notes write — any mutating CLI subcommand or MCP tool (PostToolUse) | the pack syncs the fresh refs to the remote; reads (`list`, `show`, `search`, `status`, …) never trigger |
| `git commit` / `jj commit` / `jj describe` / `ccx vcs ship` (PostToolUse), holding exactly one task | the pack links the commit onto the task you hold; the first time per agent it names the task and the `task unlink` undo |
| `cc-notes task claim` / `task start` (PostToolUse), once per agent | you hold a lease — `task renew` on long work, `task done` when finished, `task claim --steal` to reclaim a crashed hold (sync is automatic now) |
| `cc-notes` binary missing, first `UserPromptSubmit` (once) | the pack is enabled but the binary is off `PATH` — name the two install paths (`brew install yasyf/tap/cc-notes` or `curl -fsSL …/install.sh \| sh`) so an opt-in repo isn't left silent |

### Approvals — cc-notes usage never prompts

Two `approval.py` hooks answer the permission dialog with *allow* whenever a
tool call is unambiguously cc-notes' own:

| Approver | Allows |
|----------|--------|
| MCP | any tool on the exact servers `cc-notes` or `plugin_cc-notes_cc-notes`, minus the carve-out below |
| CLI | one plain single-command `cc-notes`/`ccn` Bash invocation, minus the carve-out below |

The **carve-out** keeps the dialog for the calls that reach outside the git
ODB — the ones that read or write an arbitrary filesystem path, or run a stored
script. Auto-approving those would let a prompt-injected agent write any path,
read any secret into its context, or execute code with no human in the loop, so
they always prompt: `attachment get -o/--output`, `--attach`, `--apply`,
`--abort`, `--script`, `plan add --body-file`, `workflows install --dest`,
`task validate`, and `task criterion script` — and the matching MCP tools
(`task_validate`, plus any tool call carrying an `attach`, `output`, `script`,
`file`, or `body_file` path). Plain `note`/`task`/`doc`/`log`/`plan` records,
`status`, `list`, `show`, and `sync` stay prompt-free.

Everything else also falls through to the normal dialog: shell expansion
anywhere in the raw text (`$`, backticks, braces, process substitution),
pipelines, chains, redirects and heredocs — so a `--body -` fed by a heredoc
prompts; carry the text in the MCP `body` parameter instead — env-assignment
prefixes, wrappers (`sudo`, `env`, `exec`), a path-qualified binary, and a bare
`--` in the args. Explicit user deny and ask rules always win — Claude Code
evaluates them regardless of a hook allow. On capt-hook >= 9.24.0 the approvers
ride the default `PreToolUse | PermissionRequest` registration, so teammate and
subagent dialogs forwarded to the lead session — which run no `PermissionRequest`
hooks at all — are covered too. Like the rest of the pack, the approvers are
dormant without the captain-hook dispatcher plugin.

### Firing policy

Every Record nudge and Workflow reminder fires at most once per agent per session
(`max_fires=1`); the failed-CLI redirect is the one exception, capped at `NUDGE_MAX_FIRES`
(three) and once per verb. The sync actions (after a commit, a claim, a merge/pull/fetch, a push, or a
cc-notes write) carry no session cap: they run in the background with no output of their own,
and the per-turn dedup already bounds them. The auto-sync action deduplicates per target repo per turn across all of
its triggers — a commit (`git commit` / `jj commit` / `jj describe` / `ccx vcs ship`), a
claim/start, a merge/pull/fetch, a push (`git push` / `jj git push`), and every cc-notes
write (CLI or MCP) — so the several events of one turn drive a single sync per repo they
touched, whichever repositories the commands ran in. The
Surface floaters carry no cap: their per-record session dedup already bounds them. The once-per-session
orientations (the session-start task and answer floats and the install hint) fire exactly once. The
answer capture is uncapped: a cap would silently drop every answer past it.

Command triggers match on structured argv-prefix conditions, not regexes: any leg of a
compound line matches (`git commit -m x && git push`), a quoted mention (`echo "jj commit
now"`) does not, and the match is a literal prefix — a flag-interleaved form like `git
--no-pager commit` is missed on purpose. A matched leg carrying an effect-nullifying flag —
a `--dry-run`/`-n` push, a `--dry-run` reconcile, a `--help`/`-h` cc-notes invocation — is
dropped, since it publishes or runs nothing.

### The action hooks — side-effecting handlers

A handful of handlers *do* something rather than nudge, all deterministic, idempotent, and
fail-closed. Every sync runs as an async hook, so a network round trip never holds up the tool
call that triggered it. The auto-sync triggers dedup to **at most one sync per target repo per
turn** — a commit and a claim in the same turn sync once. A successful sync says nothing. A repo
with no remote or an offline box is a legitimate state, so nothing surfaces. A genuine sync
failure, such as a non-fast-forward push rejection, is recorded in session state.

`surface_sync_failures` shows each distinct message at most once per session. It
keys messages by their SHA-256 content hash, so a different message still surfaces.
A warning appears on your next tool call or prompt unless a later sync
of the same repo and remote succeeds first and clears it. Each wired remote keeps its own
warning, so a success on one never clears another's. For a failed wired remote, the hint says:
"cc-notes sync failed for <remote> — run `cc-notes sync --remote <remote>` to retry."
When the write landed in another repo, it names the directory:
"cc-notes sync failed in <dir> — run `cc-notes sync` there to retry."
A detached HEAD or a reconcile error still syncs, since the refs can ship even when reconcile
can't run.

**Auto-sync.** After a commit (`git commit`, `jj commit`, `jj describe`, `ccx vcs ship`), a
`cc-notes task claim` / `task start`, a `git merge` / `git pull` / `jj git fetch`, a push
(`git push`, `jj git push` — jj's git bridge moves only `refs/heads/*`, never the cc-notes
refs), or any cc-notes write — a mutating CLI subcommand (every noun's write verbs, bare
`reconcile`, and the two-level `task criterion` / `runbook step` / `runbook run` mutations)
or an MCP tool that isn't a known reader (a deny-list of the read tools, so the matcher
fails open: an unlisted future tool costs one harmless idempotent sync) — the pack runs
`cc-notes sync` itself in the background — once per turn across every trigger. The sync covers every
cc-notes-wired remote — each remote whose fetch refspec in the records backend's git config tracks
`refs/cc-notes/*` — via `cc-notes sync --remote <name>`, falling back to one bare
`cc-notes sync` when none is wired. Reads never sync. This replaces the old
"run cc-notes sync" nudge.

For a bound checkout, `records_git` reads `cc-notes.storage` from the checkout's local
config and uses `--git-dir=<commonDir>` for the records probes. Branch context stays
in the checkout.

The commands `cd /other/repo && git push`,
`git -C /other/repo merge topic`, `jj -R /other/repo git fetch`, and
`cc-notes -R /other/repo note add …` all act on `/other/repo`, outside the session repo.
Each sync and reconcile handler walks the parsed command legs, tracking every literal `cd`
and each leg's repository option. It walks up to `.git` to find the repository the leg ran
in and acts on that repository. The session repo syncs through its wired remotes. Any other
repo syncs bare in its own directory, once per repo per turn.

If a handler can't resolve a `cd`, it falls back to the event's working directory.
Unresolvable forms include `cd -`, a `$var`, a `~`, and a backtick substitution.
The handlers ignore `pushd`, subshells, and pipeline grouping. An MCP tool write targets the
event's working directory. A command outside any git repository spawns nothing. A repository
with no `refs/cc-notes/*` costs one ref probe and nothing else.

**Auto-reconcile.** After a `git merge` / `git pull` / `jj git fetch`, the pack runs
`cc-notes reconcile --into <current branch>` — carrying the merged branch's still-open tasks
onto your branch — then syncs, both in the background. A failed push surfaces the same retry
hint on your next event. On a detached HEAD (the colocated-jj norm — exactly where
`jj git fetch` runs) or a failed reconcile it only syncs — the fetched refs still ship; the
tasks stay put. This replaces the old reconcile-then-sync
nudge. jj merges and rebases match no trigger, so after one of those you still run
`cc-notes reconcile` yourself.

**The graph edges.** Two handlers write the relations an agent would otherwise have to
remember to write, and only when the answer is unambiguous. After a commit, if the session
holds exactly one claim — armed by a `task claim`/`task start` on either surface, disarmed by
`task done`/`task cancel` — the pack runs `cc-notes task link <id> HEAD` and says which task
it attributed the commit to, with the `task unlink` undo. Hold none or several and the
attribution would be a guess, so nothing is written. Likewise, a `task add` while exactly one
investigation is still open records the new task as that investigation's `follow-up`. Both
fail closed on everything — a cc-notes error, a missing binary, a timeout, an unreadable
session slot: because they run at `PostToolUse` the commit and the task already exist, so a
raised handler would cost real work. A missing edge costs one graph hop instead.

**The SessionEnd backstop.** A write-only session can end without ever hitting a sync
trigger (the memory mirror is the canonical case). At session end an async handler runs a
zero-network dirty check in the records backend. The check compares local `refs/cc-notes/*` tips
against their fetched copies under `refs/cc-notes-sync/<remote>/*` for every wired remote.
The handler runs `cc-notes sync` only when some wired remote is missing a local ref or holds
a differing tip; a tracking-only ref
(remote ahead) is no push moment. It is silent best-effort end to end — no remote, offline,
and timeout all stay quiet, and async dispatch drops its output anyway. Needs capt-hook >=
9.2, whose captain-hook plugin dispatches `run SessionEnd --async`.

Known limitations of this dirty check: ref-tip equality can't tell that a plain `git push`
already shipped an attachment's git-lfs content, so matching tips read clean even when that
payload never synced; and a remote-ahead ref (tracking newer than local) counts as clean,
since the backstop is a push-moment check, not a pull.

**The memory mirror.** The harness records durable agent memories as
`<slug>.md` files under a `memory/` dir inside a `.cc-pool` tree, and this handler mirrors
the repo-relevant ones into notes so they ride the repo instead of living only in the
harness. A cheap path gate (`MemoryWrite`) rejects everything but a memory slug file before
any disk read; the body is read back from disk so a `Write` and an `Edit` both yield the
final content; and the note is keyed by a `memory:<slug>` label, so the handler upserts —
`note list` to find an existing mirror, then `note edit` in place (skipping the edit when
title and body are unchanged) or `note add`. It mirrors only `feedback`, `project`, and
`reference` memories, never a `user` who-you-are memory or the `MEMORY.md` index. Because it
runs at `PostToolUse` the memory write has already landed, and every cc-notes call falls
closed to silence, so a failed mirror never disturbs it. A memory write is *not* an auto-sync
trigger: the mirror writes silently and leaves the push to the SessionEnd backstop, which
sweeps an unpushed mirror at exit. The cc-pool memory tree
is the mirror's alone: the internal-write record router hard-excludes it, so a memory write
is captured once, by the mirror, never also nudged.

**The plan capture.** An approved plan is the densest artifact a session produces — context,
approach, pitfalls, verification — and it lived only in `~/.claude/plans/*.md`, outside the
repo and outside the record. On `ExitPlanMode` this handler reads the plan text
(`planFilePath`, else the inline `plan`) and records it verbatim as an approved
`cc-notes plan`, titled from the plan's first `# ` heading and falling back to the plan
file's stem. The text rides `--body=` as one argv element: the handler shells out with a
bare argv and no shell, so there is no redirect for a `--body-file -` form to read. The
dedup key is the plan text's SHA-256, not its path — a session revises one plan file in
place across review rounds, so a path key would have captured the draft you sent back and
never the approved text.

A review round is one plan, not a pile of rivals. The handler remembers, per session, which
`cc-notes plan` it recorded for each plan file and under what title: the same file re-approved
under the same title is a revision, so the body is edited in place (it is LWW, and the drafts
stay in `cc-notes history`), while a changed title is a reused session planning different
work and mints a plan of its own with no supersede edge joining the two. The write itself is
uncapped — `max_fires` reserves its slot before the handler runs and only releases it on a
falsy result, so a cap here would burn the budget on a session's first few plans and drop
every later one in silence. Like every other cc-notes call in the pack it fails closed — a
failed capture stays silent.

**The answer capture.** An answer to `AskUserQuestion` is a decision the next session would
otherwise ask again, so the pack records every answer itself and the agent never records one by
hand. Right after `AskUserQuestion` returns, a foreground handler pairs each question with its
answer by exact question text (a multiSelect answer keeps its comma-joined labels, free
"Other" text records verbatim) and runs `cc-notes answer add`: the question as the title,
clamped to the 256-byte title cap, and a body of the answer, a `Question:` line with the full
text when the title was clamped, an `Options:` line, the user's `Notes:` annotation, and a
`Preview:` line carrying the picked option's preview. Every record carries `from:owner`,
`source:askuserquestion`, a `header:<chip>` label when the question has a header, and a scope
label from a visible heuristic. The scope is `scope:durable` when the header or the option text
says rule, standing, always, or never. It is also durable when the notes or the typed reply say
always, never, or going forward. Every other answer is `scope:ephemeral`. A title already recorded in the last 24 hours is skipped.

The record is anchored to the current branch, and the handler records silently.
It reads no transcript and calls no model, so a large session's evidence deadline cannot drop
it.

A background pass then refines what the foreground recorded. One small-model call re-labels a
scope it disagrees with and names the earlier durable answer each one replaces, which the pass
retires with `answer supersede <old> --by <new>`; the same `answer edit` adds up to ten
repo-relative files the session touched as path anchors. The refinement is best-effort: when it
fails or never runs, the heuristic scope and the branch anchor stand. An answer or note that
looks like a secret never records, because the refs sync to the remote.

A companion chat-capture pipeline records owner orders, permissions, and prohibitions typed in
chat or queued while the agent was busy. The foreground `UserPromptSubmit` pass
(`stage_chat_orders`) skips the model, `cc-notes`, and the transcript: it strips
`<system-reminder>` and `<pasted_content>` blocks, excludes `Stop hook feedback:`, slash-command
expansions, background-job or agent launch prompts, subagents, headless sessions, secrets, and
prompts without a `prompt_id`, and appends each surviving candidate's text and time to a durable
stage in session state with the hook input's `prompt_id`. A prompt counts as the owner's only when
a person typed or queued it: injected harness messages (`<channel>`, `<teammate-message>`,
`<agent-message>`, `<task-notification>`, `<cross-session-message>`) are rejected by transcript
provenance rather than text matching, so an owner prompt quoting one of those markers still
records. The verifier matches each staged candidate to its own transcript row (same `prompt_id`,
same text) and marks it `verified` only when that row's `promptSource` is `typed` or `queued` and
it is not `isMeta`, dropping system-origin rows (`CronCreate`, `ScheduleWakeup`, channel/task
injections) without a model call. An unverified candidate whose row is not visible yet retires
only when its own non-human row appears or a later human row supersedes it, so a late async
callback for an earlier prompt never deletes a newer staged prompt. Claude Code writes the row
only after `UserPromptSubmit` hooks return, so `record_chat_orders` (`async_=True`) runs on
`UserPromptSubmit`, `PostToolUse` (returning at once when nothing is staged), and `SessionEnd`,
and a `Stop` handler (`record_chat_orders_on_stop`) hands any non-empty stage to `capt-hook`'s
background pool and returns at once so tool-free turns drain without stalling turn end. Both serialize under
`ChatOrderLock`, drain verified candidates (preserving `verified=True` on staged `queued_command`
attachments and verified prompts across mid-batch retries) and scan new queued human messages
(`queued_command` attachments with `origin == "human"` and `prompt_source == "queued"` user events
from `scanned_count`), classify each via `evt.decide`, record matches verbatim with local time and
zone under `from:owner`, `source:chat`, `scope:durable` into `SessionAnswers` (editing repeats
within 10 minutes in place), persist positive classifications on staged candidates so write retries
never ask the classifier again, retire a candidate after a successful write, a negative
classification, or `CHAT_ORDER_MAX_WRITE_FAILURES` failed writes (logging a warning and recording a
captain-hook fault on give-up), and stage the recorded/updated notice through `deferred.defer` for
`float_deferred_notices`. Cursor
and Codex sessions carry no hook or transcript field distinguishing human-typed prompts from
daemon-sent ones, so they currently record nothing.

**The compact tracker.** Compaction wipes the window; the entities and owner orders the session
touched should not vanish with it. Every cc-notes entity call — an MCP tool or a `cc-notes`/`ccn`
leg of any Bash line — silently records which entity it touched and how (created, edited, or
explicitly shown; search/list/status results never count) into per-session state. Each entry
carries the touching agent; entries dedup by id within each agent, with short and full prefixes
merged. A `rm` drops every agent's entry for that id, and a 30-entry cap per agent evicts the oldest
pure-reads first. Every successful root-session `Write`, `Edit`, or `Bash` call (`record_written_notes`,
root only — only the session's own writes are recorded, never subagents') that targets a `.md` file — by `file_path` or as a literal absolute or
`~` target of `>`, `>>`, or `tee` — silently records the path and earliest write time into
per-session state (`WrittenNotes`) without reading the transcript. A companion `async_=True`
`PostToolUse` pass (`backfill_written_notes`, root only, uncapped until `backfilled` is true)
runs once per session through `tree_lines` (taking only the root transcript and skipping
sidechains, never scanning `subagents/` lanes) to recover the root session's earlier `.md` writes
and merge their paths and earliest write time into `WrittenNotes`.

On `PreCompact`, `mark_pending_compact_restore` records pending restore state (a per-compaction
generation and an armed summary-scan slot, without reading the transcript) and writes plain-stdout steering
instructions telling the compactor to carry every owner order and permission verbatim with its time
and answer id, carry every restriction with its source (an answer id, a `cci` seq or a `path:line`), and drop boilerplate
constraint claims. A companion `async_=True` `PreCompact` pass (`select_compact_owner_orders`) runs
while compaction executes so no synchronous hook ever waits on a model: it scans this session's
transcript through `cc_transcript` (`evt.ctx.t`) for the owner's typed prompts, human queued
messages, and `AskUserQuestion`/`AskQuestion` picks — applying the same `extract_owner_text`,
`SECRET_RE`, and provenance filters so pasted content, harness injections,
Stop-hook feedback, slash-command expansions, and tool output never reach the model — pairs them
with surrounding assistant replies within 6000 characters (keeping the newest on overflow), asks
TypeSafe Jev (`evt.decide`) which ones remain in force rather than answered, visibly completed, or
superseded by a later message, and stages the verbatim picks with their timestamps in session state.

When `SessionStart` fires with source `compact` — or on the next `PostToolUse` tool call or
`UserPromptSubmit` prompt when a harness omits or skips `SessionStart`, and on `UserPromptSubmit`
when Claude Code flushes the compact summary after `SessionStart`, the summary snapshot read is
incomplete, or `SessionStart` fires before the async `PreCompact` selection finishes — one ordered
synchronous restore emits a fenced block containing: (1) for the root agent, the two
commands that record and close a session commitment, then every open row of the session's
commitments ledger (labelled `session:<session id>`, written with `ccn ledger row set --session`) as
`<key> [<status>] <item> | words: … | owner: … | done when: …`, where a row whose status is not
`done` or `dropped` is open, (2) for the root agent, the `.md` files recorded in `WrittenNotes` as
the root session wrote them (only the session's own successful `Write`/`Edit` and literal absolute or `~` targets of `>`, `>>`,
or `tee` in successful `Bash` calls, plus earlier root writes recovered once in
the background via `tree_lines` across the root transcript with sidechains excluded), plus
every other `.md` file directly in those directories modified since the earliest recorded write,
grouped under each directory newest first as
`<name> | <MM-DD HH:MM zone> | <first non-empty line, clipped to 40 chars>`, unreadable files
skipped, within one restore part (6,000 bytes less the header) ending with
`+N older; ls -t the directories above for the rest.` when cut, placed after the
commitments so a long list spills into the next part, (3) every `from:owner` answer recorded in `SessionAnswers` for that
agent (captured from chat, an `AskUserQuestion` pick, a float, or an answer the agent added itself),
resolved to live heads, minus every answer id a done row's `answers` field names, newest first as
`<id> <time> <words, whole>`, (4) selected in-force owner orders from the transcript newest first as
`<local time with zone> <message verbatim>`, skipping any pick whose normalized text matches a
recorded `from:owner` answer's body text, (5) every unsourced restriction line from the compaction
summary (containing `never`, `do not`, `must not`, `until`, or `gated` without a cc-notes answer
id, `cci <seq>`, `path:line`, quote of a recorded owner answer or picked order, or cited parent
bullet, flagged for the agent to verify against the records; if reading the transcript summary
fails with `EvidenceIncomplete`, the restore still emits every other section and leaves the summary
scan armed for `UserPromptSubmit`), and (6) the touched-records digest
within 1200 bytes. Summary-only retries stay on `UserPromptSubmit` rather than `PostToolUse`. A failed ledger read emits a line naming the command to run instead of dropping
the rows. Nothing is cut by count: Claude Code saves a hook's context over 10,000 characters to a
file and shows the model only a 2 KB preview, so a restore longer than 6,000 bytes goes out in
numbered parts, the first at the restore and one more on each following `UserPromptSubmit` or
`PostToolUse` until all have arrived. Neither synchronous restore calls a model.

A root session's `SessionStart` (any source but `compact`, unless `HOOKS_CCN_LEDGER_NOTE=off`) also tells the model the one call that
records a commitment, so every promise or delegation it makes lands in the ledger the restore reads.

Claude Code 2.1.289 omits `agent_id` from `SessionStart` and supplies the parent session's
`transcript_path` even for subagent compactions. Those events resolve to `main`, so a
subagent receives the root's restore. Once Claude Code sends `agent_id`
on `SessionStart`, the same code restores each agent's own records and owner answers.

### The session bootstrap

The pack bootstraps its own binary. `ensure_cc_notes_binary` runs at `SessionStart` under
async dispatch (the captain-hook plugin's `run SessionStart --async`): it installs the
binary through the canonical installer when missing and reinstalls one older than v0.26.0
(the papercut command floor). Async dispatch drops the handler's output, so the availability line the agent
reads comes from `announce_cc_notes_available`, a once-per-session `UserPromptSubmit` nudge
that surfaces the installed version at the first prompt. The install reminder above speaks
only when the bootstrap couldn't land a binary.

## Silent unless cc-notes is installed

Every *workflow* nudge is gated behind the `CcNotesAvailable` condition, which
requires exactly one thing: the `cc-notes` binary on `PATH`. There is no
`refs/cc-notes/*` ref check — gating on that would be a chicken-and-egg wall,
since the adoption nudges that prompt the *first* cc-notes write would never fire
in a fresh repo that has no refs yet.

The one exception is the install reminder, gated on the inverse `CcNotesMissing`
(binary *not* on `PATH`). It's the only thing that speaks when the binary is absent,
so an opt-in repo whose auto-install didn't land a binary still gets a hint instead
of silence across the board.

The per-repo opt-in is the pack's **presence** in `.claude/hooks/packs.toml`,
which `cc-notes hooks install` records. A repo that doesn't want these nudges
leaves the pack out. Where the pack is enabled but the repo has no cc-notes data
yet, the Surface floaters shell out to `cc-notes` and get nothing back,
so they fall closed to silence on their own. `run_cc_notes` returns `None` on any
failure (missing flag, non-zero exit, timeout) and the parse helpers turn empty
output into nothing to render. The triggers cover the jj surface too —
`jj commit` / `jj describe`, `jj git push`, and `jj git fetch` all sync on their
own; only a jj merge or rebase still calls for a by-hand `cc-notes reconcile`,
since no matched command marks one.

## Settings

- `HOOKS_CCN_REPOS`: `os.pathsep`-separated absolute repository paths that the relay hook matches against concurrently, pooling deduplicated answers and naming `--repo <path>` in the warning header so sessions outside a git repository can open them.
- `HOOKS_CCN_LEDGER_NOTE`: set to `off` to suppress the `SessionStart` commitment-ledger note; any other value or unset leaves it enabled.

## Install

```console
$ cc-notes hooks install
```

This runs `uvx --isolated capt-hook pack add github:yasyf/cc-notes@latest`, which resolves
`@latest` to the newest release, caches the pack tarball, and records
`[packs.cc-notes]` in `.claude/hooks/packs.toml` — that file is all it writes.
The event wiring ships in the captain-hook plugin's own `hooks.json`; enable that
plugin (the dispatcher) with `uvx --isolated capt-hook skills install`, which `cc-notes init`
runs before the pack add — without it the pack is installed but dormant.
(`--isolated` keeps a machine-wide `uv tool install capt-hook` from silently
pinning `uvx` to a stale environment.) The source is unpinned on purpose:
the pack tracks `@latest`, and capt-hook
re-resolves it at most once a day and auto-fetches new releases, so the nudges
stay current on their own.

The pack cache (`~/.cache/captain-hook`) isn't committed, but `packs.toml` is, and
capt-hook auto-fetches the declared pack on the next hook event — a teammate who
clones the repo needs only the captain-hook plugin enabled. The SessionEnd
backstop needs capt-hook >= 9.2, the first release whose plugin dispatches
`run SessionEnd --async`.

## Test

The hooks carry inline tests. Run them against the module directory:

```console
$ uvx --isolated 'capt-hook>=11.0.0' pack test plugin
```

Each nudge declares its own `tests={Input(...): Warn()/Allow()}` cases covering a
firing trigger and a near-miss that must stay silent. The Surface floaters carry one
inline test each, proving a non-matching tool stays silent; their firing path shells
out to `cc-notes`, so the inline harness (which stubs `call_llm` and `evt.decide`, never
the CLI subprocess) cannot assert it deterministically.

The Record routers are model-gated, so their inline `tests={...}` mostly cover the cheap
static gate; a positive fires there only when the test supplies a stubbed verdict through
`llm=` or `decide=`. What the gate lets through, what the model routes to (note vs doc vs
log vs task vs papercut vs runbook vs investigation vs plan), the plan capture, and the per-key dedup are proven in `tests/test_cc_notes.py`, which stubs
`evt.ctx.decide`, `evt.ctx.call_llm` and `evt.ctx.git` directly.

Two handlers carry no inline tests at all: `sync_at_session_end` and
`announce_cc_notes_available`. This repo self-adopts the pack, so their firing paths run
real side-effects — a real sync, a real `cc-notes version` shell-out — the inline harness
can't contain; their coverage lives in `tests/test_cc_notes.py`. The `record.py` inline
tests assert each nudge's branch-invariant core, so they pass with or without a live
cc-notes MCP marker present. `mcp_active` swaps the suggested commands between MCP-tool and
CLI wording, but both branches share that core. The exact per-branch wording is proven in
`tests/test_cc_notes.py`, which sets a real session flag to drive the MCP branch.

The Surface floaters split into thin event wiring over pure helpers for parsing,
rendering, dedup, drift filtering, the precision filter, and task capping. Those
helpers, both gate branches (binary present opens it, binary absent fails it closed)
with `shutil.which` mocked, and the firing handlers with stubbed CLI, LLM and decision output
have direct unit tests in `tests/test_cc_notes.py`:

```console
$ uv run plugin/capt-hook/hooks/tests/test_cc_notes.py
```
