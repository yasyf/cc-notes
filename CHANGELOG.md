# Changelog

All notable changes to this project are documented here.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- **The bundled skills load a short entry and read the rest on demand.** `using-cc-notes` drops from 10,078 to 5,340 bytes and `papercut-triage` from 7,038 to 4,161 bytes, so a compaction that restores a used skill brings back less. The MCP result rules, the record-kind table and the daily workflow move word for word into `using-cc-notes/references/` (`mcp-tools.md`, `record-kinds.md`, `daily-workflow.md`); the row shape, re-run rules, self-check and worked example move into `papercut-triage/references/`. Each entry's table says which reference to read at which step.

### Removed

- **The cc-notes capt-hook pack no longer tracks written markdown files across compaction.** `record_written_notes`, `backfill_written_notes`, `WrittenNotes`, and the written-notes compaction restore section are removed; tracking the documents a session writes moved to ccx's capt-hook pack. The cc-notes restore keeps commitments, recorded owner answers, picked owner orders, unsourced summary restrictions, and touched cc-notes records.

### Fixed

- **The compaction restore caps owner answers to one part and stops double-injecting on Claude Code.** Restored owner answers now clip words and notes to `RULING_WORDS_CAP` (240 characters, keeping the answer id as the pointer to the full text) and fit newest first inside one 6,000-byte restore part behind a "+<N> more, `ccn answer show <id>`" line when cut. On Claude Code, a prompt arriving during compaction leaves the restore build to `SessionStart` instead of building part 1 before `SessionStart` builds it again; hosts without a compact `SessionStart` (such as `pi`) still restore on the next prompt.
- **The compaction restore no longer replays full commitment rows or summary lines.** Each open row comes back as its key, status and the first sentence of its `item`, under the count of open rows and the command that reads one whole; the `Stop` reminder lists rows the same way. The scan that repeated summary lines as "unsourced restriction" is removed, since the summary already holds them. Recorded answers still come back whole.
- **A long session's compaction summary no longer grows with every compaction.** The `PreCompact` steering asked for every owner order verbatim and every restriction with its source, so each summary copied the last one's list and added to it. It now leaves out the text of open commitments and recorded owner answers, which the restore brings back, quotes only orders no cc-notes answer records, and gives each restriction that still binds open work one line with its source.
- **An answer the `AskUserQuestion` or chat-order recorder writes is synced right away.** Both recorders run the same `cc-notes sync` as the other hooks once they add an answer, so it no longer waits for the next commit, push or session end to reach the remote.
- **A record written through a hook reaches the remote even when the hook's sync runs out of time.** A hook-triggered `cc-notes sync` that passes its 15-second limit now hands the work to a detached `cc-notes sync` that outlives the hook, so a long ref advertisement or a backlog no longer leaves the new record unpublished.
- **A new record no longer waits behind a long push backlog, and a sync that found another running says so.** Sync pushes refs the remote has never seen in batches of their own, ahead of any update to a ref it has, at most 256 per push. Once a batch lands while another sync of the same remote is waiting, it stops so the next run plans again. A sync that finds another one running prints `queued: another sync of <remote> is running, held by pid <pid> (<command>) since <time>; it syncs again for this run before it exits` (`queued` in `--json`) instead of a bare `rounds: 0`.
- **An `AskUserQuestion` answer is recorded in one `answer add` that nothing edits afterward.** `record_user_answers` runs in the background. It sends the model's scope label, the session's path anchors and the retrieval text in that one add, and supersedes only the older answer. A new chat order also sends its retrieval text on the add. Tools that refuse an answer edited after creation now accept these as the owner's ruling. The session-start floor moves to 0.82.0, the first binary whose `answer add` takes `--retrieval-text`.
- **The compaction restore records written markdown as the session writes it and falls back on the next tool call.** Only the root session's own successful `Write`, `Edit`, and `Bash` (`>`, `>>`, `tee`) calls targeting `.md` files now record their paths into per-session state as they happen instead of scanning the 4 MiB transcript tail window, a one-time background pass recovers the root session's earlier writes from before the release across the root transcript history (sidechains and subagents excluded), `PreCompact` and the restore no longer fail when the transcript snapshot is slow or incomplete, and a skipped `SessionStart` restore runs on the next `PostToolUse` tool call.

- **Answer reads work again right after an upgrade.** Since 0.80.1, `answer match`, `answer show`, `answer list --label`, `status`, `relevant` and `answer add` failed with "run cc-notes reindex" on any index an older release wrote. Now the first read after an upgrade builds the new answer index itself.

### Added

- **The compaction restore names the notes the session wrote.** After a compaction the root session's restore lists, right after its open commitments, the markdown files it wrote or edited, including markdown written from the shell (heredocs, `tee`, loops) and any markdown modified in those directories during the session, grouped by directory newest first, each with its time and first line, up to a full restore part, so a pending-work list kept in a file is not lost.

- **Sessions outside a git repository can surface relayed answers and opt out of the `SessionStart` ledger note.**
  - `HOOKS_CCN_REPOS`: `os.pathsep`-separated absolute repository paths that the relay hook matches against concurrently, pooling deduplicated durable answers into its single pick and including `--repo <path>` in the warning header.
  - `HOOKS_CCN_LEDGER_NOTE`: set to `off` to suppress the `SessionStart` commitment-ledger reminder; any other value or unset keeps the existing note.
  - The relay also reads `$(cat <path>)` arguments from an earlier heredoc writing `<path>` in the same command when present or from the file on disk (applying the existing JSON string extraction when the text starts with `{`), while other `$(...)` forms stay skipped.

- **A session's promises and delegations survive compaction.** `ccn ledger row set --session --key <slug> --field item=… --field words=… --field owner=… --field done=…` records one in the session's own commitments ledger (labelled `session:<id>`, local, created on first use), and `--field status=done --field answers=<ids>` closes it. After a compaction the restore lists every open row on one line, ahead of the owner's answers, and every root session start names the call.

- **Closing a pull request shows the owner's newest answers that name it.** Before `gh pr close`, every live `from:owner` answer that mentions the pull request as `#N`, `/pull/N` or `PR N` appears newest first with its time. It never blocks the close, and it catches only answers that name the pull request; an answer that decided it without naming it, such as a tap on a card, is not shown.

### Fixed

- **The compaction restore no longer loses most of what it carries.** Claude Code saves hook context over 10,000 characters to a file and shows the model a 2 KB preview, so a long session's 20 to 40 KB restore reached the model as its first five answers. The restore now goes out in numbered parts of at most 6,000 bytes, one more with each following prompt or tool call, and nothing is cut: each owner answer appears once and whole as `<id> <time> <words>`, the 160-character cut and the 1,200-byte cap on transcript orders are gone, and answers a done commitment settles drop out. Answers the session adds itself now count as recorded in it.

- **The relay shows the one answer that bears on a message, or nothing.** It asked Jev about each of its ten candidates separately and showed every yes, so a send about a release drew loosely related rulings. One Jev pick now chooses the answer that bears directly on the message, with "none" offered first. On the eval of 20 sends that should surface a known answer and 12 that should surface nothing, it shows the right answer first for 9 of 20 instead of 7, and stays silent on 11 or 12 of the 12 instead of 6.
- **The relay considers every durable answer, not only hook-captured ones.** It matched only answers labelled `from:owner`, which half of the durable answers lack: every order or card tap a session records by hand. It now ranks all live `scope:durable` answers, and Jev still decides which ones it shows.
- **A relay shows only the owner's answers that bear on the message, or
  nothing.** The relay showed the three nearest lexical matches, which were
  unrelated nine times in ten. It now pulls the ten nearest and asks Jev, once
  per candidate, whether the answer bears on what the message says or decides,
  and shows up to three it says yes to, most likely first.
- **A floated answer now shows what the owner decided.** The prompt pick
  floated only an answer's title, which for an `AskUserQuestion` answer is the
  question, so "Raise the line budget?" arrived without his yes or no. It now
  shows `<id> <time> <question> → <answer>`.
- **An answer recorded this session can float again.** Recording an owner's
  chat order or `AskUserQuestion` answer marked it seen, and the prompt pick
  skips seen answers, so the session that recorded a ruling could never be
  reminded of it. Recording now keeps it for compaction without marking it seen.
- **The prompt pick reaches answers that share one rare word with the
  prompt.** It matches with `answer match --nearest`, since the model pick
  already filters what floats.

### Added
- **Every answer can store a typo-fixed `retrieval_text` for matching.**
  `model.Answer` gains `RetrievalText` (`retrieval_text`), carried on `set_body`
  as an optional field so older `cc-notes` binaries keep reading and editing
  answer chains without unknown-op errors, fed into `answer match`'s Okapi BM25
  index alongside question, labels, and body so misspelled answers still match
  correctly spelled queries, and included in the answer corpus digest so dense
  corpora re-embed backfilled answers. A retrieval-text-only
  write leaves `body`, `title`, and `updated_at` untouched; a body edit without
  `--retrieval-text` keeps the stored `retrieval_text`. Accepted via
  `--retrieval-text` on `answer add` and `answer edit` and `retrieval_text` on
  the MCP `answer_add` and `answer_edit` tools, shown by `answer show --json`
  while leaving the owner's verbatim `title` and `body` untouched. The
  capt-hook pack populates it asynchronously with a cheap structured model call
  for `AskUserQuestion` answers, chat orders (reading the preceding assistant
  message from the session transcript), and hand-recorded `answer_add` /
  `cc-notes answer add` calls, never blocking recording on a model failure, and
  `plugin/scripts/backfill-answer-retrieval-text.py` backfills existing live
  answers once with bounded parallelism.
- **The owner's closest recorded answers ride along with a relay.** When a
  root session sends a `SendMessage`, asks with `AskUserQuestion`, steers or
  asks with `ccu steer` or `ccu ask`, or puts a card up with `cc-present ask`
  or `push`, the pack matches the outgoing text against his `from:owner`
  durable answers and adds the top three, with id, time and his words, as
  context. It never blocks the call.
- **A coordinator's `ccu decide` card and `ccu task` brief get the same
  answers.** The relay now reads the brief or the card's text, skipping
  trailing options such as `--role` or `--apart` and the doc's JSON keys, so a
  card or brief that reverses one of his rulings shows it first. A command
  that passes any operand as `"$(cat file)"` is skipped, since the text the
  owner would read is not on the command line.

### Removed
- **Dispatches and messages are no longer refused over a durable answer.**
  `gate_sends_on_answers` blocked an `Agent` dispatch or `SendMessage` it
  judged an answer bore on until the same text was sent again; it misfired on
  unrelated sends, so it is gone. Answers still float on prompts.

### Security
- **Builds with Go 1.26.11.** It fixes the `net/http` vulnerability
  [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859) that `govulncheck`
  reports against Go 1.26.10.

### Changed
- **`answer match` ranks with plain Okapi BM25.** Every hand-tuned floor,
  rarity cutoff, title boost, length bias, `match:<phrase>` priority and the
  `--nearest` flag (with its MCP `nearest` input) are gone. Answers are scored
  with Okapi BM25 (`ccx`'s k1 and b) over the lowercase letter and digit runs of
  question, labels and body, so `S3` stays one word, zero-score hits are omitted, ties break by newest update then id,
  and `--json` returns the answer summary plus `score`.
- **`answer match` takes its text as several words.** Like the search verbs,
  `ccn answer match spend cap pause` now ranks answers against the text
  `spend cap pause` instead of refusing with `accepts 1 arg(s)`; a quoted
  text and `-` for stdin run as before.
- **A search of several words finds records holding them apart.** Every
  search (`search`, `answer search`, `note search` and each other kind's, and
  their MCP tools) used to keep only records holding the whole query as one
  phrase, so `answer search "spend cap pause"` missed the ruling titled
  "spend-cap pause". Each word now counts: a record holding any of the query's
  words is found, one holding more of them ranks first, and among those a
  title match still outranks a label match, which outranks a body match. Stop
  words and words under three letters count only when the query has no other.
  The search verbs also take the words as several arguments, so
  `ccn answer search spend cap pause` runs instead of refusing with
  `accepts 1 arg(s)`.
- **A read waits out a long sync instead of failing.** A read that finds the
  managed authority held now waits up to 60 seconds for it, twice a write's 30,
  so a `cc-notes sync` that holds the lock for over 30 seconds no longer fails
  the reads queued behind it with `managed authority busy`. `CCN_LOCK_WAIT`
  still shortens either wait.
- **A read in a fresh clone answers at once.** With no managed authority, a
  read takes entity tips from the Git refs and folds only what it reads,
  instead of waiting for the import of every record. On a thin worker holding a large repository's 18,782 refs, the first
  `answer search` took 4.6 s instead of 158 s, and `plan show` 2.3 s, both
  byte-identical to the output after the import. Writes still wait for the
  import, which now folds its records on eight readers: 49.5 s instead of 158 s.

### Added
- **A dispatch or message a durable answer bears on is refused once.** Before
  an `Agent` dispatch or a `SendMessage` string leaves, `gate_sends_on_answers`
  runs `answer match` on its text and the same small classifier the prompt
  floats use. When it picks an answer, the call is refused with that answer's
  id, question and chosen answer, so the sender reads it before the step goes
  out; the same text sent again passes. Each new text is judged once, whether
  or not its answer surfaced earlier in the session.
- **`answer match --nearest` ranks without the floors.** Every answer sharing
  one rare word with the text competes on the same score, and `--limit` keeps
  the best; the MCP `answer_match` tool takes `nearest`. A question checked with
  its findings no longer misses a ruling whose subject sits only in its body:
  the floors reach a long text's ruling only through two rare words in the
  ruling's own question, so a ruling given under a narrower question never
  came back.
- **A write that a local default keeps on this clone says so.** An entity
  with a `*.log` attachment, an attachment over 10 MiB, or a `lane-brief` label
  stays off the remote. Until now, only `cc-notes sync` mentioned this, so a
  lane on another machine reading the entity found nothing. The write now
  prints one line on stderr per entity, naming the entity, the default, and
  `ccn local unmark <id>` to publish it, such as `cc-notes: kept local by
  default: log 50ae570, attachment ci-go-117663-baseline.log matches *.log`.
  MCP returns the same line as a notice. A write with `--sync` or `--local`
  prints nothing.
- **`answer match` finds an answer by words only in its body, and draws far
  fewer on a line that merely shares a word.** An answer whose deciding words sit
  in its body now matches when three rare words of the text make up at least half
  of its rare words. Rarity floors on both paths cut the rulings a real report
  line draws from 2.41 to 0.52 on average.
- **An answer reaches a session by its own words.** `answer match TEXT` ranks
  answers by the rare words they share with a text, with `match:<phrase>` labels
  first, capped at 5. The first prompt of a session and the per-prompt pick use it, so
  a durable answer with no branch, path or dir anchor reaches a session whose
  prompt names its topic.

### Fixed
- **`answer match` counts a hyphenated name once.** Its floors, two rare
  words of the text in an answer's question or three anywhere, counted each
  term a joined name yields, so `acme-east2-prod` alone made five
  (`acme-east`, `acme`, `east`, `2-prod`, `prod`) and drew any answer naming
  the same environment. Each run of letters and digits joined by dots or
  hyphens now counts once, at the rarity of its rarest shared term, and so do
  names sharing a term, such as `prod` beside `acme-east2-prod`. Ranking and
  `--nearest` are unchanged.
- **A ref a Git command deleted or rewound comes back on the next write or
  sync.** A `git fetch` with `fetch.prune` and a forced
  `+refs/cc-notes/*:refs/cc-notes/*` refspec deletes every record the remote
  lacks and rewinds every unpushed append. Each write to such a record then
  refused with `managed authority unavailable; run cc-notes reindex`, and that
  reindex ran for minutes and made the loss final. A write or `cc-notes sync`
  now re-points the ref at the managed authority's tip first, and `cc-notes
  sync` prints `restored (deleted or rewound outside cc-notes): N`. A ref moved
  onto a commit unrelated to its managed tip still refuses, naming both tips
  and the `git update-ref` that restores cc-notes' copy. While `cc-notes
  reindex` rebuilds an existing authority, reads answer from that authority, so
  `list` never names a record `show` cannot load.
- **`--commit` anchors a full sha this clone has not fetched.** A shallow clone,
  such as a thin worker's, lacks a PR head it never fetched, so `note add --commit
  <sha>` refused with "no commit". A full sha the clone lacks is now fetched
  from the derived remote first, and only a sha the remote lacks too is
  refused. An abbreviated sha or a revision still has to name a local commit.
- **A write no longer grows with the number of records.** The query generations
  a pinned reader reads now live as versions of each query key, pruned once
  neither the current nor the active generation can see them, instead of a graph
  of hash-addressed nodes with a hash index and reference counts. A write
  rewrites only the keys it changes and the versions it prunes. The authority
  moves to `authority-v3.db`: the first command after upgrading copies
  `authority-v2.db` into it without the old graph, which takes seconds and no Git
  reindex. An older binary keeps using `authority-v2.db`; each adopts the refs
  the other moved on its next write to that ref or on `cc-notes sync`. Git refs
  stay the source of truth, so a damaged `authority-v3.db` can be deleted and
  rebuilt with `cc-notes reindex`.
- **A reindex no longer blocks reads or writers while it builds.**
  `cc-notes reindex` builds the replacement authority from one snapshot of the
  refs without the authority lock, then takes it only to fold in what writers
  published meanwhile and swap the replacement in. A rebuild that mints a new
  source revision (drifted refs, a legacy import) and finds the head moved
  writes its projection, with the writers' changes applied, as the successor of
  their head, instead of building again under the lock, which on a repository
  of 120,000 source revisions locked reads out for about 38 minutes. A writer
  or reader that still times out names the holder: `held for 30s by pid 4242
  (cc-notes reindex) since <time>`, or `by readers`. Two reindexes serialize on
  their own `rebuild.lock`.
- **A reindex builds about 10 times faster.** The build no longer flushes its
  file to disk after each of its commits, one per imported source revision, and
  flushes it once before the swap: a repository of 120,000 source revisions
  reindexed in 202 seconds instead of 2,370.
- **A full listing no longer re-folds what it just cached.** The fold cache held
  16,384 entries, and a repository with about 14,000 live records filled its
  hint index so far that listing them evicted entries the same listing had
  written, so every later listing folded them again. The cache now holds 32,768
  entries, in a new `cc-notes/folds-v6` directory; the old `folds-v5` directory
  is no longer read and can be deleted.
- **The object index write-ahead log stays bounded.** Index
  writes came from short-lived connections whose passive auto-checkpoint
  always raced a concurrent reader, and read-only connections cannot
  checkpoint, so in a clone with many live MCP servers the log never reset:
  one large-repo store reached a 12 GB log beside a 4.7 GB database, and every
  `doc list` took over a minute. A write that leaves the log at 64 MiB or
  more now waits up to five seconds for older readers and truncates it, and
  `journal_size_limit` caps what a reset leaves behind. Reindexing also
  commits one pack at a time, so a killed or canceled rebuild keeps the
  packs it finished and the next run indexes only the rest.
- **`answer list` result cache rewrites entries in place instead of leaving
  stale files behind.** In 0.73.4, the cache named each entry after the exact
  set of answer ref tips, so every answer change left the previous entry
  behind and eventually evicted entries from the shared 2,048-entry relevance
  cache. Each query (filter, binary, records repository) now keeps one entry
  that records the answer ref tips it was computed from, is served only while
  they match, and is rewritten in place when they change.
- **`sync` still pushes every other ref when one attachment fails to
  upload.** `sync` uploads attachments before it pushes refs, and any
  upload failure used to fail the whole run with nothing pushed. GitHub
  answered one verify with a 422 right after a successful PUT, and every
  record in that clone stayed local until a later `sync` happened to get
  through. Now `sync` retries a refused verify twice, one and then three
  seconds later. An object that still fails holds back only the refs that
  reference it, and every other ref pushes. The run exits non-zero naming
  each held entity with the server's status and message, and prints
  `held (attachment upload failed): N`, which `--json` reports as `held`.
  The next `sync` retries the held refs.
- **A ref whose objects the remote withholds waits for the next `sync`,
  and every other ref still syncs.**
  In a `blob:none` clone, `sync` fetches the blobs a remote ref's chain is
  missing before it folds that ref. If the remote refused one of them, the
  whole run failed before anything was folded or pushed. GitHub refused one
  that way for about a minute after another clone pushed it, and every local
  record stayed off the remote until it relented. Now `sync` retries the fetch
  one ref at a time and skips each ref whose objects are still missing. Every
  other ref folds and pushes as usual. The run then exits non-zero naming each
  skipped ref and the fetch error, and prints `deferred (objects unavailable):
  N`, which `--json` reports as `deferred`. The next `sync` tries those refs
  again.
- **`history` folds a long chain once, not once per commit.** It refolded
  every prefix of the chain from the root and kept every step's snapshot, so
  `ledger history` on an 11,381-commit ledger visited about 65 million commits
  and held 11,381 ledgers in memory before printing a line. It now carries one
  fold forward a commit at a time, refolds a prefix only when a checkpoint
  changes the seed it starts from, and diffs each step against the one before
  it as it goes, holding two snapshots. The trail it prints is unchanged.
- **A commit the clone does not hold no longer reloads every pack index.**
  Every lookup that missed made go-git decode every pack's `.idx` again before
  retrying, in case a new pack had landed. `relevant` checks each record's
  commit anchors, so every record anchored to a commit the clone never fetched
  paid a full reload, which on a 758-pack clone meant re-hashing every index
  each time. A miss now reloads the indexes only when the pack directory
  changed since they were listed, or when a read failed partway through
  loading them.
- **Reading an object no longer costs millions of syscalls in a many-pack
  clone.** go-git decodes every pack's `.idx` the first time a command reads
  an object, one read per fanout entry and per bucket of each table. On a
  637-pack clone that was about 2.9 million reads, most of them four bytes,
  for each command, and `relevant` runs once for every file an agent reads.
  Pack indexes now decode through a 64 KiB buffer.
- **The fold cache scans its directory once per process.** Concurrent first
  writes to the cache each listed and stat'ed every entry, up to 16,384 files
  apiece. The first write now seeds the cache once and the others wait for it.
- **A partial clone's blobless fetch no longer breaks every read.** In a
  `blob:none` clone, a plain `git fetch` staged other agents' records without
  their `ops.json` blobs, `sync` published those refs, and one incomplete
  chain failed every `list` and `search` of that kind. `sync` now fetches the
  objects its refs lack before folding them, and every read of a record chain
  that meets an incomplete one fetches it from the promisor remote and
  retries, `history`, merges, and the attachment scan `sync` runs included.
- **`-C` points at `--repo`.** A git-style `-C <dir>` on any verb, such as
  `ccn -C <dir> papercut`, now answers `did you mean --repo?` alongside the
  verb's accepted flags, instead of listing those flags with no remedy.

### Changed
- **Any process running as the same user can now connect to the helper daemon.**
  Runtime peer and child signature checks and trust configuration are removed
  through `daemonkit` and `fusekit`, while installation still verifies the helper
  app signature and activation readiness compares the installed app bundle
  version instead of hashing the executable.
  Builds against daemonkit 0.35.2 and fusekit 1.21.0 with Go 1.26.10.
- **`answer list` reuses its stored result when answer refs match.** Previously,
  it folded every answer with one cache read and JSON decode per ref before
  labels, anchors, and `--limit`, so in a repository with 4,322 answer refs,
  capt-hook's `answer list --label scope:durable --branch <branch> --limit 12`
  did 4,322 reads for at most 12 answers. It reads refs once, reuses its entry
  in the bounded relevance cache when refs and tips, filter flags, op
  vocabulary, binary, and records repo match, applies `--limit` after sorting,
  and recomputes without timers when any change moves or drops a tip. A result
  with an answer holding ops this binary cannot fold is listed but never stored.
- **The capt-hook pack nags less.** It no longer nudges on a verbose code
  comment, a red CI run, debugging subagents, verdict-looking files, or an open
  investigation at Stop. It also drops the "cc-notes is installed" prompt, the
  commit-decision check (one model call per commit), the `cc-task:` trailer
  reminder on every commit, and the native-task mirror warning. The answer
  capture and the memory mirror still record, but say nothing about it, and the
  plan capture no longer appends the native-tasks advice to its confirmation. The
  durable-file, evidence, purge-bound path, commit-link, and lease reminders and
  the stale-record notice now speak at most once per agent. The CLI and MCP
  purge-bound path nudges are now one hook.
- **`task done` links no foreign `HEAD`.** Run with `--repo` from a working
  directory outside that checkout, `task done` links no commit unless
  `--commit` names one, instead of anchoring that checkout's unrelated `HEAD`.
- **MCP tools name each argument one way.** The record a tool acts on is always
  `id`, a criterion is `criterion`, and free text explaining an action is `note`.
  `task_criterion_*`, `task_validate`, and `task_comment_list` take `id` (was
  `task`) and `criterion` (was `crit`); `papercut_show` takes `id` (was
  `log_id`); the investigation transitions and finding dispositions take `note`
  (was `text`); `plan_done`/`plan_abandon` take `note` (was `outcome`); the
  `_expire` tools take `note` (was `reason`); `log_add`/`log_append` take `text`
  (was `entry`), like every other entry's content. A rejected old name points at
  its replacement, and `papercut` given a `title` points at `body`.

### Added
- **`list --full --json` returns whole records from one listing.** A
  caller that needed bodies, creation times, or supersede edges for a set of
  docs ran `doc show` once per id, and each `show` re-read the docs namespace
  twice to derive its reverse `supersedes` and `live_head`. `note list`,
  `doc list`, and `answer list` now take `--full`, which emits each stored
  record (body, `created_at`, forward `superseded_by`, anchors, verify and
  expiry fields) from the same single listing the summary uses, with the same
  filters and order. The fields `show` derives per record (`supersedes`,
  `live_head`, `drift`, attachments) are left out. `--full` requires `--json`,
  and the `*_list` MCP tools take `full`.
- **`doc edit --append` adds a paragraph to a doc.** Extending a doc
  meant rewriting its whole body with `--body` or a checkout, so agents
  recorded addenda as separate notes instead. `doc edit <id> --append <text>`
  (`-` reads stdin, `--append-file` reads a file) adds the text as a new
  paragraph, and `doc_edit` takes `append`. The paragraph is added to the body
  as it stands when the edit lands: a concurrent edit that wins the race is
  re-read and kept, never overwritten. It records an ordinary body edit in
  `history`, and it excludes `--body`.
- **`$CCN_REPO` names the repository when `--repo` is absent.** A
  command run from a directory outside any checkout, such as an agent's
  scratch directory, failed with `not a git repository` unless every call
  carried `--repo`. Export `CCN_REPO=<path>` once and every command, and
  `cc-notes mcp`, writes to that repository's `refs/cc-notes/*`. An explicit
  `--repo` still wins, and a `$CCN_REPO` that is not a directory fails naming
  the variable.
- **Name the commit a task closes on.** `task done --commit <rev>` (repeatable)
  links the named commits instead of `HEAD`, and `--no-commit` links none, for
  work that landed in another repository. `task_done` takes `commits` and
  `no_commit`.
- **Close a task with a note.** `task done --note` and `task_done`'s `note`
  record a closing note as a task comment in the same commit as the close.
- **Every free-text flag takes a file.** Each verb that records `--body` (note,
  doc, answer, task, sprint, project, ledger, runbook, investigation, plan,
  papercut, and their edit and comment verbs) also accepts `--body-file
  <path>`; `log add`/`log append` accept `--entry-file`, and `runbook step
  add`/`edit` accept `--text-file`. `-` reads stdin; the flag and its file twin are
  mutually exclusive. `investigation append` gains `--body` and `--body-file`
  beside its positional `TEXT`.
- **Share records storage across checkouts.** `cc-notes storage bind --source PATH`
  binds a checkout to a local repository's records through `cc-notes.storage` in
  its git configuration. Entities, sync, Git Large File Storage (LFS)
  attachments, and the fold cache use the records repository. HEAD, branches,
  anchor resolution, ancestry, witness checks, author identity, and the
  relevance cache stay with the checkout. Binding does not fetch, copy records,
  install hooks or refspecs, or start services. Shallow history that cannot
  establish commit reachability reports `HISTORY-UNAVAILABLE`, below `DRIFTED`
  and above `STALE`, without increasing `needs_review` counts. Malformed
  bindings and unavailable, replaced, or redirecting backends fail visibly
  instead of returning an empty corpus.

## [0.63.8] - 2026-10-01

### Fixed
- **The compact restores never pass 7,500 bytes together.** In 0.63.6 the
  answer restore printed every durable title even past its budget, so a session
  with many durable answers pushed the SessionStart total back over Claude
  Code's 10,000-character limit and cut the last pack's output from the
  preview. The answer restore now stays under `COMPACT_RESTORE_BUDGET` (7,500)
  less the 3,000-byte digest. Durable titles still claim the budget first and
  are never clipped. The ones that do not fit are counted as `+N more durable
  answers` with a pointer to `answer list --label scope:durable` and the
  drive's handoff doc. Other answers print only after every durable title is
  in.

## [0.63.6] - 2026-10-01

### Changed
- **The compact restore prints every durable answer's title.** Each
  `scope:durable` answer the session captured or surfaced gets its own line
  with its id and full title, even when the titles alone pass the 4.5 KB
  budget. The budget now governs only excerpts and other answers. Excerpts
  attach in rank order until one does not fit. Other answers then print as
  title lines while room lasts, and the rest are counted. The
  `also (read with answer_show):` overflow line, which clipped titles to 60
  characters, is gone.

## [0.63.5] - 2026-10-01

### Fixed
- **The compact restores fit in the context Claude Code injects.** Claude Code
  writes SessionStart context over 10,000 characters to a file and injects only
  a 2 KB preview. The answer restore printed every answer's full body, so a
  long session's 30 answers came to 19 KB and the agent saw three of them. The
  restore now stays under 4.5 KB: durable answers first, newest first, one line
  each with a 160-character excerpt. The answers that do not fit are listed by
  id and title on an `also (read with answer_show):` line, and any left after
  that are counted. The touched-records digest stays under 3 KB the same way: a
  `show` body too large for the budget prints as its pointer line.
- **The touched-records digest names real ids.** A tracked MCP create recorded
  the start of the response JSON (`[{"type`) as its id, and a Bash `cc-notes`
  call recorded `{"stdou`. The tracker now reads the MCP text blocks and the
  Bash stdout.

## [0.63.4] - 2026-10-01

### Fixed
- **A repository provision reports why the helper's source fleet is stuck.**
  cc-notes repins to fusekit v1.20.1. When the helper had published a desired
  source fleet that its topology controller never applied, every later
  `cc-notes init` failed its provisioning with `desired source fleet changed
  during every bounded CAS attempt`, although nothing had changed. Provisioning
  now waits up to 30 seconds for the pending fleet to apply. If it does not, it
  fails with `desired source fleet generation N is not applied` and the
  controller's own error. The helper also writes that error to `holder.log`
  when the controller fails.

## [0.63.3] - 2026-09-29

### Added
- **The `ledger` entity kind: a keyed row set refreshed in place from an external
  system.** The ten existing kinds all model one thing an agent wrote down. None
  of them models the many like units a long drive is actually tracking — ninety open pull
  requests, a package per migration wave, a stack per apply — where the state lives
  somewhere else and an agent's job is to keep a register of it current and to
  remember, per unit, what only the agent knows. Spelled as tasks that register
  churns a hundred entities per refresh; spelled as a doc it is a markdown table
  nothing can query.

  A ledger carries rows keyed by a string the external system already owns, each a
  flat map of string fields resolved field by field last-write-wins. `ledger sync`
  writes a whole row set in one commit and merges each row's named fields into the
  row already keyed by it, so a field the refresh does not name keeps its value —
  which is what lets a hand-set hold reason and the head sha a triage pass last
  graded survive a twenty-minute cadence that rewrites everything the external
  system reports. `--prune` removes the rows the set omits, which is how a unit that
  left the external system leaves the register, and a pass that would change nothing
  writes nothing. Field-wise merging is also what lets a refresh lane and a triage
  lane write one row concurrently and converge on the union instead of clobbering
  each other.

  Rows order by a fractional index like runbook steps, so inserting never renumbers
  neighbors; `--where NAME=VALUE` narrows both `ledger show` and `ledger row list`.
  Ledgers carry the same anchors, labels, comments, and active/archived lifecycle as
  a runbook, project in the FUSE tree read-only, and rank in `relevant` and `search`
  over their row keys and field values. Thirteen MCP tools cover the surface.

- **`cc-notes status --tasks` reports only the task buckets.** It returns the
  branch, the backlog with readiness, your branch's tasks, and the in-progress
  leases, the same rows `status` prints, without folding the other kinds or
  running the note, doc, and answer drift review behind the counts. The MCP
  `status` tool takes a matching `tasks` argument.

### Changed
- **`relevant` scopes cache dependencies and batches ancestry.** Cache lookups
  hash only the entity namespaces the command reads, the resolved base, HEAD,
  and branch refs named by those entities. Commit and branch anchor scoring now
  reuses one native Git ancestry walk instead of repeatedly decoding pack
  indexes through go-git. Unrelated refs no longer invalidate cached results.

- **No hook holds a tool result while it recalls or classifies.** The prompt
  float moved off the synchronous path; the `PostToolUse` handlers that cost the
  most had not. Over 6,769 `PostToolUse` dispatches on one machine, 383 took more
  than 5 s and the slowest took 26.4 s, with `record_user_answers` abandoned 14
  times at captain-hook's collection cutoff and `float_note_context` 9. Each was
  a `cc-notes relevant` subprocess, a small-model filter, or a triage call plus
  one `answer add` per answer, all of it between the tool finishing and the agent
  seeing its result.

  `float_note_context`, `check_note_staleness`, and `record_user_answers` now run
  `async_=True`, after the result has gone back. Claude Code never reads a
  background hook's output, so each stages its advisory through the new
  `deferred.defer` and `float_deferred_notices` floats the queue on the next
  `PostToolUse`, `PostToolUseFailure`, or `UserPromptSubmit`. An advisory now
  arrives one event after the event that earned it; the records it describes are
  written on the same schedule as before. The answer capture holds a
  session-scoped lock across list, triage, record, and supersede, so two
  background captures cannot both read the candidates before either records and
  leave a superseded answer live.

  `nudge_record_durable` keeps its synchronous model call. A `max_fires`-capped
  hook cannot make this move: captain-hook reserves a fire before the handler
  runs and releases it unless the handler returns a result, so a capped hook that
  defers instead of returning would never consume its cap.

- **The per-prompt answer filter considers 12 candidates, not 50.** Moving the
  pick into the background stopped it costing the prompt, but at 50 candidates
  it still did not finish inside captain-hook's 180 s async budget, so no answer
  ever floated. The pick is a structured small-model call whose prompt is the
  candidate list: 50 candidates render 15.3 KB and timed out at 180 s, while 10
  to 12 render 3.0-3.7 KB and returned in every run measured, the slowest at
  105.7 s. `ANSWER_CANDIDATE_LIMIT` drops to 12, the largest list measured that
  lands. Answers past the cap are not lost, only deferred: they stay unseen and
  become candidates on a later prompt.

- **The plugin reinstalls cc-notes older than 0.55.0.** The session-start
  task float reads `status --tasks`, which 0.54.0 and older binaries reject, so
  the install floors in `bootstrap.py` and `hooks/ensure-cc-notes.sh` move from
  0.46.0 to 0.55.0. That also carries the fold cache, relevance cache, and
  `--attached` fixes to machines already on 0.46–0.54.

- **Auto-sync runs in the background.** Every hook that runs `cc-notes sync`
  (after a commit, a task claim, a push, a merge or fetch, or a cc-notes write)
  is an async hook, so the fetch and push round trips no longer hold a
  worker thread while the tool call waits. A successful sync, a reconcile, and
  a benign outcome (no remote, a timeout) say nothing; the "Synced cc-notes
  refs." and "Reconciled merged tasks onto <branch>." lines are gone. A genuine
  failure is recorded in session state, and `surface_sync_failures` shows its
  retry hint once, on the next tool call or prompt. Warnings are kept per repo
  and wired remote, and a later successful sync of that same remote clears
  its warning first. The per-turn dedup and the
  SessionEnd backstop are unchanged. Commit and claim syncs are no longer
  capped at the nudges' three fires per session. After a commit, the
  background hook writes the `task link` edge onto the task the session holds
  before it syncs, so the push carries the edge; a failed link surfaces its
  retry the same way.

### Fixed
- **A prompt no longer waits on the durable-answer pick.** `float_prompt_answers`
  ran `cc-notes answer list` and a small-model filter inline on `UserPromptSubmit`,
  so every prompt after the first paid the whole pick before the agent saw the
  prompt. On one machine that was 25 s per prompt, captain-hook's collection
  cutoff, after which the verdict was abandoned and nothing surfaced at all — the
  cost was paid for no answers. The pick moves to `stage_prompt_answers`, an
  `async_=True` hook that runs after the reply has gone back and stages its result
  in session state; `float_prompt_answers` now reads that state and nothing else,
  so the prompt path makes no model call and no cc-notes call. A pick floats on
  the first prompt after it lands, and an answer another trigger surfaced in the
  meantime drops out of the float. A failed pick no longer swallows its
  exception: it stages nothing and records a captain-hook fault, so a dead backend
  is told to the user at the next session start instead of costing a silent call
  on every prompt.

- **Sync and reconcile act on the repository the command ran in.** The
  merge, push, commit, and claim hooks always reconciled and synced the
  session's repository, so a `cd /other && git merge` in one repository
  reconciled tasks in another. Every sync and reconcile hook now resolves the
  target from the command's `cd` prefixes and its `git -C`, `jj -R`, or
  `cc-notes -R` option. It syncs that repository and does nothing outside a git
  repository or in one with no cc-notes refs.

- **The session-start task float reads `status --tasks`.** `float_session_tasks`
  ran a full `status` on the first prompt and read only its task buckets. It
  needs a cc-notes binary that has `--tasks`; an older one fails the call and
  the float stays silent.

- **The cross-author signal matches non-ASCII paths.** `relevant` parsed
  `git log --name-only`, which quotes a non-ASCII path under the default
  `core.quotePath`, so a teammate's change to such a file never matched its
  anchor. It now reads `git log -z`, whose names are never quoted.

- **Reads stop re-folding a large repository on every call.** The fold cache
  held at most 1024 entries, so a repository with more live entities thrashed:
  every full listing evicted entries it had just written and folded them again
  on the next call, and concurrent sessions evicted each other's. A repository
  with 1586 entities missed about 560 entries on every `status`, `relevant`,
  `note list`, and `show`. The cap is now 16384. On a copy of that repository's
  refs, `status` drops from 2.97s to 0.93s, `relevant` from 1.92s to 1.05s,
  and `note list` from 0.50s to 0.11s.

- **A repeated `relevant` answers from a cache.** The surface hooks run
  `relevant` on every `Read` and every `Edit`. The result is cached per
  worktree, target, filter, and output shape under `.git/cc-notes/relevant-v1`.
  On a large repository, a repeated call drops from 2.1–2.5s to 0.07–0.09s.

  The key covers every input. It includes the binary, `HEAD`, and the commit
  a `--base` revision resolves to. It also covers every symbolic ref's target,
  every ref tip outside the sync tracking namespace, and the shallow boundary.
  The staleness threshold, the `GIT_*` environment, and `git var -l` complete
  the key. `git var -l` carries the author identity and the config and
  attribute file locations. It also carries the effective configuration of
  every scope, with includes resolved.

  A hit is revalidated against the clock because a fresh verdict turns stale
  at a known instant. Under `--worktree`, it is also revalidated against file
  fingerprints. These cover every drift-checked path anchor and the
  `gitattributes` files that shape how `git` hashes it.

  The fingerprints record existence, size, mtime, ctime, inode, and mode.
  The drift check takes them before and after reading the files. A result
  is cached only when the two fingerprints agree and no mtime falls within
  two seconds of the computation.

- **`relevant --attached` skips entities it is about to drop.** It scored every
  entity, including ancestry checks on commit and branch anchors, then dropped
  those with no path or dir anchor on the target. The anchor test now runs
  first, so the edit-time staleness hook's call drops from 1.94s to 0.27s with
  identical output.

- **The file surface hooks match file anchors.** Claude Code sends absolute
  paths, and `float_note_context` and `check_note_staleness` passed them to
  `cc-notes relevant` unchanged. Anchors are stored repo-relative, so no path,
  dir, or sibling anchor ever matched: the edit-time staleness warning never
  fired, and the read-time float surfaced only branch- and commit-matched
  records, for any file, including ones under `/tmp`. `relevant` and both hooks
  now spell an absolute path the way git records it, relative to the git root
  even when the project is opened in a subdirectory. Symlinks resolve in the
  directories above the file but never in its own name, so a dangling link
  keeps its tracked path. Containment is decided by file identity, and each
  component takes its directory entry's case, so a differently cased path on a
  case-insensitive filesystem still matches. A file outside the repository
  skips the call entirely.

- **The worktree drift check reads anchors from the git root.** Under
  `--worktree`, `relevant` and `note review` hashed a path anchor relative to
  the working directory, so a command run from a subdirectory reported every
  path anchor as drifted.

- **A Read surfaces records without a model call.** `float_note_context` sent
  two or more fresh records to a small-model filter, a synchronous `claude -p`
  spawn. Once file anchors match, the filter runs on reads that surface new
  file-anchored records. Each call took 7.6–26.7s on a loaded machine. A Read
  now surfaces the top `RELEVANT_LIMIT` (ten) records by rank directly, the same
  set the filter's fail-open path already showed. The edit-time staleness
  check keeps the filter, where candidates are few.

- **The availability announcement no longer runs `cc-notes version` on every
  prompt.** `announce_cc_notes_available` read the version before checking
  whether the session had already announced, so every later prompt spawned the
  binary to throw the answer away. It now checks first.
- **`cc-notes package install` works on a clean machine.** It could not succeed
  anywhere, for two independent reasons.

  It opened the deployment against the installed target before landing
  anything, so the `deployment.Install` branch guarded by `os.ErrNotExist` was
  unreachable: `holder.NewDeploymentPlan` validates the installed runtime
  executable and `daemonkit.InBundle` stats the program, and a first install
  has neither. The install path now plans through `holder.NewCandidatePlan`,
  which validates the packaged source while still programming every agent at
  the canonical installed path, and names the daemon by label alone — the
  reason `stopDaemon` already documents. `service install` and
  `package uninstall` keep the strict path, where requiring the target is
  correct.

  And the Homebrew CLI is ad-hoc signed (`Identifier=a.out`, no
  `TeamIdentifier`), so daemonkit refused it on both the control lane and the
  business lane `init` provisioning uses — `wire: untrusted peer`. The
  deployment verbs move onto the signed helper, which already carries the one
  Developer ID identity both lanes name. They run from the packaged copy, never
  the installed one: superseding a generation has to prove the installed
  executables empty, which a controller inside them forbids.

- **A structured tool response no longer kills the hook handler reading it.**
  `_tool_output` returned `evt.tool_response` raw despite its `-> str`
  annotation, and Claude Code sends that field as a **dict** for structured
  tools. Every caller feeds it to a regex, so the handler died on
  `TypeError: expected string or bytes-like object, got 'dict'` — 13 times
  across `nudge_multiagent_synthesis`, `nudge_ci_triage_investigation`, and
  `announce_pr_status` on one fleet host alone, and a dying handler takes its
  worker with it. A non-string response is now rendered as JSON, so the regexes
  see the text they were written for. Absent, empty, and string responses are
  unchanged.

  The helper was duplicated verbatim in `record.py` and `compact.py`, so the
  same bug existed twice; both copies are deleted in favour of one
  `common.tool_output`.

### Added
- **The `answer` kind preserves a user's reply with its question.** The
  question becomes the title, clamped to the CLI's 256-byte cap; a `Question:`
  body line preserves the full text when clamped. The body starts with the
  chosen answer, joining multiple selections with commas, then carries
  `Options:` for offered labels and `Notes:` for user annotations when present.
  Labels carry `scope:durable` or `scope:ephemeral`, plus `header:<chip text>`
  when supplied. Capture anchors the record to the current branch and up to
  ten repository-relative paths the session read or edited, preserving the
  context in which the user answered.
- **Answers use the note freshness lifecycle across the CLI and MCP.**
  The CLI's `answer` noun and MCP `answer_*` verbs expose `verify`, `supersede`,
  `expire`, `review`, and `rm`. A shared `--limit` on `note list`, `doc list`,
  and `answer list`, also exposed by their MCP tools, caps results to the most
  recently updated matches; zero leaves the list uncapped. Default lists
  exclude tombstoned and superseded records. Superseding a record with itself
  is now a usage error for every kind, so a record cannot hide behind its own
  replacement edge. Answers also participate in cross-kind search, `fusefs`'s
  editable Markdown projection under `/answers`, `kg` graph construction and
  stale scoring, `viz` state and events, and the web UI's browse index, kind
  facet, and detail panel.
- **The capt-hook pack captures replies and recalls durable answers.**
  `record_user_answers` runs after `AskUserQuestion` through an uncapped
  `PostToolUse` hook, using a small LLM to classify each reply as durable or
  ephemeral and match an earlier durable answer to supersede.
  `float_session_answers` digests the eight most recent live durable answers
  on the first prompt. On later prompts, `float_prompt_answers` filters unseen
  durable answers through an LLM for relevance, marking only surfaced answers
  seen so the rest remain candidates. `restore_answers_after_compact` runs on
  `SessionStart` with `source=compact`, restoring up to thirty answers captured
  or surfaced during the session. It re-reads the records before rendering:
  superseded answers restore as their live replacements, and removed or
  expired answers drop out. File read/edit surfacing through `relevant` is
  opt-in with `git config cc-notes.answers.fileSurfacing true`.
- **`cc-notes-host` reaches the signed helper directly.** The formula installs a
  wrapper that execs the packaged `CCNotesHelper`, which now answers `version`,
  `package-install`, `package-uninstall`, `service-install`,
  `service-uninstall`, and `provision-repository`. It resolves through
  `opt_libexec`, so a `brew upgrade` unlinking the active keg cannot strand it.
- **The darwin CLI assets are Developer ID signed and notarized.** They shipped
  with whatever the cross-compiling Go linker emitted. A new `sign-darwin` job
  signs them through the tap's canonical `macos-codesign.sh` under a dotted
  identifier, so tccd keys granted permissions on the signature rather than the
  Cellar path and a `brew upgrade` stops re-prompting. This is supply-chain
  hygiene only — the helper's trust policy is unchanged, and the CLI still
  reaches the runtime through the signed helper rather than on its own.
- **Four uncapped readers open the capped show histories.** `log entry list`
  (MCP: `log_entry_list`), `investigation entry list`
  (`investigation_entry_list`), and `task comment list` (`task_comment_list`)
  return every record — uncapped, oldest-first, no `--limit` — as the read
  past a `show --json` cap; `papercut show LOG_ID INDEX` (`papercut_show`)
  returns one complaint in full by the address a `papercut list` row carries.
  Findings, criteria, and runs already had readers (`investigation finding
  list`, `task criterion list`, `runbook run list`).
- **Write acknowledgements carry two new per-write facts.** Both omitempty,
  so an ordinary ack is byte-identical to the bare summary: `reused: true`
  when the create's duplicate guard returned an existing entity instead of
  writing a twin, and `branch_set: false` when `task start` won its claim
  from a detached HEAD without setting a branch (`task claim` never carries
  it).
- **The macOS FuseKit service now has an explicit, fenced machine lifecycle.**
  `cc-notes package install` verifies the delivered signed app, atomically publishes it at
  `~/Applications/CCNotesHelper.app`, and activates the `~/CCNotes` presentation through
  daemonkit. `service uninstall` durably deactivates the runtime while retaining the app;
  `package uninstall` removes both. Repository `init` only provisions through an already-installed service.
- **FuseKit authority publication is now a product-owned library surface.**
  cc-notes renders complete Git-derived snapshots and fenced successor deltas,
  provisions exact repository tenants, streams attachment content into the
  catalog, and derives `PrepareTenant` from the committed source response.
- **Kind-scoped misses now name the entity's actual kind.** When a noun-scoped
  command (`doc show`, `note edit`, `task done`, …) misses, cc-notes scans the
  other kinds for the id and, on a clean match, appends a hint to the exit-3
  not-found error: `"e39ee86" is a note — "cc-notes show e39ee86" resolves it
  (or use a note-scoped command)`. A prefix matching several other kinds lists
  them; a miss everywhere stays a plain not-found. The MCP `*_show`/`*_edit`
  tools inherit the hint through the CLI bridge.
- **MCP tool calls with wrong argument names now name the accepted ones.**
  A pre-validating middleware checks argument keys against each tool's schema
  before the SDK rejects them, replacing the opaque `unexpected additional
  properties` failure with one line naming the tool's accepted properties
  (required starred) and a did-you-mean for common wrong names (`text`/
  `comment`→`body`, `complaint`→`body`, `evidence`→`note`, `tags`→`labels`).
  Wrong names still fail — arguments are never rewritten.

### Changed
- **The signed helper deploys through daemonkit v0.21's `deploy` package.**
  cc-notes repins to daemonkit v0.21.3 and fusekit v1.16.0, which withdrew the
  eight daemonkit packages the helper was built on (`service`, `daemon`,
  `deployment`, `proc`, `worker`, `wire`, `trust`, and `codeidentity`). Install,
  supersede, activate, and uninstall are now `deploy.Open` and four verbs
  against a single `daemonkit.Daemon` declaration that the launcher and the
  running helper both read, so the agent label, wire schema, and trust posture
  cannot drift apart between the two halves.
- **`service uninstall` takes the LaunchAgent down with the runtime.** One
  `Client.Stop` drains the helper through its control lane and then removes its
  agent, and it clears the markerless plist a pre-v0.21 install left behind,
  which `launchd.Remove` refuses to touch. The daemon it stops names no program
  on purpose. A stated one would add an executable inventory gate, and that gate
  meets a live pre-v0.21 runtime and refuses the removal instead of doing it.
- **Helper trust collapsed from three roles to one control lane.** FuseKit
  retired `trustroles`, so the separate stop, receipt, and readiness controllers
  became a single `Controller` requirement. The helper still serves under
  `ServingSigned` against its own signing identity, and the mount presentation
  is still the only business lane it admits.
- **Deployment quiesce and readiness moved into daemonkit.** The product-hook
  machinery that observed runtime health, settled the prior generation, and
  minted proof digests has no successor, because `deploy` performs the whole
  settlement itself and hands back the proofs. cc-notes now asserts on those
  proofs instead of producing them.
- **Listings and write acknowledgements return summaries.** Every MCP tool
  result is the CLI's `--json`, and a listing or ack used to ship every byte
  of body/entries/comments/steps/runs/findings — `log_append` echoed a whole
  journal back as the receipt for one appended entry. They now emit per-kind
  summary DTOs whose field set mirrors the lean text lines: identity,
  lifecycle status, and a tally wherever the entity carries an append-only
  history. Measured on this repository: `doc list` 91,830 → 3,877 bytes,
  `note list` 85,718 → 16,476, `search` 40,745 → 4,069, `relevant`
  46,348 → 3,122, `status` 15,855 → 1,923.
- **Every JSON field omits its zero value.** DTO fields are `omitempty`
  across the board and empty slices stay nil, so no payload carries a field
  at its zero value — absence means the zero value. The few fields that
  survive their zero value are named per shape in the CLI reference.
- **`<noun> show --json` caps its embedded history at the 20 most recent.**
  Exactly five collections cap, each beside a count of what was elided: log
  entries and investigation timeline entries (`entries_omitted`),
  investigation findings (`findings_omitted`), task comments
  (`comments_omitted`), and runbook runs (`runs_omitted`). Sprint, project,
  and runbook comments come back whole; the new uncapped readers recover the
  elided members.
- **`papercut list` is newest-first, capped, and clipped.** The listing caps
  at 20 (`--limit N`, 0 = all) and clips each complaint's text to a
  300-character preview whose in-band marker names the exact `papercut show`
  call that reads it back whole. Rows carry an `index` — the entry's position
  within its own journal, stable regardless of `--limit`.
- **`history` clips change values at 300 characters.** The scalar `from`/`to`
  and each element of an added/removed set delta clip alike, carrying the
  marker in-band; `--full` (MCP: `full`) emits the exact historical values.
- **The Claude plugin versions in lockstep with the binary.** `plugin.json`'s
  version now tracks the release-tag line: it jumps to `0.46.0`, and every
  future `vX.Y.Z` tag rewrites it to match, so a consumer's plugin cache
  refreshes to the pack that ships with the binary it installed. The shared
  plugin autobump now guards `cc-notes`, warning on drift instead of advancing
  the retired `0.15.x` patch line.
- **BREAKING: helper deployment is explicit and has no compatibility path.**
  Repository provisioning no longer fetches, installs, upgrades, starts, or
  retires helper generations. The old helper fetch state, direct service
  controller, and implicit `init` lifecycle are deleted.
- **BREAKING: the legacy mount/content daemon is removed.** The `mount` and
  `contentd` commands, local runtime lifecycle, watcher/spool/registry state,
  FUSE-specific artifacts, and automatic `.notes` mount setup no longer exist.
  The fixed signed helper embeds FuseKit and provisions repositories through
  one callback-scoped, publication-fenced tenant controller on its existing
  daemonkit session. There is no second product listener, helper subprocess,
  or compatibility path.
- **BREAKING (MCP): the `papercut` tool's `text` argument is renamed `body`**,
  matching every other free-text tool argument. Schema-driven callers pick the
  new name up automatically; anything hardcoding `text` now gets the middleware
  hint naming `body`.

### Fixed
- **A ref lock file no longer takes down every command.** git writes a loose
  ref by filling `<ref>.lock` and renaming it into place, so a repository under
  concurrent git activity carries zero-byte `.lock` files a nontrivial fraction
  of the time. go-git's loose-ref walk read them like any other ref and aborted
  the entire enumeration on the first empty one, so an unrelated in-flight
  `git fetch` reduced every `cc-notes` command to `error: list refs: ref file
  is empty`. The ref tree's listings now withhold `.lock` entries, as git's own
  enumeration does. A genuinely empty ref file, which the transient-empty retry
  cannot outlast, still fails.
- **A refused investigation transition now names its way forward.** `illegal
  status transition` said only what was refused, so an investigation opened and
  fed evidence had no reachable verdict: `open → fixed` and `open → confirmed`
  are both illegal, and nothing in the refusal named `root-cause` as the step
  between. The conflict now lists every status the record can still reach and
  the command that performs each, and the MCP bridge carries that hint into the
  tool result instead of dropping it.
- **`investigation_root_cause` resolves as a CLI typo.** The MCP-style
  did-you-mean split the token only on `_`, so a hyphenated leaf verb never
  matched. `cc-notes investigation_root_cause` advised upgrading the binary for
  a command it already had, and `cc-notes investigation root_cause` dead-ended
  because the hint ran at the root alone. Both now name
  `investigation root-cause`, as does `investigation_follow_up`.
- **`attachment_get` rejects an empty `output`.** It previously dropped the
  `--output` flag when the value was `""`, which made the CLI stream raw
  attachment bytes into the tool result — the one thing its description
  promises never happens. An empty path now fails before the CLI runs.
- **A whole-response empty array renders as `[]`, not `null`.** The
  zero-value omission left nil slices marshalling to `null` at the top level
  of a listing, which a client iterating a whole response cannot consume;
  an empty collection now pins to `[]`.
- Helper runtime replacement now uses daemonkit `v0.19.1` terminal owner
  claims, so a failed owner settles and releases its listener before a
  successor starts.
- Signed helper deployment now uses FuseKit `v1.15.1` canonical entitlement
  attestation, and releases require one immutable annotated tag signed by the
  fleet release key.
- Signed FUSE libraries without entitlements now use FuseKit `v1.15.2`'s
  canonical empty entitlement identity while malformed codesign output remains
  rejected.
- Helper application publishing now uses the final reusable release workflow,
  which applies the same trusted signed-tag gate before building the nested
  application artifact.
- cc-notes now opens repositories with `extensions.worktreeConfig`, including
  Conductor shared repos and jj-colocated checkouts, and partial clones by
  resolving repository paths with real git and constructing go-git's
  filesystem storage directly, bypassing its open-time extension allowlist.
  Repositories with `extensions.objectFormat` other than `sha1` or
  `extensions.refStorage` other than `files` are rejected with specific errors;
  repository discovery now runs through the real git binary, so opening a
  repository requires git on PATH, consistent with every other cc-notes
  operation.
- Cross-kind ambiguity reports from top-level `show`/`compact` no longer
  mislabel every match as a note: both commands now resolve through
  `notes.Client.ResolveEntity`, whose `AmbiguousKindsError` carries the real
  per-kind labels (the CLI-internal duplicate resolver is gone).
- Signed helper deployment now uses FuseKit `v1.15.4`, whose launchd job drops
  `LimitLoadToSessionType`: the key made `launchctl bootstrap` fail with
  `Input/output error` on every load, so upgrades never converged. cc-notes'
  deployment attestation drops its matching `Aqua` session type too, so the
  policy digest still describes the plan that is actually deployed.
- Helper installation now uses daemonkit `v0.20.9`, which resolves the real
  home directory from the passwd database rather than `$HOME`: a helper
  installed by a Homebrew postinstall, which runs under a sandboxed temporary
  home, now registers its launchd job against the account's own directory
  instead of one that vanishes. `launchctl` exit 5 is no longer classified as
  transient and retried, and recovery-mode reconcile clears an install that
  has wedged itself.

### Added
- **Writes stamp the Claude session id into their op pack.** Every entity
  mutation — note add, doc edit, log append, task ops, compaction, sync
  merges — records the writing Claude session in a new pack-level `session`
  field, read from `CC_NOTES_SESSION_ID` when set (set-but-empty suppresses
  the stamp), else `CLAUDE_CODE_SESSION_ID`, else omitted entirely: a
  session-less pack is byte-identical to the old wire format, so existing
  entity ids and stored chains are untouched, and old binaries ignore the new
  key. `history` shows the stamp as a `session:<first 8 chars>` suffix in text
  and the full id under `session` in `--json`, and the viz entity-trail panel
  shows it beside the author.
- **`notes.Client` now owns the repo-utility surface — status, relevance,
  history, blame, sync, reconcile, and gc — as a library.** The in-process
  `notes` client gains `Status`, `Relevant`, `History`, `Blame`, `Sync`,
  `Reconcile`, and `GC`, each returning a folded `model.*` snapshot or a small
  public report, so an embedding consumer drives them without shelling out or
  importing `internal/*`. The matching CLI commands and the shared print layer
  are rewired onto the client, so the domain logic for these commands lives in
  one place; CLI text and JSON output are byte-identical. `History`
  re-expresses each commit's change trail as a `notes.HistoryEntry` /
  `FieldChange` of formatted strings, keeping `internal/fold` and
  `internal/trail` off the public surface. Reverse-index reads move onto the
  client too — `TasksBlocking`, `SprintTasks`, `ProjectSprints`, `ProjectTasks`,
  and a single-fold `TasksBlockingIndex` — so the print DTOs no longer reach
  into the store, and the client-only repo-utility commands drop their duplicate
  store open.
- **A verbose comment's rationale routes to cc-notes.** The capt-hook pack
  gains `comments.py`: a declarative advisory that rides along with the general
  pack's verbose-comment deny (an `Edit`/`Write`/`MultiEdit` leaving a non-doc
  comment run over 3 lines / 200 chars is blocked). When an edit introduces or
  grows a too-long comment block — inline or doc-shaped, since a
  rationale-stuffed doc comment is equally durable — it points that rationale
  at `cc-notes note add` (a decision or fact) or `cc-notes doc add --when …`
  (living guidance) and asks for the comment to shrink to one terse pointer.
  Declarative (not a handler-backed nudge) so it survives the deny a nudge
  would be skipped behind, surfacing exactly when the block fires.
- **cc-notes usage never permission-prompts.** The capt-hook pack gains
  `approval.py`: two allow-only `PermissionRequest` approvers that answer
  a would-be dialog with *allow* for any MCP tool on the exact servers
  `cc-notes` / `plugin_cc-notes_cc-notes` and for one plain single-command
  `cc-notes`/`ccn` Bash invocation (any subcommand). A carve-out keeps the
  dialog for the calls that reach outside the git ODB — reading or writing an
  arbitrary path, or running a stored script: `attachment get -o`, `--attach`,
  `--apply`, `--abort`, `--script`, `workflows install --dir`,
  `mount --socket`, `task validate`, `task criterion script`, and the matching
  MCP tools (`task_validate`, plus any call carrying an `attach`/`output`/
  `script`/`file` path). Everything else fails closed to the normal dialog —
  shell expansion in the raw text, pipelines, chains, redirects/heredocs,
  env-assignment prefixes, wrappers, path-qualified binaries, and a bare `--`.
  The Claude Code plugin now session-attaches the whole pack via
  `plugin/hooks/hooks.json` (manifest at `plugin/hooks/capt-hook.toml`, plus
  an async binary-install backstop), applying it wherever the plugin is
  enabled; a repo's same-named `packs.toml` pin keeps precedence, so the two
  delivery paths never double-load.
- **`cc-notes papercut` — a repo-wide friction-complaint journal.**
  `cc-notes papercut "<complaint>"` files a one-paragraph complaint — a
  dead-end tool call, a broken link, a misleading doc — as an entry in a
  shared log titled `papercuts` (tagged `papercut`, auto-created on first
  use), and `cc-notes papercut list` reads the chronology back; `--model`
  (or `CC_NOTES_MODEL`, with the flag winning) records the model identity
  on the entry. Mirrored as the `papercut` and `papercut_list` MCP tools.
  To carry the identity, log entries gain an optional `model` field —
  additive and lenient-decode compatible: an old binary ignores the field,
  and an old binary compacting a journal drops stored model values
  (accepted).

### Changed
- **A detached HEAD is first-class: branch-scoped commands resolve the
  branch jj-aware.** In a colocated jj repo git HEAD sits detached at the
  working-copy parent as the normal state, and `task start`, `task add`,
  `task list`, `task ready`, and `reconcile` hard-errored there
  ("detached HEAD; …"). A jj-aware resolver now finds the current branch
  even when detached: the branch HEAD points at when attached, else the
  nearest local branch on `trunk..HEAD` not yet merged into the trunk
  (the exported jj bookmark you advanced past), else the trunk itself
  (`origin/HEAD`, else a local `main`, else `master`). When even that
  fails, each command degrades instead of erroring: `task start` — which
  gains a `--branch` flag — claims the task without setting a branch and
  warns on stderr; `task add` lands the task on the backlog with a stderr
  note (`--branch` overrides, `--backlog` stays explicit); `task list`
  and `task ready` fall back to the backlog view. `reconcile` still
  requires a real target: it resolves the same way when detached and
  errors asking for `--into` only when nothing resolves. An explicit
  empty `--branch=` / `--into=` is a usage error, rejected before any
  mutation.
- **The `notes` package is the domain core.** The importable
  `notes.Client` (`github.com/yasyf/cc-notes/notes`) is now the single
  implementation of every entity operation — task, note, doc, log,
  runbook, sprint, and project create/read/edit/transition/lifecycle,
  plus attachments — and the `cc-notes` CLI and the MCP server both
  drive it; it was previously a thin, partial facade nothing used.
  Repo-utility commands (`status`, `relevant`, `history`, `blame`,
  `sync`, `reconcile`, `gc`, `mount`, `viz`) still operate on the store
  directly.
- `cc-notes init` and `cc-notes hooks install` wire capt-hook through `uvx
  --isolated capt-hook`, keeping a machine-wide `uv tool install capt-hook`
  from silently pinning bare `uvx` to a stale environment.
- The release workflow no longer bumps `.claude/capt-hook.toml` on `main`
  after tagging — that ordering left every tagged commit self-labeled one
  pack version behind. The manifest's `version` is frozen at the inert
  `0.0.0` (capt-hook ≥ 9.7.0 shows the resolved release tag for moving
  packs instead of reading it).

### Fixed
- **Auto-sync no longer hard-codes `origin`.** The capt-hook pack derives
  the cc-notes-wired remotes from git config and syncs each via `cc-notes
  sync --remote <name>` (one bare sync when none is wired), and the
  SessionEnd dirty backstop checks every wired remote's tracking refs
  instead of only `refs/cc-notes-sync/origin/*`. The Go side follows: a
  bare `cc-notes sync` (no `--remote`) fans out over every cc-notes-wired
  remote in config order (else `origin`), matching the pack, while `gc`'s
  tombstone prune, `task claim`'s post-claim sync, and the refspec
  auto-install (its announcements included) derive a single remote — the
  sole wired remote wins, else `origin`. Either way a repo wired via
  `cc-notes init --remote upstream` syncs where it was wired.
- **A cross-repo cc-notes write syncs the repo it wrote.** `cd /other/repo
  && cc-notes note add …` synced the session repo and confirmed as if the
  foreign write had shipped. The pack now walks the parsed command legs,
  tracking every literal `cd` to resolve the directory each write leg runs
  in, and runs `cc-notes sync` in the written repo, confirming "Synced
  cc-notes refs in <dir>." — once per target repo per turn. A `cd` it can't
  resolve structurally (`cd -`, a `$var`, a `~`, a backtick substitution)
  falls back to the session repo; record writes only, and an MCP write
  always targets the session repo.
- **`cc-notes viz` no longer hangs forever on large repositories.** The graph
  build did per-branch serial git work — one `merge-base` exec plus an
  in-process ancestry walk per branch — which took 10+ minutes over a few
  hundred branches while the browser sat on "Loading timeline…" with no
  feedback. Enumeration, tip times, and merged-detection now batch into single
  `for-each-ref` calls, the surviving merge-base execs run eight wide, the
  first-parent scans are memoized and bounded by the history window, and
  concurrent page loads share one build instead of stacking rebuilds. Lanes
  are windowed as a result: a branch whose tip predates the history window
  (default 90 days) is hidden unless it is the trunk, rejoined the trunk
  inside the window, or is named by a live task; deleted branches merged
  before the window are no longer mined; `--max-lanes` (default 100) caps the
  board, and the header counts hidden lanes. viz also never hangs silently
  now: `--build-timeout` (default 60s) cuts a runaway build over to a
  descriptive 504 the UI renders, the browser aborts a wedged request after
  90s with a reload hint, and the serving terminal logs 5xx responses and
  slow builds.

## [0.63.2] - 2026-09-28

### Fixed

- **Ref lookup no longer walks every repository ref.** ID resolution, entity
  listings, sync, source indexing, and visualization now ask Git only for the
  namespaces they consume. History also reuses the kind and full ID its command
  already resolved. A full 56-commit history read in a repository with 63,251
  packed refs now completes in 16.29 seconds with two Go threads.

## [0.63.1] - 2026-09-24

### Fixed

- **MCP tools accept equivalent content field names.** `log_add` and
  `log_append` accept `body`, `description`, or `text` for `entry`. Tools
  whose content field is `body` or `text` accept the other names too.
  Supplying multiple names for the same field still fails without writing
  anything. Unrelated arguments retain their existing validation.

## [0.63.0] - 2026-09-23

### Fixed

- **Upgrading an installed helper survives a launchd relaunch of the
  incumbent.** cc-notes repins to daemonkit v0.31.1 and fusekit v1.20.0.
  `package install` superseding a running helper drained it, and when its
  FuseKit shutdown stage failed the helper exited 1; the LaunchAgent's
  `KeepAlive` relaunched it in the same second, and daemonkit v0.23.0's
  `Quiesce` then refused the swap with `live processes remain on the
  deployment's executables`. `Quiesce` now
  terminates what still runs from the bundle's executables at its pinned
  identity before it proves the inventory empty, escalates an incumbent that
  will not leave, and `Supersede` restores the incumbent on any abort before
  the swap commits.

## [0.62.1] - 2026-09-23

### Fixed

- **`cc-notes package install` accepts the helper's readiness proof.** daemonkit
  reports a ready daemon's build as the SHA-256 of its executable. The activation
  check compared that digest with the version string (`v0.62.0 (<commit>)`), so it
  could never match. Every package install and service activation failed with
  `daemonkit returned an inexact readiness proof`, even though the helper was
  running. The check now hashes the installed executable and compares the digests.

## [0.62.0] - 2026-09-23

### Changed

- **`investigation_finding_clear` and `_confirm` take their evidence as `text`.**
  Every other investigation tool names its evidence field `text`. These two used
  `why`, so an agent reaching for `text` got an unknown-property error. The CLI
  keeps `--why`.

### Fixed

- **A finding id that matches nothing lists the investigation's findings.** The
  not-found error names each finding's short id and text, as the ambiguous-prefix
  error already did. An agent that guessed an id like `1` can retry with the
  right one directly, without calling `investigation_finding_list` first.
- **An MCP call missing a required argument names it and the accepted set.** The
  argument pre-check now reports `missing required property "commits"; accepted:
  id*, commits*, text (* = required)` in place of the SDK's raw schema-validation
  error. `investigation_fix`'s `commits` schema also says that an unmerged PR's
  head sha counts.

## [0.61.0] - 2026-09-23

### Fixed

- **MCP tools now accept `description` as an alias for `body`.** Task,
  runbook, sprint, project, and ledger DTOs echo `body` back as
  `description`, so agents reusing that field on `runbook_add` or
  `task_add` hit `unknown property "description"`. The did-you-mean
  middleware now rewrites `description` to `body` before the unknown-key
  check, only when the tool accepts `body`, does not declare
  `description`, and the call sends no `body`. Sending both keys, or
  sending `description` to a tool without `body` such as `task_claim`,
  still errors; input schemas stay closed.

## [0.60.0] - 2026-09-23

### Fixed

- **The record router no longer tells an agent to delete a durable memory
  file outside its own working tree.** `DurableInternalWrite` matched
  `/memory/` anywhere in an absolute path, so a write to
  `~/.claude/projects/*/memory/` — Claude Code's own auto-memory, outside
  every working tree — drew the same "delete the loose file" advice a real
  in-repo leftover earns. The check now requires the path to sit inside the
  session's own working tree, reusing the relevance surface's `repo_path`
  and deciding containment by file identity; a session outside any git
  repository no longer fires the nudge at all.

- **`nudge_record_evidence` no longer misfires on a tracked file staged
  through `/tmp` and copied back.** Moving a tracked YAML config between two
  checkouts via `cp` to `/tmp` and back read as run output landing in the
  durable tree, because the check saw only the second leg's `/tmp` source.
  It now tracks, per command line, which `/tmp` paths an earlier leg
  populated from an already-tracked source, and exempts those paths from the
  run-output check on a later leg; a genuine untracked run-output copy still
  fires.

## [0.27.0] - 2026-07-12

Shared runtime v2: cc-notes becomes a plain tenant of the shared FuseKit runtime.

### Changed
- **The private mount holder is gone.** Mounts are served by the shared
  multi-tenant FuseKit runtime (wire proto 2, `Owner="cc-notes"`,
  feature-negotiated via `hello`), and the store→tree renderer now runs
  behind **contentd** — a KeepAlive LaunchAgent serving the content tree on
  `~/.fusekit/spool/cc-notes/c.sock` with commit-on-Flush semantics and
  per-node versions driving the holder's NFS cache defeat. The holder alone
  mounts, unmounts, and clears carcasses; cc-notes retains no force
  primitive of any kind.
- **`mount --shutdown` reclaims only cc-notes' own mounts** (owner-scoped,
  lease-gated holder-side) and can no longer stop any holder process;
  `mount --stop` refuses a foreign tenant's mount and, while the legacy
  private holder still serves the target, prints the graceful displacement
  recipe instead of tearing down beneath it.
- First mounts await contentd's socket readiness; a brew upgrade recycles a
  stale contentd via a boot stamp; detached mounting is macOS-only
  (`mount --foreground` remains the portable path).

### Removed
- The `mount-holder` subcommand, the in-process holder host, and the private
  holder state (`~/.cc-notes/mounts.sock`, `~/.cc-notes/bin`,
  `mount-holder.log`).

## [0.25.0] - 2026-07-11

### Added
- **Auto-sync now covers the whole publish surface, with a SessionEnd
  backstop.** The capt-hook pack syncs after jj commits (`jj commit`,
  `jj describe`, `ccx vcs ship`), pushes (`git push`/`jj git push` — jj's git
  bridge never carries `refs/cc-notes/*`), `jj git fetch` (the reconcile
  path), and every cc-notes write — mutating CLI subcommands and MCP tools;
  reads never trigger — still deduped to one sync per turn. A new async
  SessionEnd hook backstops write-only sessions: a zero-network dirty check
  of `refs/cc-notes/*` against the `refs/cc-notes-sync/origin/*` tracking
  namespace, syncing only when something is unpushed and staying silent on
  no-remote/offline/timeout. The backstop requires capt-hook >= 9.2, whose
  captain-hook plugin dispatches `run SessionEnd --async`.

### Changed
- Auto-reconcile falls back to a plain sync on a detached HEAD (the
  colocated-jj norm) or a failed reconcile instead of staying silent, so
  fetched refs still ship; manual `cc-notes reconcile` remains only for jj
  merges and rebases.
- The pack's command matching moved from regexes to capt-hook's structured
  `Runs()` argv-prefix conditions: compound lines match, quoted mentions
  don't, and flag-interleaved forms (`git --no-pager commit`) are missed by
  design.
- The pack owns session bootstrap: an async SessionStart hook installs or
  upgrades the binary (>= 0.22.0) and re-ensures the mount, and a
  once-per-session UserPromptSubmit nudge announces availability, replacing
  the plugin's `ensure-cc-notes.sh` SessionStart script and the plugin.json
  hooks block, both removed.
- `cc-notes init` now enables the captain-hook plugin (`uvx capt-hook skills
  install`, the dispatcher) before adding the pack; under capt-hook 9.0.0,
  `capt-hook pack add` writes only `.claude/hooks/packs.toml` — event wiring
  ships in the captain-hook plugin's hooks.json, and settings generation is
  gone.

## [0.24.0] - 2026-07-11

### Changed
- **Whole-codebase consolidation, no format changes.** Every layer that
  repeated per-kind wiring now derives it from one kind registry: a canonical
  `model.Kind` with `Meta()` snapshot headers and kind-tagged create ops, a
  splicing op codec, a table-driven ref scheme, one generic fold engine with
  per-kind folders, a generic store list core, CLI verb/document builders over
  per-kind specs, and a fusefs codec + layout + diff-combinator engine. Net
  effect: about 1,600 fewer production lines and a new entity kind now costs
  registry rows plus its genuinely kind-specific logic instead of ~30 hand
  -written seams. The storage format, CLI vocabulary, JSON output, mount file
  format, and viz wire format are unchanged — pinned by new golden batteries
  (wire-byte, vocabulary, DTO-shape, and a 33-fixture mount corpus) and proven
  by an end-to-end diff: the v0.23.0 and v0.24.0 binaries produce byte
  -identical output for every read command and every help screen over the same
  repo, and old on-disk histories fold identically.
- `note add` validates its title and body before touching the repository,
  matching `doc add` — a usage error no longer installs cc-notes refspecs
  into `.git/config` as a side effect.

### Added
- The release workflow smoke-tests the pure (non-FUSE) darwin binary on a
  macOS runner before publishing assets: version stamp, `init`, and a note
  round-trip in a fresh repo.

### Removed
- The standalone reconcile CI workflow — a byte-duplicate of the dogfooded
  template's job that raced it on every push to main.
- web: the unused `d3-array` dependency, orphaned CSS, and duplicated
  clipboard/format helpers; the TypeScript config now enables
  `noUncheckedIndexedAccess`.

## [0.23.0] - 2026-07-10

### Added
- **Runbooks: ordered procedures with tracked runs.** A runbook is a sequence
  of steps — instruction text plus an optional command — whose executions are
  first-class: each run records the runner, timestamps, per-step outcomes
  (done/failed/skipped), an overall status, and an optional task cite. Runs
  live as ops on the runbook's own chain (`refs/cc-notes/runbooks/*`), folded
  with the same rules as every other kind; step positions use fractional
  indexing so inserts never renumber neighbors. Surfaces: a full `runbook`
  CLI noun group (`runbook` / `step` / `run` verbs, with writes gated on
  active runbooks), nine MCP tools covering the run loop, viz timeline +
  browse + detail, read-only FUSE rendering, a runbooks reference in the
  using-cc-notes skill, and the plugin record-router now routes
  runbook-shaped content to `runbook add` instead of `doc add`.

### Changed
- `cc-notes compact ID` now accepts all seven entity kinds — sprint, project,
  and runbook join note, doc, log, and task — resolving the id across every
  kind the way `show` and `history` already do. Its unknown-id failure is now
  the shared `no entity matches "<id>"`, unifying the message with `show` and
  `history`.
- Duplicate creates now report as a typed `DuplicateError` (sentinel
  `ErrDuplicate`) carrying the surviving snapshot: the CLI warns on stderr
  and echoes the survivor, and the `notes` client treats create as
  idempotent over content. Sprint and project also join the fold disk cache
  alongside runbook.

## [0.22.0] - 2026-07-08

### Changed
- **BREAKING: one flag vocabulary across the whole CLI.** Tasks, sprints, and
  projects take `--body` (was `--desc`); notes, docs, and logs take
  `--label`/`--add-label`/`--rm-label` (was `--tag`/`--add-tag`/`--rm-tag`);
  the `note`/`doc`/`log search` anchor filters match `list`
  (`--path`/`--dir`/`--branch`/`--commit`, were `--anchor-*`); the
  `note`/`doc supersede` undo is `--clear` (was `--remove`); `log append`
  takes `--entry` (was `-m`/`--message`), matching `log add`; `task edit`
  clears the assignee with `--no-assignee` (was `--unassign`) and gains
  `--branch`/`--backlog`; `sprint start` is now `sprint activate`; and
  `task criterion reset` is now `task criterion pending`. Hard cutover, no
  aliases. The MCP tools follow the same vocabulary: inputs renamed to match,
  `task_move` deleted, `sprint_start` renamed `sprint_activate`, and
  `task_criterion_reset` renamed `task_criterion_pending`. JSON output and the
  storage format are unchanged — entities still store and echo `description`
  and `tags`.
- The plugin's session bootstrap (`ensure-cc-notes.sh`) now enforces a version
  floor: an installed binary older than v0.22.0 is re-installed through the
  canonical installer, so upgraded hooks never run the new flags against an
  old binary.

### Added
- **Did-you-mean hints on the old spellings.** An unknown or renamed flag
  exits 2 with a hint naming the replacement (`unknown flag: --desc (did you
  mean --body?)`), and a removed or noun-less command names its successor
  (`task move` hints `task edit --branch`; a bare `list` hints `task list`,
  `note list`, …).
- **A kind-agnostic `cc-notes show ID`.** Like `history`, `compact`, and
  `blame`, `show` is a global read: it resolves any entity id — note, doc,
  log, task, sprint, or project — with no noun and renders that entity's
  noun-scoped `show` output, `--json` included.

### Removed
- `cc-notes task move` — re-home a task with `task edit --branch <branch>`
  (or `--backlog`); running `task move` exits 2 with that hint.

## [0.21.2] - 2026-07-08

### Fixed
- Listing cc-notes refs no longer races concurrent git ref writes — a ref
  rewritten mid-scan is retried instead of failing the listing.

### Security
- Builds moved to Go 1.26.5, picking up the fix for GO-2026-5856.

## [0.21.1] - 2026-07-08

### Fixed
- **A long-lived repo handle no longer misses objects from a freshly landed
  pack.** go-git seeds its packfile index on the first pack-touching read and
  never rescans it, so a pack that arrived afterward — a later `sync` fetch
  round, the `viz`/mount holder's long-running handle, or an external
  `repack`/`gc` — was invisible, surfacing as a spurious `incomplete chain …
  (shallow clone?)` in `sync` and as silently truncated graphs in `viz`. Object
  reads now reindex and retry once on a miss, mirroring git's own object
  database. Genuine misses report `missing from object database` on a full
  clone and keep the `missing (shallow clone)` hint only when `.git/shallow`
  actually exists.

### Changed
- Entity creation gained a best-effort exact-duplicate guard across all kinds,
  and the viz web UI refetches on SSE reconnect, lazy-loads the detail chunk,
  and keeps the lane-label gutter sticky.

## [0.21.0] - 2026-07-08

### Added
- **The viz web UI grew a Browse tab and a richer detail view.** Browse offers
  a faceted entity table, a task kanban, global search, and hash routing; the
  detail sidebar renders markdown, a typed trail, and attachment viewers.
  Merged-and-deleted branches are mined from the git DAG into real timeline
  lanes, backed by new `/api/entities` and `/api/blob` endpoints (blob access
  hardened per security review).

## [0.20.0] - 2026-07-07

### Fixed
- git-lfs batch auth honors `http.<url>.extraheader`, so attachment sync works
  behind header-injected credentials (for example, CI tokens).

### Changed
- The bundled hooks re-registered for capt-hook 8.7.0, adding the SessionEnd
  and SubagentStop hook groups.

## [0.19.0] - 2026-07-07

### Added
- **`--checkout` prefills the edit buffer.** `note add`/`doc add --checkout`
  now seed the frontmatter buffer from the `TITLE` and the
  `--when`/`--tag`/`--commit`/`--path`/`--dir`/`--branch` flags passed alongside
  it (commit anchors resolved to full SHAs), so the file-mode long-body flow
  starts from a filled-in template. `TITLE` is optional with `--checkout` — the
  buffer's `title` field or a leading `# ` heading supplies it.
- **Attachments ingest at apply and edit time.** `note add`/`doc add --apply
  <path> --attach <file>` ingests attachments in the same create transaction,
  and `--attach` on `note edit`/`doc edit` attaches to an entity that already
  exists — a name colliding with a live attachment needs `--replace`, and
  `--rm-attachment` still drops one.
- **An MCP server exposes the CLI as tools.** `cc-notes mcp` runs a stdio Model
  Context Protocol server whose tools mirror the command surface one-to-one
  (`doc_add`, `note_edit`, `task_claim`, …), each driving the CLI in-process so
  validation and `--json` output match exactly; a long doc or note body rides
  the `body` parameter instead of a checkout buffer. The Claude Code plugin
  wires it automatically through a bundled `.mcp.json`, surfacing the tools as
  `mcp__plugin_cc-notes_cc-notes__<tool>`. Setup and host-facing commands
  (`init`, mount, `gc`/`compact`, `viz`, `version`, the installers, and the
  `--checkout`/`--apply` file mode) stay CLI-only; a missing or older binary
  leaves the server `failed` in `/mcp` without disturbing the session, and
  `deniedMcpServers` turns it off while keeping the hooks.

### Changed
- The authoring guidance — the README, the using-cc-notes skill and CLI
  reference, and the capt-hook record nudges — now leads with the
  `--checkout`/`--apply` file-mode flow for a long doc or note body, keeping
  `--body`/`--body -` as the short-body path.
- **The capt-hook nudges follow the MCP server.** When the cc-notes MCP server
  is serving the repo — detected best-effort from its liveness marker under the
  git common dir, or a prior MCP tool call this session — the record, plan,
  claim, commit, and staleness nudges teach the matching `noun_verb` tools
  (the `body` param for a long doc/note body, `task_add` with `backlog=true` for
  shared work) instead of CLI lines. Detection only ever changes wording, never
  whether a nudge fires, so with the server absent the CLI wording is unchanged.
  A new nudge also catches an MCP record write (`doc_add`/`note_add`/…) whose
  body points at a purge-bound `/tmp` or scratchpad path.

## [0.18.0] - 2026-07-07

### Added
- **`cc-notes viz` serves a live visualization of branch and entity activity.**
  It binds a loopback web server (`--port`, default ephemeral; `--no-open` to
  skip the browser) with two views: a swimlane timeline of branches and entity
  lifecycle events with a detail panel per event, and a commit-DAG view with
  paging and per-commit entity badges. Both refresh live over SSE as refs move,
  driven by a poll watcher (`--poll`, default 2s), and the default window
  reaches back to the oldest fork still backed by a ref.
- **Release binaries embed the viz web UI.** The published binaries are built
  with `-tags webui` and carry the compiled single-page app; a plain `go build`
  stays pure Go and serves a no-UI notice instead.

## [0.17.0] - 2026-07-05

### Changed
- **Entity titles are capped at 256 bytes.** Every `add` and `edit --title` —
  notes, docs, logs, tasks, sprints, projects, and the `--checkout`/`--apply`
  file mode — rejects a longer (or empty) title with a hint naming where the
  content belongs on that command (`--body`, the checked-out buffer, `--desc`,
  or log entries). A title is a short handle: it renders on every lean line and
  floats into future agents' context, so the content belongs in the body.
  Existing entities with longer titles stay readable; only new writes through
  the CLI are held to the cap.
- **A doc must carry its body.** `doc add` with no `--body` and no `--attach`
  is rejected, and `doc edit --body ""` can no longer blank one. The failure
  this guards against: a durable handoff doc whose title is the whole payload
  and whose "full detail" lives in a purged `/tmp` scratchpad file.

### Added
- **The capt-hook pack nudges on ephemeral-path references.** A
  `cc-notes note/doc/log` write whose title or body text points at `/tmp`,
  `/var`, or a session scratchpad draws a static nudge to carry the content in
  the record instead — `--body -` for text, `--attach` for artifacts. Tag,
  branch, and anchor flag values are exempt, as is `--attach` itself. The
  memory mirror now clamps note titles to the cap instead of silently failing.

## [0.16.0] - 2026-07-04

### Fixed
- **Plain `git fetch --prune` can no longer delete unsynced cc-notes data.** The
  installed fetch refspec used to mirror straight into the canonical
  `refs/cc-notes/*` namespace, so a plain fetch or pull with `fetch.prune`
  enabled pruned locally-created, not-yet-synced entities and could
  force-clobber diverged tips. `init`/auto-install now install
  `+refs/cc-notes/*:refs/cc-notes-sync/<remote>/*` — the same tracking namespace
  `cc-notes sync` converges from — and upgrade the old refspec in place on every
  configured remote (announced on stderr) the next time any cc-notes command
  runs in a wired repo.

### Changed
- **A plain `git fetch`/`git pull` now stages incoming cc-notes data instead of
  publishing it into your view.** `cc-notes sync` folds staged data into the
  canonical refs, and `cc-notes reconcile` now folds before reconciling — so the
  capt-hook pack, the reconcile CI workflow, and the post-merge hook all see
  just-pulled work. Plain `git push` still publishes immediately.
  `reconcile --dry-run` stays strictly no-write and reads canonical state only.

## [0.15.1] - 2026-07-03

### Fixed
- The hooks pack migrated off the `captain_hook.command` module that newer
  capt-hook releases removed, and the plugin version was bumped so
  `claude plugin update` re-caches the fix — sessions on current capt-hook no
  longer break on the cc-notes hooks.

## [0.15.0] - 2026-07-02

### Added
- **File attachments on notes, docs, and logs.** A repeatable `--attach` on
  `note`/`doc`/`log add` and `log append` (replacing a live name requires
  `--replace`), `--rm-attachment` on edit, `attachment get`/`attachment path`,
  and `show` rendering attachments with a missing-locally marker plus the sync
  hint. The FUSE mount serves a read-only `/attachments/<short>/<name>` tree.
  Content is stored content-addressed under `<git-common-dir>/lfs` and moved by
  a native, stdlib-only git-lfs client — endpoint discovery, Batch API,
  `git credential` and ssh `git-lfs-authenticate` auth — with no `git-lfs`
  binary required. `cc-notes sync` uploads referenced objects before pushing
  refs and downloads missing content after the push loop converges, so an LFS
  outage never blocks publishing refs. Only `cc-notes sync` moves LFS content —
  a plain `git push` publishes refs without it.
- The plugin nudges evidence archiving: run output copied into a git worktree
  or machine-generated evidence files suggest `cc-notes log append --attach`,
  with a tripwire for files over 1 MB headed into git history.

### Fixed
- **`git lfs prune` can no longer delete un-synced attachments.**
  `lfs.pruneverifyremotealways` only verifies objects reachable from git
  commits; attachments are referenced solely by `refs/cc-notes/*`, so prune
  could drop an un-synced attachment without ever consulting the remote —
  unrecoverable data loss. The first attach now also installs
  `lfs.pruneverifyunreachablealways=true`, under which prune either retains the
  unverified object or refuses outright, naming it.

## [0.14.1] - 2026-07-02

### Changed
- CI and the embedded `cc-notes workflows install` template moved to the
  Node-24 actions baseline: `actions/checkout@v7` and
  `golangci-lint-action@v9`.

## [0.14.0] - 2026-06-27

### Added
- **Edit docs and notes as plain files, no mount required.** `doc` and `note`
  `add`/`edit` gain `--checkout`, which renders the entity to a
  Markdown+frontmatter buffer under `<git-common-dir>/cc-notes/edit/` and
  prints its path; `--apply` diffs the edited file against the checkout-time
  snapshot and commits the resulting ops, so concurrent edits to untouched
  fields merge; `--abort` discards the buffer. File-created entities are born
  verified, like a flag-driven add.

### Changed
- **The plugin now syncs and reconciles automatically.** The run-sync and
  reconcile nudges became side-effects: `cc-notes sync` runs after
  commit/claim/merge (once per turn), and `cc-notes reconcile --into <branch>`
  plus a sync run after merge/pull. No-remote and offline repos stay silent; a
  genuine push rejection surfaces a retry hint instead of being reported as
  synced. The pack itself split into themed modules.

## [0.13.1] - 2026-06-25

### Changed
- The release workflow adopted the shared `yasyf/homebrew-tap` actions —
  tag-on-main verification, Developer-ID import, formula render and publish.
  The pure/fuse build matrix and smoke tests are unchanged.

## [0.13.0] - 2026-06-24

### Changed
- **Every plugin nudge now follows one Surface/Record framework.** Surface
  (pull): `cc-notes relevant` floats the durable records anchored to a touched
  file, and a small LLM keeps the worthwhile subset — failing open, so a broken
  filter shows everything instead of hiding context. Record (push): a cheap
  static gate flags a candidate write and a small LLM confirms it is durable
  and routes it to exactly one primitive — note, doc, log, or task — failing
  closed to silence. A new commit handler always emits the `cc-task` link and
  sync reminders and routes durable decisions to a note or doc; a new plan
  handler extracts a plan's durable items into `cc-notes task add`.
  `NUDGE_MAX_FIRES` caps every Record router, with per-key dedup on top. The
  pack requires capt-hook ≥ 4.2.0.

## [0.12.0] - 2026-06-23

### Added
- **An append-only `log` primitive.** Logs are a sixth entity: like docs but
  append-only — a chronological journal (incident timeline, rollout log,
  debugging session) you keep adding to. Each entry's author and timestamp come
  from its own commit, and entries fold in linearization order, so cross-branch
  merges converge with no reconcile. `cc-notes log
  add/append/list/show/edit/rm/search`; logs float via `relevant` and count in
  `status`; the FUSE mount serves `/logs/<id>.md` with append-only write-back
  (tail appends create entries; editing an existing entry fails the flush).
- `cc-notes history <id>` (and per-noun `history` aliases): a read-only viewer
  over an entity's op-commit chain that reports the fields each edit changed —
  who set the status, when a label was added — with `--reverse`, `--limit`, and
  `--json`. No-op and bookkeeping commits are skipped; checkpoints render as a
  compacted marker.

## [0.11.0] - 2026-06-23

### Added
- **cc-pool memory writes now mirror into durable notes.** A PostToolUse
  handler auto-captures an agent's repo-relevant memory writes (feedback,
  project, and reference kinds; user memories are skipped) as git-synced notes
  keyed by a `memory:<slug>` tag, so the first write creates the note and a
  later edit updates it in place. It falls closed to silence on any cc-notes
  failure, so the memory write it shadows is never disturbed.

## [0.10.1] - 2026-06-23

### Added
- A nudge that routes durable internal writes — handoffs, decisions — toward
  `cc-notes doc`/`note`/`task` instead of loose files.

### Fixed
- Short commit anchors expand to the full sha at add time.

## [0.10.0] - 2026-06-23

### Changed
- **`init` now auto-mounts the repo's `.notes` by default.** `--no-mount` opts
  out, and the preference persists in the `cc-notes.autoMount` git config; the
  bundled SessionStart hook runs a self-gating, best-effort `mount --auto` so
  the mount returns each session. The mount holder now spawns from a stable
  binary copy, so the macOS "Network Volumes" grant survives version upgrades,
  and a holder left running at an older cc-notes version is converge-replaced
  on the next mount. A non-fuse binary never spawns or contacts a holder.

### Fixed
- The plugin version was bumped so `claude plugin update` re-caches the doc
  skill and handoff-detection nudge shipped in 0.9.0 — clients had stayed
  pinned to the older cache.

## [0.9.0] - 2026-06-23

### Added
- **A `doc` primitive for long-form agent handoffs.** A doc is the long-form
  sibling of a note: durable, repo-global, drift-checked guidance written for
  future agents, carrying a free-text `--when` read-trigger. It is a full peer
  of note/task/sprint/project across the model, refs, fold, store, CLI command
  group, and FUSE mount, with the note freshness lifecycle
  (verify/witness/expire/supersede). `cc-notes relevant` ranks docs alongside
  notes, the read- and edit-time hooks float a doc's pointer and verdict —
  title, `--when`, drift, a `doc show` hint — without ever surfacing the body,
  and an LLM-backed nudge suggests storing internal agent-handoff `.md` files
  as docs instead of loose files.

## [0.8.0] - 2026-06-23

### Changed
- **`cc-notes mount` now defaults to an in-repo `.notes` symlink.** Run with no
  `MOUNTPOINT` and the mount is served at the managed per-repo default under
  `~/.cc-notes/mnt` and presented in the repo as a `.notes` symlink into it
  (`cd .notes` to browse), kept out of git via `.git/info/exclude` — never the
  tracked `.gitignore`. The live mount stays out of the working tree: on macOS it
  is an NFS-backed fuse-t mount that doesn't belong inside a checkout that
  `git status`, editors, and watchers walk. Pass an explicit `MOUNTPOINT` to
  serve there instead, with no symlink. `mount --stop .notes` resolves the
  symlink to its managed mountpoint, and `--stop`/`--shutdown` remove the
  `.notes` symlink they created. A pre-existing real `.notes` file or directory
  is never clobbered — the mount fails fast before serving.

## [0.7.8] - 2026-06-21

### Added
- A `ccn` shorthand for `cc-notes`. Homebrew and the install script now drop a
  `ccn` symlink next to the binary, and the CLI shows `ccn` in its help/usage
  when invoked through it.
- **The plugin auto-installs the cc-notes binary on first session.** Enabling
  the plugin adds a bundled SessionStart hook that installs cc-notes when it is
  missing — preferring Homebrew, falling back to the release download verified
  against `SHA256SUMS.txt` — and is an instant no-op once present. A visible
  fallback nudge fires only when the binary is still absent after the
  bootstrap.

## [0.7.7] - 2026-06-20

### Changed
- `hooks install` and `init` now pin the hooks pack to
  `github:yasyf/cc-notes@latest` instead of a frozen version. capt-hook fetches
  the pack on demand and re-resolves `@latest` at most once a day, so a fresh
  clone needs no manual `pack update`.
- `skills install --global` enables the cc-notes plugin in the user's
  `~/.claude/settings.json`, so the using-cc-notes skill is discoverable in
  every repo.

### Fixed
- The adoption nudges now gate on the binary alone instead of also probing
  `refs/cc-notes/*` — a fresh repo with cc-notes installed gets the nudges that
  prompt the first write, instead of the chicken-and-egg silence that kept the
  pack dark until something had already written a ref.

## [0.7.6] - 2026-06-20

### Fixed
- `mount --shutdown` now reaps a wedged holder whose socket lingered after a
  timed-out shutdown, killing it by peer credentials — bounded, identity-gated,
  never by process name.

## [0.7.5] - 2026-06-19

Identical to 0.7.4 — `v0.7.5` tags the same commit as `v0.7.4`, re-tagged to
re-run the release pipeline. No code changes.

## [0.7.4] - 2026-06-19

### Fixed
- `cc-notes init` no longer aborts when capt-hook's pack loader tries to import
  the pack's standalone test script as a hook — the script moved under
  `plugin/hooks/tests/`, outside the loader's glob.

## [0.7.3] - 2026-06-19

### Fixed
- **macOS 15/26 no longer SIGKILLs the darwin binaries.** Release binaries are
  Developer-ID signed and notarized instead of ad-hoc signed; the fuse build
  disables library validation for FUSE-T.

## [0.7.2] - 2026-06-18

### Changed
- The Homebrew formula publishes via the shared `yasyf/homebrew-tap` publish
  action instead of per-repo tap git mechanics.

## [0.7.1] - 2026-06-18

### Added
- `cc-notes note expire`: an agent-asserted out-of-date flag, distinct from the
  time-based `STALE` verdict and softer than `rm`/`supersede`. Adds a
  top-precedence `EXPIRED` review verdict, an `--expired` filter, and `--clear`
  (also cleared on verify); who/when are stamped from the commit, like
  `note verify`.

### Changed
- **Homebrew installs moved to the shared tap:**
  `brew install yasyf/tap/cc-notes`. The formula publishes to
  `yasyf/homebrew-tap`, keeping the native-linux FUSE build; the in-repo tap is
  gone.

## [0.7.0] - 2026-06-18

### Added
- **A public in-process Go API.** A top-level `notes` package exposes a
  `Client`, opened over a repo dir, that drives projects, sprints, and tasks —
  create, read, list, resolve, and lifecycle transitions — and returns folded
  model snapshots, so external modules can drive cc-notes in-process instead of
  shelling out to the CLI. The facade's import graph is CGO/FUSE-free, so a
  consumer links it into a static binary.

### Changed
- `internal/model` was promoted to the public `model` package at the repo root.
  The wire format is keyed on JSON kind/tags, not the import path, so existing
  repos and entity ids are unaffected.

## [0.6.0] - 2026-06-18

### Added
- **`cc-notes relevant PATH`: predictive note ranking.** Ranks notes by
  relevance to a file and branch — path, dir-ancestor, sibling, current-branch,
  and merged-commit/branch signals, plus a cross-author boost — with
  `--attached` and `--worktree` modes and plain or `--json` output for hook
  consumption.
- Directory anchors: a first-class `dir` anchor kind across
  `note add/edit/list/search`, witnessed by the subtree tree oid so the anchor
  drifts when the subtree changes.
- The static session-start nudge became three capt-hook handlers, all
  warn-only and gated on adoption: a session-start task floater, a note-context
  floater that runs `cc-notes relevant` on read, and a staleness check that
  prompts verify/edit/supersede on edit.

### Fixed
- `scripts/install.sh` is POSIX sh (`#!/bin/sh`, no `pipefail`), so
  `curl | sh` works on dash-based systems such as Ubuntu; the reconcile
  workflow's installer step and the `init --ci` template are fixed the same
  way.

## [0.5.0] - 2026-06-18

### Changed
- **`cc-notes init` now does everything.** It still installs the
  `refs/cc-notes/*` refspecs, and now also wires up whatever the repository is
  ready for: when a `.claude/` directory exists it registers the cc-notes plugin
  in `.claude/settings.json` and enables the cc-notes capt-hook pack, and when a
  `.github/` directory exists it installs the reconcile GitHub Actions workflow.
  Pass `--no-ci` to skip the workflow or `--ci` to force it without a `.github/`
  directory. `init` never creates `.claude/` — it only wires Claude Code when the
  repo already uses it.
- `cc-notes skills install` now registers the cc-notes plugin in
  `.claude/settings.json` (the skill loads from the plugin, tracking the
  repository) instead of copying the skill tree into `.claude/skills/`. The
  capt-hook pack manifest moved from the repo root to `.claude/capt-hook.toml`.
- **BREAKING (UX): `cc-notes mount` now detaches by default.** A background mount
  holder serves the mount; the command prints the mountpoint and returns, and the
  mount outlives the invocation. `mount` no longer blocks, and **Ctrl-C no longer
  unmounts** — tear a mount down with `cc-notes mount --stop DIR` or a plain
  `umount DIR` (the holder reconciles either). To keep the old in-process
  lifecycle — block in the foreground, Ctrl-C unmounts — pass
  `cc-notes mount --foreground`. Three new flags drive the holder directly:
  `--stop DIR` unmounts one mount, `--list` prints what the holder serves, and
  `--shutdown` unmounts everything and stops the holder. One holder serves every
  repo mounted on the machine over a single socket (`~/.cc-notes/mounts.sock`)
  and outlives the CLI invocations that drive it. Failures keep the existing
  exit-code contract: a holder conflict (a busy dir, a foreign mount in the way,
  a base mismatch) exits 4; an unreachable holder, a denied "Network Volumes"
  grant, or a wedged unmount exits 1; a bad flag combination exits 2.
- The FUSE mount machinery now rides the shared
  [`github.com/yasyf/fusekit`](https://github.com/yasyf/fusekit) library: the
  detached mount-holder protocol, cgofuse-load panic recovery, pre-mount carcass
  cleanup, bounded teardown, and the NFS cache-defeat hooks. What the mount
  renders is unchanged.

## [0.4.0] - 2026-06-17

### Added
- Projects and Sprints, an optional planning layer over tasks and notes: new
  entity kinds at flat repo-wide refs `refs/cc-notes/{projects,sprints}/<id>`,
  carried by the existing `refs/cc-notes/*` refspec with no sync changes. A task
  holds independent sprint and project pointers and a sprint holds a project
  pointer — membership is an upward last-write-wins pointer, with tasks-in-sprint,
  sprints-in-project, and tasks-in-project derived as reverse indexes. Both kinds
  carry a lifecycle status; sprints add optional start/end dates. Managed via the
  new `cc-notes project` and `cc-notes sprint` command groups.
- Task validation criteria: structured `{id, text, script, status}` checks on a
  task, required by default at `cc-notes task add` (escape hatch
  `--no-validation-criteria`) and managed via the `cc-notes task criterion`
  subgroup. `cc-notes task done` is gated on every criterion being met, with
  `--force` to override.
- `cc-notes task validate`: runs a criterion's check script, explicit-only — it
  prints each script first, requires `--yes` or an interactive TTY, refuses a
  non-terminal stdin, and runs under `sh -c` with a bounded timeout in the repo.
  Validation scripts ride sync from untrusted peers, so they never execute
  implicitly.
- FUSE mount support for the planning layer: flat editable `/sprints/<id>.json`
  and `/projects/<id>.json` files (criteria editable, membership display-only),
  plus a read-only nested browse tree at
  `/projects/<p>/sprints/<s>/tasks/<t>.json` whose leaves symlink to the real
  flat task files.

### Changed
- The cc-notes nudge hooks now ship as a capt-hook pack. `cc-notes hooks install`
  enables it via `capt-hook pack add github:yasyf/cc-notes`, which caches the
  pinned pack and wires the events into `.claude/settings.local.json`, instead of
  vendoring `cc_notes.py` and hand-wiring `.claude/settings.json`.

## [0.3.0] - 2026-06-16

Tasks are now global. A task's branch is a folded attribute, not part of its
ref, so one task crosses branches, merges, and machines while every agent shares
a single backlog.

### Added
- Leases on claimed tasks: a claim opens a lease with a heartbeat, so a crashed
  agent's grab never locks work forever. Any edit, comment, or
  `cc-notes task renew` refreshes the heartbeat; `cc-notes task stale` lists
  leases past the TTL, and `cc-notes task claim --steal` reclaims an expired one
  — a holder who renewed in time keeps it. Set the threshold with
  `cc-notes.leaseTTL` in git config.
- Note verification as first-class state: every note is born verified against
  the current HEAD with a witness snapshot of its anchored content.
  `cc-notes note verify` re-confirms a fact, `cc-notes note supersede` records a
  replacement and drops the old note from default listings, and
  `cc-notes note review` flags decay as `DRIFTED`, `STALE`, or `UNVERIFIED` —
  each verdict computed by the reader against a threshold, never stored.
- `cc-notes reconcile`: carries a merged branch's open and in-progress tasks
  onto the target branch by rewriting their branch attribute, idempotently.
  It auto-discovers branches whose tip is an ancestor of the target; `--from`
  with `--force` handles squash and rebase merges that break the ancestry test.
  Wired into CI via the `reconcile.yml` workflow and, optionally, a git
  post-merge hook installed by `cc-notes init --hook`.
- Commit-to-task linkage: a `cc-task: <id>` git trailer or `cc-notes task done`
  anchors a commit onto the task it implemented, and `cc-notes blame <sha>`
  reads the link back to name the task(s) a commit built.
- Compaction and garbage collection for long-lived entities:
  `cc-notes compact` checkpoints an entity's op-log into a seed the fold replays
  from for cheap reads, and `cc-notes gc` prunes the local fold cache, with
  `--prune-remote` deleting tombstoned refs on the default remote.
- A Claude Code plugin under `plugin/`: the `using-cc-notes` skill bundling the
  full CLI reference, plus capt-hook enforcement hooks, installed by
  `cc-notes skills install` and `cc-notes hooks install`.

### Changed
- Tasks live at one flat ref per id, `refs/cc-notes/tasks/<id>`, with a `branch`
  attribute that folds last-write-wins. The branch-less backlog is the shared
  cross-agent queue; `task list` and `task ready` default to the current branch,
  `cc-notes task move` re-homes a task, and `cc-notes task start` claims a
  backlog item and moves it onto your branch in one step.
- `cc-notes sync` drives git directly, so it converges `refs/cc-notes/*` even
  under jj, whose git bridge only carries `refs/heads/*`. reconcile and sync are
  explicit commands, not git hooks, because jj fires no hooks and would silently
  strand a merged branch's tasks.
- README rewritten to the global-task model: coordinating across branches with
  the backlog and leases, reconcile after a merge, and keeping notes honest.

### Removed
- The per-branch task model, where a task's branch was encoded in its ref name.
- The branch-scoped `promote` command, replaced by `cc-notes reconcile`.

## [0.2.0] - 2026-06-12

cc-notes is now a Go program. The Python `note add/list` scaffold, published to
PyPI as `cc-notes` 0.1.0, is superseded by prebuilt binaries from GitHub
Releases.

### Added
- Git-native storage: notes and tasks live as custom objects on
  `refs/cc-notes/*` — notes globally, tasks per-branch — pushed and pulled with
  the repo and invisible in checkouts and the GitHub UI.
- Event-log CRDT: each entity is a chain of operation-pack commits; concurrent
  edits union-merge, fold deterministically, last-write-wins per field, and
  `claim` is conditional first-wins.
- Agents-first CLI: `note` and `task` noun groups with lean tab-separated
  output, `--json` everywhere, and branchable exit codes — 0 ok, 1 error,
  2 usage, 3 not-found, 4 conflict, 5 ambiguous.
- Task lifecycle: claim, ready, done, cancel, dependencies, and branch-scoped
  `promote`.
- Sync: `cc-notes init` installs refspecs so plain `git push`/`git pull` carry
  the data; `cc-notes sync` converges diverged refs via union merge.
- Optional FUSE layer: `cc-notes mount DIR` exposes notes as Markdown and tasks
  as JSON, write-through on save, backed by FUSE-T on macOS and libfuse on
  Linux.
- Release binaries: pure static builds plus FUSE variants for
  darwin/linux × amd64/arm64, with `scripts/install.sh` for installation.
- Homebrew install: an in-repo tap formula
  (`brew install yasyf/cc-notes/cc-notes`), auto-bumped by the release
  workflow on stable tags.

### Changed
- README rewritten as a slim front door: pitch, install, quickstart, and
  command pointers. The agent-contract, syncing, mounting, and architecture
  deep dives are gone.

### Removed
- The Python package and its PyPI release pipeline.
- The Python-era documentation site (GitHub Pages) and the repo homepage link
  that pointed at it.

[Unreleased]: https://github.com/yasyf/cc-notes/compare/v0.25.0...HEAD
[0.25.0]: https://github.com/yasyf/cc-notes/compare/v0.24.0...v0.25.0
[0.24.0]: https://github.com/yasyf/cc-notes/compare/v0.23.0...v0.24.0
[0.23.0]: https://github.com/yasyf/cc-notes/compare/v0.22.0...v0.23.0
[0.22.0]: https://github.com/yasyf/cc-notes/compare/v0.21.2...v0.22.0
[0.21.2]: https://github.com/yasyf/cc-notes/compare/v0.21.1...v0.21.2
[0.21.1]: https://github.com/yasyf/cc-notes/compare/v0.21.0...v0.21.1
[0.21.0]: https://github.com/yasyf/cc-notes/compare/v0.20.0...v0.21.0
[0.20.0]: https://github.com/yasyf/cc-notes/compare/v0.19.0...v0.20.0
[0.19.0]: https://github.com/yasyf/cc-notes/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/yasyf/cc-notes/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/yasyf/cc-notes/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/yasyf/cc-notes/compare/v0.15.1...v0.16.0
[0.15.1]: https://github.com/yasyf/cc-notes/compare/v0.15.0...v0.15.1
[0.15.0]: https://github.com/yasyf/cc-notes/compare/v0.14.1...v0.15.0
[0.14.1]: https://github.com/yasyf/cc-notes/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/yasyf/cc-notes/compare/v0.13.1...v0.14.0
[0.13.1]: https://github.com/yasyf/cc-notes/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/yasyf/cc-notes/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/yasyf/cc-notes/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/yasyf/cc-notes/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/yasyf/cc-notes/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/yasyf/cc-notes/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/yasyf/cc-notes/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/yasyf/cc-notes/compare/v0.7.8...v0.8.0
[0.7.8]: https://github.com/yasyf/cc-notes/compare/v0.7.7...v0.7.8
[0.7.7]: https://github.com/yasyf/cc-notes/compare/v0.7.6...v0.7.7
[0.7.6]: https://github.com/yasyf/cc-notes/compare/v0.7.5...v0.7.6
[0.7.5]: https://github.com/yasyf/cc-notes/compare/v0.7.4...v0.7.5
[0.7.4]: https://github.com/yasyf/cc-notes/compare/v0.7.3...v0.7.4
[0.7.3]: https://github.com/yasyf/cc-notes/compare/v0.7.2...v0.7.3
[0.7.2]: https://github.com/yasyf/cc-notes/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/yasyf/cc-notes/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/yasyf/cc-notes/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/yasyf/cc-notes/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/yasyf/cc-notes/compare/v0.4.1...v0.5.0
[0.4.0]: https://github.com/yasyf/cc-notes/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/yasyf/cc-notes/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/yasyf/cc-notes/releases/tag/v0.2.0
