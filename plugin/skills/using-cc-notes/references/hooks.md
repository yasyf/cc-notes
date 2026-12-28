# Automatic hooks (capt-hook pack)

When the cc-notes capt-hook pack is enabled (installed via `cc-notes init` or `cc-notes hooks install`), four behaviors run automatically in the background without manual calls.

## Answers (automatic capture and recall)

- `record_user_answers` captures replies after every `AskUserQuestion` or Cursor `AskQuestion` in the background; `float_deferred_notices` acknowledges capture on the next event.
- Prompt-time surfacing draws from two sets: live `scope:durable` answers anchored to the current branch (skipped on trunk, whose newest answers are unrelated to the current session) and answers ranked by `cc-notes answer match` for the prompt.
- On the first prompt, `float_session_answers` surfaces up to 8 recent live durable answers for the branch plus one matched answer judged relevant by a small classifier. Prompts that mostly repeat another session's first prompt (such as a launch template) skip matched answers.
- On subsequent prompts, `stage_prompt_answers` picks one unseen answer in the background that the prompt clearly bears on or would violate, and `float_prompt_answers` injects that staged pick on the next prompt without a model call.
- After a compaction the restore brings back every owner answer captured, surfaced or added this session, whole, except the ones a done commitment row settles.
- File surfacing through `relevant` is opt-in: `git config cc-notes.answers.fileSurfacing true`. The `answers` seen-set tracks what has already surfaced.

See [Answers](answers.md) for the full record shape and lifecycle.

## Memory mirror

A `PostToolUse` hook watches harness memory writes and mirrors repo-relevant kinds (`feedback`, `project`, and `reference`; `user` memories are skipped) into notes keyed by a `memory:<slug>` label. First write creates the note; later edits update the same note one-to-one, using the memory's description as title and body verbatim, labeled `memory`, `memory:<slug>`, and `memory-type:<type>`.

List mirrored notes with `cc-notes note list --label memory`. The memory write always lands first and untouched; mirror errors fail silently. Because a memory write is not an auto-sync trigger, run `cc-notes sync` to publish it immediately (otherwise the `SessionEnd` backstop sweeps it on exit).

## Auto-sync and auto-reconcile

An async `PostToolUse` hook runs `cc-notes sync` across every cc-notes-wired remote (at most once per target repo per turn) after:

- Commits (`git commit`, `jj commit`, `jj describe`, `ccx vcs ship`)
- Pushes (`git push`, `jj git push` — jj's git bridge skips `refs/cc-notes/*`, so this hook moves them)
- Task claims (`cc-notes task claim`, `task start`)
- Merges/fetches (`git merge`, `git pull`, `jj git fetch`)
- Any mutating cc-notes CLI subcommand or MCP tool (reads never trigger)

Target repo resolution inspects `cd /other/repo && ...`, `git -C`, `jj -R`, and `cc-notes -R`, falling back to cwd when a `cd` cannot be resolved structurally (`cd -`, `$var`, `~`, backticks). Commands outside any cc-notes repository trigger nothing.

After `git merge`, `git pull`, or `jj git fetch`, the hook runs `cc-notes reconcile --into <current branch>` before syncing; on a detached HEAD (such as colocated jj) or a failed reconcile, it falls back to plain sync. Run `reconcile` by hand after a `jj` merge or rebase.

Both hooks are idempotent and fail-closed: successful syncs, repos with no remote, and offline hosts stay silent; genuine failures (such as a rejected non-fast-forward push) surface one short retry hint on the next tool call or prompt. At `SessionEnd`, an async backstop compares local `refs/cc-notes/*` tips against every wired remote's fetched tracking refs with zero network and syncs only when something is unpushed (requires capt-hook >= 9.2).

## Compact survival

After a compaction, `SessionStart` (or the next prompt, on a harness that skips it) restores one fenced block, in this order:

- **Session commitments**, for the root agent: the two commands that record and close one, then every open row of the session's commitments ledger on one line each, `<key> [<status>] <item> | words: … | owner: … | done when: …`. Record a row with `ccn ledger row set --session --key <slug> --field item=… --field words=… --field owner=… --field done=…` whenever you promise something or delegate work, and close it with `--field status=done --field answers=<answer ids it settles>` once an observation proves the check. A row whose status is not `done` or `dropped` stays open.
- **The owner's answers** recorded this session, newest first.
- **In-force owner orders** picked from the transcript, then **unsourced restrictions** from the summary to verify against the records.
- **Touched records**: one line per cc-notes entity the session created, edited or showed. Re-open one with `show`.

The whole restore fits into at most two 6,000-byte parts (Claude Code shows only a 2 KB preview of hook context over 10,000 characters, so a second part arrives with the next prompt or tool call). Open commitments keep priority over answers, picked orders, and touched records; any truncated section ends with a `+N more` line naming `ccn ledger show <id>` or `ccn answer search <query>`. A new compaction replaces any undelivered parts left queued from an earlier compaction instead of appending.
