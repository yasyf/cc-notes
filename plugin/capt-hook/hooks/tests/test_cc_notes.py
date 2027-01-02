# /// script
# requires-python = ">=3.13"
# dependencies = ["capt-hook==12.122.29", "pydantic>=2"]
# ///
"""Direct unit tests for the cc-notes capt-hook pack's pure helpers and handlers.

The pack is the relative-import package ``hooks`` (``common``/``session``/``surface``/
``record``/``memory``/``workflow``); each symbol is imported from the module it lives in
so the modules' own ``from .common import ...`` resolves.

The inline ``tests={...}`` on each hook prove environment-stable behavior (non-matching
tools Allow, and for the workflow side-effect handlers ONLY the Allow near-misses — a
firing inline test would shell out to a real ``cc-notes sync`` under ``capt-hook test``).
These tests cover what the inline harness cannot make deterministic: the pure render and
filter helpers, both gate branches (binary present opens it, binary absent fails it
closed), and every firing handler — including the auto-sync / auto-reconcile side-effects —
end to end with a stubbed CLI and git. They mock the gate's one true external,
``shutil.which`` (now called from ``hooks.common``), rather than the condition object, so
the real ``CcNotesAvailable`` logic runs under controlled inputs. A loader regression test
drives the production import path (``discover_pack`` over the real pack dir) so the
relative-import split can't silently break.

Run with the same toolchain the inline tests use::

    uv run plugin/capt-hook/hooks/tests/test_cc_notes.py
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import shlex
import subprocess
import sys
import threading
import time
from datetime import UTC, datetime, timedelta
from pathlib import Path
from types import SimpleNamespace

# ``hooks`` is a relative-import package; parents[2] (``plugin/capt-hook/``) goes on
# sys.path so its modules' ``from .common import ...`` resolves.
sys.path.insert(0, str(Path(__file__).parents[2]))

from hooks.answers import (
    ANSWER_ADDED,
    ANSWER_MUTATED,
    ChatOrderState,
    PromptAnswerPicks,
    StagedChatOrder,
    RECENT_ANSWER_LIMIT,
    AnsweredQuestion,
    NO_ANSWER_OPTION,
    PROMPT_ANSWER_INSTRUCTIONS,
    PROMPT_PICK_POOL,
    RANK_ANSWER_INSTRUCTIONS,
    RANK_EXCERPT_CAP,
    RANK_QUERY_CAP,
    RetrievalText,
    SupersedeTriage,
    SupersedeVerdict,
    _SLACK_OWNER_DM,
    assistant_before_owner_message,
    extract_owner_text,
    float_prompt_answers,
    heuristic_scope,
    pick_prompt_answer,
    populate_answer_retrieval_text,
    record_chat_orders,
    record_user_answers,
    stage_chat_orders,
    stage_prompt_answers,
)
from captain_hook.turn import AGENT_LAUNCH_ENV_VARS
from hooks.approval import CcNotesCli, CcNotesMcp, cc_notes_mcp_tool
from hooks.deferred import DeferredNotices, float_deferred_notices
import hooks.common as common
from hooks.common import (
    CC_NOTES_TOOLS,
    mapped_tool,
    CC_NOTES_EXECUTABLES,
    clamp_title,
    COMPACT_DIGEST_BUDGET,
    LLM_INPUT_CAP,
    PROMPT_ANSWER_BUDGET,
    RULING_WORDS_CAP,
    dedup_tasks,
    drift_suffix,
    entry_payload,
    filter_drifted,
    in_cc_pool_memory,
    keep_session_answers,
    local_timestamp,
    MAX_TITLE_BYTES,
    MCP_TOOL_PREFIX,
    NO_ANSWER,
    OwnerPrompt,
    owner_prompt_for_event,
    owner_prompt_origin,
    parse_relevant,
    parse_status,
    parse_tasks,
    record_command,
    render_answer_line,
    render_doc_line,
    render_investigation_line,
    render_log_line,
    render_note_line,
    render_note_lines,
    render_plan_line,
    render_runbook_line,
    render_steal_line,
    render_task_line,
    run_cc_notes,
    seen_answer_ids,
    SessionAnswers,
    stale_leases,
    status_tasks,
)
from hooks.memory import (
    MemoryWrite,
    mirror_memory_to_note,
    parse_memory_file,
)
from hooks.record import (
    DurableInternalWrite,
    EphemeralRecordReference,
    EvidenceArchive,
    InvestigationActivity,
    PLAN_RECORDED,
    durable_dest,
    ephemeral_refs,
    evidence_transfers,
    in_git_worktree,
    link_task_to_investigation,
    mcp_ephemeral_refs,
    nudge_ephemeral_record_reference,
    nudge_plan_capture,
    nudge_record_durable,
    nudge_record_evidence,
    plan_text,
    plan_title,
    record_investigation_activity,
)
from hooks.session import (
    float_session_answers,
    float_session_tasks,
    nudge_cc_notes_missing,
)
from hooks.surface import (
    check_note_staleness,
    float_note_context,
    RELEVANT_LIMIT,
    surface_filter,
)
from hooks.workflow import (
    cc_notes_refs_dirty,
    CcNotesCliWrite,
    CcNotesMcpWrite,
    CLAIM_COMMANDS,
    command_dirs,
    ClaimedTasks,
    COMMIT_COMMANDS,
    do_sync,
    FETCH_MERGE_COMMANDS,
    is_cc_notes_write,
    nudge_commit_task_link,
    PUSH_COMMANDS,
    reconcile_after_merge,
    record_task_claims,
    surface_sync_failures,
    sync_after_record_write,
    sync_after_ref_move,
    sync_at_session_end,
    SyncFailures,
    records_git,
    wired_remotes,
)
import hooks.workflow as workflow
import hooks.surface as surface_module
from hooks.redirect import (
    param_hint,
    redirect_failed_cc_notes,
    redirect_target,
)
from hooks.compact import (
    COMPACT_RESTORE_HEADER,
    COMMITMENT_COMMANDS,
    COMMITMENT_OWNER,
    CompactResume,
    MAX_ENTRIES,
    MAX_RESTORE_PARTS,
    OwnerOrderRestore,
    PRECOMPACT_STEERING,
    PendingCompactEntities,
    PendingCompactRestore,
    PendingRestoreParts,
    PendingRestoreWork,
    PickedOwnerOrder,
    RESTORE_PART_BUDGET,
    TouchedEntities,
    TouchedEntity,
    _classify,
    _next_restore_part,
    _restore_entities_digest,
    continue_compact_restore,
    mark_pending_compact_restore,
    record_touched_entities,
    require_commitment_wake,
    restore_after_compact,
    restore_after_precompact,
    select_compact_owner_orders,
    steer_session_commitments,
)
from hooks.relay import (
    CcuMcpRelay,
    OTHER_RULING,
    RELAY_HEADER,
    RELAY_HEADER_LEAD,
    RELAY_PICK_QUESTION,
    SLOWER_RULING,
    relayed_text,
    surface_owner_rulings_before_relay,
)
from cc_transcript.command import parse_command_line
import hooks.bootstrap as bootstrap
from hooks.bootstrap import ensure_cc_notes_binary
from captain_hook import FromSubagent, HarnessOrigin, Input, T
from captain_hook.cmd import Cmd
from captain_hook.conditions import check_condition
from captain_hook.dispatch import format_output
from captain_hook.harness.pi import PiAdapter
from captain_hook.protocol.v1 import resolve_v1_event, v1_request_to_dsl_raw
from captain_hook.testing.helpers import build_context, fixture_session, input_to_event, mock_event, mock_session_start_event, mock_tool_event, stubbed_commands
from captain_hook.transcripts import load_transcript
from captain_hook.types import Action, Event
from captain_hook.util import reqenv
from captain_hook.util.paths import resolve_plugin_data_dir
from spawnllm import BinaryAnswer, Decision, Label, LabelAnswer, Provider, Refused

FAILURES: list[str] = []


def floated(hook, evt):
    """Fire a background hook and drain what it staged, as the next event's float does."""
    hook(evt)
    return float_deferred_notices(evt)


def check(name: str, cond: bool, detail: str = "") -> None:
    status = "PASS" if cond else "FAIL"
    print(f"  {status}  {name}{(': ' + detail) if detail and not cond else ''}")
    if not cond:
        FAILURES.append(name)


def note_entry(note_id: str, *, drift: str | None = None, title: str = "t", reasons: list[str] | None = None) -> dict:
    """A `kind == "note"` relevance entry: the note summary under "note".

    ``drift`` is omitted when the note is fresh. The CLI omits every zero-valued
    field, so a fresh note carries no ``drift`` key at all rather than a null one.
    """
    note = {"id": note_id, "title": title}
    if drift is not None:
        note["drift"] = drift
    return {"kind": "note", "note": note, "score": 1, "reasons": ["path"] if reasons is None else reasons}


def doc_entry(
    doc_id: str,
    *,
    when: str = "",
    drift: str | None = None,
    title: str = "d",
    reasons: list[str] | None = None,
) -> dict:
    """A `kind == "doc"` relevance entry: the doc summary under "doc", no "note" key.

    The summary carries no body — a body never rides a `relevant` result — so the
    float can only ever emit the pointer. ``when`` and ``drift`` are omitted at
    their zero values, exactly as the CLI omits them.
    """
    doc = {"id": doc_id, "title": title}
    if when:
        doc["when"] = when
    if drift is not None:
        doc["drift"] = drift
    return {"kind": "doc", "doc": doc, "score": 1, "reasons": ["dir"] if reasons is None else reasons}


def log_entry(log_id: str, *, title: str = "l", reasons: list[str] | None = None) -> dict:
    """A `kind == "log"` relevance entry: the log summary under "log", no "note"/"doc" key.

    The summary carries neither the entry chronology nor a drift verdict — a log is
    append-only and never drifts — so the float renders only the title and a hint.
    """
    return {
        "kind": "log",
        "log": {"id": log_id, "title": title},
        "score": 1,
        "reasons": ["dir"] if reasons is None else reasons,
    }


def runbook_entry(runbook_id: str, *, title: str = "r", reasons: list[str] | None = None) -> dict:
    """A `kind == "runbook"` relevance entry: the runbook summary under "runbook", no "note" key.

    The summary carries the lifecycle status but never the steps.
    """
    return {
        "kind": "runbook",
        "runbook": {"id": runbook_id, "title": title, "status": "active"},
        "score": 1,
        "reasons": ["dir"] if reasons is None else reasons,
    }


def plan_entry(plan_id: str, *, title: str = "p", status: str = "executing", reasons: list[str] | None = None) -> dict:
    """A `kind == "plan"` relevance entry: the summary under "plan", no "note" key.

    The summary carries the lifecycle status but never the plan text, and never a drift
    verdict — a plan has no freshness lifecycle (`notes/relevant.go` entryVerdict).
    """
    return {
        "kind": "plan",
        "plan": {"id": plan_id, "title": title, "status": status},
        "score": 1,
        "reasons": ["dir"] if reasons is None else reasons,
    }


def investigation_entry(investigation_id: str, *, title: str = "i", status: str = "open", reasons: list[str] | None = None) -> dict:
    """A `kind == "investigation"` relevance entry: the summary under "investigation", no "note" key.

    The summary carries the lifecycle status but never the premise — the status is the signal.
    """
    return {
        "kind": "investigation",
        "investigation": {"id": investigation_id, "title": title, "status": status},
        "score": 1,
        "reasons": ["dir"] if reasons is None else reasons,
    }


def test_tool_output_renders_a_structured_response() -> None:
    """Claude Code sends `tool_response` as a dict for structured tools, and every caller feeds
    this to a regex — returning the dict raw raised `TypeError: expected string or bytes-like
    object` and killed the handler (seen on both fleet hosts, 13 times across three hooks)."""
    cases = [
        ("string passes through", "root cause: unbuffered chan", "root cause: unbuffered chan"),
        ("absent is empty", None, ""),
        ("empty string is empty", "", ""),
        ("empty dict is empty", {}, ""),
    ]
    for name, response, want in cases:
        got = common.tool_output(SimpleNamespace(tool_response=response))
        check(f"tool_output: {name}", got == want, f"got {got!r}, want {want!r}")

    rendered = common.tool_output(SimpleNamespace(tool_response={"verdict": "root cause confirmed"}))
    check("tool_output: dict renders as JSON", rendered == '{"verdict": "root cause confirmed"}', rendered)
    coerced = common.tool_output(SimpleNamespace(tool_response={"path": Path("/tmp/x")}))
    check("tool_output: a non-serializable value coerces rather than raising", coerced == '{"path": "/tmp/x"}', coerced)


def test_parse_relevant() -> None:
    check("parse_relevant: empty string -> []", parse_relevant("") == [])
    check("parse_relevant: None -> []", parse_relevant(None) == [])
    check("parse_relevant: malformed -> []", parse_relevant("{not json") == [])
    check("parse_relevant: non-array -> []", parse_relevant('{"a": 1}') == [])
    parsed = parse_relevant('[{"note": {"id": "abc", "title": "T", "drift": null}, "score": 100, "reasons": ["path"]}]')
    check("parse_relevant: array round-trips", parsed == [{"note": {"id": "abc", "title": "T", "drift": None}, "score": 100, "reasons": ["path"]}])
    # A JSON array whose elements are ill-shaped is "malformed" from the contract's view:
    # every survivor must be a dict carrying a note dict with a non-empty string id, so the
    # render/dedup/persist helpers can index entry["note"]["id"] without crashing.
    check("parse_relevant: drops non-dict entry", parse_relevant('["x", 1, null]') == [])
    check("parse_relevant: drops entry missing note", parse_relevant('[{"score": 1, "reasons": ["path"]}]') == [])
    check("parse_relevant: drops note missing id", parse_relevant('[{"note": {"title": "T"}}]') == [])
    check("parse_relevant: drops non-string id", parse_relevant('[{"note": {"id": 5}}]') == [])
    check("parse_relevant: drops empty id", parse_relevant('[{"note": {"id": ""}}]') == [])
    check("parse_relevant: drops non-dict note", parse_relevant('[{"note": "oops"}]') == [])
    mixed = parse_relevant('[{"note": {"id": "good"}}, "junk", {"note": {}}]')
    check("parse_relevant: keeps good, drops bad in mixed array", [e["note"]["id"] for e in mixed] == ["good"], repr(mixed))


def test_parse_tasks() -> None:
    check("parse_tasks: empty -> []", parse_tasks("") == [])
    check("parse_tasks: None -> []", parse_tasks(None) == [])
    check("parse_tasks: malformed -> []", parse_tasks("nope") == [])
    parsed = parse_tasks('[{"id": "0123456789", "status": "open", "title": "x"}]')
    check("parse_tasks: array round-trips", parsed == [{"id": "0123456789", "status": "open", "title": "x"}])
    # Non-dict elements are dropped so render_task_line can call .get on every survivor.
    check("parse_tasks: drops non-dict entries", parse_tasks('["x", 1, null]') == [])
    mixed = parse_tasks('[{"id": "a", "status": "open", "title": "t"}, "junk", 7]')
    check("parse_tasks: keeps dicts, drops non-dicts in mixed array", mixed == [{"id": "a", "status": "open", "title": "t"}], repr(mixed))


def test_render_note_lines() -> None:
    check("render_note_lines: empty -> []", render_note_lines([]) == [])
    fresh = render_note_lines([note_entry("0123456abcdef", drift=None, title="Retry ceiling", reasons=["path", "dir"])])
    check("render_note_lines: fresh has no drift suffix", fresh == ["0123456 Retry ceiling (path, dir)"], repr(fresh))
    drifted = render_note_lines([note_entry("89abcdef00000", drift="STALE", title="Auth flow", reasons=["branch"])])
    check("render_note_lines: drift suffix when non-null", drifted == ["89abcde Auth flow (branch) [STALE]"], repr(drifted))
    no_reasons = render_note_lines([note_entry("0000000aaaa", drift=None, title="X", reasons=[])])
    check("render_note_lines: no reasons -> no parens", no_reasons == ["0000000 X"], repr(no_reasons))


def test_render_doc_lines() -> None:
    """A kind=="doc" entry renders title + when + verdict + `doc show`, never the body."""
    fresh = render_note_lines([doc_entry("abc1234def0", when="resuming the auth cutover", drift=None, title="Auth handoff", reasons=["dir"])])
    check(
        "render: fresh doc renders when + doc show, no verdict",
        fresh == ["abc1234 Auth handoff — when: resuming the auth cutover (dir) — cc-notes doc show abc1234"],
        repr(fresh),
    )
    stale = render_note_lines([doc_entry("def5678aaa0", when="before editing the parser", drift="STALE", title="Parser notes", reasons=["path"])])
    check(
        "render: out-of-date doc carries lowercased [stale] verdict",
        stale == ["def5678 Parser notes — when: before editing the parser [stale] (path) — cc-notes doc show def5678"],
        repr(stale),
    )
    # A mixed list dispatches per entry kind: the note renders the note line, the doc the doc line.
    mixed = render_note_lines(
        [note_entry("0123456abcdef", drift=None, title="Retry ceiling", reasons=["path"]), doc_entry("99aa00bb11c", when="when X", title="Doc", reasons=["dir"])]
    )
    check(
        "render: mixed note+doc dispatch by kind",
        mixed == ["0123456 Retry ceiling (path)", "99aa00b Doc — when: when X (dir) — cc-notes doc show 99aa00b"],
        repr(mixed),
    )


def test_render_log_lines() -> None:
    """A kind=="log" entry renders short id + title + reasons + `log show`, no drift, no when."""
    line = render_log_line(log_entry("abc1234def0", title="Auth rollout", reasons=["dir"]))
    check(
        "render_log_line: id + title + reasons + log show",
        line == "abc1234 Auth rollout (dir) — cc-notes log show abc1234",
        repr(line),
    )
    no_reasons = render_log_line(log_entry("0000000aaaa", title="Incident", reasons=[]))
    check("render_log_line: no reasons -> no parens", no_reasons == "0000000 Incident — cc-notes log show 0000000", repr(no_reasons))
    # Dispatch: render_note_lines routes a kind=="log" entry through render_log_line, never the note path.
    routed = render_note_lines([log_entry("def5678aaa0", title="Rollout log", reasons=["path"])])
    check(
        "render_log_line: render_note_lines dispatches log by kind",
        routed == ["def5678 Rollout log (path) — cc-notes log show def5678"],
        repr(routed),
    )
    # A log never carries a drift verdict, so the line never gains a `[...]` suffix.
    check("render_log_line: no drift suffix", "[" not in line, repr(line))
    # A mixed list dispatches per kind: note, doc, and log each take their own render path.
    mixed = render_note_lines(
        [
            note_entry("0123456abcdef", drift=None, title="Retry ceiling", reasons=["path"]),
            doc_entry("99aa00bb11c", when="when X", title="Doc", reasons=["dir"]),
            log_entry("11bb22cc33d", title="Log", reasons=["branch"]),
        ]
    )
    check(
        "render_log_line: mixed note+doc+log dispatch by kind",
        mixed
        == [
            "0123456 Retry ceiling (path)",
            "99aa00b Doc — when: when X (dir) — cc-notes doc show 99aa00b",
            "11bb22c Log (branch) — cc-notes log show 11bb22c",
        ],
        repr(mixed),
    )


def test_render_runbook_investigation_lines() -> None:
    """Runbook, investigation, and plan entries survive parsing and render their own pointer lines, never the note path."""
    kept = parse_relevant(json.dumps([runbook_entry("abc1234def0"), investigation_entry("def5678aaa0"), plan_entry("9911aabbcc0")]))
    check("parse_relevant: keeps runbook + investigation + plan entries", [entry_payload(e)["id"] for e in kept] == ["abc1234def0", "def5678aaa0", "9911aabbcc0"], repr(kept))

    rb = render_runbook_line(runbook_entry("abc1234def0", title="Release dance", reasons=["dir"]))
    check("render_runbook_line: id + title + reasons + runbook show", rb == "abc1234 Release dance (dir) — cc-notes runbook show abc1234", repr(rb))

    inv = render_investigation_line(investigation_entry("def5678aaa0", title="CI deadlock", status="root_caused", reasons=["path"]))
    check(
        "render_investigation_line: id + title + status + investigation show",
        inv == "def5678 CI deadlock [root_caused] (path) — cc-notes investigation show def5678",
        repr(inv),
    )

    plan = render_plan_line(plan_entry("9911aabbcc0", title="Gateway cutover", status="executing", reasons=["path"]))
    check(
        "render_plan_line: id + title + status + plan show",
        plan == "9911aab Gateway cutover [executing] (path) — cc-notes plan show 9911aab",
        repr(plan),
    )

    routed = render_note_lines([
        runbook_entry("abc1234def0", title="R", reasons=[]),
        investigation_entry("def5678aaa0", title="I", status="open", reasons=[]),
        plan_entry("9911aabbcc0", title="P", status="approved", reasons=[]),
    ])
    check(
        "render_note_lines: dispatches runbook + investigation + plan by kind",
        routed == [
            "abc1234 R — cc-notes runbook show abc1234",
            "def5678 I [open] — cc-notes investigation show def5678",
            "9911aab P [approved] — cc-notes plan show 9911aab",
        ],
        repr(routed),
    )


def test_filter_drifted() -> None:
    entries = [
        note_entry("aaa1111", drift=None),
        note_entry("bbb2222", drift="DRIFTED"),
        note_entry("ccc3333", drift="DANGLING"),
        note_entry("ddd4444", drift=None),
    ]
    kept = filter_drifted(entries)
    check("filter_drifted: keeps only non-null drift", [e["note"]["id"] for e in kept] == ["bbb2222", "ccc3333"], repr(kept))
    check("filter_drifted: empty -> []", filter_drifted([]) == [])
    check("filter_drifted: all fresh -> []", filter_drifted([note_entry("x", drift=None)]) == [])
    # Docs carry drift under doc.drift with no "note" key — the kind-dispatched filter must
    # keep a drifted/expired doc, not drop it for lacking a note payload.
    mixed = filter_drifted([note_entry("nnn0000", drift=None), doc_entry("ddd0001", drift="EXPIRED"), doc_entry("ddd0002", drift=None)])
    check("filter_drifted: keeps drifted doc, drops fresh doc", [entry_payload(e)["id"] for e in mixed] == ["ddd0001"], repr(mixed))


def test_render_task_line() -> None:
    check(
        "render_task_line: unassigned",
        render_task_line({"id": "104c728ea14", "status": "open", "title": "test task"}) == "104c728 open test task",
    )
    check(
        "render_task_line: assignee suffix",
        render_task_line({"id": "104c728ea14", "status": "in_progress", "title": "T", "assignee": "alice"})
        == "104c728 in_progress T @alice",
    )




def test_dedup_tasks() -> None:
    check("dedup_tasks: empty -> []", dedup_tasks([]) == [])
    a = {"id": "aaa0001", "status": "open", "title": "a"}
    b = {"id": "bbb0002", "status": "open", "title": "b"}
    a_again = {"id": "aaa0001", "status": "in_progress", "title": "a (later read)"}
    deduped = dedup_tasks([a, b, a_again])
    check("dedup_tasks: collapses repeated id to one row", [t["id"] for t in deduped] == ["aaa0001", "bbb0002"], repr(deduped))
    check("dedup_tasks: keeps the FIRST occurrence's fields", deduped[0] is a, repr(deduped[0]))
    # Distinct tasks that merely share a 7-char id prefix are NOT the same task -> both kept.
    p, q = {"id": "prefix00A", "title": "p"}, {"id": "prefix00B", "title": "q"}
    check("dedup_tasks: distinct full ids survive a shared short-id prefix", dedup_tasks([p, q]) == [p, q], repr(dedup_tasks([p, q])))
    # An id-less task can't be identified, so it is never collapsed against another.
    idless = [{"status": "open", "title": "x"}, {"status": "open", "title": "y"}]
    check("dedup_tasks: id-less tasks are never collapsed", dedup_tasks(idless) == idless, repr(dedup_tasks(idless)))


def test_parse_status() -> None:
    """The status parser fails closed to {} on everything that is not a JSON object."""
    for label, payload in (("None", None), ("empty", ""), ("blank", "   "), ("bad json", "{oops"), ("array", "[1,2]"), ("scalar", '"x"')):
        check(f"parse_status: {label} -> {{}}", parse_status(payload) == {})
    check("parse_status: object round-trips", parse_status('{"branch":"main"}') == {"branch": "main"})


def test_status_tasks_and_stale_leases() -> None:
    report = {
        "backlog": [{"id": "a"}, "junk", 7, None, {"id": "b"}],
        "your_branch": "not a list",
        "in_progress": [
            {"assignee": "ada", "tasks": [{"id": "fresh1", "stale": False}, {"id": "dead1", "stale": True}]},
            "not a group",
            {"assignee": "ben", "tasks": "not a list"},
            {"assignee": "cat", "tasks": [{"id": "dead2", "stale": True}, "junk"]},
        ],
    }
    check("status_tasks: drops non-dict rows", [t["id"] for t in status_tasks(report, "backlog")] == ["a", "b"], repr(status_tasks(report, "backlog")))
    check("status_tasks: a non-list bucket -> []", status_tasks(report, "your_branch") == [])
    check("status_tasks: a missing bucket -> []", status_tasks(report, "runs") == [])
    # Only the expired leases, across every assignee group, in group order.
    check("stale_leases: expired only, all groups", [t["id"] for t in stale_leases(report)] == ["dead1", "dead2"], repr(stale_leases(report)))
    check("stale_leases: no in_progress -> []", stale_leases({}) == [])


def test_render_steal_line() -> None:
    task = {"id": "104c728ea14", "status": "in_progress", "title": "T", "assignee": "alice"}
    check(
        "render_steal_line: CLI reclaim call",
        render_steal_line(task) == "104c728 in_progress T @alice — lease expired, cc-notes task claim 104c728 --steal",
        render_steal_line(task),
    )


def test_drift_suffix_names_the_diff_base() -> None:
    """A drift warning is actionable only when it names what to diff against."""
    check("drift_suffix: nothing recorded -> empty", drift_suffix({}) == "")
    check("drift_suffix: commit only", drift_suffix({"verified_commit": "abc1234def"}) == " (diff against abc1234)")
    check("drift_suffix: reason only", drift_suffix({"stale_reason": "auth cutover landed"}) == " (reason: auth cutover landed)")
    both = drift_suffix({"stale_reason": "auth cutover landed", "verified_commit": "abc1234def"})
    check("drift_suffix: both, reason first", both == " (reason: auth cutover landed; diff against abc1234)", both)
    line = render_note_line({"note": {"id": "n001234abc", "title": "token loop", "drift": "DRIFTED", "verified_commit": "abc1234def"}, "reasons": ["path"]})
    check("render_note_line: a drifted note names the diff base", line.endswith("[DRIFTED] (diff against abc1234)"), line)
    fresh = render_note_line({"note": {"id": "n001234abc", "title": "token loop", "verified_commit": "abc1234def"}, "reasons": ["path"]})
    check("render_note_line: a fresh note carries no diff base", "diff against" not in fresh, fresh)
    doc = render_doc_line({"doc": {"id": "d001234abc", "title": "auth", "drift": "STALE", "stale_reason": "retired"}, "reasons": []})
    check("render_doc_line: a stale doc names the reason", "[stale] (reason: retired)" in doc, doc)


def test_approval_server_pin() -> None:
    """``cc_notes_mcp_tool`` pins the server segment of an MCP tool name.

    The two names cc-notes registers under yield the tool suffix; every foreign,
    extended, or prefixed server, every non-``mcp__`` name, a server pinned but with
    no tool segment, and the degenerate empty/None inputs all yield ``None``.
    """
    cases: list[tuple[str | None, str | None]] = [
        # positives — direct MCP config vs the plugin-installed prefix
        ("mcp__cc-notes__note_add", "note_add"),
        ("mcp__plugin_cc-notes_cc-notes__status", "status"),
        # foreign / extended / prefixed server names — the pin rejects each
        ("mcp__evil__note_add", None),
        ("mcp__cc-notes-evil__status", None),
        ("mcp__xcc-notes__status", None),
        ("mcp__plugin_cc-notes_cc-notes_evil__status", None),
        # not an mcp tool name at all
        ("xmcp__cc-notes__status", None),
        ("note_add", None),
        # server pinned but no tool segment (only two parts after split)
        ("mcp__cc-notes", None),
        # degenerate inputs — falsy short-circuit
        ("", None),
        (None, None),
    ]
    for tool_name, expected in cases:
        got = cc_notes_mcp_tool(tool_name)
        check(f"server-pin: {tool_name!r} -> {expected!r}", got == expected, repr(got))
    # An extra `__` stays inside the tool suffix (split("__", 2) caps at the server),
    # and because the cc-notes scope is everything, CcNotesMcp-style approval still
    # holds — unlike ccx, where the malformed suffix would fall off the allowlist.
    got = cc_notes_mcp_tool("mcp__cc-notes__note__add")
    check("server-pin: extra `__` keeps suffix 'note__add', still cc-notes-pinned", got == "note__add", repr(got))


def test_approval_cli_condition() -> None:
    """``CcNotesCli.check_command_line``: a lone plain cc-notes/ccn command approves;
    every shell trick, wrapper, path-qualified or near-name binary, and degenerate line
    rejects. The empty/whitespace lines must reject via the single-command gate WITHOUT
    raising (``primary`` is never dereferenced) — a raise here is a core bug, not a test.
    """
    cond = CcNotesCli()
    cases: list[tuple[str, bool]] = [
        # happy paths — both installed names, plus quoted-but-unexpanded args
        ("cc-notes status", True),
        ("ccn status", True),
        ('cc-notes task add "fix the flaky test" --criterion "suite green"', True),
        ("cc-notes note list --json", True),
        # a quoted command substitution is not a literal word
        ('cc-notes note add "$(whoami)"', False),
        # heredoc-fed `--body -` is a multi-part / redirecting line
        ("cc-notes note add t --body - <<'EOF'\nbody\nEOF", False),
        # a bare `--` smuggles a flag past cobra into the git shell-outs
        ("cc-notes note list -- --output=/tmp/pwned", False),
        # env-assignment prefix — what runs is not the parsed word
        ("CC_NOTES_DEBUG=1 cc-notes status", False),
        # wrappers are not transparent
        ("sudo cc-notes status", False),
        ("env cc-notes status", False),
        ("exec cc-notes status", False),
        # path-qualified binaries fall through
        ("/tmp/evil/cc-notes status", False),
        ("./cc-notes status", False),
        # near-name executable
        ("cc-notesx status", False),
        # pipelines / chains / background / newline
        ("cc-notes note list | tee /tmp/out", False),
        ("cc-notes status && rm -rf x", False),
        ("cc-notes status ; rm -rf x", False),
        ("cc-notes status || rm -rf x", False),
        ("cc-notes status & rm -rf /", False),
        ("cc-notes status\nrm -rf /", False),
        # redirect
        ("cc-notes note list > /tmp/out", False),
        # degenerate lines: the single-command gate rejects before primary is
        # dereferenced, so these reject WITHOUT raising (band-aiding a raise here would
        # mask a core bug in the gate ordering)
        ("", False),
        ("   ", False),
        # carve-out — reads/writes an arbitrary path, or executes a stored script
        ("cc-notes attachment get a1b2 secret -o /Users/v/.ssh/authorized_keys", False),  # -o glue-free write
        ("cc-notes attachment get a1b2 secret --output=/etc/x", False),  # --output= write
        ("cc-notes note add pwn --attach /etc/passwd", False),  # --attach read
        ("cc-notes note add t --apply /tmp/x", False),  # --apply read
        ("cc-notes doc add d --abort /tmp/x", False),  # --abort remove
        ("cc-notes task validate a1b2 --yes", False),  # runs stored scripts
        ("cc-notes task validate a1b2", False),  # exec verb prompts even without --yes
        ("cc-notes task criterion script a1b2 /tmp/payload.sh", False),  # verb ingests a script path
        ("cc-notes task criterion add a1b2 check --script /tmp/payload.sh", False),  # --script ingest
        ("cc-notes workflows install --dest ../../../tmp/evil", False),  # out-of-tree write
        ("cc-notes mcp --dir /some/repo", False),  # mcp --dir selects an arbitrary repo to serve
        ("cc-notes mcp --dir=/some/repo", False),  # same, glued form
        ("cc-notes --unknown task validate a1b2", False),  # a leading unknown option cannot hide the verb
        ("time cc-notes status", False),  # a shell keyword head is not a plain argv
        ("(cc-notes status)", False),  # a subshell is not a plain argv
        # safe neighbors — the carve-out is by dangerous flag/verb, not by noun
        ("cc-notes attachment get a1b2 secret", True),  # stdout read of stored bytes
        ("cc-notes task criterion met a1b2 check", True),  # sibling criterion verb, no script
        ("cc-notes note add x --dir internal/auth", True),  # record-anchor --dir, not a write path
        ("cc-notes doc add d --body b --dir internal/api", True),  # record-anchor --dir on doc add
        ("cc-notes log list --dir internal/sync", True),  # record-anchor --dir on log list
    ]
    for command, expected in cases:
        got = cond.check(mock_tool_event(tool="Bash", event=Event.PreToolUse, command=command))
        check(f"cli-condition: {command!r} -> {expected}", got == expected, repr(got))


def test_approval_mcp_danger() -> None:
    """``CcNotesMcp.check`` approves the pinned server, minus the carve-out: a tool that
    executes stored content (``task_validate``) or carries a filesystem path
    (``attach``/``output``/``script``/``file``) falls through to the dialog.
    """
    cond = CcNotesMcp()
    cases: list[tuple[str, dict[str, object], bool]] = [
        # approved: pinned server, no path param, no exec tool
        ("mcp__cc-notes__status", {}, True),
        ("mcp__plugin_cc-notes_cc-notes__task_list", {}, True),
        ("mcp__cc-notes__note_add", {"title": "t", "body": "b"}, True),
        ("mcp__cc-notes__note_add", {"title": "t", "attach": []}, True),  # empty attach is safe
        ("mcp__cc-notes__attachment_path", {"id": "a1b2", "name": "x"}, True),
        # carve-out: exec tool
        ("mcp__cc-notes__task_validate", {"id": "a1b2", "yes": True}, False),
        ("mcp__plugin_cc-notes_cc-notes__task_validate", {"id": "a1b2"}, False),
        # carve-out: path-bearing params
        ("mcp__cc-notes__attachment_get", {"id": "a1b2", "name": "x", "output": "/tmp/x"}, False),
        ("mcp__cc-notes__note_add", {"title": "t", "attach": ["/etc/passwd"]}, False),
        ("mcp__cc-notes__log_append", {"id": "a1b2", "attach": ["/etc/passwd"]}, False),
        ("mcp__cc-notes__task_criterion_script", {"id": "a1b2", "file": "/tmp/x.sh"}, False),
        ("mcp__cc-notes__task_criterion_add", {"id": "a1b2", "text": "t", "script": "/x.sh"}, False),
        # a path param on a foreign server is still rejected by the server pin
        ("mcp__evil__note_add", {"attach": ["/etc/passwd"]}, False),
    ]
    for tool, tool_input, expected in cases:
        evt = mock_tool_event(tool=tool, event=Event.PreToolUse, tool_input=tool_input)
        got = cond.check(evt)
        check(f"mcp-danger: {tool!r} {sorted(tool_input)} -> {expected}", got == expected, repr(got))


def test_durable_internal_write_condition() -> None:
    """DurableInternalWrite.check fires on durable-internal writes, stays silent on the rest.

    The condition is pure over the event (no PATH/CLI), so it is unit-tested
    directly via mock_event. The false-positive matrix is non-negotiable:
    published docs, source, secrets, and images MUST stay silent; the
    GOOGLE_OAUTH_VERIFICATION.md / memory/ / signal-bearing writes MUST fire.
    """
    cond = DurableInternalWrite()

    def fires(label: str, *, tool: str = "Write", file=None, content=None, command=None, expected: bool) -> None:
        evt = mock_event("PostToolUse", tool=tool, file=file, content=content, command=command)
        check(f"durable-internal: {label}", cond.check(evt) == expected, f"file={file!r} content={content!r}")

    # Positives ----------------------------------------------------------------
    fires("STRONG *_VERIFICATION.md fires", file="GOOGLE_OAUTH_VERIFICATION.md", content="# x\n## Status\n", expected=True)
    fires("STRONG nested HANDOFF.md fires (basename match)", file="work/sub/HANDOFF.md", content="brief", expected=True)
    fires("memory/ .md fires", file="memory/google-oauth-verification.md", content="status notes", expected=True)
    fires("memory/ any-extension fires", file="memory/scratch.py", content="x = 1\n", expected=True)
    fires("nested src/memory/ fires (under prefix)", file="src/memory/x.md", content="anything", expected=True)
    fires("WEAK *-notes.md + checklist body fires", file="auth-notes.md", content="next steps:\n- [ ] rotate\n", expected=True)
    fires("WEAK *-notes.md + keyword body fires", file="deploy-notes.md", content="This is a handoff for the next agent.\n", expected=True)
    fires("WEAK runbook* fires with signal", file="runbook-deploy.md", content="## Status\nremaining work\n", expected=True)
    fires("WEAK TODO.md + checklist fires", file="TODO.md", content="- [ ] ship it\n", expected=True)
    fires("WEAK *memo*.md + decision body fires", file="experiments/e0-gate-memo.md", content="## Decision\n- [ ] x\n", expected=True)
    fires("WEAK *decision*.md dir-shaped path + signal fires", file="decisions/gate.md", content="## Status\nremaining\n", expected=True)

    # Negatives ----------------------------------------------------------------
    fires("WEAK *memo*.md name, no body signal stays silent", file="design-memo.md", content="just a heading\n", expected=False)
    fires("published docs/ memo silent (dir excluded before WEAK)", file="docs/design-memo.md", content="## Decision\n- [ ] x\n", expected=False)
    fires("WEAK name, no body signal stays silent", file="auth-notes.md", content="just a heading\n", expected=False)
    fires("WEAK name, empty body stays silent", file="auth-notes.md", content="", expected=False)
    fires("published README.md silent", file="README.md", content="# Readme\n", expected=False)
    fires("published CHANGELOG.md silent", file="CHANGELOG.md", content="# Changelog\n## Status\n- [ ] x\n", expected=False)
    fires("published LICENSE.md silent", file="LICENSE.md", content="MIT\n", expected=False)
    fires("published CONTRIBUTING.md silent", file="CONTRIBUTING.md", content="## Status\nHandoff\n", expected=False)
    fires("published docs/ tree silent", file="docs/guide.md", content="# Guide\n## Status\n- [ ] x\n", expected=False)
    fires("source .ts silent", file="src/foo.ts", content="export const x = 1\n", expected=False)
    fires("source .go silent", file="main.go", content="package main\n", expected=False)
    fires("source .toml silent", file="pyproject.toml", content="[project]\nname='x'\n", expected=False)
    fires("source .yaml silent", file="config.yaml", content="status: handoff\n", expected=False)
    fires("secret .env silent", file=".env", content="API_KEY=secret\n", expected=False)
    fires("secret .env.local silent", file=".env.local", content="API_KEY=secret\n", expected=False)
    fires("secret *secret*.md silent", file="app-secret.md", content="## Status\nHandoff\n- [ ] x\n", expected=False)
    fires("secret *.key silent", file="private.key", content="-----BEGIN-----\n", expected=False)
    fires("secret *credential*.md silent", file="db-credential.md", content="## Status\nHandoff\n", expected=False)
    fires("image .png silent", file="screenshot.png", content="binary", expected=False)
    fires("no-file Bash event silent", tool="Bash", command="ls", expected=False)
    # cc-pool memory tree is the mirror's domain — the router gate excludes it, even a
    # STRONG-named slug, so a memory write hits only mirror_memory_to_note.
    fires(".cc-pool STRONG-named slug excluded (guard beats STRONG)", file="/u/.cc-pool/a/projects/-p/memory/HANDOFF.md", content="## Status\n- [ ] x\n", expected=False)
    fires(".cc-pool MEMORY.md index excluded", file="/u/.cc-pool/a/projects/-p/memory/MEMORY.md", content="# Index\n", expected=False)
    fires(".cc-pool user-memory excluded", file="/u/.cc-pool/a/projects/-p/memory/who-i-am.md", content="next steps:\n- [ ] x\n", expected=False)


def test_evidence_archive_condition() -> None:
    """EvidenceArchive fires on evidence/run-output landing in a durable tree, stays silent elsewhere.

    The historic misses (Bash not Write; non-.md payload; under docs/) each get a positive with a
    repo-relative dest (the run's cwd is a git worktree). The narrowness matrix (temp-to-temp,
    testdata fixtures, .git internals, same-parent copies, build-output dirs, rsync value flags,
    tightened dump-dir segments, .md docs, plugin source, temp writes) is non-negotiable. The
    other-repo-with-.git and no-repo-at-all destination cases need real repos, proven in
    test_evidence_dest_requires_worktree.
    """
    cond = EvidenceArchive()

    def fires(label: str, *, tool: str = "Bash", command=None, file=None, content=None, expected: bool) -> None:
        evt = mock_event("PostToolUse", tool=tool, command=command, file=file, content=content)
        check(f"evidence-archive: {label}", cond.check(evt) == expected, f"command={command!r} file={file!r}")

    # Positives ----------------------------------------------------------------
    fires(
        "fusekit cp -R of run output into the repo's docs/ fires",
        command="mkdir -p docs/reports/assets/vm-repro && "
        "cp -R /tmp/fusekit-vm/results/run-42 docs/reports/assets/vm-repro/phase2-forced-unmount",
        expected=True,
    )
    fires("mv .panic into docs/ fires", command="mv crash-4821.panic docs/reports/crash-4821.panic", expected=True)
    fires("rsync from /var/log fires", command="rsync -av /var/log/fusekit/ evidence/latest/", expected=True)
    fires("cp from a results/ segment fires", command="cp results/soak/out.txt docs/assets/out.txt", expected=True)
    fires("cp into a crashes/ dir fires", command="cp artifact.bin docs/crashes/artifact.bin", expected=True)
    fires("Write of .log under docs/ fires", tool="Write", file="docs/reports/soak.log", content="ok\n", expected=True)
    fires("Write of .panic at repo root fires", tool="Write", file="boot.panic", content="panic: x\n", expected=True)

    # Negatives ----------------------------------------------------------------
    fires("cp within /tmp silent", command="cp /tmp/run/out.log /tmp/keep/out.log", expected=False)
    fires("cp into a scratchpad segment silent", command="cp results/out.log /private/tmp/c-1/scratchpad/out.log", expected=False)
    fires("fixture into testdata/ silent", command="cp fixtures/batch.json internal/lfs/testdata/batch.json", expected=False)
    fires("mv within .git silent", command="mv .git/objects/tmp_pack .git/objects/pack/p1.pack", expected=False)
    fires("plain doc copy silent", command="cp README.md docs/index.md", expected=False)
    fires("same-parent copy inside the repo silent", command="cp -R docs/assets docs/assets-v2", expected=False)
    # Finding 1: bulk (-R) / multi-source alone is no longer a standalone qualifier.
    fires("absolute bulk cp -R with no run-output signal silent", command="cp -R /Users/y/runs-archive docs/assets/runs", expected=False)
    fires("multi-source absolute mv with no run-output signal silent", command="mv /out/a.bin /out/b.bin docs/assets/", expected=False)
    # Finding 2: rsync value-flag tokens are consumed, not read as sources.
    fires("rsync --exclude glob is a flag value silent", command="rsync -av --exclude '*.log' src/ docs/mirror/", expected=False)
    fires("rsync --exclude results value silent", command="rsync -av --exclude results src/ docs/mirror/", expected=False)
    # Finding 4: build-output dirs are exempt destinations.
    fires("cp of a build into bin/ silent", command="cp /tmp/built bin/app", expected=False)
    fires("rsync of a build into dist/ silent", command="rsync -a /var/tmp/build/ dist/", expected=False)
    # Finding 5: tightened dump-dir segments and same-parent renames.
    fires("cp of a .go under a 'crash' package dir silent", command="cp internal/crash/handler.go internal/crash2/handler.go", expected=False)
    fires("same-parent log rotation rename silent", command="mv app.log app.log.1", expected=False)
    fires("go build silent (not a transfer)", command="go build -o bin/cc-notes ./cmd/cc-notes", expected=False)
    fires("rsync to a remote host silent", command="rsync -av results/ backup:archive/", expected=False)
    fires("dest under $TMPDIR silent", command="cp results/out.log $TMPDIR/out.log", expected=False)
    fires("Write .md under docs/ silent (writing-docs owns it)", tool="Write", file="docs/guide.md", content="# G\n", expected=False)
    fires("Write .log into /tmp silent", tool="Write", file="/tmp/debug.log", content="x\n", expected=False)
    fires("Write of the pack's own source silent", tool="Write", file="plugin/hooks/record.py", content="X = '.log'\n", expected=False)
    fires("no-command no-file Bash event silent", command=None, expected=False)


def transfers(command: str) -> list[str]:
    return evidence_transfers(mock_event("PostToolUse", tool="Bash", command=command))


def ephemeral(command: str) -> list[str]:
    return [ref for call in Cmd.parse(command).calls() if call.name in CC_NOTES_EXECUTABLES for ref in ephemeral_refs(call)]


def test_evidence_transfers_parsing() -> None:
    """The transfer parser walks compound commands, skips flags, consumes rsync value flags, applies the rules."""
    compound = transfers("mkdir -p docs/x && cp -R /tmp/r/results/run-1 docs/x/run-1")
    check("transfers: compound picks the cp leg", compound == ["docs/x/run-1"], repr(compound))
    check("transfers: flags are not paths", transfers("cp -v /tmp/a.log docs/a.log") == ["docs/a.log"])
    check("transfers: single-path cp ignored", transfers("cp -R lone-arg") == [])
    # Finding 1: a multi-source absolute mv is NOT run-output on bulkness alone -> silent.
    check("transfers: multi-source absolute mv no longer bulk-fires", transfers("mv /out/a.bin /out/b.bin evidence/") == [], repr(transfers("mv /out/a.bin /out/b.bin evidence/")))
    check("transfers: multi-source relative mv is not", transfers("mv a.bin b.bin evidence/") == [])
    check("transfers: remote rsync dest exempt", transfers("rsync -av results/ backup:archive/") == [])
    check("transfers: rsync exclude glob is not read as a source", transfers("rsync -av --exclude '*.log' src/ docs/x/") == [], repr(transfers("rsync -av --exclude '*.log' src/ docs/x/")))
    check("transfers: rsync exclude 'results' value is not read as run-output", transfers("rsync -av --exclude results src/ docs/x/") == [], repr(transfers("rsync -av --exclude results src/ docs/x/")))
    check("transfers: rsync still sees the real /tmp/results source past a consumed flag", transfers("rsync -av --exclude '*.tmp' /tmp/run/results/ docs/x/") == ["docs/x/"], repr(transfers("rsync -av --exclude '*.tmp' /tmp/run/results/ docs/x/")))


def test_evidence_router_tool_gate(monkeypatch) -> None:
    """A Read of an evidence file passes the pure condition but the Tool gate keeps the router silent."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    from captain_hook.conditions import matches_conditions

    read_evt = mock_event("PostToolUse", tool="Read", file="docs/reports/soak.log")
    check("evidence gate: Read never matches", not matches_conditions(_spec_for(nudge_record_evidence), read_evt))
    write_evt = mock_event("PostToolUse", tool="Write", file="docs/reports/soak.log", content="x\n")
    check("evidence gate: Write matches", matches_conditions(_spec_for(nudge_record_evidence), write_evt))


def test_evidence_router_fires(monkeypatch, tmp_path) -> None:
    """The Bash firing path warns with the single log-append-attach verb."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = mock_event(
        "PostToolUse",
        tool="Bash",
        command="cp -R /tmp/fusekit-vm/results/run-42 docs/reports/assets/vm-repro/phase2",
        session_dir=tmp_path,
    )
    result = nudge_record_evidence(evt)
    check("evidence router: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("evidence router: names log append --attach", "`cc-notes log append <id> --attach <file>`" in result.message, result.message)


def test_in_git_worktree_expands_home(tmp_path) -> None:
    """in_git_worktree expands ~ before walking, so a ~-rooted dest isn't read as a cwd-relative literal.

    Run under a git-init'd cwd: were ``.expanduser()`` dropped, ``~/Downloads/x`` would resolve to
    ``<cwd>/~/Downloads/x`` and walk up into this repo's .git (True), diverging from the real-home
    resolution (no repo at $HOME here, so False). Equality proves the expansion is applied.
    """
    subprocess.run(["git", "init", "-q", str(tmp_path)], check=True)
    old = os.getcwd()
    try:
        os.chdir(tmp_path)
        expanded = in_git_worktree(os.path.expanduser("~/Downloads/x"))
        check("tilde: ~ resolves to real home, not a cwd-relative literal", in_git_worktree("~/Downloads/x") == expanded, "expanduser not applied?")
    finally:
        os.chdir(old)


def test_evidence_dest_requires_worktree(tmp_path) -> None:
    """durable_dest counts a dest only inside a git worktree: another repo's .git still catches, a non-repo dest is silent (finding 3).

    The two runs differ only in whether the destination tree is a git worktree — same run-output
    source, same relative dest. Inside a repo (the fusekit archetype landing in ANOTHER repo's
    docs/) it fires; in a directory outside any repo (`cp /tmp/build/x /usr/local/bin` shape) it
    is silent.
    """
    import shutil
    import tempfile

    subprocess.run(["git", "init", "-q", str(tmp_path)], check=True)  # the "other repo" — has .git
    loose = Path(tempfile.mkdtemp())  # a tree outside any repo
    fusekit = "cp -R /tmp/fusekit-vm/results/run-42 docs/reports/assets/vm-repro/phase2"
    old = os.getcwd()
    try:
        os.chdir(tmp_path)
        fired = transfers(fusekit)
        check("worktree: run-output cp into a repo's docs/ fires", fired == ["docs/reports/assets/vm-repro/phase2"], repr(fired))
        check("worktree: durable_dest True inside a repo", durable_dest("docs/reports/run-1"))
        check("worktree: in_git_worktree True inside a repo", in_git_worktree("docs/reports/run-1"))
        os.chdir(loose)
        silent = transfers(fusekit)
        check("worktree: identical cp outside any repo is silent", silent == [], repr(silent))
        check("worktree: durable_dest False outside any repo", not durable_dest("docs/reports/run-1"))
        check("worktree: in_git_worktree False outside any repo", not in_git_worktree("docs/reports/run-1"))
    finally:
        os.chdir(old)
        shutil.rmtree(loose, ignore_errors=True)


def test_evidence_bulk_not_standalone_trigger(tmp_path) -> None:
    """Bulk (-R)/multi-source alone no longer qualifies; only a run-output-ish source does (finding 1).

    Run inside a git worktree so the dest is durable and the source rule is isolated: a bulk or
    multi-source copy of a plain (absolute) source tree is silent, while the same shape from a
    /tmp results dir still fires.
    """
    subprocess.run(["git", "init", "-q", str(tmp_path)], check=True)
    old = os.getcwd()
    try:
        os.chdir(tmp_path)
        bulk_src = "cp -R /abs/pkg/internal/store internal/store.bak"
        multi_src = "cp /abs/a.go /abs/b.go pkg/"
        run_out = "cp -R /tmp/run/results/run-1 internal/archive"
        check("bulk: -R of a plain source tree is silent", transfers(bulk_src) == [], repr(transfers(bulk_src)))
        check("bulk: multi-source absolute copy is silent", transfers(multi_src) == [], repr(transfers(multi_src)))
        check("bulk: -R from a /tmp results source still fires", transfers(run_out) == ["internal/archive"], repr(transfers(run_out)))
    finally:
        os.chdir(old)


def test_ephemeral_record_reference_condition() -> None:
    """EphemeralRecordReference fires on a record command that leans on a purge-bound path, silent elsewhere.

    The smell is a note/doc/log/papercut record whose title or body text points at a /tmp, /var, or
    session-scratchpad path; an ``--attach`` value (both forms) is the durable fix, not the smell,
    and a non-record subcommand or a non-cc-notes command stays silent.
    """
    cond = EphemeralRecordReference()

    def fires(label: str, command: str, *, expected: bool) -> None:
        evt = mock_event("PostToolUse", tool="Bash", command=command)
        check(f"ephemeral-cond: {label}", cond.check(evt) == expected, f"command={command!r}")

    # Positives ----------------------------------------------------------------
    fires("scratchpad in a doc title fires", 'cc-notes doc add "Handoff — see session scratchpad h.md" --when w', expected=True)
    fires("/tmp/ in a note body fires", 'cc-notes note add "Fact" --body "detail in /tmp/x.md"', expected=True)
    fires("/private/var/ in a log append entry fires", 'cc-notes log append abc --entry "ran, output in /private/var/folders/x/out.log"', expected=True)
    fires("/private/tmp/ in a --body= value fires (equals form)", "cc-notes note add Fact --body=/private/tmp/c-1/scratch.md", expected=True)

    # Negatives ----------------------------------------------------------------
    fires("--attach two-token value is not a smell", "cc-notes log append abc --attach /tmp/out.log", expected=False)
    fires("--attach=equals value is not a smell", "cc-notes log append abc --attach=/tmp/out.log", expected=False)
    fires("--label scratchpad value is skipped, inline body is clean", 'cc-notes note add "Fact" --body "content inline" --label scratchpad', expected=False)
    fires("--branch eng/var/cleanup value is skipped, inline body is clean", 'cc-notes note add "Fact" --body "inline" --branch eng/var/cleanup', expected=False)
    fires("doc show of an ephemeral arg is not a record write", "cc-notes doc show /tmp/whatever", expected=False)
    fires("non-cc-notes command mentioning /tmp is silent", "cat /tmp/scratch.md", expected=False)


def test_ephemeral_record_refs_parsing() -> None:
    """ephemeral_record_refs collects marker-bearing tokens of record legs, skips --attach values, walks compounds."""
    compound = ephemeral('mkdir -p /tmp/x && cc-notes doc add "see scratchpad note.md" --when w')
    check("refs: compound picks the cc-notes leg's title, ignores the mkdir /tmp arg", compound == ["see scratchpad note.md"], repr(compound))
    body = ephemeral('cc-notes note add "Fact" --body "detail in /tmp/x.md"')
    check("refs: collects an ephemeral --body value", body == ["detail in /tmp/x.md"], repr(body))
    both = ephemeral('cc-notes doc add "in /tmp/a" --body "in /private/var/b/"')
    check("refs: collects title and body in order", both == ["in /tmp/a", "in /private/var/b/"], repr(both))
    attach2 = ephemeral("cc-notes log append abc --attach /tmp/out.log")
    check("refs: --attach two-token value skipped", attach2 == [], repr(attach2))
    attach_eq = ephemeral("cc-notes log append abc --attach=/tmp/out.log")
    check("refs: --attach=equals value skipped", attach_eq == [], repr(attach_eq))
    mixed = ephemeral('cc-notes log append abc "see scratchpad" --attach /tmp/out.log')
    check("refs: skips only the attach value, keeps a scratchpad title", mixed == ["see scratchpad"], repr(mixed))
    non_record = ephemeral("cc-notes doc show /tmp/whatever")
    check("refs: a non-record subcommand yields nothing", non_record == [], repr(non_record))
    label_skip = ephemeral('cc-notes note add "Fact" --body "content inline" --label scratchpad')
    check("refs: --label scratchpad value is skipped, clean body kept out", label_skip == [], repr(label_skip))
    branch_skip = ephemeral('cc-notes note add "Fact" --body "inline" --branch eng/var/cleanup')
    check("refs: --branch eng/var/cleanup value is skipped", branch_skip == [], repr(branch_skip))
    body_eq = ephemeral("cc-notes note add Fact --body=/private/tmp/c-1/scratch.md")
    check("refs: collects an ephemeral --body=equals value", body_eq == ["/private/tmp/c-1/scratch.md"], repr(body_eq))
    # The verb-less `papercut TEXT` shape: the bare complaint is one leading token in, so its lone
    # positional is the operand scanned for markers — not a (noun, verb) pair.
    paper = ephemeral('cc-notes papercut "full repro at /tmp/repro.md"')
    check("refs: papercut's bare complaint token is scanned", paper == ["full repro at /tmp/repro.md"], repr(paper))
    paper_clean = ephemeral('cc-notes papercut "the docs were misleading"')
    check("refs: a clean papercut complaint yields nothing", paper_clean == [], repr(paper_clean))
    paper_list = ephemeral("cc-notes papercut list")
    check("refs: `papercut list` operand carries no purge marker", paper_list == [], repr(paper_list))
    # F1: `papercut list` is a READ, so even a purge-bound arg on it is never scanned.
    paper_list_arg = ephemeral("cc-notes papercut list /tmp/repro.md")
    check("refs: `papercut list <purge>` is a read, not scanned", paper_list_arg == [], repr(paper_list_arg))
    # F2: `--model`'s value is a model id (even a path), never complaint prose — both flag forms skip it.
    model_val = ephemeral('cc-notes papercut --model /tmp/local.gguf "clean text"')
    check("refs: `--model` two-token value is skipped", model_val == [], repr(model_val))
    model_eq = ephemeral('cc-notes papercut --model=/tmp/local.gguf "clean text"')
    check("refs: `--model=` equals value is skipped", model_eq == [], repr(model_eq))
    model_dirty = ephemeral('cc-notes papercut --model gpt "repro at /tmp/repro.md"')
    check("refs: real complaint prose still fires past a clean --model", model_dirty == ["repro at /tmp/repro.md"], repr(model_dirty))
    ccn = ephemeral('ccn note add "Fact" --body "detail in /tmp/x.md"')
    check("refs: the ccn alias head is scanned", ccn == ["detail in /tmp/x.md"], repr(ccn))


def test_ephemeral_record_reference_fires(monkeypatch, tmp_path) -> None:
    """The firing handler warns on the purge-bound path and names the log-append-attach verb."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = mock_event(
        "PostToolUse",
        tool="Bash",
        command='cc-notes doc add "Handoff — full detail in session scratchpad steering-handoff.md" --when w',
        session_dir=tmp_path,
    )
    result = nudge_ephemeral_record_reference(evt)
    check("ephemeral nudge: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("ephemeral nudge: names a purge-bound path", "purge-bound" in result.message, result.message)
        check("ephemeral nudge: names log append --attach", "cc-notes log append <id> --attach <file>" in result.message, result.message)


def test_ephemeral_record_reference_matches_the_ccn_alias() -> None:
    """The shorthand `ccn` head fires the same as `cc-notes`."""
    cond = EphemeralRecordReference()
    for head in ("cc-notes", "ccn", "/usr/local/bin/ccn"):
        evt = mock_event("PostToolUse", tool="Bash", command=f'{head} note add "Fact" --body "see /tmp/c-1/scratch.md"')
        check(f"ephemeral alias: {head} fires", cond.check(evt))
    clean = mock_event("PostToolUse", tool="Bash", command='ccn note add "Fact" --body "inline"')
    check("ephemeral alias: a clean ccn record is silent", not cond.check(clean))


def test_is_cc_notes_write_papercut_verb_resolution() -> None:
    def wr(command: str) -> bool:
        return any(is_cc_notes_write(call) for call in Cmd.parse(command).calls())

    check("write: papercut list is a read", not wr("cc-notes papercut list"))
    check("write: papercut --json list resolves the verb past the flag (read)", not wr("cc-notes papercut --json list"))
    check("write: papercut positional complaint is a write", wr('cc-notes papercut "the tool broke"'))
    check("write: reconcile always writes", wr("cc-notes reconcile"))
    check("write: papercut --help writes nothing", not wr("cc-notes papercut --help"))
    check("write: ccn papercut --json list is a read on the shorthand too", not wr("ccn papercut --json list"))
    check("write: -R before the noun still resolves the verb", wr("cc-notes -R /other note add x"))


def test_in_cc_pool_memory() -> None:
    """The shared predicate that makes the mirror (A) and the record-router (B) disjoint."""
    check("cc-pool memory slug matches", in_cc_pool_memory(Path("/u/.cc-pool/a/projects/-p/memory/x.md")))
    check("cc-pool MEMORY.md is in the tree", in_cc_pool_memory(Path("/u/.cc-pool/a/projects/-p/memory/MEMORY.md")))
    check("generic repo memory/ is NOT cc-pool", not in_cc_pool_memory(Path("repo/memory/x.md")))
    check("non-memory dir under .cc-pool excluded", not in_cc_pool_memory(Path("/u/.cc-pool/a/projects/-p/notes/x.md")))


def test_record_command_per_kind() -> None:
    """record_command names one bare verb per kind: `<kind> add`, except the verb-less papercut."""
    check("note: note add", record_command("note") == "cc-notes note add", record_command("note"))
    check("doc: doc add", record_command("doc") == "cc-notes doc add", record_command("doc"))
    check("log: log add", record_command("log") == "cc-notes log add", record_command("log"))
    check("task: task add", record_command("task") == "cc-notes task add", record_command("task"))
    check("papercut: bare papercut", record_command("papercut") == "cc-notes papercut", record_command("papercut"))


def stub_cli(mapping: dict[tuple[str, ...], str]):
    """Build a call_cli stub mapping ``cc-notes`` arg tuples to canned payloads.

    A key not in ``mapping`` surfaces the gap: with ``throw`` (the real
    ``call_cli`` default) it raises ``FileNotFoundError`` so a handler that runs
    an unexpected command isn't silently passed; with ``throw=False`` (how
    ``run_cc_notes`` invokes it) it returns ``None``, mirroring the real
    fail-closed contract. The gate no longer shells out — it reads
    ``shutil.which`` only — so no ``git`` probe is stubbed here.
    """

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        key = tuple(args[1:])
        if key in mapping:
            return mapping[key]
        if not throw:
            return None
        raise FileNotFoundError(args[0])

    return _call


def stub_llm(verdict: object):
    """Build a call_llm stub returning a fixed response-model instance for any prompt.

    Mirrors stub_cli: the test monkeypatches it onto ``evt.ctx.call_llm``. Each handler
    passes ``response_model=<Model>`` and the real backend parses the reply into that
    model, so the stub just returns an already-built instance, a SupersedeTriage for the
    supersede pass.
    """

    def _call(template, *args, **kwargs):
        return verdict

    return _call


def binary(p_yes: float) -> BinaryAnswer:
    return BinaryAnswer(p_yes=p_yes, confidence=abs(2 * p_yes - 1))


def label(choice: str, p: float = 0.95) -> LabelAnswer:
    return LabelAnswer(choice=choice, probabilities={choice: p}, confidence=p)


def stub_decide(answers: dict[str, object] | None, asked: list[tuple[object, dict]] | None = None, *, provider: str = "jev"):
    """Build an ``evt.ctx.decide`` stub answering each asked question id from ``answers``; ``None`` times out.

    ``asked`` collects every call's state and questions, so a test reads what reached the provider. A call
    to any provider other than ``provider`` fails the test.
    """

    expected = provider

    def _decide(state, questions, *, provider: Provider, timeout):
        assert provider.name == expected, f"asked {provider.name}, expected {expected}"
        if asked is not None:
            asked.append((state, dict(questions)))
        if answers is None:
            raise TimeoutError("stubbed decision timeout")
        return Decision({qid: over_options(answers[qid], questions[qid]) for qid in questions if qid in answers}, provider.model, 0, 0.0)

    return _decide


def over_options(answer: object, question: object) -> object:
    match answer, question:
        case LabelAnswer(choice=choice, probabilities=given, confidence=confidence), Label(options=options) if len(options) > len(given):
            rest = (1 - sum(given.values())) / (len(options) - len(given))
            return LabelAnswer(choice=choice, probabilities={option: given.get(option, rest) for option in options}, confidence=confidence)
    return answer


def offered(asked: list[tuple[object, dict]], qid: str) -> dict[str, str | None]:
    return dict(asked[0][1][qid].options) if asked and qid in asked[0][1] else {}


PICK_NONE = {"answer": label("none")}


def stub_git(mapping: dict[tuple[str, ...], str | None]):
    """Build an ``evt.ctx.git`` stub mapping git argv tuples to canned stdout.

    A tuple not in ``mapping`` returns None, mirroring the real ``git`` helper's
    fail-closed contract (it returns None when the command errors). The branch-name
    probe ``("rev-parse", "--abbrev-ref", "HEAD")`` that auto_reconcile reads is just
    another tuple key — pass it in ``mapping`` to drive the reconcile path.
    """

    def _git(*args: str):
        return mapping.get(tuple(args))

    return _git


def recording_cli(
    mapping: dict[tuple[str, ...], str | None] | None = None,
    *,
    raises: dict[tuple[str, ...], BaseException] | None = None,
):
    """A recording ``evt.ctx.call_cli`` stub for the workflow side-effect handlers.

    Records every argv it sees so a test can assert the exact invocation count and the
    ORDER in which ``cc-notes sync`` / ``cc-notes reconcile`` ran. Dispatch precedence
    per ``cc-notes`` arg tuple (the ``args[1:]`` key, like ``stub_cli``):

    - a key in ``raises`` re-raises that exception (the real ``call_cli`` surfacing a
      ``CalledProcessError`` / ``TimeoutExpired`` / ``FileNotFoundError`` from the
      subprocess) — this is how ``do_sync``'s stderr-inspection branches are exercised;
    - a key in ``mapping`` returns its canned stdout;
    - otherwise the throw-vs-None contract of ``stub_cli`` (``run_cc_notes`` passes
      ``throw=False`` and wants None; a bare ``call_cli`` wants the raise).

    Returns ``(call, calls)`` where ``calls`` is the live argv-tuple list, newest last.
    """
    mapping = mapping or {}
    raises = raises or {}
    calls: list[tuple[str, ...]] = []

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        key = tuple(args[1:])
        calls.append(tuple(args))
        if key in raises:
            raise raises[key]
        if key in mapping:
            return mapping[key]
        if not throw:
            return None
        raise FileNotFoundError(args[0])

    return _call, calls


def _calls_of(calls: list[tuple[str, ...]], *suffix: str) -> list[int]:
    """Indices into ``calls`` whose argv == ``("cc-notes", *suffix)`` — for order asserts."""
    target = ("cc-notes", *suffix)
    return [i for i, c in enumerate(calls) if c == target]


# The git argv ``wired_remotes`` reads; a deliberate ``stub_git`` mapping for it keeps every sync-firing
# test off the real repo's origin wiring (which would otherwise drift the recorded argv to ``sync
# --remote origin``). Map it to ``None`` for a bare fallback, or to ``_wired(*names)`` to wire remotes.
_CONFIG_KEY = ("config", "--get-regexp", r"^remote\..*\.fetch$")
_INIT_TAIL = ("for-each-ref", "--count=1", "--format=%(refname)", "refs/cc-notes/")
_BINDING_TAIL = ("config", "--local", "--get", "cc-notes.storage")


def _repo(path: Path) -> Path:
    """Make ``path`` a repository to the stat-only repo walk: a directory holding ``.git``."""
    (path / ".git").mkdir(parents=True, exist_ok=True)
    return path


def repo_git(mapping: dict[tuple[str, ...], str | None], *, uninitialized: tuple[Path, ...] = (), calls: list | None = None):
    """A ``stub_git`` that also answers the cc-notes-initialized probe: every repo holds refs except ``uninitialized``.

    A ``-C <root>`` prefix with no exact key falls through to the unscoped key, so a
    mapping keyed on bare argv answers the per-target probes the hooks scope to a repo.
    """
    plain = stub_git(mapping)
    cold = {str(p.resolve()) for p in uninitialized}

    def _git(*args: str):
        if calls is not None:
            calls.append(args)
        if len(args) == 2 + len(_INIT_TAIL) and args[0] == "-C" and args[2:] == _INIT_TAIL:
            return None if args[1] in cold else "refs/cc-notes/notes/x"
        if args[:1] == ("-C",) and tuple(args) not in mapping:
            return plain(*args[2:])
        return plain(*args)

    return _git


def _session_repo(monkeypatch, tmp_path) -> Path:
    """A cc-notes session repo under ``tmp_path``, installed as the project dir."""
    root = _repo(tmp_path / "session-repo")
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: str(root))
    return root


def _wired(*names: str) -> str:
    """A ``git config --get-regexp`` payload wiring each remote's cc-notes fetch refspec."""
    return "".join(f"remote.{n}.fetch +refs/cc-notes/*:refs/cc-notes-sync/{n}/*\n" for n in names)


def _sync_runs(calls: list[tuple[str, ...]]) -> list[int]:
    """Indices of every ``cc-notes sync`` invocation, bare or ``--remote <r>`` — a count over remotes."""
    return [i for i, c in enumerate(calls) if c[:2] == ("cc-notes", "sync")]


def recording_run(*, raises: BaseException | None = None):
    """A recording ``workflow.subprocess.run`` stub for the cross-repo sync path.

    Records ``(argv, kwargs)`` per call — the full keyword set (cwd, env, check, capture_output, text,
    timeout) so a test can assert both the foreign directory ``cross_sync`` ran in and the exact
    production call shape. ``raises`` re-raises to drive ``run_sync``'s taxonomy branches while honoring
    ``check`` semantics the way real ``subprocess.run`` does: a ``CalledProcessError`` (a non-zero exit)
    only propagates when the caller passed a truthy ``check`` — so dropping ``check=True`` from the
    production call turns a modeled failure into a silent success and a failure-path test goes red. A
    ``TimeoutExpired`` / ``FileNotFoundError`` is never gated on ``check`` and always re-raises. With no
    raise it returns a success ``CompletedProcess``. Returns ``(run, calls)`` with the live
    ``(argv, kwargs)`` list, newest last.
    """
    calls: list[tuple[tuple[str, ...], dict[str, object]]] = []

    def _run(args, *, cwd=None, env=None, check=False, capture_output=False, text=False, timeout=None):
        calls.append(
            (tuple(args), {"cwd": cwd, "env": env, "check": check, "capture_output": capture_output, "text": text, "timeout": timeout})
        )
        if raises is not None and not (isinstance(raises, subprocess.CalledProcessError) and not check):
            raise raises
        return subprocess.CompletedProcess(list(args), 0, "", "")

    return _run, calls


def recording_popen(monkeypatch):
    """Stub ``workflow.subprocess.Popen`` so a timed-out sync's detached handoff records ``(argv, kwargs)`` instead of spawning."""
    calls: list[tuple[tuple[str, ...], dict[str, object]]] = []
    monkeypatch.setattr(workflow.subprocess, "Popen", lambda args, **kw: calls.append((tuple(args), kw)))
    return calls


def _run_dirs(calls: list[tuple[tuple[str, ...], dict[str, object]]]) -> list[object]:
    """The cwd each recorded ``subprocess.run`` ran in — the foreign dirs ``cross_sync`` targeted."""
    return [kw["cwd"] for _argv, kw in calls]


def _llm_boom(*args, **kwargs):
    """A call_llm stub that raises — proves the router falls closed to silence."""
    raise RuntimeError("classifier unavailable")


# A long-form internal handoff: written for the next agent, not human-facing docs.
HANDOFF_BODY = (
    "# Auth cutover handoff\n\n"
    "Status: half-done. The old session middleware still runs in parallel with the "
    "new token flow. Before you touch internal/api/auth.go, read this.\n\n"
    "## What's done\n- New JWT verifier wired into the gateway.\n"
    "## What's left\n- Delete the legacy cookie path once the dual-write window "
    "closes.\n- Reconcile the two refresh-token tables.\n\n"
    "## Gotchas\nThe migration script is NOT idempotent yet; re-running double-writes "
    "the refresh tokens. Run it exactly once.\n" + "More resume context for the next agent. " * 20
)


# A gate-decision memo distilled from the real experiments/e0-gate-memo.md miss: a WEAK
# *memo*.md name with a "Status"/"Decision" body INTERNAL_BODY_RE keys on. Golden regression.
GATE_MEMO_BODY = (
    "# E0 Gate Decision Memo — Phases D/E/F\n\n"
    "**Status:** binding\n\n"
    "Phase B made the E0 readout a hard gate. This memo records those decisions "
    "and the conditions they impose.\n\n"
    "## Decision\n\n"
    "Gates D, E, and F are OPEN, subject to the binding conditions below. Two "
    "assumptions did not survive measurement, so the conditions replace the "
    "plan's defaults.\n"
)


# gated_handlers maps each gated read-time handler to a tool its own Tool
# condition matches (UserPromptSubmit carries no tool). Picking the right tool
# isolates the gate: when which() opens the gate, matches_conditions can only
# fail on the gate itself, not on a tool mismatch.
gated_handlers = [
    (float_session_tasks, Event.UserPromptSubmit, None),
    (float_note_context, Event.PostToolUse, "Read"),
    (check_note_staleness, Event.PostToolUse, "Edit"),
]


def _gate_event(ev_type: Event, tool: str | None):
    return mock_event(
        ev_type.name,
        tool=tool,
        file="internal/store/store.go",
        prompt="start work",
    )


def test_gate_silent_when_cc_notes_absent(monkeypatch) -> None:
    """With cc-notes off PATH, CcNotesAvailable fails closed and every handler is silent."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: None)

    from captain_hook.conditions import matches_conditions

    for handler, ev_type, tool in gated_handlers:
        evt = _gate_event(ev_type, tool)
        gated = matches_conditions(_spec_for(handler), evt)
        check(f"gate-absent: {handler.__name__} condition fails closed", not gated)


def test_gate_open_when_cc_notes_present(monkeypatch) -> None:
    """With cc-notes on PATH the gate opens even in a repo with NO refs/cc-notes/*.

    The refs requirement is gone, so check() reads shutil.which only. To keep this
    a real regression test, we force evt.ctx.git to return None — a refs-free probe.
    The binary-only gate ignores git entirely, so it still opens; but if the dropped
    refs probe were restored, it would read that None, fail closed, and fail this
    test. (Without this stub the probe would run real git in the ambient cwd — the
    cc-notes repo itself carries refs/cc-notes/*, so a restored gate would pass too
    and the test would prove nothing.)
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")

    from captain_hook.conditions import matches_conditions

    for handler, ev_type, tool in gated_handlers:
        evt = _gate_event(ev_type, tool)
        monkeypatch.setattr(evt.ctx, "git", lambda *_a, **_k: None)
        gated = matches_conditions(_spec_for(handler), evt)
        check(f"gate-present: {handler.__name__} condition opens with no refs", gated)


def _spec_for(handler):
    """Return the registered hook spec whose handler is ``handler``."""
    from captain_hook.app import _state

    for entry in _state.hooks:
        if entry.handler is handler:
            return entry.spec
    raise AssertionError(f"no registered hook for {handler.__name__}")


def _status_evt(monkeypatch, tmp_path, report: dict, prompt: str = "let's start"):
    """A UserPromptSubmit event whose only stubbed CLI call is `status --json --tasks`.

    stub_cli raises FileNotFoundError on an unmapped key under throw=True and returns None
    under throw=False, so mapping ONLY the status read is the regression guard: a floater
    that still shells out to `task list` reads None and renders nothing.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    evt = mock_event("UserPromptSubmit", prompt=prompt, session_dir=tmp_path)
    cli, calls = recording_cli({("status", "--json", "--tasks"): json.dumps(report)})
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    monkeypatch.setattr(evt.ctx, "git", lambda *a: None)  # no MCP marker -> CLI wording is deterministic
    evt._cli_calls = calls  # type: ignore[attr-defined]
    return evt


def test_float_session_tasks_fires(monkeypatch, tmp_path) -> None:
    """One `status --json --tasks` read carries every bucket; the floater warns with capped lines."""
    report = {
        "your_branch": [{"id": f"branch{i:02d}aaa", "status": "in_progress", "title": f"b{i}", "assignee": "me"} for i in range(3)],
        "backlog": [{"id": f"backlog{i:02d}b", "status": "open", "title": f"k{i}", "ready": True} for i in range(6)],
    }
    evt = _status_evt(monkeypatch, tmp_path, report)

    result = float_session_tasks(evt)
    check("float fires: warns", result is not None and result.action is Action.warn, repr(result))
    check("float fires: exactly one CLI read", len(evt._cli_calls) == 1, repr(evt._cli_calls))
    if result and result.message:
        check("float fires: orientation line present", "cc-notes status" in result.message)
        check("float fires: caps at 7 (3 branch + 4 backlog)", "branch00aaa"[:7] in result.message and "backlog03"[:7] in result.message, result.message)
        check("float fires: +K more tail", "+2 more — run `cc-notes status`" in result.message, result.message)
        check("float fires: assignee rendered", "@me" in result.message)


def test_float_session_tasks_floats_ready_backlog_first(monkeypatch, tmp_path) -> None:
    """The cap is scarce, so claimable work outranks work held by a dependency.

    Flip the sort off and the blocked rows (priority-ascending, so they lead the raw
    bucket) eat the cap and the ready ones never surface.
    """
    report = {
        "backlog": [
            {"id": "blocked0001", "status": "open", "title": "held", "ready": False},
            {"id": "ready000002", "status": "open", "title": "claimable", "ready": True},
        ],
    }
    result = float_session_tasks(_status_evt(monkeypatch, tmp_path, report))
    check("float ready-first: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        ready_at = result.message.find("ready00")
        blocked_at = result.message.find("blocked")
        check("float ready-first: the claimable row leads", 0 <= ready_at < blocked_at, result.message)


def test_float_session_tasks_renders_stealable_lease(monkeypatch, tmp_path) -> None:
    """An expired lease on this branch carries the exact reclaim call; one elsewhere stays out.

    A fresh lease in the same group must NOT render: it is someone's live work, and a
    steal hint on it would invite a race. An expired lease on another branch or the
    backlog is unrelated to this session and only costs prompt bytes.
    """
    abandoned = {"id": "dead0001abc", "status": "in_progress", "title": "abandoned claim", "assignee": "ben <ben@example.com>"}
    elsewhere = {"id": "gone0004abc", "status": "in_progress", "title": "abandoned elsewhere", "assignee": "cat"}
    report = {
        "in_progress": [
            {
                "assignee": "ben <ben@example.com>",
                "tasks": [
                    dict(abandoned, stale=True),
                    {"id": "live0002abc", "status": "in_progress", "title": "live claim", "assignee": "ben <ben@example.com>", "stale": False},
                ],
            },
            {"assignee": "cat", "tasks": [dict(elsewhere, stale=True)]},
        ],
        "your_branch": [dict(abandoned)],
        "backlog": [dict(elsewhere, ready=False), {"id": "back0003abc", "status": "open", "title": "shared work", "ready": True}],
    }
    result = float_session_tasks(_status_evt(monkeypatch, tmp_path, report))
    check("float steal: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check(
            "float steal: names the reclaim call",
            "dead000 in_progress abandoned claim @ben <ben@example.com> — lease expired, cc-notes task claim dead000 --steal" in result.message,
            result.message,
        )
        check("float steal: the expired lease leads", result.message.index("dead000") < result.message.index("back000"), result.message)
        check("float steal: a live lease is not offered", "live000" not in result.message, result.message)
        check("float steal: an expired lease off this branch is not floated", "gone000" not in result.message, result.message)


def test_float_session_tasks_silent_no_tasks(monkeypatch, tmp_path) -> None:
    """Gate open but an empty board -> the floater stays silent."""
    check("float silent: no tasks -> None", float_session_tasks(_status_evt(monkeypatch, tmp_path, {}, prompt="hi")) is None)


def test_float_session_tasks_dedup_overlapping_buckets(monkeypatch, tmp_path) -> None:
    """A task can sit in more than one status bucket and must render exactly once.

    An expired lease on the current branch is both an in_progress row and a your_branch
    row; on an unresolvable detached HEAD the backlog and your_branch sets coincide
    outright. Revert the dedup and each of these renders twice.
    """
    shared = {"id": "aaa0001dead", "status": "open", "title": "wire the thing"}
    leased = {"id": "bbb0002dead", "status": "in_progress", "title": "sweep the dust", "assignee": "ben", "stale": True}
    report = {
        "in_progress": [{"assignee": "ben", "tasks": [leased]}],
        "your_branch": [dict(shared), dict(leased)],
        "backlog": [dict(shared, ready=True)],
    }
    result = float_session_tasks(_status_evt(monkeypatch, tmp_path, report))
    check("float dedup: fires (warn)", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        rows = [ln for ln in result.message.splitlines() if ln.startswith(("aaa0001", "bbb0002"))]
        check("float dedup: the shared row renders once", sum(r.startswith("aaa0001") for r in rows) == 1, repr(rows))
        check("float dedup: the leased row renders once", sum(r.startswith("bbb0002") for r in rows) == 1, repr(rows))
        check("float dedup: the surviving leased row kept its steal hint", "--steal" in result.message, result.message)
        check("float dedup: 2 unique tasks fit under cap -> no '+K more' tail", "more — run `cc-notes status`" not in result.message, result.message)


def test_missing_binary_nudge_gates_on_the_binary(monkeypatch, tmp_path) -> None:
    from captain_hook.conditions import matches_conditions

    spec = _spec_for(nudge_cc_notes_missing)
    evt = mock_event("UserPromptSubmit", prompt="start work", session_dir=tmp_path)
    check("missing nudge: fires at most once", spec.max_fires == 1, repr(spec.max_fires))

    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: None)
    check("missing nudge: opens when the binary is absent", matches_conditions(spec, evt))

    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    check("missing nudge: stays closed when the binary is present", not matches_conditions(spec, evt))


def test_cc_notes_installed_off_path_resolves_and_runs_from_the_install_dir(monkeypatch, tmp_path) -> None:
    from captain_hook.conditions import matches_conditions

    binary = tmp_path / "cc-notes"
    binary.write_text("#!/bin/sh\n")
    binary.chmod(0o755)
    monkeypatch.setattr(common, "CC_NOTES_INSTALL_DIRS", (tmp_path,))
    monkeypatch.setattr(os, "environ", os.environ | {"PATH": str(tmp_path / "empty")})
    evt = mock_event("UserPromptSubmit", prompt="start work", session_dir=tmp_path)

    check("off PATH: the missing nudge stays closed", not matches_conditions(_spec_for(nudge_cc_notes_missing), evt))
    check("off PATH: the gated handlers open", matches_conditions(_spec_for(float_session_answers), evt))

    seen: list[dict | None] = []
    monkeypatch.setattr(evt.ctx, "call_cli", lambda args, **kw: seen.append(kw.get("env")) or "")
    run_cc_notes(evt, "status")
    check("off PATH: the call searches the install dir", str(tmp_path) in (seen[0] or {}).get("PATH", "").split(os.pathsep), repr(seen))

    monkeypatch.setattr(common, "CC_NOTES_INSTALL_DIRS", (tmp_path / "elsewhere",))
    check("nowhere: the missing nudge opens", matches_conditions(_spec_for(nudge_cc_notes_missing), evt))


def test_deferred_notices_float_on_the_next_event(monkeypatch, tmp_path) -> None:
    """A background hook's advisory floats on the next event, exactly once, and the event that staged it floats nothing."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps([note_entry("deadbeef000", drift=None, title="Schema", reasons=["dir"])])
    mapping = {("relevant", "internal/store/store.go", "--limit", "0", "--json"): payload}

    staging = mock_event("PostToolUse", tool="Read", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(staging.ctx, "call_cli", stub_cli(mapping))
    check("deferred: the staging event floats nothing", float_deferred_notices(staging) is None)
    float_note_context(staging)
    check("deferred: the background hook returns nothing", float_note_context(staging) is None)

    nxt = mock_event("PostToolUse", tool="Bash", command="git status", session_dir=tmp_path)
    result = float_deferred_notices(nxt)
    check("deferred: the next event floats it", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("deferred: carries the staged advisory", "deadbee Schema" in result.message, result.message)
    after = mock_event("PostToolUse", tool="Bash", command="git log", session_dir=tmp_path)
    check("deferred: a floated advisory never repeats", float_deferred_notices(after) is None)


def test_deferred_notices_keep_every_staged_advisory(monkeypatch, tmp_path) -> None:
    """Advisories staged about different files before one drain all float, and so does a second advisory about the same file."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")

    def read(path: str, entries: list[dict]) -> None:
        evt = mock_event("PostToolUse", tool="Read", file=path, session_dir=tmp_path)
        monkeypatch.setattr(evt.ctx, "call_cli", stub_cli({("relevant", path, "--limit", "0", "--json"): json.dumps(entries)}))
        float_note_context(evt)

    alpha = note_entry("aaa0001aaaa", drift=None, title="Alpha")
    read("a.go", [alpha])
    # The second read of a.go recalls Alpha again plus a newly anchored Gamma: Alpha dedups away
    # and Gamma is what the advisory carries, so keying the queue by file would drop Alpha's.
    read("a.go", [alpha, note_entry("ccc0003cccc", drift=None, title="Gamma")])
    read("b.go", [note_entry("bbb0002bbbb", drift=None, title="Beta")])
    read("b.go", [note_entry("bbb0002bbbb", drift=None, title="Beta")])

    message = (float_deferred_notices(mock_event("PostToolUse", tool="Bash", command="git status", session_dir=tmp_path)) or SimpleNamespace(message="")).message or ""
    check("deferred: every staged advisory floats", all(t in message for t in ("Alpha", "Beta", "Gamma")), message)
    check("deferred: a re-recalled record stages nothing the second time", message.count("Alpha") == 1 and message.count("Beta") == 1, message)


def test_surface_hooks_run_nothing_on_the_synchronous_path(monkeypatch, tmp_path) -> None:
    """The drain reads session state only: no cc-notes CLI call and no model call, staged or empty."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    staging = mock_event("PostToolUse", tool="Read", file="m.go", session_dir=tmp_path)
    monkeypatch.setattr(staging.ctx, "call_cli", stub_cli({("relevant", "m.go", "--limit", "0", "--json"): json.dumps([note_entry("ccc0003cccc", drift=None, title="Gamma")])}))
    float_note_context(staging)

    for label in ("staged", "empty"):
        evt = mock_event("PostToolUse", tool="Bash", command="git status", session_dir=tmp_path)
        cli_calls: list[object] = []
        monkeypatch.setattr(evt.ctx, "call_cli", lambda *a, **k: cli_calls.append(a))
        monkeypatch.setattr(evt.ctx, "decide", _llm_boom)
        float_deferred_notices(evt)
        check(f"deferred: the {label} drain runs no cc-notes CLI", cli_calls == [], repr(cli_calls))


def test_float_note_context_dedup(monkeypatch, tmp_path) -> None:
    """First read floats the note; a second read of the same note is deduped to silence."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps([note_entry("deadbeef000", drift=None, title="Schema", reasons=["dir"])])
    mapping = {("relevant", "internal/store/store.go", "--limit", "0", "--json"): payload}

    evt = mock_event("PostToolUse", tool="Read", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))
    first = floated(float_note_context, evt)
    check("note floater: first read warns", first is not None and first.action is Action.warn, repr(first))
    if first and first.message:
        check("note floater: surfaces the note", "deadbee Schema" in first.message, first.message)

    evt2 = mock_event("PostToolUse", tool="Read", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    check("note floater: second read deduped -> None", floated(float_note_context, evt2) is None)


def test_surface_hooks_query_repo_relative_paths(monkeypatch, tmp_path) -> None:
    """Claude Code sends absolute paths; anchors are repo-relative, so both surface hooks relativize before `relevant`."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    root = _repo(tmp_path / "repo")
    (root / "internal" / "store").mkdir(parents=True)
    absolute = str(root / "internal" / "store" / "store.go")
    payload = json.dumps([note_entry("stale000bbb", drift="STALE", title="Stale fact", reasons=["path"])])

    read = mock_event("PostToolUse", tool="Read", file=absolute, session_dir=tmp_path / "s1")
    monkeypatch.setattr(read.ctx, "project_root", root)
    cli, calls = recording_cli({("relevant", "internal/store/store.go", "--limit", "0", "--json"): payload})
    monkeypatch.setattr(read.ctx, "call_cli", cli)
    result = floated(float_note_context, read)
    check("repo-relative: read queries the relative path", calls == [("cc-notes", "relevant", "internal/store/store.go", "--limit", "0", "--json")], repr(calls))
    check("repo-relative: read floats the anchored note", result is not None and result.action is Action.warn, repr(result))

    edit = mock_event("PostToolUse", tool="Edit", file=absolute, session_dir=tmp_path / "s2")
    monkeypatch.setattr(edit.ctx, "project_root", root)
    cli, calls = recording_cli({("relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json"): payload})
    monkeypatch.setattr(edit.ctx, "call_cli", cli)
    monkeypatch.setattr(edit.ctx, "git", lambda *a: None)
    result = floated(check_note_staleness, edit)
    check("repo-relative: edit queries the relative path", calls == [("cc-notes", "relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json")], repr(calls))
    check("repo-relative: edit warns on the drifted note", result is not None and result.action is Action.warn, repr(result))

    link = tmp_path / "linked-worktree"
    link.symlink_to(root)
    linked = mock_event("PostToolUse", tool="Read", file=str(link / "internal" / "store" / "store.go"), session_dir=tmp_path / "s3")
    monkeypatch.setattr(linked.ctx, "project_root", root)
    cli, calls = recording_cli()
    monkeypatch.setattr(linked.ctx, "call_cli", cli)
    floated(float_note_context, linked)
    check("repo-relative: a symlinked worktree path resolves in-repo", calls == [("cc-notes", "relevant", "internal/store/store.go", "--limit", "0", "--json")], repr(calls))


def _read_path(monkeypatch, tmp_path, *, project: Path, file: str) -> list[tuple[str, ...]]:
    """The `relevant` argv a Read of ``file`` spawns with the Claude project dir at ``project``."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    evt = mock_event("PostToolUse", tool="Read", file=file, session_dir=tmp_path / "state")
    monkeypatch.setattr(evt.ctx, "project_root", project)
    cli, calls = recording_cli()
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    floated(float_note_context, evt)
    return [c[2] for c in calls if c[:2] == ("cc-notes", "relevant")]


def test_repo_path_is_relative_to_the_git_root_not_the_project_dir(monkeypatch, tmp_path) -> None:
    """A Claude project opened in a subdirectory still sends the git-root-relative path."""
    root = _repo(tmp_path / "repo")
    (root / "api").mkdir()
    sent = _read_path(monkeypatch, tmp_path, project=root / "api", file=str(root / "api" / "entry.go"))
    check("project subdir: the git-root-relative path", sent == ["api/entry.go"], repr(sent))


def test_repo_path_canonicalizes_case_on_a_case_insensitive_filesystem(monkeypatch, tmp_path) -> None:
    """A path spelled in another case still resolves inside the repo, sent in the entries' own casing."""
    root = _repo(tmp_path / "RepoCase")
    (root / "Pkg").mkdir()
    (root / "Pkg" / "Target.go").write_text("x\n")
    folded = str(root / "Pkg" / "Target.go").lower()
    if not os.path.exists(folded):
        check("case: skipped on a case-sensitive filesystem", True)
        return
    sent = _read_path(monkeypatch, tmp_path, project=root, file=folded)
    check("case: in-repo under another spelling, sent in canonical case", sent == ["Pkg/Target.go"], repr(sent))


def test_repo_path_keeps_a_dangling_symlinks_own_path(monkeypatch, tmp_path) -> None:
    """A tracked `broken.go -> missing.go` is sent as `broken.go`, the path git records, exactly as the Go CLI spells it."""
    root = _repo(tmp_path / "repo")
    (root / "broken.go").symlink_to("missing.go")
    sent = _read_path(monkeypatch, tmp_path, project=root, file=str(root / "broken.go"))
    check("dangling symlink: the link's own path", sent == ["broken.go"], repr(sent))


def test_surface_hooks_skip_files_outside_the_repo(monkeypatch, tmp_path) -> None:
    """A file outside the repository has no anchors to match, so neither surface hook spawns `relevant`."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    root = _repo(tmp_path / "repo")
    (tmp_path / "elsewhere").mkdir()
    for handler, tool in ((float_note_context, "Read"), (check_note_staleness, "Edit")):
        evt = mock_event("PostToolUse", tool=tool, file=str(tmp_path / "elsewhere" / "out.log"), session_dir=tmp_path / tool)
        monkeypatch.setattr(evt.ctx, "project_root", root)
        cli, calls = recording_cli()
        monkeypatch.setattr(evt.ctx, "call_cli", cli)
        check(f"outside repo: {handler.__name__} stays silent", handler(evt) is None)
        check(f"outside repo: {handler.__name__} spawns nothing", calls == [], repr(calls))


def test_check_note_staleness_drift_only(monkeypatch, tmp_path) -> None:
    """Only drifted notes prompt reconciliation; fresh ones are ignored; dedup holds."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps(
        [
            note_entry("fresh000aaa", drift=None, title="Fresh", reasons=["path"]),
            note_entry("stale000bbb", drift="STALE", title="Stale fact", reasons=["path"]),
        ]
    )
    mapping = {("relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json"): payload}

    evt = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))
    result = floated(check_note_staleness, evt)
    check("staleness: warns on drifted", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("staleness: names the file", "internal/store/store.go" in result.message)
        check("staleness: lists only drifted note", "stale00" in result.message and "fresh00" not in result.message, result.message)
        check("staleness: names the one reconcile verb", "`cc-notes <kind> verify <id>`" in result.message, result.message)

    evt2 = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    check("staleness: re-edit deduped -> None", floated(check_note_staleness, evt2) is None)


def test_check_note_staleness_speaks_once_per_agent(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")

    def edit(path: str, note_id: str, agent: str | None):
        evt = mock_tool_event(tool="Edit", event=Event.PostToolUse, file=path, agent_id=agent, session_dir=tmp_path)
        payload = json.dumps([note_entry(note_id, drift="STALE", title=f"Fact {note_id}", reasons=["path"])])
        monkeypatch.setattr(evt.ctx, "call_cli", stub_cli({("relevant", path, "--attached", "--worktree", "--limit", "0", "--json"): payload}))
        return floated(check_note_staleness, evt)

    check("stale once: the first drifted edit warns", edit("a.go", "stale000aaa", None) is not None)
    check("stale once: the same agent's next drifted edit is silent", edit("b.go", "stale000bbb", None) is None)
    check("stale once: another agent still gets its own notice", edit("c.go", "stale000ccc", "lane-1") is not None)


def test_check_note_staleness_all_fresh_silent(monkeypatch, tmp_path) -> None:
    """An edit near only-fresh notes prompts nothing."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps([note_entry("fresh000aaa", drift=None)])
    mapping = {("relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json"): payload}
    evt = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))
    check("staleness: all fresh -> None", floated(check_note_staleness, evt) is None)


def test_check_note_staleness_drifted_doc(monkeypatch, tmp_path) -> None:
    """A drifted kind=="doc" entry on the edited path warns, names doc commands, never leaks the body.

    Mirrors test_check_note_staleness_drift_only for a doc: drift lives under
    ``doc.drift`` (no ``note`` key), so the kind-dispatched filter/persist must
    keep it, render it through the doc-line path (pointer only), and surface the
    doc reconciliation commands.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps(
        [doc_entry("drifteddoc01", when="before touching the parser", drift="DRIFTED", title="Parser handoff", reasons=["path"])]
    )
    mapping = {("relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json"): payload}

    evt = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))
    result = floated(check_note_staleness, evt)
    check("staleness doc: warns on drifted doc", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("staleness doc: renders doc pointer", "Parser handoff" in result.message and "cc-notes doc show drifted" in result.message, result.message)
        check("staleness doc: lowercased verdict", "[drifted]" in result.message, result.message)
        check(
            "staleness doc: renders the doc pointer line verbatim, nothing more",
            result.message.count("drifted Parser handoff — when: before touching the parser [drifted] (path) — cc-notes doc show drifted") == 1,
            result.message,
        )
        check("staleness doc: names the one reconcile verb", "`cc-notes <kind> verify <id>`" in result.message, result.message)

    evt2 = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    check("staleness doc: re-edit deduped -> None", floated(check_note_staleness, evt2) is None)


def test_check_note_staleness_multi_filters_but_judges_all(monkeypatch, tmp_path) -> None:
    """With 2+ drifted records the filter drops the plainly unrelated one, yet marks ALL drifted judged once/session.

    check_note_staleness marks every drifted record judged before the filter decides, so it
    needs its own multi-candidate litmus. The re-edit fires a failing decision stub, which keeps
    every record: if the dropped drf0002bbb were not marked judged on the first pass, it would
    resurface here, so the silent second call is the behavioral proof that ALL drifted ids were marked.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps(
        [
            note_entry("drf0001aaa", drift="STALE", title="Keep"),
            note_entry("drf0002bbb", drift="DRIFTED", title="Drop"),
            note_entry("drf0003ccc", drift="EXPIRED", title="Keep2"),
        ]
    )
    mapping = {("relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json"): payload}
    evt = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"drf0001aaa": binary(0.1), "drf0002bbb": binary(0.95), "drf0003ccc": binary(0.2)}, asked))
    result = floated(check_note_staleness, evt)
    check("staleness multi: the edit path asks one decision about every record", len(asked) == 1 and list(asked[0][1]) == ["drf0001aaa", "drf0002bbb", "drf0003ccc"], repr(asked))
    check("staleness multi: the state names the repo-relative file", asked and asked[0][0] == "The agent just edited the file internal/store/store.go.", repr(asked))
    check("staleness multi: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("staleness multi: surfaces picked", "drf0001" in result.message and "drf0003" in result.message, result.message)
        check("staleness multi: drops unpicked", "drf0002" not in result.message, result.message)
    evt2 = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    monkeypatch.setattr(evt2.ctx, "decide", stub_decide(None))
    check("staleness multi: re-edit fully deduped to silence (dropped drf0002 was marked)", floated(check_note_staleness, evt2) is None)


def test_float_and_staleness_scopes_are_isolated(monkeypatch, tmp_path) -> None:
    """A read-time float of id X must NOT suppress the edit-time staleness warning for that same X.

    The two handlers dedup under distinct scopes ("floated" vs "stale") on the SAME session
    store. If they shared a scope, floating X on read would mark it judged everywhere and the
    later edit-time drift warning for X would be wrongly swallowed. Both events share one
    session_dir so the scopes coexist; only the scope split keeps them independent.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    note_id = "sharedid0001"
    read_payload = json.dumps([note_entry(note_id, drift=None, title="Shared fact", reasons=["dir"])])
    edit_payload = json.dumps([note_entry(note_id, drift="STALE", title="Shared fact", reasons=["path"])])

    read_evt = mock_event("PostToolUse", tool="Read", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(read_evt.ctx, "call_cli", stub_cli({("relevant", "internal/store/store.go", "--limit", "0", "--json"): read_payload}))
    read_result = floated(float_note_context, read_evt)
    check("scope isolation: read floats the shared note", read_result is not None and note_id[:7] in (read_result.message or ""), repr(read_result))

    edit_evt = mock_event("PostToolUse", tool="Edit", file="internal/store/store.go", session_dir=tmp_path)
    monkeypatch.setattr(
        edit_evt.ctx, "call_cli", stub_cli({("relevant", "internal/store/store.go", "--attached", "--worktree", "--limit", "0", "--json"): edit_payload})
    )
    edit_result = floated(check_note_staleness, edit_evt)
    check(
        "scope isolation: a read-time float does NOT suppress the edit-time staleness warning for the same id",
        edit_result is not None and note_id[:7] in (edit_result.message or ""),
        repr(edit_result),
    )


def test_run_cc_notes_passes_throw_false(monkeypatch, tmp_path) -> None:
    """run_cc_notes invokes call_cli with throw=False, delegating fail-closed to capt-hook.

    The swallowing of every subprocess failure mode (missing binary, non-zero
    exit, timeout) now lives in ``call_cli(throw=False)``; the pack's job is only
    to pass that flag and return whatever comes back. The stub returns None on the
    throw=False contract, mirroring the real backend.
    """
    evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)

    seen: dict[str, object] = {}

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        seen["throw"] = throw
        return None

    monkeypatch.setattr(evt.ctx, "call_cli", _call)
    result = run_cc_notes(evt, "relevant", "x.go", "--json")
    check("run_cc_notes: passes throw=False", seen.get("throw") is False, repr(seen.get("throw")))
    check("run_cc_notes: returns call_cli result (None)", result is None, repr(result))


def test_handlers_silent_on_malformed_array(monkeypatch, tmp_path) -> None:
    """A JSON array of ill-shaped entries never crashes a handler — it stays silent."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    junk = '["x", 1, null, {"note": "oops"}, {"note": {"id": ""}}, {"score": 1}]'

    read_map = {("relevant", "x.go", "--limit", "0", "--json"): junk}
    edit_map = {("relevant", "x.go", "--attached", "--worktree", "--limit", "0", "--json"): junk}

    def silent_or_fail(label: str, handler, evt) -> None:
        """Record a clean FAIL (not an aborting traceback) if a handler raises on junk."""
        try:
            check(f"malformed array: {label} -> None", handler(evt) is None)
        except BaseException as raised:  # noqa: BLE001 — the defect is exactly an escaped crash
            check(f"malformed array: {label} -> None", False, f"crashed: {type(raised).__name__}: {raised}")

    read_evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    monkeypatch.setattr(read_evt.ctx, "call_cli", stub_cli(read_map))
    silent_or_fail("float_note_context", float_note_context, read_evt)

    edit_evt = mock_event("PostToolUse", tool="Edit", file="x.go", session_dir=tmp_path)
    monkeypatch.setattr(edit_evt.ctx, "call_cli", stub_cli(edit_map))
    silent_or_fail("check_note_staleness", check_note_staleness, edit_evt)

    # A malformed status payload must not crash the session-start floater either: a
    # top-level array instead of an object, non-dict bucket rows, an in_progress group
    # that is not a group. The surviving {} renders a degenerate (blank-field) line but
    # the handler must return without raising.
    for label, payload in (
        ("array instead of object", '["junk", 5]'),
        ("non-dict rows", '{"backlog": ["junk", 5, null, {}], "your_branch": 7, "in_progress": ["nope", {"tasks": 3}]}'),
    ):
        prompt_evt = mock_event("UserPromptSubmit", prompt="hi", session_dir=tmp_path)
        monkeypatch.setattr(prompt_evt.ctx, "call_cli", stub_cli({("status", "--json", "--tasks"): payload}))
        try:
            float_session_tasks(prompt_evt)
            check(f"malformed status ({label}): float_session_tasks does not crash", True)
        except BaseException as raised:  # noqa: BLE001
            check(f"malformed status ({label}): float_session_tasks does not crash", False, f"{type(raised).__name__}: {raised}")


def test_record_router_routes_each_kind(monkeypatch, tmp_path) -> None:
    """Each routed kind warns with its one cc-notes verb and never echoes the verdict's title, area, or reasoning."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    verbs = {
        "doc": "cc-notes doc add",
        "log": "cc-notes log add",
        "note": "cc-notes note add",
        "task": "cc-notes task add",
        "papercut": "cc-notes papercut",
        "runbook": "cc-notes runbook add",
        "investigation": "cc-notes investigation open",
        "plan": "cc-notes plan add",
    }
    for kind, verb in verbs.items():
        evt = mock_event("PostToolUse", tool="Write", file="HANDOFF.md", content=HANDOFF_BODY, session_dir=tmp_path)
        asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(evt.ctx, "decide", stub_decide({"durable": binary(0.9), "kind": label(kind)}, asked, provider="openai"))
        result = nudge_record_durable(evt)
        check(f"router {kind}: the state leads with the path", asked and asked[0][0].startswith("Path: HANDOFF.md\n\n"), repr(asked))
        check(f"router {kind}: warns", result is not None and result.action is Action.warn, repr(result))
        if result and result.message:
            m = result.message
            check(f"router {kind}: names `{verb}`", f"`{verb}`" in m, m)
            check(f"router {kind}: states the rule only", all(leak not in m for leak in ("Auth cutover", "internal/api", "in-flight handoff", "--when")), m)


def test_record_router_silent_when_not_recorded(monkeypatch, tmp_path) -> None:
    """A static-gate false positive stays silent: durable below 0.5, a refusal, or a failed call records nothing."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    for name, answers in (
        ("durable below the floor", {"durable": binary(0.49), "kind": label("doc")}),
        ("a refused kind", {"durable": binary(0.9), "kind": Refused()}),
        ("a failed call", None),
    ):
        evt = mock_event("PostToolUse", tool="Write", file="STATUS.md", content=HANDOFF_BODY, session_dir=tmp_path / name)
        monkeypatch.setattr(evt.ctx, "decide", stub_decide(answers, provider="openai"))
        check(f"router: silent on {name}", nudge_record_durable(evt) is None)


def test_record_router_routes_decision_memo(monkeypatch, tmp_path) -> None:
    """Golden regression: a gate-decision memo fires DurableInternalWrite and routes as a doc.

    The historic miss — an agent wrote experiments/e0-gate-memo.md and no nudge fired,
    because the path vocabulary carried no memo/decision names. The distilled body trips
    INTERNAL_BODY_RE on "Status"/"Decision", so the WEAK *memo*.md name now qualifies.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    evt = mock_event("PostToolUse", tool="Write", file="experiments/e0-gate-memo.md", content=GATE_MEMO_BODY, session_dir=tmp_path)
    check("decision memo: DurableInternalWrite fires", DurableInternalWrite().check(evt), repr(evt.file))
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"durable": binary(0.5), "kind": label("doc")}, provider="openai"))
    result = nudge_record_durable(evt)
    check("decision memo: warns", result is not None and result.action is Action.warn, repr(result))
    message = result.message if result and result.message else ""
    check("decision memo: has message", bool(message), repr(result))
    check("decision memo: names cc-notes doc add", "cc-notes doc add" in message, message)
    check("decision memo: states the rule only", all(leak not in message for leak in ("E0 gate decision", "experiments", "binding gate decision")), message)


def test_durable_internal_write_investigation_globs() -> None:
    """The investigation/postmortem/rca/incident WEAK globs fire only with an investigation body signal."""
    fire = mock_tool_event(tool="Write", event=Event.PostToolUse, file="incident-2026.md", content="Root cause: unbuffered chan\n")
    check("investigation glob + body fires", DurableInternalWrite().check(fire), repr(fire.file))
    stem = mock_tool_event(tool="Write", event=Event.PostToolUse, file="deadlock-rca.md", content="we suspected the pool rewrite; later exonerated it\n")
    check("rca glob + stem body fires (suspected/exonerated)", DurableInternalWrite().check(stem), repr(stem.file))
    post = mock_tool_event(tool="Write", event=Event.PostToolUse, file="deadlock-postmortem.md", content="bisect narrowed it; falsified the pool theory\n")
    check("postmortem glob + stem body fires (bisect/falsified)", DurableInternalWrite().check(post), repr(post.file))
    quiet = mock_tool_event(tool="Write", event=Event.PostToolUse, file="incident-2026.md", content="just a plain sentence about lunch\n")
    check("investigation glob, no body signal stays silent", not DurableInternalWrite().check(quiet), repr(quiet.file))


def test_durable_internal_write_scoped_to_session_worktree(tmp_path) -> None:
    """Only a write inside the session repo's working tree is a loose file to record and delete.

    The misfire: a Write to Claude Code's auto-memory under ~/.claude/projects/*/memory/, from a
    session rooted in a repo, fired the doc route and told the agent to delete its own memory. The
    same body written inside the session repo still fires; a memory/ path, a plans/ memo, a
    STRONG-named file outside any repo, and one in another repo stay silent.
    """
    import shutil
    import tempfile

    subprocess.run(["git", "init", "-q", str(tmp_path)], check=True)
    (tmp_path / "memory").mkdir()
    loose = Path(tempfile.mkdtemp())
    other = Path(tempfile.mkdtemp())
    subprocess.run(["git", "init", "-q", str(other)], check=True)
    memory_body = "---\nname: when the owner says it exists, find it\ndescription: search before denying\nmetadata:\n  type: feedback\n---\nbody\n"
    old = os.environ.get("CLAUDE_PROJECT_DIR")
    os.environ["CLAUDE_PROJECT_DIR"] = str(tmp_path)
    try:
        def fires(file: Path | str, content: str) -> bool:
            return DurableInternalWrite().check(mock_tool_event(tool="Write", event=Event.PostToolUse, file=str(file), content=content))

        check("session tree: in-repo HANDOFF.md fires", fires(tmp_path / "HANDOFF.md", HANDOFF_BODY))
        check("session tree: in-repo memory/ slug fires", fires(tmp_path / "memory" / "x.md", memory_body))
        check(
            "session tree: Claude Code auto-memory outside the repo is silent",
            not fires(
                "/Users/example/.claude/projects/-Users-example-Code-app/memory/when-the-owner-says-it-exists-find-it.md",
                memory_body,
            ),
        )
        check("session tree: ~/.claude/plans memo is silent", not fires(Path.home() / ".claude" / "plans" / "gateway-plan-memo.md", GATE_MEMO_BODY))
        check("session tree: STRONG name outside any repo is silent", not fires(loose / "HANDOFF.md", HANDOFF_BODY))
        check("session tree: STRONG name in another repo is silent", not fires(other / "HANDOFF.md", HANDOFF_BODY))
    finally:
        if old is None:
            os.environ.pop("CLAUDE_PROJECT_DIR", None)
        else:
            os.environ["CLAUDE_PROJECT_DIR"] = old
        shutil.rmtree(loose, ignore_errors=True)
        shutil.rmtree(other, ignore_errors=True)


def test_record_investigation_activity_flags(tmp_path) -> None:
    """The recorder arms the id an `open` mints, keeps root-cause unresolved, and leaves reads state-neutral."""
    ev = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__investigation_open", event=Event.PostToolUse,
        tool_input={"title": "x", "premise": "y"}, output='{"id":"abc123def","title":"x"}', session_dir=tmp_path,
    )
    record_investigation_activity(ev)
    act = ev.ctx.s.load(InvestigationActivity)
    check("recorder: open arms the minted id", act.unresolved == ["abc123def"], repr(act))
    ev2 = mock_event("PostToolUse", tool="Bash", command="cc-notes investigation root-cause abc123 'the true cause'", session_dir=tmp_path)
    record_investigation_activity(ev2)
    act2 = ev2.ctx.s.load(InvestigationActivity)
    check("recorder: root-cause is nonterminal, id stays unresolved", act2.unresolved == ["abc123def"], repr(act2))
    ev_read = mock_event("PostToolUse", tool="Bash", command="cc-notes investigation list", session_dir=tmp_path)
    record_investigation_activity(ev_read)
    act3 = ev_read.ctx.s.load(InvestigationActivity)
    check("recorder: a read verb is state-neutral", act3.unresolved == ["abc123def"], repr(act3))
    ev4 = mock_event("PostToolUse", tool="Read", file="m.py", session_dir=tmp_path)
    check("recorder: a non-investigation call is not recorded", record_investigation_activity(ev4) is None)


def test_record_investigation_per_id_lifecycle(tmp_path) -> None:
    """refB#3: open->root-cause->reopen leaves the id unresolved; A/B arcs track independently."""
    def open_inv(sd, oid) -> None:
        record_investigation_activity(mock_tool_event(
            tool="mcp__plugin_cc-notes_cc-notes__investigation_open", event=Event.PostToolUse,
            tool_input={"title": "t", "premise": "p"}, output='{"id":"%s"}' % oid, session_dir=sd,
        ))

    def verb(sd, cmd) -> None:
        record_investigation_activity(mock_event("PostToolUse", tool="Bash", command=cmd, session_dir=sd))

    a = tmp_path / "a"; a.mkdir()
    open_inv(a, "aaa111aaa")
    verb(a, "cc-notes investigation root-cause aaa111 'the cause'")
    verb(a, "cc-notes investigation reopen aaa111 'needs more'")
    act = mock_event("Stop", session_dir=a).ctx.s.load(InvestigationActivity)
    check("per-id: open->root-cause->reopen stays unresolved", act.unresolved == ["aaa111aaa"], repr(act))

    b = tmp_path / "b"; b.mkdir()
    open_inv(b, "aaa111aaa")
    open_inv(b, "bbb222bbb")
    verb(b, "cc-notes investigation confirm aaa111 'proof it holds'")
    act_b = mock_event("Stop", session_dir=b).ctx.s.load(InvestigationActivity)
    check("per-id: confirm A removes only A", act_b.unresolved == ["bbb222bbb"], repr(act_b))


def test_float_note_context_floats_doc(monkeypatch, tmp_path) -> None:
    """A kind=="doc" entry from `relevant` floats its when/verdict pointer and persists by doc id."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps(
        [doc_entry("d0cd0c00111", when="before touching the auth flow", drift="DRIFTED", title="Auth handoff", reasons=["dir"])]
    )
    mapping = {("relevant", "internal/api/auth.go", "--limit", "0", "--json"): payload}
    evt = mock_event("PostToolUse", tool="Read", file="internal/api/auth.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))

    result = floated(float_note_context, evt)
    check("doc float: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("doc float: renders when trigger", "before touching the auth flow" in result.message, result.message)
        check("doc float: renders lowercased verdict", "[drifted]" in result.message, result.message)
        check("doc float: renders doc show hint", "cc-notes doc show d0cd0c0" in result.message, result.message)
        check(
            "doc float: renders the doc pointer line verbatim, nothing more",
            result.message.count("d0cd0c0 Auth handoff — when: before touching the auth flow [drifted] (dir) — cc-notes doc show d0cd0c0") == 1,
            result.message,
        )

    evt2 = mock_event("PostToolUse", tool="Read", file="internal/api/auth.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    check("doc float: re-read deduped by doc id -> None", floated(float_note_context, evt2) is None)


def test_float_note_context_floats_log(monkeypatch, tmp_path) -> None:
    """A kind=="log" entry from `relevant` floats its `log show` pointer and persists by log id.

    A log is surfaced on read exactly like a doc, but it is an append-only journal:
    it renders only its title and a ``log show`` hint, never the entry chronology,
    and never a drift verdict (a log can't drift).
    """
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    payload = json.dumps([log_entry("105f00ba9c1", title="Auth rollout", reasons=["dir"])])
    mapping = {("relevant", "internal/api/auth.go", "--limit", "0", "--json"): payload}
    evt = mock_event("PostToolUse", tool="Read", file="internal/api/auth.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))

    result = floated(float_note_context, evt)
    check("log float: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("log float: renders title", "Auth rollout" in result.message, result.message)
        check("log float: renders log show hint", "cc-notes log show 105f00b" in result.message, result.message)
        check("log float: no drift verdict", "[" not in result.message.split("Auth rollout", 1)[1], result.message)
        check(
            "log float: renders the log pointer line verbatim, nothing more",
            result.message.count("105f00b Auth rollout (dir) — cc-notes log show 105f00b") == 1,
            result.message,
        )

    evt2 = mock_event("PostToolUse", tool="Read", file="internal/api/auth.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    check("log float: re-read deduped by log id -> None", floated(float_note_context, evt2) is None)


def test_surface_filter_single_skips_the_classifier(monkeypatch, tmp_path) -> None:
    """A lone candidate surfaces directly, with no decision paid for (a boom stub proves it)."""
    evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "decide", _llm_boom)
    kept = surface_filter(evt, [note_entry("only0001aaa", title="Sole")], path="x.go", touched="read")
    check("surface filter: single candidate bypasses the classifier", [entry_payload(e)["id"] for e in kept] == ["only0001aaa"], repr(kept))


def test_surface_filter_drops_only_the_plainly_unrelated(monkeypatch, tmp_path) -> None:
    """With 2+ candidates a record drops only at p >= 0.7 that it is plainly unrelated, preserving order."""
    evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    fresh = [note_entry("aaa0001xxx"), note_entry("bbb0002xxx"), note_entry("ccc0003xxx")]
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"aaa0001xxx": binary(0.69), "bbb0002xxx": binary(0.7), "ccc0003xxx": binary(0.1)}))
    kept = surface_filter(evt, fresh, path="x.go", touched="read")
    check("surface filter: drops at the floor, keeps below it", [entry_payload(e)["id"] for e in kept] == ["aaa0001xxx", "ccc0003xxx"], repr(kept))


def test_surface_filter_asks_records_sharing_a_short_id_apart(monkeypatch, tmp_path) -> None:
    """Two records sharing a seven-character prefix each get their own question and verdict."""
    evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    fresh = [note_entry("abc1234aaaa"), note_entry("abc1234bbbb")]
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"abc1234aaaa": binary(0.1), "abc1234bbbb": binary(0.9)}))
    kept = surface_filter(evt, fresh, path="x.go", touched="read")
    check("surface filter: a shared prefix never merges two verdicts", [entry_payload(e)["id"] for e in kept] == ["abc1234aaaa"], repr(kept))


def test_surface_filter_keeps_on_a_refusal_or_a_failed_call(monkeypatch, tmp_path) -> None:
    """A refused question keeps its record, and a failed decision keeps every record."""
    evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    fresh = [note_entry("aaa0001xxx"), note_entry("bbb0002xxx")]
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"aaa0001xxx": Refused(), "bbb0002xxx": binary(0.9)}))
    kept = surface_filter(evt, fresh, path="x.go", touched="read")
    check("surface filter: a refusal keeps the record", [entry_payload(e)["id"] for e in kept] == ["aaa0001xxx"], repr(kept))
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(None))
    kept = surface_filter(evt, fresh, path="x.go", touched="read")
    check("surface filter: a timed-out decision keeps every record", [entry_payload(e)["id"] for e in kept] == ["aaa0001xxx", "bbb0002xxx"], repr(kept))


def test_float_note_context_surfaces_top_ranked_without_a_model(monkeypatch, tmp_path) -> None:
    """A Read with more fresh candidates than RELEVANT_LIMIT surfaces the top-ranked RELEVANT_LIMIT, in rank order, and never calls the model."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    ids = [f"r{i:02d}0000xxx" for i in range(RELEVANT_LIMIT + 3)]
    payload = json.dumps([note_entry(nid, title=f"Rank {i}") for i, nid in enumerate(ids)])
    mapping = {("relevant", "x.go", "--limit", "0", "--json"): payload}
    asked: list[tuple[object, dict]] = []
    evt = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(mapping))
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({}, asked))
    result = floated(float_note_context, evt)
    check("top-ranked float: no classifier call", asked == [], repr(asked))
    check("top-ranked float: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        shown = [nid[:7] for nid in ids if nid[:7] in result.message]
        check("top-ranked float: surfaces exactly the top RELEVANT_LIMIT in rank order", shown == [nid[:7] for nid in ids[:RELEVANT_LIMIT]], result.message)
        check(
            "top-ranked float: rank order kept",
            [result.message.index(nid[:7]) for nid in ids[:RELEVANT_LIMIT]] == sorted(result.message.index(nid[:7]) for nid in ids[:RELEVANT_LIMIT]),
            result.message,
        )
    evt2 = mock_event("PostToolUse", tool="Read", file="x.go", session_dir=tmp_path)
    monkeypatch.setattr(evt2.ctx, "call_cli", stub_cli(mapping))
    check("top-ranked float: re-read deduped to silence", floated(float_note_context, evt2) is None)


def commit_event(tmp_path, monkeypatch, *, command="git commit -m x"):
    evt = mock_event("PostToolUse", tool="Bash", command=command, session_dir=tmp_path)
    _session_repo(monkeypatch, tmp_path)
    monkeypatch.setattr(evt.ctx, "git", repo_git({("rev-parse", "HEAD"): "deadsha000", _CONFIG_KEY: None}))
    call, calls = recording_cli({("sync",): "ok"})
    monkeypatch.setattr(evt.ctx, "call_cli", call)
    evt._sync_calls = calls  # type: ignore[attr-defined]
    return evt


SAMPLE_PLAN = "# Plan\n\n## Approach\n1. Add the widget\n2. Wire it up\n\n## Tasks\n- build the gateway client\n"
REVISED_PLAN = SAMPLE_PLAN + "\n## Pitfalls\n- the widget is load-bearing\n"
# Same file, a different H1: the session was reused for unrelated work, not a revision round.
RETITLED_PLAN = "# Rewrite the gateway\n\n## Approach\n1. Start from the transport layer\n"
PLAN_ID = "a1b2c3d4e5f67890"
# The ids the capture stub mints in order, so several plans recorded in one session are
# distinguishable; PLAN_ID leads, and an add past the last is a loud IndexError.
PLAN_IDS = (PLAN_ID, "b2c3d4e5f6789012", "c3d4e5f678901234", "d4e5f67890123456", "e5f6789012345678", "f678901234567890")


def stub_plan_cli(plan_id: str = PLAN_ID):
    """A recording ``call_cli`` stub answering `cc-notes plan add|edit --json`.

    Records the ``cc-notes`` argvs only — ``mcp_active``'s git-common-dir probe rides the
    same ``call_cli`` and would otherwise land in the capture assertions. The capture argv
    carries the whole plan text, so it is matched on its leading ``plan add`` tokens rather
    than an exact tuple. Each add mints the next :data:`PLAN_IDS` entry (``plan_id`` leads),
    so a session that records several plans can tell them apart; an edit answers with the id
    it was handed, the shape the real CLI prints for an in-place revision. An empty
    ``plan_id`` returns None, the shape ``run_cc_notes`` produces when the subprocess fails.
    """
    calls: list[tuple[str, ...]] = []
    minted: list[str] = []

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        if args[0] != "cc-notes":
            return None
        calls.append(tuple(args))
        verb = tuple(args[1:3])
        if verb == ("plan", "add"):
            if not plan_id:
                return None
            minted.append(plan_id if not minted else PLAN_IDS[len(minted)])
            return json.dumps({"id": minted[-1], "title": "t", "status": "approved"})
        if verb == ("plan", "edit"):
            return json.dumps({"id": args[3], "title": "t", "status": "approved"}) if plan_id else None
        if not throw:
            return None
        raise FileNotFoundError(args[0])

    return _call, calls


def plan_adds(calls: list[tuple[str, ...]]) -> list[tuple[str, ...]]:
    return [c for c in calls if c[1:3] == ("plan", "add")]


def plan_edits(calls: list[tuple[str, ...]]) -> list[tuple[str, ...]]:
    return [c for c in calls if c[1:3] == ("plan", "edit")]


def plan_event(tmp_path, monkeypatch, *, plan_path=None, inline=None, cli=None):
    """An ExitPlanMode event with planFilePath/plan in tool_input, and the LLM + capture CLI stubbed."""
    evt = mock_event("PostToolUse", tool="ExitPlanMode", session_dir=tmp_path)
    ti: dict = {}
    if plan_path is not None:
        ti["planFilePath"] = str(plan_path)
    if inline is not None:
        ti["plan"] = inline
    evt._raw["tool_input"] = ti
    monkeypatch.setattr(evt.ctx, "call_cli", cli if cli is not None else stub_plan_cli()[0])
    return evt


def test_plan_without_text_is_silent(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = stub_plan_cli()
    check("plan without text: silent", nudge_plan_capture(plan_event(tmp_path, monkeypatch, cli=cli)) is None)
    check("plan without text: nothing captured", calls == [], repr(calls))


def test_plan_captures_body_verbatim(monkeypatch, tmp_path) -> None:
    """The approved plan is recorded verbatim as an approved cc-notes plan, titled from its H1."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plan_path = tmp_path / "plan.md"
    plan_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    cli, calls = stub_plan_cli()
    result = nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli))
    check("plan capture: one plan add call", len(calls) == 1, repr(calls))
    argv = calls[0] if calls else ()
    check("plan capture: cc-notes plan add --json --approved", argv[:5] == ("cc-notes", "plan", "add", "--json", "--approved"), repr(argv))
    check("plan capture: body carries the plan verbatim", f"--body={SAMPLE_PLAN.strip()}" in argv, repr(argv))
    check("plan capture: title is the H1, passed after --", argv[-2:] == ("--", "Plan"), repr(argv))
    check("plan capture: warn names the recorded plan", result is not None and "Plan recorded as a cc-notes plan" in (result.message or ""), repr(result))


def test_plan_capture_failure_is_silent(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plan_path = tmp_path / "plan.md"
    plan_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    cli, _ = stub_plan_cli(plan_id="")
    check("plan capture fail: silent", nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli)) is None)


def test_plan_title_prefers_h1(tmp_path) -> None:
    """The captured title is the plan's first H1; without one it falls back to the plan file's stem."""
    heading = mock_event("PostToolUse", tool="ExitPlanMode")
    heading._raw["tool_input"] = {"planFilePath": "/p/ccn-purring-treehouse.md"}
    check("plan title: first H1 wins", plan_title(heading, SAMPLE_PLAN) == "Plan")
    check("plan title: falls back to the file stem", plan_title(heading, "no heading here\n") == "ccn-purring-treehouse")
    check("plan title: an `#hashtag` is not a heading", plan_title(heading, "#hashtag not a heading\n") == "ccn-purring-treehouse")
    inline = mock_event("PostToolUse", tool="ExitPlanMode")
    inline._raw["tool_input"] = {"plan": "body"}
    check("plan title: no heading and no file", plan_title(inline, "body only\n") == "Approved plan")
    check("plan title: clamped to the CLI's title cap", len(plan_title(inline, "# " + "x" * 400).encode()) == MAX_TITLE_BYTES)


def test_plan_dedup_per_content(monkeypatch, tmp_path) -> None:
    """The dedup key is the plan TEXT, not its path: a revision of the same file re-captures.

    The regression this pins: a session revises one plan file in place across review
    rounds, so a path-keyed gate captured the draft the user sent back and never the
    approved text.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plan_path = tmp_path / "plan.md"
    cli, calls = stub_plan_cli()

    plan_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    first = plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli)
    check("plan dedup: first body fires", nudge_plan_capture(first) is not None)
    plan_path.write_text(REVISED_PLAN, encoding="utf-8")
    revised = plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli)
    check("plan dedup: same path, revised body re-fires", nudge_plan_capture(revised) is not None)
    check("plan dedup: both bodies reached cc-notes", len(calls) == 2, repr(calls))
    check("plan dedup: the second call carries the revised text", len(calls) == 2 and f"--body={REVISED_PLAN.strip()}" in calls[1], repr(calls))
    check("plan dedup: the revision landed on the record already held", len(calls) == 2 and calls[1][1:3] == ("plan", "edit"), repr(calls))

    again = plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli)
    check("plan dedup: same path, identical body silent", nudge_plan_capture(again) is None)
    check("plan dedup: the silent re-approval captured nothing more", len(calls) == 2, repr(calls))

    other_path = tmp_path / "plan2.md"
    other_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    third = plan_event(tmp_path, monkeypatch, plan_path=other_path, cli=cli)
    check("plan dedup: a new plan path re-fires", nudge_plan_capture(third) is not None)

    inline = plan_event(tmp_path, monkeypatch, inline=SAMPLE_PLAN, cli=cli)
    check("plan dedup: a path-less inline plan fires", nudge_plan_capture(inline) is not None)
    inline_again = plan_event(tmp_path, monkeypatch, inline=SAMPLE_PLAN, cli=cli)
    check("plan dedup: the same inline plan is silent", nudge_plan_capture(inline_again) is None)


def plan_hook_entry():
    """The registered ``nudge_plan_capture`` hook, loaded through the production pack path.

    ``max_fires`` lives in ``execute_hook``, not the handler: the dispatcher reserves a slot
    before the handler runs and hands it back only when the result is falsy. A direct handler
    call cannot see a cap at all, so the capture-budget regression is only observable by
    driving the registered hook the way production does.
    """
    from captain_hook.app import _state
    from captain_hook.loader import discover_pack

    before = len(_state.hooks)
    discover_pack("cc-notes", Path(__file__).parents[1])
    return next(h for h in _state.hooks[before:] if h.name == "nudge_plan_capture")


def test_capped_nudges_speak_once_per_agent(tmp_path) -> None:
    from captain_hook.app import _state
    from captain_hook.dispatch import execute_hook
    from captain_hook.loader import discover_pack

    before = len(_state.hooks)
    discover_pack("cc-notes", Path(__file__).parents[1])
    loaded = {h.name: h for h in _state.hooks[before:]}

    def fire(name: str, agent: str | None) -> bool:
        evt = mock_tool_event(tool="Bash", event=Event.PostToolUse, command="true", agent_id=agent, session_dir=tmp_path / name)
        return execute_hook(loaded[name], evt, tmp_path / name / "hook-state") is not None

    for name in ("nudge_record_evidence", "nudge_ephemeral_record_reference"):
        fires = [fire(name, agent) for agent in (None, None, "lane-1", "lane-1", "lane-2", None)]
        check(f"{name}: once per agent", fires == [True, False, True, False, True, False], repr(fires))
    for name in ("nudge_record_durable", "nudge_commit_task_link"):
        check(f"{name}: capped at one fire", loaded[name].spec.max_fires == 1, repr(loaded[name].spec.max_fires))


def test_plan_capture_outlives_the_nudge_budget(monkeypatch, tmp_path) -> None:
    """Six approved plans in one session all reach cc-notes: the capture carries no fire cap.

    The regression this pins: the handler was registered ``max_fires=NUDGE_MAX_FIRES`` and every
    fire returns a warn, so each capture permanently burned a reserved slot — approvals four
    through six wrote nothing and said nothing.
    """
    from captain_hook.dispatch import execute_hook

    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    entry = plan_hook_entry()
    cli, calls = stub_plan_cli()
    session, hook_state = tmp_path / "session", tmp_path / "hook-state"
    results = []
    for i in range(6):
        plan_path = tmp_path / f"plan{i}.md"
        plan_path.write_text(f"# Plan {i}\n\n## Approach\n1. Step {i}\n", encoding="utf-8")
        results.append(execute_hook(entry, plan_event(session, monkeypatch, plan_path=plan_path, cli=cli), hook_state))
    adds = plan_adds(calls)
    # A dropped fire is None, not an empty warn — the regression's shape, rendered so the
    # checks below report it instead of raising on the missing attribute.
    messages = [(r.message or "") if r else "" for r in results]
    check("plan budget: the registered hook is uncapped", entry.spec.max_fires is None, repr(entry.spec.max_fires))
    check("plan budget: all six approvals captured", [c[-1] for c in adds] == [f"Plan {i}" for i in range(6)], repr(adds))
    check("plan budget: every fire named the plan it wrote", all("cc-notes plan" in m for m in messages), repr(messages))


def test_plan_revision_edits_the_record_in_place(monkeypatch, tmp_path) -> None:
    """Same file, same title, a revised body: one plan, its text edited in place.

    A revision round is one plan carried through review, not two rival records — the body is
    LWW and every earlier draft stays readable through ``cc-notes history``.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plan_path = tmp_path / "plan.md"
    cli, calls = stub_plan_cli()
    plan_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli))
    plan_path.write_text(REVISED_PLAN, encoding="utf-8")
    result = nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli))
    check("plan revision: exactly one plan was created", len(plan_adds(calls)) == 1, repr(calls))
    check(
        "plan revision: the re-approval edits that plan's body",
        plan_edits(calls) == [("cc-notes", "plan", "edit", PLAN_ID, "--json", f"--body={REVISED_PLAN.strip()}")],
        repr(plan_edits(calls)),
    )
    check("plan revision: the warn says the revision landed in place", result is not None and "revision written to its cc-notes plan in place" in (result.message or ""), repr(result))


def test_plan_retitle_mints_an_unrelated_plan(monkeypatch, tmp_path) -> None:
    """Same file, a CHANGED title: a reused session planning different work gets its own plan, unlinked.

    The two plans are unrelated, not successive drafts, so no supersede edge joins them.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plan_path = tmp_path / "plan.md"
    cli, calls = stub_plan_cli()
    plan_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli))
    plan_path.write_text(RETITLED_PLAN, encoding="utf-8")
    result = nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli))
    check("plan retitle: two plans recorded", [c[-1] for c in plan_adds(calls)] == ["Plan", "Rewrite the gateway"], repr(plan_adds(calls)))
    check("plan retitle: the second body was not edited into the first", plan_edits(calls) == [], repr(calls))
    check("plan retitle: no supersede edge joins them", not [c for c in calls if "supersede" in c], repr(calls))
    check("plan retitle: the warn says a new plan was recorded", result is not None and "Plan recorded as a cc-notes plan" in (result.message or ""), repr(result))


def test_plan_identical_body_captures_once(monkeypatch, tmp_path) -> None:
    """Re-approving byte-identical text writes nothing more — the content digest still gates the fire."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plan_path = tmp_path / "plan.md"
    plan_path.write_text(SAMPLE_PLAN, encoding="utf-8")
    cli, calls = stub_plan_cli()
    check("plan digest: the first approval captures", nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli)) is not None)
    check("plan digest: re-approving the same text is silent", nudge_plan_capture(plan_event(tmp_path, monkeypatch, plan_path=plan_path, cli=cli)) is None)
    check("plan digest: one capture, no re-edit", len(plan_adds(calls)) == 1 and plan_edits(calls) == [], repr(calls))


def test_plan_text_prefers_file_over_inline(tmp_path) -> None:
    """plan_text reads the authoritative file when planFilePath is present, else the inline plan."""
    plan_path = tmp_path / "p.md"
    plan_path.write_text("FROM FILE\n", encoding="utf-8")
    from_file = mock_event("PostToolUse", tool="ExitPlanMode")
    from_file._raw["tool_input"] = {"planFilePath": str(plan_path), "plan": "FROM INLINE"}
    check("plan_text: prefers the file", plan_text(from_file) == "FROM FILE")
    inline_only = mock_event("PostToolUse", tool="ExitPlanMode")
    inline_only._raw["tool_input"] = {"plan": "FROM INLINE"}
    check("plan_text: falls back to inline", plan_text(inline_only) == "FROM INLINE")
    none_evt = mock_event("PostToolUse", tool="ExitPlanMode")
    none_evt._raw["tool_input"] = {}
    check("plan_text: None when neither present", plan_text(none_evt) is None)


def write_memory(tmp_path: Path, slug: str, mtype: str, description: str, body: str) -> Path:
    """Write a realistic cc-pool memory file on disk and return its path.

    The path has the shape the MemoryWrite gate keys on — a ``<slug>.md`` under a
    ``memory/`` dir inside a ``.cc-pool`` tree — and the frontmatter carries the
    ``node_type`` sibling that the type parse must not confuse with ``type``.
    """
    mempath = tmp_path / ".cc-pool" / "accounts" / "a" / "projects" / "-p" / "memory" / f"{slug}.md"
    mempath.parent.mkdir(parents=True, exist_ok=True)
    mempath.write_text(
        f"---\nname: {slug}\ndescription: {description}\nmetadata:\n"
        f"  node_type: memory\n  type: {mtype}\n  originSessionId: sess-1\n---\n\n{body}\n",
        encoding="utf-8",
    )
    return mempath


def memory_summary(note_id: str, title: str, slug: str) -> dict:
    """The summary shape a `note list --json` row actually carries — no body.

    Bodies ride `note show` alone, so a stub that hands one back to the listing would
    hide the very regression these tests exist to catch.
    """
    return {
        "id": note_id,
        "title": title,
        "tags": ["memory", f"memory:{slug}", "memory-type:feedback"],
        "author": "alex",
        "updated_at": "2026-07-24T18:03:11Z",
    }


def memory_full(note_id: str, title: str, slug: str, body: str) -> dict:
    """The full shape `note show ID --json` carries — the summary plus the body."""
    return {**memory_summary(note_id, title, slug), "body": body, "created_at": "2026-07-01T09:00:00Z"}


def mirror_cli(list_payload: str = "[]", show_payload: str = "{}", add_payload: str = '{"id": "abc1234def0"}'):
    """A recording call_cli stub for the memory mirror, returning canned note output.

    Dispatches on the ``note <verb>`` pair: ``list`` yields ``list_payload``, ``show``
    yields ``show_payload``, ``add`` yields ``add_payload``, ``edit`` yields ``""``.
    Records every argv so a test can assert exactly which commands the handler issued
    (and which it skipped).
    """
    calls: list[list[str]] = []

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        calls.append(list(args))
        verb = tuple(args[1:3])
        if verb == ("note", "list"):
            return list_payload
        if verb == ("note", "show"):
            return show_payload
        if verb == ("note", "add"):
            return add_payload
        if verb == ("note", "edit"):
            return ""
        if not throw:
            return None
        raise FileNotFoundError(args[0])

    return _call, calls


def test_parse_memory_file(tmp_path) -> None:
    """Frontmatter parse pulls metadata.type (not node_type), an unquoted description, a stripped body."""
    p = tmp_path / "m.md"
    p.write_text(
        '---\nname: foo\ndescription: "Quoted: with colon"\nmetadata:\n'
        "  node_type: memory\n  type: project\n  originSessionId: s\n---\n\nBody line one.\n\nBody line two.\n",
        encoding="utf-8",
    )
    parsed = parse_memory_file(p)
    check("parse_memory: not None", parsed is not None, repr(parsed))
    if parsed:
        check("parse_memory: type from metadata, not node_type", parsed.type == "project", parsed.type)
        check("parse_memory: description unquoted", parsed.title == "Quoted: with colon", parsed.title)
        check("parse_memory: body stripped, internals kept", parsed.body == "Body line one.\n\nBody line two.", repr(parsed.body))
    nofront = tmp_path / "plain.md"
    nofront.write_text("# Just markdown\nno frontmatter\n", encoding="utf-8")
    check("parse_memory: no frontmatter -> None", parse_memory_file(nofront) is None)


def test_memory_write_condition() -> None:
    """The path gate matches a memory slug file and nothing else — index, source, or non-.cc-pool .md."""
    cond = MemoryWrite()

    def fires(path: str) -> bool:
        return cond.check(mock_event("PostToolUse", tool="Write", file=path))

    check("MemoryWrite: matches a memory slug file", fires("/u/.cc-pool/accounts/a/projects/-p/memory/my-fact.md"))
    check("MemoryWrite: skips the MEMORY.md index", not fires("/u/.cc-pool/accounts/a/projects/-p/memory/MEMORY.md"))
    check("MemoryWrite: skips a normal source file", not fires("internal/store/store.go"))
    check("MemoryWrite: skips a .md outside a memory dir", not fires("/u/.cc-pool/accounts/a/projects/-p/notes/x.md"))
    check("MemoryWrite: skips a memory dir outside .cc-pool", not fires("/u/code/memory/x.md"))


def test_mirror_creates_note(monkeypatch, tmp_path) -> None:
    """First write of a feedback memory issues one note add, keyed and typed, no edit."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    mem = write_memory(tmp_path, "retry-ceiling", "feedback", "Retry backoff caps at 30s", "The server drops past 30s.")
    evt = mock_event("PostToolUse", tool="Write", file=str(mem), session_dir=tmp_path)
    call, calls = mirror_cli(list_payload="[]")
    monkeypatch.setattr(evt.ctx, "call_cli", call)

    check("mirror create: records silently", mirror_memory_to_note(evt) is None)
    adds = [c for c in calls if tuple(c[1:3]) == ("note", "add")]
    check("mirror create: issues exactly one note add", len(adds) == 1, repr(calls))
    if adds:
        a = adds[0]
        check("mirror create: keys by slug tag", "memory:retry-ceiling" in a, repr(a))
        check("mirror create: tags type", "memory-type:feedback" in a, repr(a))
        check("mirror create: carries generic memory tag", "memory" in a, repr(a))
        check("mirror create: carries the stripped body", "--body=The server drops past 30s." in a, repr(a))
        check("mirror create: title is the positional after --", a[-2] == "--" and a[-1] == "Retry backoff caps at 30s", repr(a))
    check("mirror create: issues no edit", not any(tuple(c[1:3]) == ("note", "edit") for c in calls), repr(calls))


def test_mirror_updates_note(monkeypatch, tmp_path) -> None:
    """A later write with a changed body edits the SAME note id in place, never adds.

    The body the comparison sees comes from `note show`, not the bodyless listing, so
    this also pins that the show is issued against the id the listing resolved.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    mem = write_memory(tmp_path, "retry-ceiling", "feedback", "Retry ceiling", "v2 body")
    evt = mock_event("PostToolUse", tool="Write", file=str(mem), session_dir=tmp_path)
    existing = json.dumps([memory_summary("abc1234def0", "Retry ceiling", "retry-ceiling")])
    shown = json.dumps(memory_full("abc1234def0", "Retry ceiling", "retry-ceiling", "v1 body"))
    call, calls = mirror_cli(list_payload=existing, show_payload=shown)
    monkeypatch.setattr(evt.ctx, "call_cli", call)

    check("mirror update: records silently", mirror_memory_to_note(evt) is None)
    shows = [c for c in calls if tuple(c[1:3]) == ("note", "show")]
    check("mirror update: one show fetches the body by the listed id", len(shows) == 1 and shows[0][3:] == ["abc1234def0", "--json"], repr(calls))
    edits = [c for c in calls if tuple(c[1:3]) == ("note", "edit")]
    check("mirror update: one edit on the same id", len(edits) == 1 and edits[0][3] == "abc1234def0", repr(calls))
    if edits:
        check("mirror update: carries the new body", "--body=v2 body" in edits[0], repr(edits[0]))
        check("mirror update: carries the title", "--title=Retry ceiling" in edits[0], repr(edits[0]))
    check("mirror update: issues no add", not any(tuple(c[1:3]) == ("note", "add") for c in calls), repr(calls))


def test_mirror_skips_unchanged(monkeypatch, tmp_path) -> None:
    """When the shown body and the listed title already match, only the reads run — no edit churn.

    The listing payload is the real summary shape and carries NO body: a mirror that
    compared against `note list` output would read "" here, miss the match, and edit on
    every single write.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    mem = write_memory(tmp_path, "retry-ceiling", "feedback", "Retry ceiling", "same body")
    evt = mock_event("PostToolUse", tool="Write", file=str(mem), session_dir=tmp_path)
    existing = json.dumps([memory_summary("abc1234def0", "Retry ceiling", "retry-ceiling")])
    shown = json.dumps(memory_full("abc1234def0", "Retry ceiling", "retry-ceiling", "same body"))
    call, calls = mirror_cli(list_payload=existing, show_payload=shown)
    monkeypatch.setattr(evt.ctx, "call_cli", call)

    check("mirror skip: silent when unchanged", mirror_memory_to_note(evt) is None)
    check("mirror skip: no body key ever rides the listing stub", "body" not in json.loads(existing)[0], existing)
    check("mirror skip: only the list + show reads issued", [tuple(c[1:3]) for c in calls] == [("note", "list"), ("note", "show")], repr(calls))
    check("mirror skip: the show targets the listed id", calls[-1][3:] == ["abc1234def0", "--json"], repr(calls[-1]))


def test_mirror_changed_title_skips_show(monkeypatch, tmp_path) -> None:
    """A changed title settles the comparison off the listing alone — no body fetch, straight to the edit."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    mem = write_memory(tmp_path, "retry-ceiling", "feedback", "Retry ceiling, revised", "same body")
    evt = mock_event("PostToolUse", tool="Write", file=str(mem), session_dir=tmp_path)
    existing = json.dumps([memory_summary("abc1234def0", "Retry ceiling", "retry-ceiling")])
    call, calls = mirror_cli(list_payload=existing, show_payload=json.dumps(memory_full("abc1234def0", "Retry ceiling", "retry-ceiling", "same body")))
    monkeypatch.setattr(evt.ctx, "call_cli", call)

    check("mirror retitle: records silently", mirror_memory_to_note(evt) is None)
    check("mirror retitle: no body fetch — the title alone decided it", [tuple(c[1:3]) for c in calls] == [("note", "list"), ("note", "edit")], repr(calls))
    edits = [c for c in calls if tuple(c[1:3]) == ("note", "edit")]
    if edits:
        check("mirror retitle: carries the new title", "--title=Retry ceiling, revised" in edits[0], repr(edits[0]))


def test_mirror_skips_user_type(monkeypatch, tmp_path) -> None:
    """A user (who-you-are) memory is repo-irrelevant — no note, and not even a lookup."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    mem = write_memory(tmp_path, "who-i-am", "user", "Alex prefers Go", "Some user fact.")
    evt = mock_event("PostToolUse", tool="Write", file=str(mem), session_dir=tmp_path)
    call, calls = mirror_cli()
    monkeypatch.setattr(evt.ctx, "call_cli", call)

    check("mirror user-skip: silent", mirror_memory_to_note(evt) is None)
    check("mirror user-skip: issues no cc-notes calls at all", calls == [], repr(calls))


def test_clamp_title() -> None:
    """clamp_title caps a title at 256 UTF-8 bytes on a rune boundary, passing short ones through."""
    check("clamp: cap constant is 256", MAX_TITLE_BYTES == 256)
    short = "A short handle"
    check("clamp: short title unchanged", clamp_title(short) == short)
    at_cap = "x" * 256
    check("clamp: exactly 256 bytes unchanged", clamp_title(at_cap) == at_cap and len(clamp_title(at_cap).encode()) == 256)
    over = clamp_title("x" * 300)
    check("clamp: over-cap ASCII clamps to 256 bytes", over == "x" * 256 and len(over.encode()) == 256, repr(over))
    # A CJK rune is 3 UTF-8 bytes; 100 of them is 300 bytes. The cap must land on a rune
    # boundary (256 // 3 == 85 whole runes = 255 bytes), never a partial rune.
    cjk = clamp_title("包" * 100)
    check("clamp: CJK clamps on a rune boundary, no partial rune", cjk == "包" * 85 and len(cjk.encode()) == 255, f"{len(cjk.encode())} bytes, {len(cjk)} runes")


def test_mirror_clamps_long_title(monkeypatch, tmp_path) -> None:
    """A memory description over 256 bytes is clamped before shelling `note add`, so the mirror still fires.

    The Go CLI rejects an over-cap title (exit 2) and run_cc_notes fails closed, so without the
    clamp a long description would silently stop mirroring — this proves the positional title is
    capped and equals clamp_title of the parsed description.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    long_desc = "A durable handoff description long enough to blow past the cap " * 6  # ~372 bytes
    mem = write_memory(tmp_path, "long-fact", "feedback", long_desc, "body text")
    evt = mock_event("PostToolUse", tool="Write", file=str(mem), session_dir=tmp_path)
    call, calls = mirror_cli(list_payload="[]")
    monkeypatch.setattr(evt.ctx, "call_cli", call)

    check("clamp mirror: records silently", mirror_memory_to_note(evt) is None)
    adds = [c for c in calls if tuple(c[1:3]) == ("note", "add")]
    check("clamp mirror: issues exactly one note add", len(adds) == 1, repr(calls))
    if adds:
        parsed = parse_memory_file(mem)
        title_arg = adds[0][-1]
        check("clamp mirror: title is the positional after --", adds[0][-2] == "--", repr(adds[0]))
        check("clamp mirror: positional title is <= 256 bytes", len(title_arg.encode()) <= 256, f"{len(title_arg.encode())} bytes")
        check("clamp mirror: title equals clamp_title(parsed description)", parsed is not None and title_arg == clamp_title(parsed.title), repr(title_arg))


def merge_event(tmp_path, monkeypatch, *, branch="feature/x", cli=None):
    """A `git merge` event with the branch-name probe stubbed; ``cli`` is the recording call_cli to use.

    auto_reconcile reads the current branch via ``git rev-parse --abbrev-ref HEAD``; ``branch`` seeds
    that probe (pass ``"HEAD"`` for a detached head). When ``cli`` is omitted a recording stub that
    answers ``reconcile``+``sync`` with success is installed; the recording ``calls`` list is exposed
    on ``evt._cli_calls`` for order assertions.
    """
    evt = mock_event("PostToolUse", tool="Bash", command="git merge feature/x", session_dir=tmp_path)
    _session_repo(monkeypatch, tmp_path)
    monkeypatch.setattr(evt.ctx, "git", repo_git({("rev-parse", "--abbrev-ref", "HEAD"): branch, _CONFIG_KEY: None}))
    if cli is None:
        cli, calls = recording_cli({("reconcile", "--into", branch): "ok", ("sync",): "ok"})
    else:
        calls = []
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    evt._cli_calls = calls  # type: ignore[attr-defined]
    return evt


def claim_event(tmp_path, monkeypatch, *, cli=None):
    evt = mock_event("PostToolUse", tool="Bash", command="cc-notes task claim abc1234", session_dir=tmp_path)
    _session_repo(monkeypatch, tmp_path)
    monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
    if cli is None:
        cli, calls = recording_cli({("sync",): "ok"})
    else:
        calls = []
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    evt._cli_calls = calls  # type: ignore[attr-defined]
    return evt


def _rejected(stderr: str) -> subprocess.CalledProcessError:
    return subprocess.CalledProcessError(1, ["cc-notes", "sync"], stderr=stderr)


def _next_event(tmp_path, **kw):
    """The following event in the same session — where a queued background sync failure surfaces."""
    return mock_event("PostToolUse", tool="Bash", command="git status", session_dir=tmp_path, **kw)


def test_auto_sync_once_per_turn(monkeypatch, tmp_path) -> None:
    """A commit and a claim in ONE turn (shared session_dir) issue exactly ONE cc-notes sync.

    Both fire ``sync_after_ref_move`` in the background, but ``should_autosync`` claims a single
    per-turn token, so the second is suppressed. They share one recording call_cli so the assertion is
    a hard count on ``["cc-notes", "sync"]`` invocations across both fires.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = recording_cli({("sync",): "ok"})

    commit = commit_event(tmp_path, monkeypatch)
    monkeypatch.setattr(commit.ctx, "call_cli", cli)
    check("once-per-turn: commit sync returns nothing", sync_after_ref_move(commit) is None)

    claim = claim_event(tmp_path, monkeypatch, cli=cli)
    check("once-per-turn: claim sync returns nothing", sync_after_ref_move(claim) is None)

    check("once-per-turn: exactly one cc-notes sync across both fires", len(_calls_of(calls, "sync")) == 1, repr(calls))


def test_auto_sync_success_stays_silent(monkeypatch, tmp_path) -> None:
    """A successful background sync queues nothing, so the next event surfaces nothing."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = claim_event(tmp_path, monkeypatch)
    check("sync success: the background hook returns nothing", sync_after_ref_move(evt) is None)
    check("sync success: a cc-notes sync ran", _calls_of(evt._cli_calls, "sync") == [0], repr(evt._cli_calls))
    check("sync success: nothing queued", evt.ctx.s.load(SyncFailures).by_target == {})
    check("sync success: the next event is silent", surface_sync_failures(_next_event(tmp_path)) is None)


def test_auto_sync_failure_warns_on_next_event_once(monkeypatch, tmp_path) -> None:
    """A genuine push rejection in the background warns on the NEXT event, exactly once."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, _calls = recording_cli(raises={("sync",): _rejected("! [rejected] non-fast-forward\n")})
    evt = claim_event(tmp_path, monkeypatch, cli=cli)
    check("sync failure: the background hook returns nothing", sync_after_ref_move(evt) is None)

    first = surface_sync_failures(_next_event(tmp_path))
    check("sync failure: the next event warns", first is not None and first.action is Action.warn, repr(first))
    if first and first.message:
        check("sync failure: names the retry", "cc-notes sync failed — run `cc-notes sync` to retry." in first.message, first.message)
    check("sync failure: the event after that is silent", surface_sync_failures(_next_event(tmp_path)) is None)
    check(
        "sync failure: a prompt surfaces it too",
        sync_after_ref_move(claim_event(tmp_path / "prompt", monkeypatch, cli=cli)) is None
        and surface_sync_failures(mock_event("UserPromptSubmit", prompt="next", session_dir=tmp_path / "prompt")) is not None,
    )
    evt = claim_event(tmp_path, monkeypatch, cli=cli)
    [outcome] = do_sync(evt, records_git(evt))
    check("sync failure: do_sync carries the failure line", not outcome.synced and outcome.failure is not None and "cc-notes sync failed" in outcome.failure, repr(outcome))


def test_auto_sync_success_clears_a_pending_failure(monkeypatch, tmp_path) -> None:
    """A failure queued but not yet surfaced is cleared by a later successful sync of the same repo."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(workflow, "should_autosync", lambda *_a, **_k: True)
    failing, _calls = recording_cli(raises={("sync",): _rejected("! [rejected] non-fast-forward\n")})
    sync_after_ref_move(claim_event(tmp_path, monkeypatch, cli=failing))
    check("failure then success: the failure is pending", _pending_sync_failures(tmp_path) != {}, repr(_pending_sync_failures(tmp_path)))

    recording_popen(monkeypatch)
    benign, _calls = recording_cli(raises={("sync",): subprocess.TimeoutExpired(cmd="cc-notes sync", timeout=15)})
    sync_after_ref_move(claim_event(tmp_path, monkeypatch, cli=benign))
    check("failure then timeout: the failure still stands", _pending_sync_failures(tmp_path) != {}, repr(_pending_sync_failures(tmp_path)))

    sync_after_ref_move(claim_event(tmp_path, monkeypatch))
    check("failure then success: nothing pending", _pending_sync_failures(tmp_path) == {}, repr(_pending_sync_failures(tmp_path)))
    check("failure then success: the next event is silent", surface_sync_failures(_next_event(tmp_path)) is None)


def test_identical_sync_failure_surfaces_once_per_session(monkeypatch, tmp_path) -> None:
    """A sync failure that recurs with the same message warns once; a different message still warns."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(workflow, "should_autosync", lambda *_a, **_k: True)
    cli, _calls = recording_cli(raises={("sync",): _rejected("! [rejected] non-fast-forward\n")})
    sync_after_ref_move(claim_event(tmp_path, monkeypatch, cli=cli))
    first = surface_sync_failures(_next_event(tmp_path))
    sync_after_ref_move(claim_event(tmp_path, monkeypatch, cli=cli))
    repeat = surface_sync_failures(_next_event(tmp_path))
    check("sync dedupe: the first failure warns", first is not None and "cc-notes sync failed" in (first.message or ""), repr(first))
    check("sync dedupe: the identical failure never warns again", repeat is None, repr(repeat))
    check("sync dedupe: the repeat is drained, not left pending", _pending_sync_failures(tmp_path) == {}, repr(_pending_sync_failures(tmp_path)))
    with _next_event(tmp_path).ctx.s[SyncFailures].mutate() as state:
        state.by_target = {"other#": "cc-notes sync failed in /other — run `cc-notes sync` there to retry."}
    other = surface_sync_failures(_next_event(tmp_path))
    check("sync dedupe: a different failure still warns", other is not None and "/other" in (other.message or ""), repr(other))


def _pending_sync_failures(tmp_path) -> dict[str, str]:
    return _next_event(tmp_path).ctx.s.load(SyncFailures).by_target


def test_partial_success_keeps_the_other_remotes_pending_failure(monkeypatch, tmp_path) -> None:
    """With two wired remotes, a success on one clears only that remote's warning; the other's failure still surfaces."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(workflow, "should_autosync", lambda *_a, **_k: True)
    wired = {_CONFIG_KEY: _wired("origin", "upstream")}

    def sync(cli):
        evt = claim_event(tmp_path, monkeypatch, cli=cli)
        monkeypatch.setattr(evt.ctx, "git", repo_git(wired))
        sync_after_ref_move(evt)

    both_fail, _ = recording_cli(raises={("sync", "--remote", "origin"): _rejected("! [rejected]\n"), ("sync", "--remote", "upstream"): _rejected("! [rejected]\n")})
    sync(both_fail)
    recording_popen(monkeypatch)
    upstream_times_out, _ = recording_cli(
        {("sync", "--remote", "origin"): "ok"},
        raises={("sync", "--remote", "upstream"): subprocess.TimeoutExpired(cmd="cc-notes sync", timeout=15)},
    )
    sync(upstream_times_out)
    surfaced = surface_sync_failures(_next_event(tmp_path))
    message = surfaced.message if surfaced else ""
    check("partial success: the still-failing remote surfaces", "--remote upstream" in (message or ""), repr(message))
    check("partial success: the remote that synced does not", "--remote origin" not in (message or ""), repr(message))


def test_auto_sync_benign_outcomes_queue_nothing(monkeypatch, tmp_path) -> None:
    """No remote, a timeout, and a vanished binary are benign: nothing queues and nothing surfaces."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    for name, exc in (
        ("no-remote", _rejected("remote not configured\n")),
        ("timeout", subprocess.TimeoutExpired(cmd="cc-notes sync", timeout=15)),
        ("missing-binary", FileNotFoundError("cc-notes")),
    ):
        session = tmp_path / name
        session.mkdir()
        detached = recording_popen(monkeypatch)
        cli, calls = recording_cli(raises={("sync",): exc})
        evt = claim_event(session, monkeypatch, cli=cli)
        sync_after_ref_move(evt)
        check(f"{name}: the sync was attempted", _calls_of(calls, "sync") == [0], repr(calls))
        handed_off = [(argv, kw["cwd"], kw["start_new_session"]) for argv, kw in detached]
        expected = [(("cc-notes", "sync"), str(session / "session-repo"), True)] if name == "timeout" else []
        check(f"{name}: only a timeout hands the sync to a detached run", handed_off == expected, repr(handed_off))
        check(f"{name}: nothing surfaces on the next event", surface_sync_failures(_next_event(session)) is None)
        check(f"{name}: do_sync is neither synced nor failed", do_sync(evt := claim_event(session, monkeypatch, cli=cli), records_git(evt)) == [("", False, None)])


def test_reconcile_after_merge(monkeypatch, tmp_path) -> None:
    """After a merge, reconcile carries the branch's tasks then sync pushes them — in that order, silently."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = merge_event(tmp_path, monkeypatch, branch="feature/x")
    check("reconcile: returns nothing", reconcile_after_merge(evt) is None)
    recon = _calls_of(evt._cli_calls, "reconcile", "--into", "feature/x")
    sync = _calls_of(evt._cli_calls, "sync")
    check("reconcile: a reconcile ran", recon == [0], repr(evt._cli_calls))
    check("reconcile: a sync ran AFTER the reconcile", sync == [1] and sync[0] > recon[0], repr(evt._cli_calls))
    check("reconcile: the next event is silent", surface_sync_failures(_next_event(tmp_path)) is None)


def test_reconcile_surfaces_sync_failure(monkeypatch, tmp_path) -> None:
    """A merge reconciles locally but a genuine push rejection queues its retry for the next event."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = recording_cli(
        {("reconcile", "--into", "feature/x"): "ok"},
        raises={("sync",): _rejected("! [rejected] non-fast-forward\n")},
    )
    evt = merge_event(tmp_path, monkeypatch, branch="feature/x", cli=cli)
    reconcile_after_merge(evt)
    check("reconcile-syncfail: reconcile then sync both ran", _calls_of(calls, "reconcile", "--into", "feature/x") == [0] and _calls_of(calls, "sync") == [1], repr(calls))
    result = surface_sync_failures(_next_event(tmp_path))
    check("reconcile-syncfail: the next event surfaces the sync failure", result is not None and "cc-notes sync failed" in (result.message or ""), repr(result))


def test_jj_fetch_detached_head_falls_back_to_sync(monkeypatch, tmp_path) -> None:
    """A detached HEAD (the colocated-jj norm `jj git fetch` targets) can't reconcile onto a branch, so it only syncs."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = merge_event(tmp_path, monkeypatch, branch="HEAD")
    reconcile_after_merge(evt)
    check("detached fallback: no reconcile ran", _calls_of(evt._cli_calls, "reconcile", "--into", "HEAD") == [], repr(evt._cli_calls))
    check("detached fallback: a sync ran", _calls_of(evt._cli_calls, "sync") == [0], repr(evt._cli_calls))


def test_reconcile_failure_falls_back_to_sync(monkeypatch, tmp_path) -> None:
    """A reconcile that fails closed (run_cc_notes -> None) still syncs — the fetched refs ship."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = recording_cli({("sync",): "ok"})
    evt = merge_event(tmp_path, monkeypatch, branch="feature/x", cli=cli)
    reconcile_after_merge(evt)
    check("reconcile-fail fallback: a reconcile was attempted", _calls_of(calls, "reconcile", "--into", "feature/x") == [0], repr(calls))
    check("reconcile-fail fallback: a sync ran after the failed reconcile", _calls_of(calls, "sync") == [1], repr(calls))


def test_reconcile_respects_turn_token(monkeypatch, tmp_path) -> None:
    """A commit then a merge in ONE turn sync once: reconcile still runs, but its sync rides the shared per-turn token."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = recording_cli({("reconcile", "--into", "feature/x"): "ok", ("sync",): "ok"})

    commit = commit_event(tmp_path, monkeypatch)
    monkeypatch.setattr(commit.ctx, "call_cli", cli)
    sync_after_ref_move(commit)

    merge = merge_event(tmp_path, monkeypatch, branch="feature/x", cli=cli)
    reconcile_after_merge(merge)

    check("reconcile-token: exactly one sync across the turn", len(_calls_of(calls, "sync")) == 1, repr(calls))
    check("reconcile-token: the reconcile still ran", _calls_of(calls, "reconcile", "--into", "feature/x") != [], repr(calls))


def test_claim_spawns_nothing(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = claim_event(tmp_path, monkeypatch)
    check("claim: the nudge registers no spawn", evt._cli_calls == [], repr(evt._cli_calls))


def test_sync_hooks_run_in_the_background(monkeypatch) -> None:
    """Every sync-spawning hook is registered async; the failure surfacer is synchronous so its warn lands."""
    for handler in (sync_after_ref_move, sync_after_record_write, reconcile_after_merge, sync_at_session_end):
        check(f"async: {handler.__name__}", _spec_for(handler).async_ is True)
    check("sync: surface_sync_failures", _spec_for(surface_sync_failures).async_ is False)


LINKED = ("cc-notes", "task", "link", "abc1234", "HEAD")

# The three ways a cc-notes call fails under a hook. recording_cli raises them unconditionally —
# harsher than the real call_cli, which swallows all three under throw=False.
CLI_FAILURES = {
    "cc-notes error": subprocess.CalledProcessError(1, ["cc-notes"], stderr="no such task\n"),
    "timeout": subprocess.TimeoutExpired(cmd="cc-notes", timeout=10),
    "missing binary": FileNotFoundError("cc-notes"),
}


def task_call(tmp_path, command=None, *, tool=None, tool_input=None, output=None):
    """A PostToolUse for one cc-notes task call, on whichever surface, sharing tmp_path's session."""
    if tool is not None:
        return mock_tool_event(tool=tool, event=Event.PostToolUse, tool_input=tool_input, output=output, session_dir=tmp_path)
    return mock_tool_event(tool="Bash", event=Event.PostToolUse, command=command, output=output, session_dir=tmp_path)


def commit_after_claims(tmp_path, monkeypatch, *calls, cli=None):
    for command in calls:
        record_task_claims(task_call(tmp_path, command))
    evt = commit_event(tmp_path, monkeypatch)
    if cli is None:
        cli, recorded = recording_cli({("sync",): "ok", LINKED[1:]: "abc1234\tin_progress\tP2\t-\tt"})
    else:
        recorded = []
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    result = nudge_commit_task_link(evt)
    sync_after_ref_move(evt)
    return result, recorded


def test_commit_links_the_single_claimed_task(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    result, calls = commit_after_claims(tmp_path, monkeypatch, "cc-notes task claim abc1234")
    check("link: the task link ran with HEAD", LINKED in calls, repr(calls))
    check("link: the link is written before the sync", LINKED in calls and ("cc-notes", "sync") in calls and calls.index(LINKED) < calls.index(("cc-notes", "sync")), repr(calls))
    check("link: warns, never blocks", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("link: names the linked task", "`abc1234`" in result.message, result.message)
        check("link: names the CLI undo", "cc-notes task unlink abc1234" in result.message, result.message)


def test_background_sync_links_the_commit_before_syncing(monkeypatch, tmp_path) -> None:
    """The background sync alone writes the `task link` edge and then syncs, so the push carries it.

    The commit nudge and the background sync run as separate dispatches with no order between them, so
    the edge must not depend on the nudge: this drives only ``sync_after_ref_move``.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    record_task_claims(task_call(tmp_path, "cc-notes task claim abc1234"))
    evt = commit_event(tmp_path, monkeypatch)
    cli, calls = recording_cli({("sync",): "ok", LINKED[1:]: "abc1234\tin_progress\tP2\t-\tt"})
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    sync_after_ref_move(evt)
    check("background link: ordered link then sync", calls == [LINKED, ("cc-notes", "sync")], repr(calls))
    sync_after_ref_move(commit_event(tmp_path, monkeypatch))
    check("background link: the same HEAD links once", calls.count(LINKED) == 1, repr(calls))


def test_commit_writes_no_link_without_exactly_one_claim(monkeypatch, tmp_path) -> None:
    """Zero claims, two claims, and a released claim each leave the commit's task a guess — no edge."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cases = {
        "no claim at all": ([], ()),
        "two claims held": (["cc-notes task claim abc1234", "cc-notes task claim def5678"], ()),
        "the claim was closed": (["cc-notes task claim abc1234", "cc-notes task done abc1234"], ()),
        "the claim was cancelled": (["cc-notes task claim abc1234", "cc-notes task cancel abc1234"], ()),
        # A prefix and a full id name one task, so re-claiming under a longer spelling is one hold.
        "the same task under two spellings": (["cc-notes task claim abc1234", "cc-notes task claim abc1234ff"], ("abc1234ff",)),
    }
    for name, (claims, relink) in cases.items():
        session = tmp_path / name.replace(" ", "_")
        session.mkdir()
        result, calls = commit_after_claims(session, monkeypatch, *claims)
        linked = [c for c in calls if c[:3] == ("cc-notes", "task", "link")]
        want = [("cc-notes", "task", "link", tid, "HEAD") for tid in relink]
        check(f"no-link [{name}]: link calls are {want}", linked == want, repr(calls))
        if not relink:
            check(f"no-link [{name}]: no link notice", result is None, repr(result))


def test_claim_recorder_ignores_the_lines_that_move_no_lease(tmp_path) -> None:
    """`task renew` keeps a hold rather than moving one, and a `--help` leg takes none at all."""
    for command in ("cc-notes task claim abc1234", "cc-notes task renew abc1234", "cc-notes task done abc1234 --help"):
        record_task_claims(task_call(tmp_path, command))
    held = mock_event("Stop", session_dir=tmp_path).ctx.s.load(ClaimedTasks).ids
    check("recorder: only the claim moved the set", held == ["abc1234"], repr(held))


def test_commit_link_failure_never_costs_the_commit(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = recording_cli({("sync",): "ok"})
    result, _ = commit_after_claims(tmp_path, monkeypatch, "cc-notes task claim abc1234", cli=cli)
    check("commit link failure: it really attempted the link", LINKED in calls, repr(calls))
    check("commit link failure: the sync still ran after it", ("cc-notes", "sync") in calls, repr(calls))
    check("commit link failure: warns, never blocks", result is not None and result.action is Action.warn, repr(result))
    surfaced = surface_sync_failures(_next_event(tmp_path))
    check("commit link failure: the failed link surfaces its retry next", surfaced is not None and "cc-notes task link abc1234" in (surfaced.message or ""), repr(surfaced))


def investigation_task_add(tmp_path, monkeypatch, *, unresolved, cli, output="abc1234\topen\tP2\t-\tship the fix"):
    """A `cc-notes task add` PostToolUse in a session holding ``unresolved`` open investigations."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = task_call(tmp_path, "cc-notes task add 'ship the fix'", output=output)
    evt.ctx.s[InvestigationActivity].set(InvestigationActivity(unresolved=list(unresolved)))
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    return evt


def test_task_created_mid_investigation_becomes_a_follow_up(monkeypatch, tmp_path) -> None:
    """One investigation in flight makes a new task its follow-up — the outbound edge, written for real."""
    follow_up = ("cc-notes", "investigation", "follow-up", "inv0001", "abc1234")
    cli, calls = recording_cli({follow_up[1:]: "inv0001\topen\tthe rotor stalls"})
    evt = investigation_task_add(tmp_path, monkeypatch, unresolved=["inv0001"], cli=cli)
    result = link_task_to_investigation(evt)
    check("follow-up: the edge was written", calls == [follow_up], repr(calls))
    check("follow-up: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("follow-up: states the link", "follow-up" in result.message, result.message)


def test_task_created_writes_no_edge_when_the_parent_is_a_guess(monkeypatch, tmp_path) -> None:
    """No investigation, several, an idless output, and the investigation's own id all write nothing."""
    cases = {
        "none in flight": ([], "abc1234\topen\tP2\t-\tt"),
        "two in flight": (["inv0001", "inv0002"], "abc1234\topen\tP2\t-\tt"),
        "no id in the output": (["inv0001"], ""),
        # `investigation follow-up X X` would be a self-edge: the minted id resolves to the parent.
        "the task id prefixes the investigation": (["inv0001abc"], "inv0001\topen\tP2\t-\tt"),
    }
    for name, (unresolved, output) in cases.items():
        session = tmp_path / name.replace(" ", "_")
        session.mkdir()
        cli, calls = recording_cli()
        result = link_task_to_investigation(investigation_task_add(session, monkeypatch, unresolved=unresolved, cli=cli, output=output))
        check(f"no follow-up [{name}]: silent", result is None, repr(result))
        check(f"no follow-up [{name}]: no cc-notes call", calls == [], repr(calls))


def test_task_follow_up_failure_claims_no_edge(monkeypatch, tmp_path) -> None:
    """A follow-up call that fails closed to None claims no edge."""
    cli, calls = recording_cli()
    evt = investigation_task_add(tmp_path, monkeypatch, unresolved=["inv0001"], cli=cli)
    result = link_task_to_investigation(evt)
    check("follow-up failure: it really attempted the edge", len(calls) == 1, repr(calls))
    check("follow-up failure: claims no edge it did not write", result is None, repr(result))


def test_pack_loads_under_discover_pack() -> None:
    """The PRODUCTION import path loads the relative-import pack without raising and registers handlers.

    ``discover_pack`` imports every ``*.py`` under the pack dir into a synthesized package, driving the
    same relative-import resolution the real Claude Code runtime uses. A broken split (a bad ``from
    .common import`` or a missing symbol) would surface here as a missing handler in the registry — the
    truest guard for the file split. Asserting on registered handler NAMES (not identity) is robust to
    ``discover_pack`` creating distinct module/function objects under its own package namespace.
    """
    from captain_hook.app import _state
    from captain_hook.loader import discover_pack

    pack_dir = Path(__file__).parents[1]  # plugin/capt-hook/hooks
    before_count = len(_state.hooks)  # the list grows by one per registered hook (count, not name-set)
    try:
        discover_pack("cc-notes", pack_dir)
    except Exception as e:  # noqa: BLE001 — a failed production import is exactly the regression we guard
        check("discover_pack: loads the pack without raising", False, f"{type(e).__name__}: {e}")
        return
    check("discover_pack: loads the pack without raising", True)
    registered = _state.hooks[before_count:]
    names = {h.name for h in registered}
    expected = {
        "float_session_tasks",
        "float_note_context",
        "check_note_staleness",
        "nudge_record_durable",
        "nudge_record_evidence",
        "nudge_ephemeral_record_reference",
        "nudge_plan_capture",
        "mirror_memory_to_note",
        "nudge_commit_task_link",
        "reconcile_after_merge",
        "record_task_claims",
        "link_task_to_investigation",
        "sync_after_ref_move",
        "sync_after_record_write",
        "surface_sync_failures",
        "sync_at_session_end",
        "ensure_cc_notes_binary",
        "stage_chat_orders",
        "record_chat_orders",
        "require_commitment_wake",
    }
    missing = expected - names
    check("discover_pack: every cc-notes handler registered", not missing, f"missing handlers: {sorted(missing)}; got={sorted(names)}")
    check(
        "discover_pack: it registered the full pack (the named @on handlers + the bare claim nudge)",
        len(registered) >= len(expected) + 1,
        f"registered {len(registered)} hooks this pass: {sorted(h.name for h in registered)}",
    )


















def test_mcp_ephemeral_refs_scans_content_fields() -> None:
    """mcp_ephemeral_refs collects tool_input content-field values that name a purge-bound path."""
    hit = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__note_add", event=Event.PostToolUse, tool_input={"title": "Fact", "body": "detail in /tmp/x.md"})
    check("mcp refs: /tmp in body collected", mcp_ephemeral_refs(hit) == ["detail in /tmp/x.md"], repr(mcp_ephemeral_refs(hit)))
    entry = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__log_append", event=Event.PostToolUse, tool_input={"text": "output in /private/var/folders/x/out.log"})
    check("mcp refs: /private/var in log_append entry collected", mcp_ephemeral_refs(entry) == ["output in /private/var/folders/x/out.log"], repr(mcp_ephemeral_refs(entry)))
    title = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__doc_add", event=Event.PostToolUse, tool_input={"title": "see session scratchpad h.md", "body": "b"})
    check("mcp refs: scratchpad in title collected", mcp_ephemeral_refs(title) == ["see session scratchpad h.md"], repr(mcp_ephemeral_refs(title)))
    clean = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__note_add", event=Event.PostToolUse, tool_input={"title": "Fact", "body": "the backoff caps at 30s"})
    check("mcp refs: clean content -> none", mcp_ephemeral_refs(clean) == [], repr(mcp_ephemeral_refs(clean)))


def test_mcp_ephemeral_gate_scopes_to_write_tools(monkeypatch) -> None:
    """The purge-bound gate matches the MCP write tools with a purge-bound field, never a read tool or clean write."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    from captain_hook.conditions import matches_conditions

    spec = _spec_for(nudge_ephemeral_record_reference)
    hit = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__doc_add", event=Event.PostToolUse, tool_input={"body": "detail in /tmp/x.md"})
    check("mcp ephemeral gate: doc_add with a marker matches", matches_conditions(spec, hit))
    show = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__doc_show", event=Event.PostToolUse, tool_input={"body": "detail in /tmp/x.md"})
    check("mcp ephemeral gate: doc_show never matches (not a write tool)", not matches_conditions(spec, show))
    clean = mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__note_add", event=Event.PostToolUse, tool_input={"body": "inline content"})
    check("mcp ephemeral gate: a clean write does not match", not matches_conditions(spec, clean))


def test_mcp_ephemeral_reference_fires(monkeypatch, tmp_path) -> None:
    """The purge-bound handler warns on an MCP record write and names the attach param."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__doc_add",
        event=Event.PostToolUse,
        tool_input={"title": "Handoff", "when": "w", "body": "full detail in session scratchpad steering-handoff.md"},
        session_dir=tmp_path,
    )
    result = nudge_ephemeral_record_reference(evt)
    check("mcp ephemeral: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("mcp ephemeral: names the attach param", "`attach` param" in result.message, result.message)
        check("mcp ephemeral: names a purge-bound path", "purge-bound" in result.message, result.message)


def redirect_event(tmp_path, command: str, error: str):
    return mock_tool_event(tool="Bash", event=Event.PostToolUseFailure, command=command, error=error, session_dir=tmp_path)


def test_redirect_mapped_tool() -> None:
    check("map: inventory is the 18-tool MCP set", len(CC_NOTES_TOOLS) == 18, str(len(CC_NOTES_TOOLS)))
    check("map: plan add drops the title positional -> plan_add", mapped_tool(["plan", "add", "Ship it", "--approved"]) == "plan_add", repr(mapped_tool(["plan", "add", "Ship it", "--approved"])))
    check("map: plan comment -> plan_comment", mapped_tool(["plan", "comment", "abc", "--body", "hi"]) == "plan_comment")
    check("map: ledger row set -> ledger_row_set", mapped_tool(["ledger", "row", "set", "abc", "--key", "k"]) == "ledger_row_set")
    check("map: ledger row list -> ledger_row_list", mapped_tool(["ledger", "row", "list", "abc"]) == "ledger_row_list")
    check("map: answer search -> answer_search", mapped_tool(["answer", "search", "cache"]) == "answer_search")
    check("map: bare papercut TEXT -> papercut", mapped_tool(["papercut", "the tool broke"]) == "papercut")
    check("map: bare search -> search", mapped_tool(["search", "deploy"]) == "search")
    check("map: bare show -> show", mapped_tool(["show", "abc1234"]) == "show")
    check("map: CLI-only papercut list -> None (not papercut)", mapped_tool(["papercut", "list"]) is None, repr(mapped_tool(["papercut", "list"])))
    check("map: CLI-only runbook add -> None", mapped_tool(["runbook", "add", "Deploy", "--branch", "main"]) is None)
    check("map: CLI-only plan start -> None", mapped_tool(["plan", "start", "abc"]) is None)
    check("map: CLI-only investigation open -> None", mapped_tool(["investigation", "open", "Deadlock", "premise"]) is None)
    check("map: CLI-only task criterion met -> None", mapped_tool(["task", "criterion", "met", "abc"]) is None)
    check("map: operator gc -> None", mapped_tool(["gc"]) is None)
    check("map: operator workflows install -> None", mapped_tool(["workflows", "install", "--dest", "x"]) is None)
    check("map: unknown verb note badverb -> None", mapped_tool(["note", "badverb", "x"]) is None)


def test_redirect_param_hints_by_family() -> None:
    check("hint: plan_comment -> id/body", param_hint("plan_comment") == "key params: id, body", param_hint("plan_comment"))
    check("hint: ledger_row_set -> id/key/fields", param_hint("ledger_row_set") == "key params: id, key, fields", param_hint("ledger_row_set"))
    check("hint: log_append -> id/text/attach", param_hint("log_append") == "key params: id, text, attach", param_hint("log_append"))
    check("hint: note_add -> title/body/anchors/labels", "anchors (commits/paths/dirs/branches)" in param_hint("note_add") and "body" in param_hint("note_add"), param_hint("note_add"))
    check("hint: status (no family) -> default", param_hint("status") == "named params in place of the CLI flags", param_hint("status"))


def test_redirect_target_basename_and_wrappers(tmp_path) -> None:
    err = "Exit code 2\nunknown flag: --branch"

    def tgt(cmd: str):
        return redirect_target(redirect_event(tmp_path, cmd, err))

    check("target: absolute-path head matches by basename", tgt("/opt/homebrew/bin/cc-notes note add x --oops y") == "note_add", repr(tgt("/opt/homebrew/bin/cc-notes note add x --oops y")))
    check("target: ./cc-notes matches by basename", tgt("./cc-notes plan add x --oops y") == "plan_add")
    check("target: ccn shorthand maps", tgt("ccn ledger row set abc --oops") == "ledger_row_set")
    check("target: env wrapper is stripped", tgt("env cc-notes note add x --oops y") == "note_add")
    check("target: env VAR=val assignments are stripped", tgt("env FOO=bar cc-notes note add x --oops") == "note_add")
    check("target: CLI-only command stays unmapped", tgt("cc-notes runbook add x --oops") is None)
    check("target: $(which ...) head stays unmapped", tgt("$(which cc-notes) note add x") is None)
    check("target: a non-cc-notes binary stays unmapped", tgt("git push origin main") is None)


def test_redirect_fires_on_runbook_add_usage_error(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    err = "Exit code 2\nError: unknown flag: --oops\nUsage:\n  cc-notes note add [flags]"
    result = redirect_failed_cc_notes(redirect_event(tmp_path, 'cc-notes note add "Fact" --oops x', err))
    check("redirect: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("redirect: names the note_add tool", "note_add" in result.message, result.message)
        check("redirect: params hint mentions anchors + body", "anchors" in result.message and "body" in result.message, result.message)
        check("redirect: drops the causal 'no flag or arity to get wrong' claim", "arity to get wrong" not in result.message, result.message)
    cli_only = redirect_failed_cc_notes(redirect_event(tmp_path, 'cc-notes runbook add "Deploy" --attach x', err))
    check("redirect: CLI-only runbook add stays silent", cli_only is None, repr(cli_only))


def test_redirect_fires_on_criterion_arity_error(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    err = "Exit code 2\nError: accepts 1 arg(s), received 0"
    result = redirect_failed_cc_notes(redirect_event(tmp_path, "cc-notes ledger row set --key k", err))
    check("redirect arity: names ledger_row_set", result is not None and "ledger_row_set" in result.message, result.message if result else "")
    check("redirect arity: param hint is the ledger_row_set clause", result is not None and "id, key, fields" in result.message, result.message if result else "")


def test_redirect_silent_on_operator_and_no_exit_header(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    gc = redirect_event(tmp_path, "cc-notes gc", "Exit code 2\nunknown flag: --oops")
    check("redirect: operator gc exit-2 stays silent (maps to no tool)", redirect_failed_cc_notes(gc) is None)
    blocked = redirect_event(tmp_path, "cc-notes note add x --oops y", "BLOCKED: a guard tripped")
    check("redirect: a failure with no `Exit code` header stays silent", redirect_failed_cc_notes(blocked) is None)


def test_redirect_dedup_per_shape(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    err = "Exit code 2\nunknown flag: --oops"
    first = redirect_failed_cc_notes(redirect_event(tmp_path, 'cc-notes plan add "Deploy" --oops x', err))
    check("redirect dedup: first fire warns", first is not None and first.action is Action.warn, repr(first))
    again = redirect_failed_cc_notes(redirect_event(tmp_path, 'cc-notes plan add "Other" --oops y', err))
    check("redirect dedup: second same-shape fire is silent", again is None, repr(again))


def test_redirect_target_reads_bash_command(tmp_path) -> None:
    err = "Exit code 2\nunknown flag: --oops"
    hit = redirect_event(tmp_path, "cc-notes log append abc --oops main", err)
    check("target: log append exit-2 -> log_append", redirect_target(hit) == "log_append", repr(redirect_target(hit)))
    exit1 = redirect_event(tmp_path, "cc-notes show abc", "Exit code 1\nnot found")
    check("target: a runtime exit-1 is not a usage error -> None", redirect_target(exit1) is None)


def test_redirect_fires_through_capt_hook_dispatch(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    from captain_hook.dispatch import dispatch

    err = "Exit code 2\nError: unknown flag: --oops\nUsage:\n  cc-notes note add [flags]"
    evt = mock_tool_event(
        tool="Bash",
        event=Event.PostToolUseFailure,
        command='cc-notes note add "T" --oops x',
        error=err,
        session_dir=tmp_path,
    )
    out = dispatch(Event.PostToolUseFailure, evt, tmp_path)
    text = json.dumps(out) if out is not None else ""
    check("dispatch: PostToolUseFailure routes to redirect and fires with note_add", "note_add" in text, text)


def _matches(cond, command: str) -> bool:
    return check_condition(cond, mock_event("PostToolUse", tool="Bash", command=command))


def test_push_commands_match_structurally(monkeypatch) -> None:
    """PUSH_COMMANDS matches git/jj push verb-argv prefixes (incl. compound and global-option-led), not quoted or unrelated commands."""
    truth = {
        "git push": True,
        "jj git push": True,
        "git push --force origin main": True,
        "cd sub && jj git push": True,
        "git status": False,
        "echo 'jj git push'": False,
        "git log --grep 'git push'": False,
        "jj rebase -d main": False,
        "git -c push.default=current push": True,
        "git --no-pager push": True,
        "git -C ../other push": True,
        "jj --no-pager git push": True,
        # A dry-run push publishes nothing, so it must not trigger a cc-notes sync.
        "git push --dry-run": False,
        "git push -n": False,
        "git push -n origin main": False,
        "git -c push.default=current push --dry-run": False,
        "jj git push --dry-run": False,
    }
    for cmd, want in truth.items():
        check(f"PUSH_COMMANDS[{cmd!r}] == {want}", _matches(PUSH_COMMANDS, cmd) == want, f"got {_matches(PUSH_COMMANDS, cmd)}")


def test_commit_commands_match_structurally(monkeypatch) -> None:
    """COMMIT_COMMANDS matches git/jj commit, jj describe, and ccx vcs ship, global options before the verb included — never a quoted line, an unrelated one, or a `--help`."""
    truth = {
        "git commit -m x": True,
        "jj commit -m x": True,
        "jj describe -m x": True,
        "ccx vcs ship -m x": True,
        "cd sub && jj commit": True,
        "jj diff": False,
        "git log": False,
        "echo 'jj commit now'": False,
        "ccx vcs diff": False,
        "git -C ../other commit -m x": True,
        "git --no-pager commit -m x": True,
        "git -c user.name=x commit -m x": True,
        "git -c user.name=x --no-pager commit -m x": True,
        "git --help commit": False,
        # A dry-run commit writes nothing, but `git commit -n` is --no-verify (a real commit),
        # NOT dry-run — only push treats -n as dry-run.
        "git commit --dry-run": False,
        "git commit -n": True,
        "git commit -n -m x": True,
        "git -c user.name=x commit --dry-run": False,
    }
    for cmd, want in truth.items():
        check(f"COMMIT_COMMANDS[{cmd!r}] == {want}", _matches(COMMIT_COMMANDS, cmd) == want, f"got {_matches(COMMIT_COMMANDS, cmd)}")


def test_fetch_merge_commands_match_structurally(monkeypatch) -> None:
    """FETCH_MERGE_COMMANDS matches git merge/pull and jj git fetch, global options before the verb included, not their read-only or quoted neighbors."""
    truth = {
        "git merge feature": True,
        "git pull": True,
        "jj git fetch": True,
        "cd x && jj git fetch": True,
        "git -C ../other merge feature": True,
        "jj -R ../other git fetch": True,
        "git --no-pager merge feature": True,
        "git -c merge.ff=false merge feature": True,
        "git -C ../other log --no-merges": False,
        "git log --no-merges": False,
        "jj git remote list": False,
        "echo 'git merge'": False,
        "git status": False,
    }
    for cmd, want in truth.items():
        check(f"FETCH_MERGE_COMMANDS[{cmd!r}] == {want}", _matches(FETCH_MERGE_COMMANDS, cmd) == want, f"got {_matches(FETCH_MERGE_COMMANDS, cmd)}")


def test_claim_commands_match_structurally(monkeypatch) -> None:
    """CLAIM_COMMANDS fires on cc-notes/ccn task claim|start, global options before the noun included, never on a read or a --help/-h invocation."""
    truth = {
        "cc-notes task claim abc": True,
        "cc-notes task start abc": True,
        "ccn task claim abc": True,
        "ccn task start abc": True,
        "cc-notes task list": False,
        "cc-notes task show abc": False,
        "echo 'cc-notes task claim'": False,
        # A help invocation claims no lease, so it must not fire the lease teach.
        "cc-notes task claim abc --help": False,
        "cc-notes task claim abc -h": False,
        "ccn task start abc --help": False,
        "cc-notes --json task claim abc": True,
        "cc-notes -R ../other task claim abc": True,
    }
    for cmd, want in truth.items():
        check(f"CLAIM_COMMANDS[{cmd!r}] == {want}", _matches(CLAIM_COMMANDS, cmd) == want, f"got {_matches(CLAIM_COMMANDS, cmd)}")


def test_cli_write_matcher(monkeypatch) -> None:
    """CcNotesCliWrite fires on cc-notes state changes (incl. reconcile, papercut, criterion writes, compound) but never on reads."""
    truth = {
        'cc-notes note add "x" --body -': True,
        "cc-notes task done abc": True,
        "cc-notes task criterion add abc c": True,
        "cc-notes reconcile --into main": True,
        # papercut is a bare-noun write: filing a complaint mutates, `papercut list` only reads it back.
        'cc-notes papercut "the search tool returned nothing"': True,
        "cc-notes papercut list": False,
        "cc-notes project complete abc": True,
        "cc-notes sprint activate abc": True,
        "cd sub && cc-notes note edit abc": True,
        # runbook: top-level verbs and step/run mutations write; list/show/history read.
        "cc-notes runbook add x": True,
        "cc-notes runbook edit abc --title y": True,
        "cc-notes runbook archive abc": True,
        "cc-notes runbook step add abc do": True,
        "cc-notes runbook step rm abc s1": True,
        "cc-notes runbook run start abc": True,
        "cc-notes runbook run done abc s1": True,
        "cc-notes runbook run finish abc": True,
        # ledger: every lifecycle verb, the refresh, and row mutations write; list/show/search/history and
        # `row list` read.
        "cc-notes ledger add Stack": True,
        "cc-notes ledger edit abc --title y": True,
        "cc-notes ledger rm abc": True,
        "cc-notes ledger comment abc 'held'": True,
        "cc-notes ledger activate abc": True,
        "cc-notes ledger archive abc": True,
        "cc-notes ledger sync abc --file rows.json --prune": True,
        "cc-notes ledger row set abc --key pr-1 --field state=open": True,
        "cc-notes ledger row rm abc --key pr-1": True,
        "cc-notes ledger list": False,
        "cc-notes ledger show abc": False,
        "cc-notes ledger search stack": False,
        "cc-notes ledger history abc": False,
        "cc-notes ledger row list abc": False,
        # investigation: open (and its `add` alias), timeline growth, verdicts, and finding mutations write;
        # list/show/search/history and `finding list` read.
        "cc-notes investigation open Deadlock premise": True,
        "cc-notes investigation add Deadlock premise": True,
        "cc-notes investigation append abc 'more evidence'": True,
        "cc-notes investigation root-cause abc 'the cause'": True,
        "cc-notes investigation fix abc --commit deadbeef": True,
        "cc-notes investigation confirm abc 'proof'": True,
        "cc-notes investigation exonerate abc 'falsified'": True,
        "cc-notes investigation abandon abc": True,
        "cc-notes investigation reopen abc 'reason'": True,
        "cc-notes investigation edit abc --title y": True,
        "cc-notes investigation rm abc": True,
        "cc-notes investigation finding add abc 'a finding'": True,
        "cc-notes investigation finding confirm abc f1 --why w": True,
        "cc-notes investigation list": False,
        "cc-notes investigation show abc": False,
        "cc-notes investigation search deadlock": False,
        "cc-notes investigation history abc": False,
        "cc-notes investigation finding list abc": False,
        # the `ccn` shorthand is the same binary, so it writes just like cc-notes.
        'ccn note add "x" --body -': True,
        "ccn task done abc": True,
        "ccn reconcile --into main": True,
        "cc-notes note list --json": False,
        "cc-notes task criterion list abc": False,
        "cc-notes task show abc": False,
        "cc-notes runbook list": False,
        "cc-notes runbook show abc": False,
        "cc-notes runbook history abc": False,
        "cc-notes runbook step list abc": False,
        "cc-notes runbook run list abc": False,
        "cc-notes runbook run show abc": False,
        "cc-notes status": False,
        "cc-notes sync": False,
        "echo 'cc-notes note add'": False,
        # help/dry-run legs write nothing, so they never sync.
        "cc-notes note add x --help": False,
        "cc-notes task done abc -h": False,
        "cc-notes reconcile --dry-run": False,
        "cc-notes reconcile --dry-run --into main": False,
        "ccn task done abc --help": False,
    }
    for cmd, want in truth.items():
        check(f"CcNotesCliWrite[{cmd!r}] == {want}", _matches(CcNotesCliWrite(), cmd) == want, f"got {_matches(CcNotesCliWrite(), cmd)}")


def test_mcp_write_matcher(monkeypatch) -> None:
    """CcNotesMcpWrite fires on every cc-notes MCP tool whose suffix is not a known reader (fails open on the unknown)."""
    def w(tool: str) -> bool:
        return check_condition(CcNotesMcpWrite(), mock_event("PostToolUse", tool=tool))

    P = MCP_TOOL_PREFIX
    truth = {
        P + "note_add": True,
        P + "task_done": True,
        P + "task_criterion_met": True,
        P + "doc_supersede": True,
        P + "reconcile": True,
        P + "project_complete": True,
        P + "sprint_activate": True,
        P + "runbook_add": True,
        P + "runbook_step_add": True,
        P + "runbook_run_start": True,
        P + "runbook_run_done": True,
        P + "runbook_run_finish": True,
        P + "ledger_add": True,
        P + "ledger_edit": True,
        P + "ledger_rm": True,
        P + "ledger_comment": True,
        P + "ledger_activate": True,
        P + "ledger_archive": True,
        P + "ledger_sync": True,
        P + "ledger_row_set": True,
        P + "ledger_row_rm": True,
        P + "ledger_list": False,
        P + "ledger_show": False,
        P + "ledger_search": False,
        P + "ledger_row_list": False,
        P + "investigation_open": True,
        P + "investigation_append": True,
        P + "investigation_finding_add": True,
        P + "investigation_confirm": True,
        P + "investigation_rm": True,
        P + "investigation_edit": True,
        P + "papercut": True,
        P + "papercut_list": False,
        P + "note_list": False,
        P + "task_criterion_list": False,
        P + "task_show": False,
        P + "runbook_list": False,
        P + "runbook_show": False,
        P + "investigation_list": False,
        P + "investigation_show": False,
        P + "investigation_search": False,
        P + "investigation_finding_list": False,
        P + "status": False,
        P + "search": False,
        P + "show": False,
        P + "sync": False,
        P + "blame": False,
        P + "attachment_get": False,
        "Edit": False,
        "Bash": False,
    }
    for tool, want in truth.items():
        check(f"CcNotesMcpWrite[{tool!r}] == {want}", w(tool) == want, f"got {w(tool)}")


def test_mcp_reconcile_dry_run_is_not_a_write(monkeypatch) -> None:
    """An MCP reconcile with dry_run set only reports the plan (tools_repo.go), so it is not a sync trigger."""
    def w(dry_run: object) -> bool:
        tool_input = {} if dry_run is None else {"dry_run": dry_run}
        evt = mock_tool_event(tool=MCP_TOOL_PREFIX + "reconcile", event=Event.PostToolUse, tool_input=tool_input)
        return check_condition(CcNotesMcpWrite(), evt)

    check("mcp reconcile dry_run=True is not a write", w(True) is False, repr(w(True)))
    check("mcp reconcile dry_run=False is a write", w(False) is True, repr(w(False)))
    check("mcp reconcile without dry_run is a write", w(None) is True, repr(w(None)))


def test_sync_after_push_syncs_silently(monkeypatch, tmp_path) -> None:
    """A jj/git push funnels through auto_sync: exactly one cc-notes sync, and no confirmation."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = mock_event("PostToolUse", tool="Bash", command="jj git push", session_dir=tmp_path)
    _session_repo(monkeypatch, tmp_path)
    monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
    cli, calls = recording_cli({("sync",): "ok"})
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    check("push-sync: returns nothing", sync_after_ref_move(evt) is None)
    check("push-sync: exactly one sync ran", _calls_of(calls, "sync") == [0], repr(calls))
    check("push-sync: the next event is silent", surface_sync_failures(_next_event(tmp_path)) is None)


def test_ledger_writes_sync_and_ledger_reads_do_not(monkeypatch, tmp_path) -> None:
    """A CLI or MCP ledger write runs the background sync; a ledger MCP read never matches the sync hook."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    from captain_hook.conditions import matches_conditions

    for i, command in enumerate(("cc-notes ledger sync abc --file rows.json", "cc-notes ledger row set abc --key pr-1 --field state=open")):
        session = tmp_path / f"cli{i}"
        session.mkdir()
        evt = mock_event("PostToolUse", tool="Bash", command=command, session_dir=session)
        _session_repo(monkeypatch, session)
        monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
        cli, calls = recording_cli({("sync",): "ok"})
        monkeypatch.setattr(evt.ctx, "call_cli", cli)
        check(f"ledger write {command!r}: the sync hook matches", matches_conditions(_spec_for(sync_after_record_write), evt))
        sync_after_record_write(evt)
        check(f"ledger write {command!r}: a sync ran", _calls_of(calls, "sync") == [0], repr(calls))

    for tool in ("ledger_list", "ledger_show", "ledger_search", "ledger_row_list"):
        evt = mock_tool_event(tool=MCP_TOOL_PREFIX + tool, event=Event.PostToolUse, tool_input={"id": "abc"}, session_dir=tmp_path / "reads")
        check(f"ledger read {tool}: the sync hook does not match", not matches_conditions(_spec_for(sync_after_record_write), evt))
    write = mock_tool_event(tool=MCP_TOOL_PREFIX + "ledger_sync", event=Event.PostToolUse, tool_input={"id": "abc"}, session_dir=tmp_path / "mcp")
    check("ledger write ledger_sync: the sync hook matches", matches_conditions(_spec_for(sync_after_record_write), write))


def test_mcp_write_triggers_sync(monkeypatch, tmp_path) -> None:
    """A cc-notes MCP write tool call auto-syncs the SESSION repo (command_line is None), silently.

    MCP writes always target the session repo, so the cross-repo reshape must leave this path unchanged.
    The wired-remotes probe is stubbed to zero wired so do_sync stays on the byte-identical bare sync.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = mock_tool_event(tool=MCP_TOOL_PREFIX + "note_add", event=Event.PostToolUse, tool_input={"title": "x"}, session_dir=tmp_path)
    _session_repo(monkeypatch, tmp_path)
    monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
    cli, calls = recording_cli({("sync",): "ok"})
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    check("mcp-write sync: returns nothing", sync_after_record_write(evt) is None)
    check("mcp-write sync: exactly one sync ran", _calls_of(calls, "sync") == [0], repr(calls))


def test_jj_commit_and_describe_trigger_background_sync(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    for i, cmd in enumerate(("jj commit -m x", "jj describe -m x", "ccx vcs ship -m x")):
        sub = tmp_path / f"s{i}"
        sub.mkdir()
        evt = commit_event(sub, monkeypatch, command=cmd)
        sync_after_ref_move(evt)
        check(f"a sync ran for {cmd!r}", _calls_of(evt._sync_calls, "sync") == [0], repr(evt._sync_calls))


def test_write_sync_still_once_per_turn(monkeypatch, tmp_path) -> None:
    """A commit and a cc-notes MCP write in the SAME turn issue exactly one cc-notes sync total."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    cli, calls = recording_cli({("sync",): "ok"})
    commit = commit_event(tmp_path, monkeypatch)
    monkeypatch.setattr(commit.ctx, "call_cli", cli)  # share the single recorder across both handlers
    sync_after_ref_move(commit)
    write = mock_tool_event(tool=MCP_TOOL_PREFIX + "note_add", event=Event.PostToolUse, tool_input={"title": "x"}, session_dir=tmp_path)
    monkeypatch.setattr(write.ctx, "call_cli", cli)
    monkeypatch.setattr(write.ctx, "git", repo_git({_CONFIG_KEY: None}))
    sync_after_record_write(write)
    check("write-once: exactly one sync across the turn", len(_calls_of(calls, "sync")) == 1, repr(calls))


_FER_KEY = ("for-each-ref", "--format=%(refname) %(objectname)", "refs/cc-notes/", "refs/cc-notes-sync/")


def _session_end_event(tmp_path, monkeypatch, *, for_each_ref, wired=("origin",), sync="ok", raises=None):
    """A SessionEnd event with the for-each-ref dirty probe, the wired-remotes probe, and a sync CLI stubbed.

    ``wired`` is the set of cc-notes-wired remotes the dirty check buckets tracking refs under and that
    ``do_sync`` fans out over (each syncs via ``--remote <r>``). The recording sync CLI answers each
    wired remote's argv, so ``_sync_runs`` counts the fan-out regardless of remote.
    """
    evt = mock_event("SessionEnd", reason="other", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "git", stub_git({_FER_KEY: for_each_ref, _CONFIG_KEY: _wired(*wired)}))
    sync_map = {("sync", "--remote", r): sync for r in wired} if sync is not None else None
    cli, calls = recording_cli(sync_map, raises=raises)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    return evt, calls


def test_session_end_syncs_when_ref_dirty(monkeypatch, tmp_path) -> None:
    """A local ref whose sha differs from its tracking copy is dirty — SessionEnd pushes exactly once."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = "refs/cc-notes/notes/abc aaa\nrefs/cc-notes-sync/origin/notes/abc bbb\n"
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out)
    sync_at_session_end(evt)
    check("session-end dirty: exactly one sync ran", _sync_runs(calls) == [0], repr(calls))


def test_session_end_syncs_when_tracking_missing(monkeypatch, tmp_path) -> None:
    """A local ref with no tracking counterpart (never synced) is dirty — SessionEnd pushes it."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = "refs/cc-notes/notes/abc aaa\n"
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out)
    sync_at_session_end(evt)
    check("session-end tracking-missing: exactly one sync ran", _sync_runs(calls) == [0], repr(calls))


def test_session_end_skips_when_clean(monkeypatch, tmp_path) -> None:
    """Every local ref matches its tracking sha — clean, so SessionEnd never syncs."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = "refs/cc-notes/notes/abc aaa\nrefs/cc-notes-sync/origin/notes/abc aaa\n"
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out)
    sync_at_session_end(evt)
    check("session-end clean: no sync ran", _sync_runs(calls) == [], repr(calls))


def test_session_end_skips_when_no_local_refs(monkeypatch, tmp_path) -> None:
    """A repo with no local cc-notes refs (empty for-each-ref) reads clean — no sync."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref="")
    sync_at_session_end(evt)
    check("session-end no-local: no sync ran", _sync_runs(calls) == [], repr(calls))


def test_session_end_skips_when_tracking_only(monkeypatch, tmp_path) -> None:
    """A tracking-only ref (remote ahead, no local) is no push moment — clean, no sync."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = "refs/cc-notes-sync/origin/notes/abc bbb\n"
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out)
    sync_at_session_end(evt)
    check("session-end tracking-only: no sync ran", _sync_runs(calls) == [], repr(calls))


def test_session_end_skips_when_git_fails(monkeypatch, tmp_path) -> None:
    """A git failure (for-each-ref returns None) reads clean — SessionEnd stays silent, no sync."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=None)
    sync_at_session_end(evt)
    check("session-end git-fail: no sync ran", _sync_runs(calls) == [], repr(calls))


def test_session_end_silent_on_sync_failure(monkeypatch, tmp_path) -> None:
    """A dirty ref whose sync raises (rejected push / timeout / missing binary) returns None and never raises."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = "refs/cc-notes/notes/abc aaa\n"
    recording_popen(monkeypatch)
    for exc in (
        subprocess.CalledProcessError(1, ["cc-notes", "sync"], stderr="! [rejected] non-fast-forward\n"),
        subprocess.TimeoutExpired(cmd="cc-notes sync", timeout=15),
        FileNotFoundError("cc-notes"),
    ):
        evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out, sync=None, raises={("sync", "--remote", "origin"): exc})
        try:
            result = sync_at_session_end(evt)
            ok = result is None and _sync_runs(calls) == [0]
        except Exception as e:  # noqa: BLE001 — the point of the test is that it must not raise
            ok = False
            check(f"session-end must not raise on {type(exc).__name__}", False, repr(e))
            continue
        check(f"session-end silent on {type(exc).__name__}: attempted the sync, returned None", ok, repr(calls))


def test_cc_notes_refs_dirty_maps_suffix_exactly(monkeypatch, tmp_path) -> None:
    """The dirty check keys on the ref suffix, so a same-suffix sha mismatch is dirty while distinct suffixes stay independent."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    # Two suffixes: tasks/main matches (clean), notes/x differs (dirty) -> overall dirty.
    out = (
        "refs/cc-notes/tasks/main aaa\n"
        "refs/cc-notes-sync/origin/tasks/main aaa\n"
        "refs/cc-notes/notes/x ccc\n"
        "refs/cc-notes-sync/origin/notes/x ddd\n"
    )
    evt = mock_event("SessionEnd", reason="other", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "git", stub_git({_FER_KEY: out, _CONFIG_KEY: _wired("origin")}))
    check("dirty check: one differing suffix makes the repo dirty", cc_notes_refs_dirty(evt, records_git(evt)) is True)


def _remotes(monkeypatch, tmp_path, config_out) -> list[str]:
    """Run ``wired_remotes`` against a ``git config --get-regexp`` payload stub."""
    evt = mock_event("PostToolUse", tool="Bash", command="cc-notes note add x", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "git", stub_git({_CONFIG_KEY: config_out}))
    return wired_remotes(evt, ())


def test_wired_remotes_parses_origin(monkeypatch, tmp_path) -> None:
    """A single origin whose fetch refspec is the cc-notes tracking spec is the sole wired remote."""
    got = _remotes(monkeypatch, tmp_path, _wired("origin"))
    check("wired: origin parsed", got == ["origin"], repr(got))


def test_wired_remotes_multiple_config_order(monkeypatch, tmp_path) -> None:
    """Two wired remotes are returned in git-config order."""
    got = _remotes(monkeypatch, tmp_path, _wired("origin", "upstream"))
    check("wired: config order preserved", got == ["origin", "upstream"], repr(got))


def test_wired_remotes_ignores_unrelated_refspecs(monkeypatch, tmp_path) -> None:
    """A remote wired only for refs/heads is not cc-notes-wired; origin's heads line doesn't double-count it."""
    cfg = (
        "remote.origin.fetch +refs/heads/*:refs/remotes/origin/*\n"
        "remote.origin.fetch +refs/cc-notes/*:refs/cc-notes-sync/origin/*\n"
        "remote.backup.fetch +refs/heads/*:refs/remotes/backup/*\n"
    )
    got = _remotes(monkeypatch, tmp_path, cfg)
    check("wired: unrelated refspecs ignored, no dupes", got == ["origin"], repr(got))


def test_wired_remotes_counts_pre_fix_form(monkeypatch, tmp_path) -> None:
    """The pre-fix same-namespace refspec (+refs/cc-notes/*:refs/cc-notes/*) still counts as wired."""
    got = _remotes(monkeypatch, tmp_path, "remote.origin.fetch +refs/cc-notes/*:refs/cc-notes/*\n")
    check("wired: pre-fix form counted", got == ["origin"], repr(got))


def test_wired_remotes_dotted_remote_name(monkeypatch, tmp_path) -> None:
    """A remote name containing dots is parsed whole (strip only the remote./.fetch bookends)."""
    got = _remotes(monkeypatch, tmp_path, "remote.my.fork.fetch +refs/cc-notes/*:refs/cc-notes-sync/my.fork/*\n")
    check("wired: dotted remote name", got == ["my.fork"], repr(got))


def test_wired_remotes_empty_on_git_failure(monkeypatch, tmp_path) -> None:
    """A git failure (config returns None) reads as zero wired remotes."""
    got = _remotes(monkeypatch, tmp_path, None)
    check("wired: git failure -> []", got == [], repr(got))


def _do_sync_event(monkeypatch, tmp_path, *, wired, mapping=None, raises=None):
    """A do_sync event with the wired-remotes probe and a recording sync CLI stubbed."""
    evt = mock_event("PostToolUse", tool="Bash", command="cc-notes note add x", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "git", stub_git({_CONFIG_KEY: _wired(*wired)}))
    cli, calls = recording_cli(mapping, raises=raises)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    return evt, calls


def test_do_sync_syncs_each_wired_remote(monkeypatch, tmp_path) -> None:
    """Two wired remotes each get a `cc-notes sync --remote <r>`, in config order."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _do_sync_event(
        monkeypatch, tmp_path, wired=("origin", "upstream"),
        mapping={("sync", "--remote", "origin"): "ok", ("sync", "--remote", "upstream"): "ok"},
    )
    outcome = do_sync(evt, records_git(evt))
    check("do_sync: origin then upstream via --remote",
          _calls_of(calls, "sync", "--remote", "origin") == [0] and _calls_of(calls, "sync", "--remote", "upstream") == [1], repr(calls))
    check("do_sync: multi-remote success is synced with no line", outcome == [("origin", True, None), ("upstream", True, None)], repr(outcome))


def test_do_sync_zero_wired_falls_back_bare(monkeypatch, tmp_path) -> None:
    """No wired remote falls back to a bare `cc-notes sync` (no --remote)."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _do_sync_event(monkeypatch, tmp_path, wired=(), mapping={("sync",): "ok"})
    outcome = do_sync(evt, records_git(evt))
    check("do_sync: bare sync when zero wired", calls == [("cc-notes", "sync")], repr(calls))
    check("do_sync: bare success is synced with no line", outcome == [("", True, None)], repr(outcome))


def test_do_sync_single_wired_uses_remote(monkeypatch, tmp_path) -> None:
    """A single wired remote syncs via --remote, and success yields no line."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _do_sync_event(monkeypatch, tmp_path, wired=("origin",), mapping={("sync", "--remote", "origin"): "ok"})
    outcome = do_sync(evt, records_git(evt))
    check("do_sync: single wired uses --remote", calls == [("cc-notes", "sync", "--remote", "origin")], repr(calls))
    check("do_sync: success is synced with no line", outcome == [("origin", True, None)], repr(outcome))


def test_do_sync_multi_remote_failure_names_remote(monkeypatch, tmp_path) -> None:
    """A genuine push rejection on one of several remotes names that remote in the failure line."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _do_sync_event(
        monkeypatch, tmp_path, wired=("origin", "upstream"),
        mapping={("sync", "--remote", "origin"): "ok"},
        raises={("sync", "--remote", "upstream"): _rejected("! [rejected] non-fast-forward\n")},
    )
    line = next(o.failure for o in do_sync(evt, records_git(evt)) if o.failure)
    check(
        "do_sync: failure names the exact per-remote retry",
        line is not None and "cc-notes sync failed" in line and "`cc-notes sync --remote upstream`" in line,
        repr(line),
    )


def test_do_sync_partial_failure_warns(monkeypatch, tmp_path) -> None:
    """When one remote succeeds and another genuinely fails, the failure line names the failed remote."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt, calls = _do_sync_event(
        monkeypatch, tmp_path, wired=("origin", "upstream"),
        mapping={("sync", "--remote", "origin"): "ok"},
        raises={("sync", "--remote", "upstream"): _rejected("! [rejected] non-fast-forward\n")},
    )
    line = next(o.failure for o in do_sync(evt, records_git(evt)) if o.failure)
    check("do_sync: partial failure warns", line is not None and "cc-notes sync failed" in line and "Synced cc-notes refs." not in line, repr(line))
    check("do_sync: both remotes were attempted", len(_sync_runs(calls)) == 2, repr(calls))


def test_session_end_dirty_when_one_wired_remote_lags(monkeypatch, tmp_path) -> None:
    """Two wired remotes, one lagging: the repo reads dirty and SessionEnd fans the sync over both."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = (
        "refs/cc-notes/notes/x aaa\n"
        "refs/cc-notes-sync/origin/notes/x aaa\n"
        "refs/cc-notes-sync/upstream/notes/x bbb\n"
    )
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out, wired=("origin", "upstream"))
    sync_at_session_end(evt)
    check("session-end multi lag: a sync ran", _sync_runs(calls) != [], repr(calls))


def test_session_end_clean_when_all_wired_remotes_match(monkeypatch, tmp_path) -> None:
    """Two wired remotes both current: clean, so SessionEnd never syncs."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = (
        "refs/cc-notes/notes/x aaa\n"
        "refs/cc-notes-sync/origin/notes/x aaa\n"
        "refs/cc-notes-sync/upstream/notes/x aaa\n"
    )
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out, wired=("origin", "upstream"))
    sync_at_session_end(evt)
    check("session-end multi match: no sync ran", _sync_runs(calls) == [], repr(calls))


def test_session_end_non_origin_only_remote_clean(monkeypatch, tmp_path) -> None:
    """A repo wired to only a non-origin remote reads its tracking under that remote — clean, no false sync.

    This pins the bug the old hard-coded refs/cc-notes-sync/origin/ prefix caused: an upstream-only repo's
    tracking refs were invisible, so the backstop saw every local ref as untracked and synced every session.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    out = "refs/cc-notes/notes/x aaa\nrefs/cc-notes-sync/upstream/notes/x aaa\n"
    evt, calls = _session_end_event(tmp_path, monkeypatch, for_each_ref=out, wired=("upstream",))
    sync_at_session_end(evt)
    check("session-end upstream-only: no false sync", _sync_runs(calls) == [], repr(calls))


def _targets(cmd: str, base: str | None) -> list[str | None]:
    return command_dirs(Cmd(parse_command_line(cmd), raw=cmd, cwd=Path(base) if base else None), base, is_cc_notes_write)


def test_write_targets(tmp_path) -> None:
    base = tmp_path.resolve() / "session"
    other = tmp_path.resolve() / "other"
    (base / "sub").mkdir(parents=True)
    (other / "inner").mkdir(parents=True)
    b, o = str(base), str(other)
    check("targets: an absolute -R replaces the dir", _targets(f"cc-notes -R {o} note add x", b) == [o])
    check("targets: a relative --repo joins the cd walk", _targets(f"cd {o} && cc-notes note add x --repo=inner", b) == [f"{o}/inner"])
    check("targets: a -R read is not a write", _targets(f"cc-notes -R {o} note list", b) == [])
    check("targets: no cd -> base", _targets("cc-notes note add x", b) == [b])
    check("targets: absolute cd", _targets(f"cd {o} && cc-notes note add x", b) == [o])
    check("targets: relative cd joins base", _targets("cd sub && cc-notes note add x", b) == [f"{b}/sub"])
    check("targets: chained cds compose", _targets(f"cd {o} && cd inner && cc-notes note add x", b) == [f"{o}/inner"])
    check("targets: a cd after the write doesn't move it", _targets(f"cc-notes note add x && cd {o}", b) == [b])
    check("targets: two writes in distinct dirs", _targets(f"cc-notes note add a && cd {o} && cc-notes note add b", b) == [b, o])
    check("targets: an unresolvable cd leaves the walk at base", _targets('cd "$(mktemp -d)" && cc-notes note add x', b) == [b])
    check("targets: an absolute cd resolves even with no base", _targets(f"cd {o} && cc-notes note add x", None) == [o])
    check("targets: a relative cd with no base is unresolvable", _targets("cd sub && cc-notes note add x", None) == [None])


def _cross_event(tmp_path, monkeypatch, *, command, base, run_raises=None):
    """A record-write Bash event with the session repo at ``base`` (via CLAUDE_PROJECT_DIR).

    ``base=None`` models an unknown session base (``resolve_project_dir`` returns None). Stubs the
    session-repo sync (``call_cli`` -> ``evt._cli_calls``) and the cross-repo sync
    (``workflow.subprocess.run`` -> ``evt._run_calls`` recording ``(argv, kwargs)``). The wired-remotes
    probe reads zero wired, so the session path stays on the bare `cc-notes sync`.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    evt = mock_event("PostToolUse", tool="Bash", command=command, session_dir=tmp_path)
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: None if base is None else str(base))
    monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
    cli, cli_calls = recording_cli({("sync",): "ok"})
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    run, run_calls = recording_run(raises=run_raises)
    monkeypatch.setattr(workflow.subprocess, "run", run)
    evt._cli_calls = cli_calls  # type: ignore[attr-defined]
    evt._run_calls = run_calls  # type: ignore[attr-defined]
    evt._popen_calls = recording_popen(monkeypatch)  # type: ignore[attr-defined]
    return evt


def test_cross_repo_write_syncs_target_dir(monkeypatch, tmp_path) -> None:
    """A `cd <other> && cc-notes note add` syncs the OTHER repo via subprocess.run in that dir, not the session repo."""
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {other} && cc-notes note add x", base=base)
    sync_after_record_write(evt)
    check("cross write: exactly one cross subprocess.run", len(evt._run_calls) == 1, repr(evt._run_calls))
    argv, kw = evt._run_calls[0]
    check("cross write: bare `cc-notes sync` argv", argv == ("cc-notes", "sync"), repr(argv))
    check("cross write: ran in the target dir", kw["cwd"] == str(other.resolve()), repr(kw))
    check(
        "cross write: production kwargs are exact",
        (kw["check"], kw["capture_output"], kw["text"], kw["timeout"]) == (True, True, True, 15),
        repr(kw),
    )
    check("cross write: env is os.environ with the install dirs on PATH", kw["env"] == os.environ | {"PATH": common.cc_notes_search_path()}, repr(kw["env"]))
    check("cross write: the session repo was not synced", _calls_of(evt._cli_calls, "sync") == [], repr(evt._cli_calls))


def test_cross_repo_investigation_write_syncs_target_dir(monkeypatch, tmp_path) -> None:
    """refA#1: a `cd <other> && cc-notes investigation open` is classified as a write, so the FOREIGN repo
    is synced in that dir — the case the session-end backstop (session repo only) can't cover."""
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {other} && cc-notes investigation open Deadlock premise", base=base)
    sync_after_record_write(evt)
    check("cross investigation: exactly one cross subprocess.run", len(evt._run_calls) == 1, repr(evt._run_calls))
    argv, kw = evt._run_calls[0]
    check("cross investigation: bare `cc-notes sync` argv", argv == ("cc-notes", "sync"), repr(argv))
    check("cross investigation: ran in the target dir", kw["cwd"] == str(other.resolve()), repr(kw))
    check("cross investigation: the session repo was not synced", _calls_of(evt._cli_calls, "sync") == [], repr(evt._cli_calls))


def test_cross_repo_failure_names_dir(monkeypatch, tmp_path) -> None:
    """A genuine failure in the foreign repo surfaces a dir-named retry hint on the next event."""
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {other} && cc-notes note add x", base=base, run_raises=_rejected("! [rejected] non-fast-forward\n"))
    sync_after_record_write(evt)
    result = surface_sync_failures(_next_event(tmp_path))
    check("cross fail: names the dir in the retry hint", result is not None and f"cc-notes sync failed in {other.resolve()}" in (result.message or ""), repr(result))


def test_cross_repo_remote_not_configured_silent(monkeypatch, tmp_path) -> None:
    """A foreign repo with no remote is benign — the sync was attempted but no line surfaces."""
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    err = subprocess.CalledProcessError(1, ["cc-notes", "sync"], stderr="remote not configured\n")
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {other} && cc-notes note add x", base=base, run_raises=err)
    sync_after_record_write(evt)
    check("cross no-remote: silent (no warn)", surface_sync_failures(_next_event(tmp_path)) is None)
    check("cross no-remote: the sync was attempted in the dir", _run_dirs(evt._run_calls) == [str(other.resolve())], repr(evt._run_calls))


def test_cross_repo_timeout_silent(monkeypatch, tmp_path) -> None:
    """A foreign sync that times out is silent — no fabricated failure line."""
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {other} && cc-notes note add x", base=base, run_raises=subprocess.TimeoutExpired(cmd="cc-notes sync", timeout=15))
    sync_after_record_write(evt)
    check("cross timeout: silent", surface_sync_failures(_next_event(tmp_path)) is None)
    handed_off = [(argv, kw["cwd"], kw["start_new_session"]) for argv, kw in evt._popen_calls]
    check("cross timeout: a detached sync finishes in the foreign dir", handed_off == [(("cc-notes", "sync"), str(other.resolve()), True)], repr(handed_off))


def test_cross_repo_subdir_of_session_uses_session_path(monkeypatch, tmp_path) -> None:
    """A `cd <session>/sub` write is inside the session repo — it syncs the session repo, not cross."""
    base = tmp_path / "session"
    sub = base / "sub"
    sub.mkdir(parents=True)
    _repo(base)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {sub} && cc-notes note add x", base=base)
    sync_after_record_write(evt)
    check("subdir: session sync via call_cli", _calls_of(evt._cli_calls, "sync") == [0], repr(evt._cli_calls))
    check("subdir: no cross subprocess.run", evt._run_calls == [], repr(evt._run_calls))


def test_cross_repo_unresolvable_falls_back_to_session(monkeypatch, tmp_path) -> None:
    """An unresolvable cd target (a command substitution) falls back to syncing the session repo."""
    base = tmp_path / "session"
    _repo(base)
    evt = _cross_event(tmp_path, monkeypatch, command='cd "$(mktemp -d)" && cc-notes note add x', base=base)
    sync_after_record_write(evt)
    check("unresolvable: session sync ran", _calls_of(evt._cli_calls, "sync") == [0], repr(evt._cli_calls))
    check("unresolvable: no cross subprocess.run", evt._run_calls == [], repr(evt._run_calls))


def test_cross_repo_none_base_absolute_cd_is_cross(monkeypatch, tmp_path) -> None:
    """An unknown session base (resolve_project_dir None) + an absolute cd to a real dir is a CROSS sync:
    the write's directory is known exactly, so it syncs THAT repo, not the session repo."""
    other = tmp_path / "other"
    _repo(other)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {other} && cc-notes note add x", base=None)
    sync_after_record_write(evt)
    check("none-base absolute cd: cross sync in the target dir", _run_dirs(evt._run_calls) == [str(other.resolve())], repr(evt._run_calls))
    check("none-base absolute cd: session repo not synced", _calls_of(evt._cli_calls, "sync") == [], repr(evt._cli_calls))


def test_cross_repo_nonexistent_dir_falls_back_to_session(monkeypatch, tmp_path) -> None:
    """A cd target that resolves but is not a real directory (a failed `cd /missing`) falls back to a
    session sync — the write actually landed in the session repo."""
    base = tmp_path / "session"
    _repo(base)
    missing = tmp_path / "missing"  # never created
    evt = _cross_event(tmp_path, monkeypatch, command=f"cd {missing} && cc-notes note add x", base=base)
    sync_after_record_write(evt)
    check("missing-dir: session sync ran", _calls_of(evt._cli_calls, "sync") == [0], repr(evt._cli_calls))
    check("missing-dir: no cross subprocess.run", evt._run_calls == [], repr(evt._run_calls))


def test_cross_repo_and_session_write_same_turn_syncs_both(monkeypatch, tmp_path) -> None:
    """A session write and a foreign write in ONE command sync BOTH repos (distinct once slots)."""
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    evt = _cross_event(tmp_path, monkeypatch, command=f"cc-notes note add a ; cd {other} && cc-notes note add b", base=base)
    sync_after_record_write(evt)
    check("both: session sync via call_cli", _calls_of(evt._cli_calls, "sync") == [0], repr(evt._cli_calls))
    check("both: cross sync via subprocess.run in the target dir", _run_dirs(evt._run_calls) == [str(other.resolve())], repr(evt._run_calls))


def test_cross_repo_once_per_turn_per_target(monkeypatch, tmp_path) -> None:
    """Two writes to the SAME foreign repo in one turn sync it exactly once (its own once slot)."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    cli, _cli_calls = recording_cli({("sync",): "ok"})
    run, run_calls = recording_run()
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: str(base))
    for _ in range(2):
        evt = mock_event("PostToolUse", tool="Bash", command=f"cd {other} && cc-notes note add x", session_dir=tmp_path)
        monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
        monkeypatch.setattr(evt.ctx, "call_cli", cli)
        monkeypatch.setattr(workflow.subprocess, "run", run)
        sync_after_record_write(evt)
    check("once-per-target: exactly one cross sync across the turn", len(run_calls) == 1, repr(run_calls))


def test_push_in_other_repo_syncs_that_repo(monkeypatch, tmp_path) -> None:
    """A `cd <other> && git push` syncs the repo the push ran in, never the session repo."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    evt = mock_event("PostToolUse", tool="Bash", command=f"cd {other} && git push", session_dir=tmp_path)
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: str(base))
    monkeypatch.setattr(evt.ctx, "git", repo_git({_CONFIG_KEY: None}))
    cli, cli_calls = recording_cli({("sync",): "ok"})
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    run, run_calls = recording_run()
    monkeypatch.setattr(workflow.subprocess, "run", run)
    sync_after_ref_move(evt)
    check("push scope: no session sync", _calls_of(cli_calls, "sync") == [], repr(cli_calls))
    check("push scope: the other repo synced in its dir", _run_dirs(run_calls) == [str(other.resolve())], repr(run_calls))


def test_merge_in_other_repo_reconciles_and_syncs_that_repo(monkeypatch, tmp_path) -> None:
    """A merge behind `cd <other> &&`, `git -C <other>`, or `jj -R <other>` reconciles onto that repo's branch and syncs that repo."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    base, other = tmp_path / "session", tmp_path / "other"
    _repo(base); _repo(other)
    real = str(other.resolve())
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: str(base))
    for i, command in enumerate((f"cd {other} && git merge feature/x", f"git -C {other} merge feature/x", f"jj -R {other} git fetch")):
        session = tmp_path / f"state{i}"
        session.mkdir()
        evt = mock_event("PostToolUse", tool="Bash", command=command, session_dir=session)
        monkeypatch.setattr(evt.ctx, "git", repo_git({("-C", real, "rev-parse", "--abbrev-ref", "HEAD"): "topic", _CONFIG_KEY: None}))
        cli, cli_calls = recording_cli({("-R", real, "reconcile", "--into", "topic"): "ok", ("sync",): "ok"})
        monkeypatch.setattr(evt.ctx, "call_cli", cli)
        run, run_calls = recording_run()
        monkeypatch.setattr(workflow.subprocess, "run", run)
        reconcile_after_merge(evt)
        check(f"merge target {command!r}: reconciled the other repo's branch", ("cc-notes", "-R", real, "reconcile", "--into", "topic") in cli_calls, repr(cli_calls))
        check(f"merge target {command!r}: no session sync", _calls_of(cli_calls, "sync") == [], repr(cli_calls))
        check(f"merge target {command!r}: synced the other repo in its dir", _run_dirs(run_calls) == [real], repr(run_calls))


_REAL_RUN = subprocess.run


def real_git(cwd: Path):
    """An ``evt.ctx.git`` running real git in ``cwd``: stdout, or None when git fails, the helper's fail-closed contract.

    It holds the unpatched ``subprocess.run``, so a test may still stub ``workflow.subprocess.run``.
    """

    def _git(*args: str) -> str | None:
        done = _REAL_RUN(["git", *args], cwd=cwd, capture_output=True, text=True, check=False)
        return done.stdout if done.returncode == 0 else None

    return _git


def _bound_checkout(tmp_path: Path) -> Path:
    """A checkout on ``topic`` bound to a records backend that holds a never-synced record and wires origin.

    The checkout itself holds no records and no remotes; the binding is the canonical
    ``cc-notes.storage`` wire form ``cc-notes storage bind`` publishes in the checkout's common config.
    """
    backend, checkout = tmp_path / "backend", tmp_path / "checkout"
    for repo, branch in ((backend, "main"), (checkout, "topic")):
        _REAL_RUN(["git", "init", "-q", "-b", branch, str(repo)], check=True)
        _REAL_RUN(
            ["git", "-C", str(repo), "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false",
             "commit", "-q", "--no-verify", "--allow-empty", "-m", "c"],
            check=True,
        )
    _REAL_RUN(["git", "-C", str(backend), "update-ref", "refs/cc-notes/notes/x", "HEAD"], check=True)
    _REAL_RUN(["git", "-C", str(backend), "config", "remote.origin.fetch", "+refs/cc-notes/*:refs/cc-notes-sync/origin/*"], check=True)
    common_dir = (backend / ".git").resolve()
    stat = common_dir.stat()
    binding = json.dumps({"version": 1, "commonDir": str(common_dir), "device": stat.st_dev, "inode": stat.st_ino})
    _REAL_RUN(["git", "-C", str(checkout), "config", "cc-notes.storage", binding], check=True)
    return checkout


def test_bound_checkout_syncs_and_reconciles_through_its_backend(monkeypatch, tmp_path) -> None:
    """A bound checkout's records, tracking refs, and wired remotes live in its backend; its branch stays its own.

    The write, merge, and SessionEnd hooks find the record and the origin wiring through the binding,
    from the session repo and from a foreign session alike, and reconcile onto the checkout's branch.
    """
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    checkout = _bound_checkout(tmp_path)
    real = str(checkout.resolve())
    synced = ("cc-notes", "sync", "--remote", "origin")
    answers = {("sync", "--remote", "origin"): "ok", ("reconcile", "--into", "topic"): "ok", ("-R", real, "reconcile", "--into", "topic"): "ok"}

    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: real)
    for handler, command, expected in (
        (sync_after_record_write, "cc-notes note add x", [synced]),
        (reconcile_after_merge, "git merge feature/x", [("cc-notes", "reconcile", "--into", "topic"), synced]),
    ):
        state = tmp_path / f"state-{handler.__name__}"
        state.mkdir()
        evt = mock_event("PostToolUse", tool="Bash", command=command, session_dir=state)
        monkeypatch.setattr(evt.ctx, "git", real_git(checkout))
        cli, calls = recording_cli(answers)
        monkeypatch.setattr(evt.ctx, "call_cli", cli)
        handler(evt)
        check(f"bound session {command!r}: synced origin through the backend", calls == expected, repr(calls))

    state = tmp_path / "state-session-end"
    state.mkdir()
    end = mock_event("SessionEnd", reason="other", session_dir=state)
    monkeypatch.setattr(end.ctx, "git", real_git(checkout))
    cli, calls = recording_cli(answers)
    monkeypatch.setattr(end.ctx, "call_cli", cli)
    check("bound session end: the backend's unsynced record reads dirty", cc_notes_refs_dirty(end, records_git(end)) is True)
    sync_at_session_end(end)
    check("bound session end: synced origin through the backend", calls == [synced], repr(calls))

    elsewhere = tmp_path / "elsewhere"
    _REAL_RUN(["git", "init", "-q", str(elsewhere)], check=True)
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: str(elsewhere))
    state = tmp_path / "state-foreign"
    state.mkdir()
    evt = mock_event("PostToolUse", tool="Bash", command=f"git -C {checkout} merge feature/x", session_dir=state)
    monkeypatch.setattr(evt.ctx, "git", real_git(elsewhere))
    cli, calls = recording_cli(answers)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    run, run_calls = recording_run()
    monkeypatch.setattr(workflow.subprocess, "run", run)
    reconcile_after_merge(evt)
    check("bound foreign merge: reconciled onto the checkout's branch", calls == [("cc-notes", "-R", real, "reconcile", "--into", "topic")], repr(calls))
    check("bound foreign merge: synced the checkout in its dir", _run_dirs(run_calls) == [real], repr(run_calls))


def test_sync_hooks_outside_any_repo_spawn_nothing(monkeypatch, tmp_path) -> None:
    """Outside any git repository nothing spawns at all; in a repo with no cc-notes refs only the refs probe runs."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    plain = tmp_path / "plain"
    plain.mkdir()
    cold = _repo(tmp_path / "cold")
    monkeypatch.setattr(workflow, "resolve_project_dir", lambda: str(plain))
    cases = (
        (sync_after_ref_move, "git push", False),
        (reconcile_after_merge, "git merge feature/x", False),
        (sync_after_record_write, "cc-notes note add x", False),
        (sync_after_ref_move, f"cd {cold} && git push", True),
        (reconcile_after_merge, f"git -C {cold} merge feature/x", True),
        (sync_after_record_write, f"cc-notes -R {cold} note add x", True),
    )
    for i, (handler, command, in_repo) in enumerate(cases):
        session = tmp_path / f"state{i}"
        session.mkdir()
        evt = mock_event("PostToolUse", tool="Bash", command=command, session_dir=session)
        git_calls: list[tuple[str, ...]] = []
        monkeypatch.setattr(evt.ctx, "git", repo_git({}, uninitialized=(cold,), calls=git_calls))
        cli, cli_calls = recording_cli()
        monkeypatch.setattr(evt.ctx, "call_cli", cli)
        run, run_calls = recording_run()
        monkeypatch.setattr(workflow.subprocess, "run", run)
        handler(evt)
        probes = [("-C", str(cold.resolve()), *_BINDING_TAIL), ("-C", str(cold.resolve()), *_INIT_TAIL)] if in_repo else []
        check(f"no target {command!r}: only the binding and refs probes ran", git_calls == probes, repr(git_calls))
        check(f"no target {command!r}: no cc-notes call", cli_calls == [] and run_calls == [], repr((cli_calls, run_calls)))


def test_bootstrap_parse_version(monkeypatch) -> None:
    """_parse_version extracts an (X, Y, Z) tuple from the cc-notes version line, None when unreadable."""
    check("parse: v-prefixed", bootstrap._parse_version("v0.22.0 (abc)") == (0, 22, 0))
    check("parse: bare with sha", bootstrap._parse_version("0.22.1 (deadbeef)") == (0, 22, 1))
    check("parse: pre-release suffix", bootstrap._parse_version("0.23.0-dirty") == (0, 23, 0))
    check("parse: unparseable -> None", bootstrap._parse_version("garbage") is None)
    check("parse: empty -> None", bootstrap._parse_version("") is None)
    check("parse: None -> None", bootstrap._parse_version(None) is None)


def test_bootstrap_installs_when_absent(monkeypatch, tmp_path) -> None:
    """An absent binary runs the curl installer. Async dispatch ignores the return."""
    state = {"installed": False}
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes" if state["installed"] else None)
    monkeypatch.setattr(common.subprocess, "Popen", lambda *_a, **_kw: SimpleNamespace())
    calls: list[tuple] = []

    def cli(args, *, input=None, timeout=30, env=None, throw=True):
        calls.append(tuple(args))
        if args[:2] == ["sh", "-c"]:
            state["installed"] = True
            return ""
        return ""

    evt = mock_event("SessionStart", source="startup", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    result = ensure_cc_notes_binary(evt)
    check("bootstrap absent: ran the curl installer", any(c[:2] == ("sh", "-c") and "install.sh" in c[2] for c in calls), repr(calls))
    check("bootstrap absent: returns None (async dispatch drops the output)", result is None, repr(result))


def test_bootstrap_upgrades_when_stale(monkeypatch, tmp_path) -> None:
    """A present-but-stale binary reinstalls and returns no context line."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(common.subprocess, "Popen", lambda *_a, **_kw: SimpleNamespace())
    calls: list[tuple] = []

    def cli(args, *, input=None, timeout=30, env=None, throw=True):
        calls.append(tuple(args))
        return "0.80.1 (old)" if args == ["cc-notes", "version"] else ""

    evt = mock_event("SessionStart", source="startup", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    result = ensure_cc_notes_binary(evt)
    check("bootstrap stale: ran the installer", any(c[:2] == ("sh", "-c") for c in calls), repr(calls))
    check(
        "bootstrap stale: never changes the service",
        all("service install" not in " ".join(c) and "service uninstall" not in " ".join(c) for c in calls),
        repr(calls),
    )
    check("bootstrap stale: returns None", result is None, repr(result))


def test_bootstrap_noop_when_current(monkeypatch, tmp_path) -> None:
    """A current binary skips the installer and returns no context line."""
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(common.subprocess, "Popen", lambda *_a, **_kw: SimpleNamespace())
    calls: list[tuple] = []

    def cli(args, *, input=None, timeout=30, env=None, throw=True):
        calls.append(tuple(args))
        return "0.82.0 (cur)" if args == ["cc-notes", "version"] else ""

    evt = mock_event("SessionStart", source="startup", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    result = ensure_cc_notes_binary(evt)
    check("bootstrap current: no installer ran", not any(c[:2] == ("sh", "-c") for c in calls), repr(calls))
    check("bootstrap current: returns None", result is None, repr(result))


def test_bootstrap_skips_non_startup_source(monkeypatch, tmp_path) -> None:
    """A clear/compact SessionStart returns None before any shell-out (matcher parity with startup|resume)."""
    calls: list[tuple] = []

    def cli(args, **kwargs):
        calls.append(tuple(args))
        return ""

    evt = mock_event("SessionStart", source="clear", session_dir=tmp_path)
    monkeypatch.setattr(evt.ctx, "call_cli", cli)
    check("bootstrap gate: clear source returns None", ensure_cc_notes_binary(evt) is None)
    check("bootstrap gate: no cli calls", calls == [], repr(calls))


def test_compact_tracker_mcp_create(tmp_path) -> None:
    """An MCP create records one entry: id minted from the {"id":...} response, kind + title from the tool name/input."""
    evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__note_add", event=Event.PostToolUse,
        tool_input={"title": "Retry ceiling"},
        output='{"id":"bf40c631d8c16a6351ef71d6b0b7417bfd503c53","title":"Retry ceiling"}', session_dir=tmp_path,
    )
    record_touched_entities(evt)
    state = evt.ctx.s.load(TouchedEntities)
    check("compact mcp create: one entry", len(state.entries) == 1, repr(state))
    e = state.entries[0]
    check("compact mcp create: minted 40-hex id", e.id == "bf40c631d8c16a6351ef71d6b0b7417bfd503c53", e.id)
    check("compact mcp create: kind from noun prefix", e.kind == "note", e.kind)
    check("compact mcp create: created verb", e.verbs == ["create"], repr(e.verbs))
    check("compact mcp create: title from input", e.title == "Retry ceiling", e.title)


def test_compact_tracker_mcp_show(tmp_path) -> None:
    """An MCP show records a read: id from the input, title scraped from the show response header."""
    body = "id: 8acb2a03a4eae6b4cf0541d76c4678b826ac13ce\ntitle: Header Probe Note\ntags: -\n"
    evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__note_show", event=Event.PostToolUse,
        tool_input={"id": "8acb2a0"}, output=body, session_dir=tmp_path,
    )
    record_touched_entities(evt)
    e = evt.ctx.s.load(TouchedEntities).entries[0]
    check("compact mcp show: id from input", e.id == "8acb2a0", e.id)
    check("compact mcp show: title from response header", e.title == "Header Probe Note", e.title)
    check("compact mcp show: read verb", e.verbs == ["read"], repr(e.verbs))


def test_compact_tracker_cli_create(tmp_path) -> None:
    """A `cc-notes note add` Bash create records the short id from its lean stdout first token and the positional title."""
    evt = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='cc-notes note add "Title One"',
        output="2c93472\t2026-07-19\t-\tTitle One\n", session_dir=tmp_path,
    )
    record_touched_entities(evt)
    e = evt.ctx.s.load(TouchedEntities).entries[0]
    check("compact cli create: id from lean first token", e.id == "2c93472", e.id)
    check("compact cli create: title from positional", e.title == "Title One", e.title)
    check("compact cli create: created verb", e.verbs == ["create"], repr(e.verbs))


def test_compact_tracker_merges_short_and_full_id(tmp_path) -> None:
    """A CLI show (short id) and a later MCP edit (full id) collapse to one entry keeping the longer id."""
    full = "bf40c631d8c16a6351ef71d6b0b7417bfd503c53"
    ev1 = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command="cc-notes note show bf40c63",
        output="id: %s\ntitle: Merged Note\n" % full, session_dir=tmp_path,
    )
    record_touched_entities(ev1)
    ev2 = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__note_edit", event=Event.PostToolUse,
        tool_input={"id": full, "title": "Merged Note v2"}, session_dir=tmp_path,
    )
    record_touched_entities(ev2)
    state = ev2.ctx.s.load(TouchedEntities)
    check("compact merge: single entry", len(state.entries) == 1, repr(state))
    e = state.entries[0]
    check("compact merge: prefers the longer (full) id", e.id == full, e.id)
    check("compact merge: read then edit verbs", e.verbs == ["read", "edit"], repr(e.verbs))
    check("compact merge: title updated by the edit", e.title == "Merged Note v2", e.title)


def test_compact_tracker_ignores_reads_and_foreign(tmp_path) -> None:
    """Lists, search, status, MCP list tools, and non-cc-notes edits record nothing."""
    for tool, kw in [
        ("Bash", {"command": "cc-notes note list"}),
        ("Bash", {"command": "cc-notes search foo"}),
        ("Bash", {"command": "cc-notes status"}),
        ("Edit", {"file": "m.py", "content": "x"}),
        ("mcp__plugin_cc-notes_cc-notes__task_list", {"tool_input": {}}),
    ]:
        record_touched_entities(mock_tool_event(tool=tool, event=Event.PostToolUse, session_dir=tmp_path, **kw))
    state = mock_tool_event(tool="Bash", event=Event.PostToolUse, command="cc-notes status", session_dir=tmp_path).ctx.s.load(TouchedEntities)
    check("compact ignores: lists/search/status/foreign record nothing", state.entries == [], repr(state))


def test_compact_tracker_rm_deletes_entry(tmp_path) -> None:
    """A two-token `*_rm` from any agent deletes every agent's tracked entry so a deleted entity is never restored."""
    ev1 = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__note_add", event=Event.PostToolUse,
        tool_input={"title": "Doomed"}, output='{"id":"abc123def456"}', session_dir=tmp_path,
    )
    record_touched_entities(ev1)
    ev2 = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__note_rm", event=Event.PostToolUse, agent_id="lane-1",
        tool_input={"id": "abc123def456"}, session_dir=tmp_path,
    )
    record_touched_entities(ev2)
    check("compact rm: entry deleted", ev2.ctx.s.load(TouchedEntities).entries == [], repr(ev2.ctx.s.load(TouchedEntities)))


def test_compact_tracker_evicts_beyond_cap(tmp_path) -> None:
    """Past MAX_ENTRIES the oldest pure-read entry evicts; the set stays capped and keeps the newest."""
    for i in range(MAX_ENTRIES + 1):
        record_touched_entities(mock_tool_event(
            tool="mcp__plugin_cc-notes_cc-notes__note_show", event=Event.PostToolUse,
            tool_input={"id": f"{i:040d}"}, output="title: n%d\n" % i, session_dir=tmp_path,
        ))
    state = mock_tool_event(tool="Bash", event=Event.PostToolUse, command="cc-notes status", session_dir=tmp_path).ctx.s.load(TouchedEntities)
    ids = {e.id for e in state.entries}
    check("compact evict: capped at MAX_ENTRIES", len(state.entries) == MAX_ENTRIES, str(len(state.entries)))
    check("compact evict: oldest read evicted", f"{0:040d}" not in ids, "id0 still present")
    check("compact evict: newest retained", f"{MAX_ENTRIES:040d}" in ids, "newest missing")


def _seed_touched(evt, entries: list[TouchedEntity]) -> None:
    with evt.ctx.s[TouchedEntities].mutate() as st:
        st.entries.extend(entries)
        st.next_seq = max((e.seq for e in entries), default=-1) + 1


def compact_start(monkeypatch, tmp_path, **kwargs):
    evt = mock_session_start_event("compact", session_dir=tmp_path, **kwargs)
    evt._raw["session_id"] = "s-restore"
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli({ledger_list(evt): "[]"}))
    return evt


COMMANDS_ONLY = "\n".join([COMPACT_RESTORE_HEADER, "```", *COMMITMENT_COMMANDS, "```"])


def test_compact_restore_digest_lines(monkeypatch, tmp_path) -> None:
    """A compaction restores one kind/id/title line per touched record, most recent first, shelling out only for the session ledger."""
    evt = compact_start(monkeypatch, tmp_path)
    _seed_touched(evt, [
        TouchedEntity(id="aaa0001", kind="note", title="Alpha", verbs=["create"], seq=0),
        TouchedEntity(id="bbb0002", kind="task", title="Beta", verbs=["edit"], seq=1),
    ])
    calls: list[tuple] = []
    monkeypatch.setattr(evt.ctx, "call_cli", lambda args, **k: calls.append(tuple(args)) or "[]")
    result = restore_after_compact(evt)
    check("compact restore: warns", result is not None, repr(result))
    lines = result.message.split("\n") if result else []
    check(
        "compact restore: header, fenced lines newest first, pointer",
        lines == [COMPACT_RESTORE_HEADER, "```", *COMMITMENT_COMMANDS, "", "task bbb0002 Beta", "note aaa0001 Alpha", "`cc-notes show <id>` re-opens one.", "```"],
        repr(lines),
    )
    check("compact restore: shells out only for the session ledger", calls == [("cc-notes", *ledger_list(evt))], repr(calls))


def test_compact_restore_scopes_to_the_agent(monkeypatch, tmp_path) -> None:
    """Each agent's compaction restores only the records that agent touched; an agent that touched none gets nothing."""
    for agent, ident in ((None, "aaa0001"), ("lane-1", "bbb0002")):
        record_touched_entities(mock_tool_event(
            tool="mcp__plugin_cc-notes_cc-notes__note_show", event=Event.PostToolUse, agent_id=agent,
            tool_input={"id": ident}, output=f"title: {ident}\n", session_dir=tmp_path,
        ))
    root = restore_after_compact(compact_start(monkeypatch, tmp_path))
    lane = restore_after_compact(mock_session_start_event("compact", agent_id="lane-1", session_dir=tmp_path))
    other = restore_after_compact(mock_session_start_event("compact", agent_id="lane-2", session_dir=tmp_path))
    check("compact agent: the root restores only its own record", root is not None and "aaa0001" in root.message and "bbb0002" not in root.message, repr(root))
    check("compact agent: the lane restores only its own record", lane is not None and "bbb0002" in lane.message and "aaa0001" not in lane.message, repr(lane))
    check("compact agent: an agent that touched nothing restores nothing", other is None, repr(other))


def test_compact_restore_source_gate(tmp_path) -> None:
    """The restorer's condition matches only a compaction, never a fresh startup — even with populated state."""
    populated = mock_event("SessionStart", source="startup", session_dir=tmp_path)
    _seed_touched(populated, [TouchedEntity(id="aaa0001", kind="note", verbs=["create"], seq=0)])
    check("compact gate: startup does not match", not check_condition(CompactResume(), populated))
    check("compact gate: compact matches", check_condition(CompactResume(), mock_event("SessionStart", source="compact", session_dir=tmp_path)))


def test_compact_restore_silent_empty(monkeypatch, tmp_path) -> None:
    """A compaction with nothing to restore gives the root only the commitment commands and a subagent nothing."""
    restored = restore_after_compact(compact_start(monkeypatch, tmp_path))
    check("compact restore empty: only the commitment commands", restored is not None and restored.message == COMMANDS_ONLY, repr(restored))
    check("compact restore empty: a subagent stays silent", restore_after_compact(compact_start(monkeypatch, tmp_path, agent_id="lane-1")) is None)


def test_compact_restore_fits_the_budget(monkeypatch, tmp_path) -> None:
    """Long-titled records stop at COMPACT_DIGEST_BUDGET behind a count folded into the pointer line."""
    evt = compact_start(monkeypatch, tmp_path)
    _seed_touched(evt, [TouchedEntity(id=f"id{i:05d}", kind="note", title="t" * 250, verbs=["read"], seq=i) for i in range(MAX_ENTRIES)])
    msg = restore_after_compact(evt).message
    shown = msg.count("note id")
    digest = msg[msg.index("note id") :]
    check("compact budget: digest inside COMPACT_DIGEST_BUDGET", len(digest.encode()) <= COMPACT_DIGEST_BUDGET, str(len(digest.encode())))
    check(
        "compact budget: the rest counted",
        0 < shown < MAX_ENTRIES and msg.endswith(f"+{MAX_ENTRIES - shown} more. `cc-notes show <id>` re-opens one.\n```"),
        msg,
    )


def test_compact_restore_post_tool_fallback(monkeypatch, tmp_path) -> None:
    """When SessionStart was skipped, the next PostToolUse runs the restore, and later calls only drain queued parts."""
    fallback_dir = tmp_path / "fallback"
    mark_pending_compact_restore(mock_event("PreCompact", session_dir=fallback_dir))

    tool_evt = mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=fallback_dir)
    tool_evt._raw["session_id"] = "s-restore"
    monkeypatch.setattr(
        tool_evt.ctx,
        "call_cli",
        stub_cli(
            {
                ledger_list(tool_evt): json.dumps([{"id": "led1111aaaa"}]),
                ("ledger", "show", "led1111aaaa", "--json"): json.dumps(
                    {"rows": [{"key": "ship", "fields": {"item": "ship it", "status": "open"}}]}
                ),
            }
        ),
    )
    check("post-tool fallback: PendingRestoreWork matches pending entities", check_condition(PendingRestoreWork(), tool_evt))
    res = continue_compact_restore(tool_evt)
    msg = res.message if res else ""
    check(
        "post-tool fallback: returns part 1 with commitments",
        res is not None
        and COMMITMENT_COMMANDS[0] in msg
        and "ship [open] ship it" in msg,
        repr(res),
    )
    pending = tool_evt.ctx.s.load(PendingCompactRestore)
    check(
        "post-tool fallback: clears entities",
        "main" not in pending.entities,
        repr(pending),
    )

    parts_dir = tmp_path / "parts"
    seed_evt = mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=parts_dir)
    seed_evt.ctx.s[PendingCompactRestore].set(PendingCompactRestore(parts={"main": ["next part", "last part"]}))
    next_res = continue_compact_restore(seed_evt)
    check(
        "post-tool fallback: with only parts queued returns the next part",
        next_res is not None
        and next_res.message == "next part"
        and seed_evt.ctx.s.load(PendingCompactRestore).parts.get("main") == ["last part"],
        repr((next_res, seed_evt.ctx.s.load(PendingCompactRestore))),
    )

    race_dir = tmp_path / "race"
    race_evt = mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=race_dir)
    race_evt.ctx.s[PendingCompactRestore].set(PendingCompactRestore(parts={"main": ["part 2", "part 3"]}))
    race_res = _restore_entities_digest(race_evt, from_session_start=False)
    race_pending = race_evt.ctx.s.load(PendingCompactRestore)
    check(
        "post-tool fallback: _restore_entities_digest without pending entities delegates part delivery",
        race_res is not None
        and race_res.message == "part 2"
        and race_pending.parts.get("main") == ["part 3"],
        repr((race_res, race_pending)),
    )


def test_precompact_marks_pending_without_reading_transcript(tmp_path) -> None:
    """PreCompact marks pending entities even when reading the transcript raises EvidenceIncomplete."""
    from captain_hook.snapshots.client import EvidenceIncomplete
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    def boom():
        raise EvidenceIncomplete("stale", "deadline exceeded")

    pre = mock_event("PreCompact", session_dir=tmp_path)
    pre.ctx.transcript = LazyTranscript(TranscriptPins(boom), seed=True)
    res = mark_pending_compact_restore(pre)
    pending = pre.ctx.s.load(PendingCompactRestore)
    check(
        "precompact no-transcript: warns and marks entities",
        res is not None
        and res.message == PRECOMPACT_STEERING
        and "main" in pending.entities,
        repr((res, pending)),
    )


def test_compact_restore_never_reads_the_transcript(monkeypatch, tmp_path) -> None:
    """When the transcript snapshot raises EvidenceIncomplete, SessionStart and PostToolUse restore still return part 1."""
    from captain_hook.snapshots.client import EvidenceIncomplete
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    def boom():
        raise EvidenceIncomplete("stale", "deadline exceeded")

    ss_dir = tmp_path / "session-start"
    mark_pending_compact_restore(mock_event("PreCompact", session_dir=ss_dir))

    ss_evt = compact_start(monkeypatch, ss_dir)
    monkeypatch.setattr(
        ss_evt.ctx,
        "call_cli",
        stub_cli(
            {
                ledger_list(ss_evt): json.dumps([{"id": "led2222bbbb"}]),
                ("ledger", "show", "led2222bbbb", "--json"): json.dumps(
                    {"rows": [{"key": "verify", "fields": {"item": "verify CI", "status": "open"}}]}
                ),
            }
        ),
    )
    ss_evt.ctx.transcript = LazyTranscript(TranscriptPins(boom), seed=True)
    ss_res = restore_after_compact(ss_evt)
    ss_msg = ss_res.message if ss_res else ""
    ss_pending = ss_evt.ctx.s.load(PendingCompactRestore)
    check(
        "EvidenceIncomplete SessionStart: still returns part 1 with commitments",
        ss_res is not None
        and COMMITMENT_COMMANDS[0] in ss_msg
        and "verify [open] verify CI" in ss_msg
        and "main" not in ss_pending.entities,
        repr((ss_res, ss_pending)),
    )

    post_dir = tmp_path / "post-tool"
    mark_pending_compact_restore(mock_event("PreCompact", session_dir=post_dir))

    post_evt = mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=post_dir)
    post_evt._raw["session_id"] = "s-restore"
    monkeypatch.setattr(post_evt.ctx, "call_cli", stub_cli({ledger_list(post_evt): "[]"}))
    post_evt.ctx.transcript = LazyTranscript(TranscriptPins(boom), seed=True)
    post_res = continue_compact_restore(post_evt)
    post_msg = post_res.message if post_res else ""
    post_pending = post_evt.ctx.s.load(PendingCompactRestore)
    check(
        "EvidenceIncomplete PostToolUse: still returns part 1 with commitments",
        post_res is not None
        and COMMITMENT_COMMANDS[0] in post_msg
        and "main" not in post_pending.entities,
        repr((post_res, post_pending)),
    )


def test_compact_tracker_reads_wrapped_responses(tmp_path) -> None:
    """An MCP content-block response and a Bash stdout dict yield the real id and title, not their JSON wrapping."""
    full = "bf40c631d8c16a6351ef71d6b0b7417bfd503c53"
    mcp = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__doc_add", event=Event.PostToolUse,
        tool_input={"title": "Wrapped"}, output=[{"type": "text", "text": json.dumps({"id": full, "title": "Wrapped"})}], session_dir=tmp_path / "mcp",
    )
    record_touched_entities(mcp)
    check("compact wrapped mcp: id from the text block", [e.id for e in mcp.ctx.s.load(TouchedEntities).entries] == [full], repr(mcp.ctx.s.load(TouchedEntities)))

    cli = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='cc-notes note add "Lean"',
        output={"stdout": "2c93472\t2026-07-19\t-\tLean\n", "stderr": "", "interrupted": False}, session_dir=tmp_path / "cli",
    )
    record_touched_entities(cli)
    check("compact wrapped bash: id from stdout", [e.id for e in cli.ctx.s.load(TouchedEntities).entries] == ["2c93472"], repr(cli.ctx.s.load(TouchedEntities)))

    show = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command="cc-notes note show 8acb2a0",
        output={"stdout": "id: 8acb2a0\ntitle: Shown Note\n", "stderr": ""}, session_dir=tmp_path / "show",
    )
    record_touched_entities(show)
    check("compact wrapped bash: show title from stdout", [e.title for e in show.ctx.s.load(TouchedEntities).entries] == ["Shown Note"], repr(show.ctx.s.load(TouchedEntities)))


def test_compact_tracker_evicts_per_agent(tmp_path) -> None:
    """One agent's touches never evict another's: the cap applies per agent."""
    for i in range(MAX_ENTRIES + 1):
        record_touched_entities(mock_tool_event(
            tool="mcp__plugin_cc-notes_cc-notes__note_show", event=Event.PostToolUse, agent_id="lane-1",
            tool_input={"id": f"{i:040d}"}, output="title: n%d\n" % i, session_dir=tmp_path,
        ))
    record_touched_entities(mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__note_show", event=Event.PostToolUse,
        tool_input={"id": "root0001"}, output="title: root\n", session_dir=tmp_path,
    ))
    entries = mock_event("SessionStart", source="compact", session_dir=tmp_path).ctx.s.load(TouchedEntities).entries
    check("compact evict per agent: the lane is capped", sum(e.agent == "lane-1" for e in entries) == MAX_ENTRIES, repr(len(entries)))
    check("compact evict per agent: the root keeps its record", [e.id for e in entries if e.agent == "main"] == ["root0001"], repr(entries[-1]))


def test_compact_classification_derives_structurally(tmp_path) -> None:
    """Spot-checks pin the structural classifier's shape rules (create/read/remove/ignored/edit)."""
    spot = {
        "task_criterion_add": "edit", "runbook_run_show": "read", "investigation_open": "create",
        "note_rm": "remove", "task_ready": "ignored", "papercut": "create", "papercut_list": "ignored",
        "note_add": "create", "show": "read", "attachment_get": "ignored", "log_append": "edit",
        "investigation_finding_rm": "edit", "runbook_step_add": "edit", "sprint_complete": "edit",
    }
    for name, want in spot.items():
        check(f"classify spot: {name} -> {want}", _classify(name) == want, _classify(name))


def test_compact_tracker_drops_flag_value_as_id(tmp_path) -> None:
    """A value-flag's argument before the id positional never leaks in as the id; id-first ordering still records."""
    dropped = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='cc-notes log append -m "some entry" abc1234', session_dir=tmp_path,
    )
    record_touched_entities(dropped)
    check("compact flag-guard: -m value not taken as id -> touch dropped", dropped.ctx.s.load(TouchedEntities).entries == [], repr(dropped.ctx.s.load(TouchedEntities)))
    ok = mock_tool_event(tool="Bash", event=Event.PostToolUse, command='cc-notes log append abc1234 -m "x"', session_dir=tmp_path)
    record_touched_entities(ok)
    check("compact flag-guard: id-first ordering still records", ok.ctx.s.load(TouchedEntities).entries[0].id == "abc1234", repr(ok.ctx.s.load(TouchedEntities)))


def test_compact_tracker_skips_compound_create(tmp_path) -> None:
    """A create on a compound line (shared output blob) is not minted; a read/edit on a compound line still tracks by argv."""
    evt = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='git rev-parse HEAD && cc-notes note add "New note"',
        output="deadbeefcafe1234\n2c93472\t2026-07-19\t-\tNew note\n", session_dir=tmp_path,
    )
    record_touched_entities(evt)
    check("compact compound: create on a compound line records nothing", evt.ctx.s.load(TouchedEntities).entries == [], repr(evt.ctx.s.load(TouchedEntities)))
    ok = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command="echo hi && cc-notes note show abc1234",
        output="id: abc1234\ntitle: Shown\n", session_dir=tmp_path,
    )
    record_touched_entities(ok)
    check("compact compound: a read on a compound line still tracks by argv id", ok.ctx.s.load(TouchedEntities).entries[0].id == "abc1234", repr(ok.ctx.s.load(TouchedEntities)))


def test_compact_tracker_lean_line_ignores_embedded_json(tmp_path) -> None:
    """A lean CLI create whose title contains a `{"id":"..."}` fragment mints its first token, not the fragment."""
    evt = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='cc-notes note add "see {id:deadbeef}"',
        output='2c93472\t2026-07-19\t-\tsee {"id":"deadbeef"}\n', session_dir=tmp_path,
    )
    record_touched_entities(evt)
    check("compact lean-fragment: mints the short first token, not the embedded id", evt.ctx.s.load(TouchedEntities).entries[0].id == "2c93472", repr(evt.ctx.s.load(TouchedEntities)))


def test_compact_tracker_cli_json_create_uses_regex(tmp_path) -> None:
    """A `--json` CLI create mints the full id via the {"id":...} regex, not the first token of the JSON blob."""
    full = "bf40c631d8c16a6351ef71d6b0b7417bfd503c53"
    evt = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='cc-notes note add "T2" --json',
        output='{"id":"%s","title":"T2","body":""}' % full, session_dir=tmp_path,
    )
    record_touched_entities(evt)
    check("compact cli-json: mints full id via regex", evt.ctx.s.load(TouchedEntities).entries[0].id == full, repr(evt.ctx.s.load(TouchedEntities)))


def test_compact_tracker_mcp_task_validate_uses_id_param(tmp_path) -> None:
    """MCP task_validate carries its task under the `id` param, so it records rather than dropping."""
    evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__task_validate", event=Event.PostToolUse,
        tool_input={"id": "task9999"}, session_dir=tmp_path,
    )
    record_touched_entities(evt)
    e = evt.ctx.s.load(TouchedEntities).entries[0]
    check("compact task_validate: id from `id` param", e.id == "task9999", e.id)
    check("compact task_validate: kind task, edit verb", e.kind == "task" and e.verbs == ["edit"], repr(e))


def test_compact_tracker_checkout_records_nothing(tmp_path) -> None:
    """A `--checkout` CLI create only writes a template file and prints its PATH — no entity is born yet."""
    evt = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command='cc-notes doc add "Guide" --checkout --when "x"',
        output="/tmp/cc-notes-checkout-abcd.md\n", session_dir=tmp_path,
    )
    record_touched_entities(evt)
    check("compact --checkout: records nothing", evt.ctx.s.load(TouchedEntities).entries == [], repr(evt.ctx.s.load(TouchedEntities)))


def test_compact_tracker_entity_kind_upgrades_on_merge(tmp_path) -> None:
    """A bare-`show` placeholder (kind 'entity') upgrades to the concrete kind when a per-kind touch merges in."""
    ev1 = mock_tool_event(
        tool="Bash", event=Event.PostToolUse, command="cc-notes show abc1234",
        output="id: abc1234\ntitle: Thing\n", session_dir=tmp_path,
    )
    record_touched_entities(ev1)
    check("compact kind-upgrade: bare show records kind 'entity'", ev1.ctx.s.load(TouchedEntities).entries[0].kind == "entity")
    ev2 = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__task_show", event=Event.PostToolUse,
        tool_input={"id": "abc1234"}, output="title: Thing\n", session_dir=tmp_path,
    )
    record_touched_entities(ev2)
    state = ev2.ctx.s.load(TouchedEntities)
    check("compact kind-upgrade: single merged entry", len(state.entries) == 1, repr(state))
    check("compact kind-upgrade: entity -> task", state.entries[0].kind == "task", state.entries[0].kind)


ANSWER_ROOT = "/repo"
ANSWER_LIST = ("answer", "list", "--json", "--label", "scope:durable", "--limit", str(common.ANSWER_CANDIDATE_LIMIT))
BRANCH_ANSWER_LIST = ("answer", "list", "--json", "--label", "scope:durable", "--branch", "feat/x", "--limit", str(common.ANSWER_CANDIDATE_LIMIT))
RECENT_LIST = ("answer", "list", "--json", "--limit", str(RECENT_ANSWER_LIMIT))
ANSWER_GIT = {("rev-parse", "--show-toplevel"): f"{ANSWER_ROOT}\n", ("rev-parse", "--abbrev-ref", "HEAD"): "feat/x\n"}
CAPTURE_FLAGS = ("--label", "from:owner", "--label", "source:askuserquestion")


def question(text: str, header: str = "", labels: tuple[str, ...] = ("A", "B"), multi: bool = False, description: str = "") -> dict:
    return {"question": text, "header": header, "multiSelect": multi, "options": [{"label": l, "description": description} for l in labels]}


def durable_answer(answer_id: str, title: str = "Q?", body: str = "A") -> dict:
    return {"id": answer_id, "title": title, "body": body, "tags": ["scope:durable"], "updated_at": "2026-09-15T00:00:00Z"}


def recent_answer(title: str, hours_ago: float) -> dict:
    at = datetime.now(UTC) - timedelta(hours=hours_ago)
    return {"id": "rec0001ffff", "title": title, "body": "A", "tags": [], "updated_at": at.strftime("%Y-%m-%dT%H:%M:%SZ")}


def touched_transcript(*paths: str):
    return fixture_session(
        [
            {"type": "user", "message": {"role": "user", "content": [{"type": "text", "text": "go"}]}},
            {
                "type": "assistant",
                "message": {
                    "role": "assistant",
                    "content": [{"type": "tool_use", "id": f"tu-{i}", "name": "Read", "input": {"file_path": p}} for i, p in enumerate(paths)],
                },
            },
        ]
    )


def answer_event(
    monkeypatch, tmp_path, questions: list[dict], response, *,
    candidates: list[dict] | None = None, recent: list[dict] | None = None, triage=None, supersedes: str = "",
    retrieval_text: str | BaseException = "",
    added: tuple[str, ...] = ("ans0001aaaa",), paths: tuple[str, ...] = (),
):
    """An AskUserQuestion PostToolUse with the answer CLI, git, and triage stubbed; returns (evt, calls)."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(common, "ANSWER_READS", common.OrderedDict())
    evt = mock_tool_event(
        tool="AskUserQuestion", event=Event.PostToolUse, tool_input={"questions": questions},
        transcript=touched_transcript(*paths), session_dir=tmp_path,
    )
    evt._raw["tool_response"] = response
    ids = iter(added)
    calls: list[tuple[str, ...]] = []

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        calls.append(tuple(args[1:]))
        if tuple(args[1:]) == ANSWER_LIST:
            return json.dumps(candidates or [])
        if tuple(args[1:]) == RECENT_LIST:
            return json.dumps(recent or [])
        if args[1:3] == ["answer", "add"]:
            return json.dumps({"id": next(ids)})
        if args[1:3] in (["answer", "supersede"], ["answer", "edit"]):
            return "{}"
        return None

    def _call_llm(template, *args, response_model=None, **kwargs):
        if response_model is RetrievalText:
            if isinstance(retrieval_text, BaseException):
                raise retrieval_text
            return RetrievalText(retrieval_text=retrieval_text)
        return supersede_triage(supersedes)

    monkeypatch.setattr(evt.ctx, "call_cli", _call)
    monkeypatch.setattr(evt.ctx, "git", stub_git(ANSWER_GIT))
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(triage))
    monkeypatch.setattr(evt.ctx, "call_llm", _call_llm)
    return evt, calls


def supersede_triage(named: str = "") -> SupersedeTriage:
    return SupersedeTriage(verdicts=[SupersedeVerdict(index=0, supersedes=named)] if named else [])


def answer_adds(calls: list[tuple[str, ...]]) -> list[tuple[str, ...]]:
    return [c for c in calls if c[:2] == ("answer", "add")]


def answer_edits(calls: list[tuple[str, ...]]) -> list[tuple[str, ...]]:
    return [c for c in calls if c[:2] == ("answer", "edit")]


def test_record_user_answers_single(monkeypatch, tmp_path) -> None:
    """One answer records with the capture labels and branch; an unjudged scope keeps the heuristic one."""
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Which language?", header="Lang", labels=("Go", "Rust"))],
        {"questions": [], "answers": {"Which language?": "Go"}, "annotations": {}},
    )
    check("answer single: records silently", record_user_answers(evt) is None)
    expected = (
        "answer", "add", "--json", *CAPTURE_FLAGS, "--label", "scope:ephemeral", "--label", "header:Lang",
        "--branch", "feat/x", "--body=Go\nOptions: Go | Rust", "--", "Which language?",
    )
    check("answer single: exact add argv", answer_adds(calls) == [expected], repr(answer_adds(calls)))
    check("answer single: dedupe reads recent answers first", calls[0] == RECENT_LIST, repr(calls))


def test_record_user_answers_heuristic_scope() -> None:
    """Rule words in the header or options, or always/never/going forward in the reply, record durable."""

    def pair(answer: str = "A", header: str = "", description: str = "", notes: str = "") -> AnsweredQuestion:
        return AnsweredQuestion(
            question="Q?", header=header, answer=answer, options=["A", "B"], notes=notes,
            asked="\n".join([header, f"A {description}", f"B {description}"]), preview="",
        )

    cases = {
        "header names a standing rule": (pair(header="Standing rule"), "durable"),
        "option text says always": (pair(description="always ask first"), "durable"),
        "notes say going forward": (pair(notes="Going forward, ship on merge"), "durable"),
        "typed reply says never": (pair(answer="never deploy on fridays"), "durable"),
        "picked label says never": (AnsweredQuestion("Q?", "", "Never", ["Never", "Now"], "", "\nNever \nNow ", ""), "durable"),
        "plain pick": (pair(), "ephemeral"),
        "multi pick": (pair(answer="A, B"), "ephemeral"),
        "a pick in a never-free question": (pair(notes="ship it now"), "ephemeral"),
    }
    for name, (case, want) in cases.items():
        check(f"answer scope: {name}", heuristic_scope(case) == want, heuristic_scope(case))


def test_record_user_answers_dedupes_recent_titles(monkeypatch, tmp_path) -> None:
    """A title recorded in the last 24 hours is skipped; an older one records again."""
    for hours, want in ((1, 0), (25, 1)):
        evt, calls = answer_event(
            monkeypatch, tmp_path / str(hours), [question("Which language?")], {"answers": {"Which language?": "A"}},
            recent=[recent_answer("Which language?", hours)],
        )
        record_user_answers(evt)
        check(f"answer dedupe: {hours}h old -> {want} add", len(answer_adds(calls)) == want, repr(calls))


def test_record_user_answers_multiselect(monkeypatch, tmp_path) -> None:
    """A multiSelect answer keeps its comma-joined labels and records ephemeral without a header label."""
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Which checks?", labels=("lint", "test", "fmt"), multi=True)],
        json.dumps({"answers": {"Which checks?": "lint, test"}}),
    )
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("answer multi: one add", len(adds) == 1, repr(adds))
    check("answer multi: string tool_response parsed, labels joined", adds and "--body=lint, test\nOptions: lint | test | fmt" in adds[0], repr(adds))
    check("answer multi: plain picks are ephemeral", adds and "scope:ephemeral" in adds[0], repr(adds))
    check("answer multi: no header label without a header", adds and not any(a.startswith("header:") for a in adds[0]), repr(adds))


def test_record_user_answers_free_text_notes_and_preview(monkeypatch, tmp_path) -> None:
    """Free "Other" text records verbatim, notes and the picked preview ride their own lines, secrets never record."""
    evt, calls = answer_event(
        monkeypatch, tmp_path,
        [question("Indent style?"), question("Deploy key?"), question("Branch name?")],
        {
            "answers": {"Indent style?": "tabs, width 4", "Deploy key?": "ghp_" + "a" * 36, "Branch name?": "B", "Unasked?": "A"},
            "annotations": {
                "Indent style?": {"notes": "matches the go fmt default", "preview": "x"},
                "Branch name?": {"notes": "token: hunter2hunter2", "preview": "password: hunter2hunter2"},
            },
        },
        added=("ans0001aaaa", "ans0002bbbb"),
    )
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("answer free: secret answer and unasked key skipped", [a[-1] for a in adds] == ["Indent style?", "Branch name?"], repr(adds))
    check("answer free: free text, notes, preview body", adds and "--body=tabs, width 4\nOptions: A | B\nNotes: matches the go fmt default\nPreview: x" in adds[0], repr(adds))
    check("answer free: secret-looking notes and preview dropped", len(adds) == 2 and "--body=B\nOptions: A | B" in adds[1], repr(adds))
    lines = evt.ctx.s.load(SessionAnswers).lines
    check("answer free: preview stays out of the rendered answer", lines.get("ans0001aaaa") == "ans0001 Indent style? → tabs, width 4", repr(lines))


def test_record_user_answers_writes_everything_in_one_add(monkeypatch, tmp_path) -> None:
    """The model's scope, in-repo session paths and retrieval text ride the one add, and no edit follows it."""
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Which language?", labels=("Go", "Rust"))], {"answers": {"Which language?": "Go"}},
        triage={"durable": binary(0.9)}, retrieval_text="Language choice: use Go.",
        paths=(f"{ANSWER_ROOT}/src/a.go", "/elsewhere/x.go", f"{ANSWER_ROOT}/src/b.go", f"{ANSWER_ROOT}/src/a.go"),
    )
    record_user_answers(evt)
    expected = (
        "answer", "add", "--json", *CAPTURE_FLAGS, "--label", "scope:durable", "--branch", "feat/x",
        "--path", "src/a.go", "--path", "src/b.go", "--retrieval-text", "Language choice: use Go.",
        "--body=Go\nOptions: Go | Rust", "--", "Which language?",
    )
    check("one add: scope, paths and retrieval text on the add", answer_adds(calls) == [expected], repr(calls))
    check("one add: no edit follows the add", answer_edits(calls) == [], repr(calls))
    check("one add: a sync publishes the answer after the add", calls[-1][:1] == ("sync",) and calls.index(expected) < len(calls) - 1, repr(calls))


def test_record_user_answers_prepares_paths_before_model_release(monkeypatch, tmp_path) -> None:
    import spawnllm
    from captain_hook import context
    from captain_hook.context import HookContext
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Which language?", labels=("Go", "Rust"))],
        {"answers": {"Which language?": "Go"}},
        candidates=[durable_answer("old0001cccc", title="Which language?", body="Rust")],
        triage={"durable": binary(0.9)},
        paths=("/elsewhere/x.go", *(f"src/p{i}.go" for i in range(12)), f"{ANSWER_ROOT}/src/p11.go"),
    )
    evt._raw["cwd"] = ANSWER_ROOT
    transcript = evt.ctx.transcript
    source = LazyTranscript(TranscriptPins(lambda: transcript), seed=True)
    evt.ctx.transcript = source
    monkeypatch.setattr(evt.ctx, "call_llm", HookContext.call_llm.__get__(evt.ctx))
    monkeypatch.setattr(context, "ready_backend", lambda *args: SimpleNamespace(provider="fixture"))
    prompts: list[str] = []

    def model(prompt, response_model, **kwargs):
        assert source.released
        assert source.pins.pending == 0
        prompts.append(prompt)
        if response_model is RetrievalText:
            return RetrievalText(retrieval_text="Language choice: use Go.")
        assert response_model is SupersedeTriage
        return supersede_triage("old0001")

    monkeypatch.setattr(spawnllm, "extract_sync", model)
    record_user_answers(evt)
    expected = (
        "answer", "add", "--json", *CAPTURE_FLAGS, "--label", "scope:durable", "--branch", "feat/x",
        *(arg for i in range(11, 1, -1) for arg in ("--path", f"src/p{i}.go")),
        "--retrieval-text", "Language choice: use Go.", "--body=Go\nOptions: Go | Rust", "--", "Which language?",
    )
    check("record lifetime: bounded relative paths survive release", answer_adds(calls) == [expected], repr(calls))
    check("record lifetime: no edit follows the add", answer_edits(calls) == [], repr(calls))
    check("record lifetime: supersede choice survives release", ("answer", "supersede", "old0001cccc", "--by", "ans0001aaaa", "--json") in calls, repr(calls))
    check("record lifetime: two model calls after release", len(prompts) == 2, repr(prompts))


def test_record_user_answers_retrieval_text_and_failure(monkeypatch, tmp_path) -> None:
    evt, calls = answer_event(
        monkeypatch, tmp_path / "ok",
        [question("Which cache backend?", labels=("Redis", "Memcached"))],
        {"answers": {"Which cache backend?": "Redis"}},
        triage={"durable": binary(0.1)},
        retrieval_text="Cache backend choice: use Redis.",
    )
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("record retrieval: writes retrieval text on the add", len(adds) == 1 and "--retrieval-text" in adds[0] and "Cache backend choice: use Redis." in adds[0], repr(calls))
    check("record retrieval: no edit", answer_edits(calls) == [], repr(calls))

    fail_evt, fail_calls = answer_event(
        monkeypatch, tmp_path / "fail",
        [question("Which cache backend?", labels=("Redis", "Memcached"))],
        {"answers": {"Which cache backend?": "Redis"}},
        triage={"durable": binary(0.95)},
        retrieval_text=TimeoutError("timed out"),
    )
    record_user_answers(fail_evt)
    fail_adds = answer_adds(fail_calls)
    check("record retrieval: failure still records with the model's scope", len(fail_adds) == 1 and "scope:durable" in fail_adds[0] and "--retrieval-text" not in fail_adds[0], repr(fail_calls))
    check("record retrieval: failure edits nothing", answer_edits(fail_calls) == [], repr(fail_calls))


def test_record_user_answers_agreeing_triage_records_ephemeral(monkeypatch, tmp_path) -> None:
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Q?")], {"answers": {"Q?": "A"}},
        triage={"durable": binary(0.1)},
    )
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("record agree: ephemeral add, no edit", len(adds) == 1 and "scope:ephemeral" in adds[0] and answer_edits(calls) == [], repr(calls))


def test_record_user_answers_durable_floor_and_unjudged_scope(monkeypatch, tmp_path) -> None:
    """p_yes at 0.4 records durable, below it ephemeral, and a timed-out scope decision keeps the heuristic scope."""
    for p_yes, want in ((0.4, "scope:durable"), (0.39, "scope:ephemeral")):
        evt, calls = answer_event(monkeypatch, tmp_path / str(p_yes), [question("Q?")], {"answers": {"Q?": "A"}}, triage={"durable": binary(p_yes)})
        record_user_answers(evt)
        adds = answer_adds(calls)
        check(f"record floor: p_yes {p_yes} records {want}", len(adds) == 1 and want in adds[0], repr(calls))
    evt, calls = answer_event(monkeypatch, tmp_path / "timeout", [question("Q?")], {"answers": {"Q?": "A"}})
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("record timeout: an unjudged scope records the heuristic one", len(adds) == 1 and "scope:ephemeral" in adds[0], repr(calls))


def test_record_user_answers_deduped_reads_nothing_more(monkeypatch, tmp_path) -> None:
    """A deduped answer stops after the recent-titles read, with no transcript, model or write."""
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Q?")], {"answers": {"Q?": "A"}}, recent=[recent_answer("Q?", 1)],
        triage={"durable": binary(0.1)}, supersedes="old0001",
    )

    def unavailable():
        raise AssertionError("an uncaptured answer must not load the transcript")

    evt.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
    record_user_answers(evt)
    check("record deduped: only the recent-titles read", calls == [RECENT_LIST], repr(calls))


def test_record_user_answers_supersedes(monkeypatch, tmp_path) -> None:
    """A triage naming a candidate supersedes it by full id; the ledger keeps the old id, whose restore resolves to the replacement."""
    old = durable_answer("old0001cccc", title="Which language?", body="Rust")
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Which language?", labels=("Go", "Rust"))],
        {"answers": {"Which language?": "Go"}},
        candidates=[old, durable_answer("ans0001aaaa", title="Which language?", body="Go")],
    )
    evt.ctx.s[SessionAnswers].set(SessionAnswers(lines={"old0001cccc": "old0001 Which language? → Rust"}))
    prompts: list[str] = []
    monkeypatch.setattr(evt.ctx, "call_llm", lambda prompt, **kw: prompts.append(str(prompt)) or supersede_triage("old0001"))
    record_user_answers(evt)
    check("record supersede: supersede argv", ("answer", "supersede", "old0001cccc", "--by", "ans0001aaaa", "--json") in calls, repr(calls))
    check("record supersede: the fresh record is never its own candidate", prompts and all("ans0001aaaa\t" not in prompt for prompt in prompts), repr(prompts))
    lines = evt.ctx.s.load(SessionAnswers).lines
    check("refine supersede: ledger keeps both ids", list(lines) == ["old0001cccc", "ans0001aaaa"], repr(lines))


def test_record_user_answers_long_question(monkeypatch, tmp_path) -> None:
    """A question over the title cap records a clamped title plus the full text on a Question: line."""
    long_q = "Which retry policy should the sync loop use when the remote rejects a push? " * 5
    evt, calls = answer_event(monkeypatch, tmp_path, [question(long_q, labels=("Backoff", "Fail"))], {"answers": {long_q: "Backoff"}})
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("answer long: fixture exceeds the cap", len(long_q.encode()) > MAX_TITLE_BYTES)
    check("answer long: title clamped", adds and adds[0][-1] == clamp_title(long_q) and adds[0][-1] != long_q, repr(adds))
    check("answer long: Question: line after the answer", adds and f"--body=Backoff\nQuestion: {long_q}\nOptions: Backoff | Fail" in adds[0], repr(adds))
    lines = evt.ctx.s.load(SessionAnswers).lines
    check("answer long: ledger line renders the full question", lines.get("ans0001aaaa") == f"ans0001 {long_q} → Backoff", repr(lines))
    record = durable_answer("ans0001aaaa", title=clamp_title(long_q), body=f"Backoff\nQuestion: {long_q}\nOptions: Backoff | Fail")
    check("answer long: render_note_lines uses the full question", render_note_lines([{"kind": "answer", "answer": record}]) == [f"ans0001 {long_q} → Backoff"])

    triage_prompts: list[str] = []
    later, later_calls = answer_event(
        monkeypatch, tmp_path / "later", [question(long_q)], {"answers": {long_q: "Fail"}}, candidates=[record], added=("ans0002bbbb",),
    )
    monkeypatch.setattr(later.ctx, "call_llm", lambda prompt, **kw: triage_prompts.append(str(prompt)) or supersede_triage())
    record_user_answers(later)
    check("answer long: triage candidates carry the full question", any(f"ans0001aaaa\tans0001 {long_q} → Backoff" in prompt for prompt in triage_prompts), repr(triage_prompts))


def test_record_user_answers_reused_id_never_self_supersedes(monkeypatch, tmp_path) -> None:
    """An identical answer add reuses the candidate's id, so a triage naming it must not supersede it with itself."""
    same = durable_answer("old0001cccc", title="Which language?", body="Go")
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Which language?", labels=("Go", "Rust"))],
        {"answers": {"Which language?": "Go"}},
        candidates=[same], added=("old0001cccc",),
        triage={"durable": binary(0.1)}, supersedes="old0001",
    )
    record_user_answers(evt)
    check("refine reuse: no supersede call", not any(c[:2] == ("answer", "supersede") for c in calls), repr(calls))


def test_record_user_answers_supersede_needs_unique_prefix(monkeypatch, tmp_path) -> None:
    """A triage id supersedes only a candidate it names exactly or as a unique prefix, never one it merely extends."""
    candidates = [durable_answer("old0001cccc"), durable_answer("old0001dddd"), durable_answer("old0002eeee")]
    for named, want in (("old0001", None), ("old0002eeeeffff", None), ("old0001dddd", "old0001dddd"), ("old0002", "old0002eeee")):
        evt, calls = answer_event(
            monkeypatch, tmp_path / named, [question("Q?")], {"answers": {"Q?": "A"}},
            candidates=candidates, triage={"durable": binary(0.1)}, supersedes=named,
        )
        record_user_answers(evt)
        supersedes = [c[2] for c in calls if c[:2] == ("answer", "supersede")]
        check(f"refine prefix: {named} supersedes {want}", supersedes == ([want] if want else []), repr(supersedes))


def test_record_user_answers_unknown_supersede_ignored(monkeypatch, tmp_path) -> None:
    evt, calls = answer_event(
        monkeypatch, tmp_path, [question("Q?")], {"answers": {"Q?": "A"}},
        triage={"durable": binary(0.1)}, supersedes="nope123",
    )
    record_user_answers(evt)
    check("refine supersede: a non-candidate id never supersedes", not any(c[:2] == ("answer", "supersede") for c in calls), repr(calls))


def test_record_user_answers_silent_without_answers(monkeypatch, tmp_path) -> None:
    evt, calls = answer_event(monkeypatch, tmp_path, [question("Q?")], None)
    check("answer none: silent", record_user_answers(evt) is None)
    check("answer none: no CLI calls", calls == [], repr(calls))


def prompt_event(
    monkeypatch, tmp_path, candidates: list[dict], prompt: str = "work on auth", foreign: list[dict] | None = None, branch: str | None = "feat/x\n",
    *, state: Path | None = None, trunk: str | None = None, transcript=None, prompt_id: str | None = None, root_transcript=None,
):
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(common, "state_root", lambda: state or tmp_path / "state")
    evt = mock_event("UserPromptSubmit", prompt=prompt, transcript=transcript, session_dir=tmp_path)
    evt._raw["session_id"] = tmp_path.name
    if prompt_id is not None:
        evt._raw["prompt_id"] = prompt_id
    if root_transcript is not None:
        evt.ctx.root_transcript = root_transcript
    listings = {BRANCH_ANSWER_LIST: json.dumps(candidates), ANSWER_LIST: json.dumps([*(foreign or []), *candidates])}
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli(listings))
    monkeypatch.setattr(evt.ctx, "git", stub_git({("rev-parse", "--abbrev-ref", "HEAD"): branch, ("symbolic-ref", "--short", "refs/remotes/origin/HEAD"): trunk}))
    return evt


def test_float_session_answers_digest(monkeypatch, tmp_path) -> None:
    """The digest renders Q → A for the 8 most recent unseen durable answers and marks only those seen."""
    rows = [durable_answer(f"ans{i:04d}xxxx", title=f"Q{i}?", body=f"A{i}\nOptions: A{i} | B") for i in range(10)]
    result = float_session_answers(prompt_event(monkeypatch, tmp_path, rows))
    check("digest: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("digest: Q → A with the first body line only", "ans0000 Q0? → A0\n" in result.message, result.message)
        check("digest: caps at 8", "ans0007" in result.message and "ans0008" not in result.message, result.message)
        check("digest: +2 more tail", "+2 more — run `cc-notes answer list --label scope:durable --branch feat/x`" in result.message, result.message)
    check("digest: a later prompt never refires", float_session_answers(prompt_event(monkeypatch, tmp_path, rows)) is None)


def test_float_session_answers_empty_first_prompt_spends_digest(monkeypatch, tmp_path) -> None:
    """An empty first listing still claims the first prompt, so a later prompt gets no unfiltered digest."""
    check("digest empty: silent when nothing is listed", float_session_answers(prompt_event(monkeypatch, tmp_path, [])) is None)
    later = float_session_answers(prompt_event(monkeypatch, tmp_path, [durable_answer("ans0001aaaa")]))
    check("digest empty: a later prompt stays silent", later is None, repr(later))


def test_durable_answers_skip_expired(monkeypatch, tmp_path) -> None:
    """An expired answer never reaches the digest or the per-prompt filter."""
    rows = [durable_answer("live001aaaa", title="Tabs?", body="yes"), durable_answer("gone001bbbb", title="Spaces?", body="yes") | {"stale_at": "2026-09-15T00:00:00Z"}]
    digest = float_session_answers(prompt_event(monkeypatch, tmp_path, rows))
    check("expired: digest keeps the live answer", digest is not None and "live001" in (digest.message or ""), repr(digest))
    check("expired: digest drops the expired answer", digest is not None and "gone001" not in (digest.message or ""), repr(digest))
    evt = prompt_event(monkeypatch, tmp_path / "prompt", rows)
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(evt)
    options = offered(asked, "answer")
    check("expired: prompt filter never sees the expired answer", "live001aaaa" in options and "gone001bbbb" not in options, repr(options))


def test_branch_answers_scope_the_floats_to_the_current_branch(monkeypatch, tmp_path) -> None:
    """Both answer floats recall only the current branch's durable answers; another workstream's answer never reaches them."""
    rows = [durable_answer("auth001aaaa", title="Session store?", body="Redis")]
    foreign = [durable_answer("inc0001zzzz", title="How should incident updates be presented?", body="A chart on the card")]
    digest = float_session_answers(prompt_event(monkeypatch, tmp_path / "digest", rows, foreign=foreign))
    check("branch scope: digest floats the branch answer", digest is not None and "auth001" in (digest.message or ""), repr(digest))
    check("branch scope: digest never floats another branch's answer", digest is not None and "inc0001" not in (digest.message or ""), repr(digest))

    evt = prompt_event(monkeypatch, tmp_path / "prompt", rows, prompt="apply the incident fix", foreign=foreign)
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"answer": label("inc0001zzzz")}, asked))
    stage_prompt_answers(evt)
    options = offered(asked, "answer")
    check("branch scope: the pick sees only the branch answer", list(options) == ["none", "auth001aaaa"], repr(options))
    check(
        "branch scope: the pick sees the chosen answer, not just the question",
        options.get("auth001aaaa") == "Question it settled: Session store? | Recorded answer: Redis",
        repr(options),
    )
    check("branch scope: the pick reads the prompt", asked and asked[0][0] == "apply the incident fix", repr(asked))
    check("branch scope: a picked id outside the candidates floats nothing", float_prompt_answers(prompt_event(monkeypatch, tmp_path / "prompt", rows)) is None)


def names_prompt(args: list[str], prompt: str) -> bool:
    return args[1:] == ["answer", "match", "--json", "--label", "scope:durable", "--limit", str(common.ANSWER_MATCH_LIMIT), "--", prompt]


def test_a_ruling_with_no_anchor_floats_on_the_first_prompt_that_names_its_topic(monkeypatch, tmp_path) -> None:
    """The Akamai ruling carries no branch, path or dir, so only the prompt's own words can reach it, and they do on the first prompt, ahead of the branch's."""
    prompt = "journal cadence calls fail with 403s at the GSK edge"
    ruling = durable_answer("ff7fca1aaaa", title="Do we chase Akamai edge 403s (GSK or any tenant proxy) at all, ever?", body="No. Never a lane, a read, a report, a line to him.")
    evt = prompt_event(monkeypatch, tmp_path, [durable_answer("auth001aaaa", title="Session store?", body="Redis")], prompt=prompt)
    listed = evt.ctx.call_cli
    monkeypatch.setattr(evt.ctx, "call_cli", lambda args, **kw: json.dumps([ruling]) if names_prompt(args, prompt) else listed(args, **kw))
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"answer": label("ff7fca1aaaa")}))
    digest = float_session_answers(evt)
    message = digest.message or "" if digest else ""
    check("match: the ruling floats with its answer", "ff7fca1 Do we chase Akamai edge 403s" in message and "Never a lane" in message, message)
    check("match: the ruling comes before the branch's answers", message.find("ff7fca1") < message.find("auth001"), message)


def named_prompt_event(monkeypatch, tmp_path, prompt: str, named: list[dict], **kw):
    evt = prompt_event(monkeypatch, tmp_path, [durable_answer("auth001aaaa", title="Session store?", body="Redis")], prompt=prompt, **kw)
    listed = evt.ctx.call_cli
    monkeypatch.setattr(evt.ctx, "call_cli", lambda args, **kw: json.dumps(named) if names_prompt(args, prompt) else listed(args, **kw))
    return evt


def test_first_prompt_floats_only_the_named_answer_the_judge_keeps(monkeypatch, tmp_path) -> None:
    """The first prompt's matched answers go through the prompt judge: the one it picks floats, the rest never do."""
    prompt = "move the session store off redis before the auth migration"
    named = [durable_answer("kept001aaaa", title="Where does session state live?", body="Postgres"), durable_answer("drop001bbbb", title="Button color?", body="Blue")]
    evt = named_prompt_event(monkeypatch, tmp_path, prompt, named)
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"answer": label("kept001aaaa")}, asked))
    message = (float_session_answers(evt) or SimpleNamespace(message="")).message or ""
    check("judged: the judge reads the prompt", asked and asked[0][0] == prompt, repr(asked))
    check("judged: the judge is offered only the matched answers", list(offered(asked, "answer")) == ["none", "kept001aaaa", "drop001bbbb"], repr(asked))
    check("judged: the kept answer floats", "kept001" in message, message)
    check("judged: the rejected answer never floats", "drop001" not in message, message)

    rejected = named_prompt_event(monkeypatch, tmp_path / "none", prompt, named)
    monkeypatch.setattr(rejected.ctx, "decide", stub_decide(PICK_NONE))
    message = (float_session_answers(rejected) or SimpleNamespace(message="")).message or ""
    check("judged: none floats no matched answer", "kept001" not in message and "drop001" not in message and "auth001" in message, message)


def test_first_prompt_lists_no_branch_answers_on_the_trunk(monkeypatch, tmp_path) -> None:
    """On the remote's default branch, the newest answers recorded there say nothing about this session, so neither path lists them."""
    rows = [durable_answer(f"dev{i:04d}xxxx", title=f"Q{i}?") for i in range(10)]
    check("trunk: the first prompt lists nothing", float_session_answers(prompt_event(monkeypatch, tmp_path / "digest", rows, branch="dev\n", trunk="origin/dev\n")) is None)
    evt = prompt_event(monkeypatch, tmp_path / "prompt", rows, branch="dev\n", trunk="origin/dev\n")
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(evt)
    check("trunk: the prompt pick is offered none of them", asked == [], repr(asked))
    check("trunk: a feature branch still lists its answers", float_session_answers(prompt_event(monkeypatch, tmp_path / "feature", rows, trunk="origin/dev\n")) is not None)


LAUNCH = """You are working inside a multi-agent worker harness. You are a dispatched worker.
Report the task outcome exactly once with harness orchestration send --type worker_done --task-id {task}
Send a heartbeat every 5 minutes while actively working on the task.
=== TASK ===
Lane {lane}: read the whole brief and follow it exactly."""


def test_a_launch_template_draws_no_matched_answers(monkeypatch, tmp_path) -> None:
    """A first prompt that mostly repeats another session's first prompt is a template: it draws no match, and neither does a later templated prompt."""
    state = tmp_path / "state"
    ruling = [durable_answer("merge01aaaa", title="Who merges?", body="The owner")]
    first = named_prompt_event(monkeypatch, tmp_path / "lane-a", LAUNCH.format(task="task_a1", lane="alpha"), ruling, state=state)
    monkeypatch.setattr(first.ctx, "decide", stub_decide({"answer": label("merge01aaaa")}))
    check("template: the first launch is not yet known", "merge01" in ((float_session_answers(first) or SimpleNamespace(message="")).message or ""))

    own = named_prompt_event(monkeypatch, tmp_path / "lane-a", LAUNCH.format(task="task_a1", lane="alpha"), [durable_answer("other01cccc")], state=state)
    own_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(own.ctx, "decide", stub_decide(PICK_NONE, own_asked))
    stage_prompt_answers(own)
    check("template: a session's own first prompt never counts against it", own_asked != [], repr(own_asked))

    second = named_prompt_event(monkeypatch, tmp_path / "lane-b", LAUNCH.format(task="task_b2", lane="beta"), ruling, state=state)
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(second.ctx, "decide", stub_decide({"answer": label("merge01aaaa")}, asked))
    digest = float_session_answers(second)
    check("template: a repeated launch floats no matched answer", digest is not None and "merge01" not in (digest.message or "") and "auth001" in (digest.message or ""), repr(digest))
    check("template: the judge never runs", asked == [], repr(asked))

    again = named_prompt_event(monkeypatch, tmp_path / "lane-b", LAUNCH.format(task="task_b3", lane="beta"), ruling, state=state)
    monkeypatch.setattr(again.ctx, "decide", stub_decide({"answer": label("merge01aaaa")}, asked))
    stage_prompt_answers(again)
    check("template: a later templated prompt stages nothing", asked == [], repr(asked))

    person = "why does the journal cadence alert keep paging on the gsk tenant"
    root = named_prompt_event(monkeypatch, tmp_path / "root", person, ruling, state=state)
    monkeypatch.setattr(root.ctx, "decide", stub_decide({"answer": label("merge01aaaa")}))
    check("template: a prompt of a person's own words still matches", "merge01" in ((float_session_answers(root) or SimpleNamespace(message="")).message or ""))


def test_a_ruling_the_prompt_names_reaches_the_prompt_pick(monkeypatch, tmp_path) -> None:
    """A later prompt offers the answers its words name to the pick, beside the branch's."""
    prompt = "journal cadence calls fail with 403s at the GSK edge"
    evt = prompt_event(monkeypatch, tmp_path, [durable_answer("auth001aaaa", title="Session store?", body="Redis")], prompt=prompt)
    listed = evt.ctx.call_cli
    ruling = durable_answer("ff7fca1aaaa", title="Do we chase Akamai edge 403s?", body="No.")
    monkeypatch.setattr(evt.ctx, "call_cli", lambda args, **kw: json.dumps([ruling]) if names_prompt(args, prompt) else listed(args, **kw))
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(evt)
    options = offered(asked, "answer")
    check("match: the pick is offered the ruling and the branch answer", "ff7fca1aaaa" in options and "auth001aaaa" in options, repr(options))


def test_branch_answers_float_nothing_on_a_detached_head(monkeypatch, tmp_path) -> None:
    """A detached HEAD has no branch to scope to, so neither float lists answers or calls the model."""
    rows = [durable_answer("auth001aaaa", title="Session store?", body="Redis")]
    check("detached: digest silent", float_session_answers(prompt_event(monkeypatch, tmp_path / "digest", rows, branch="HEAD\n")) is None)
    evt = prompt_event(monkeypatch, tmp_path / "prompt", rows, branch="HEAD\n")
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"answer": label("auth001aaaa")}, asked))
    stage_prompt_answers(evt)
    check("detached: the pick never runs", asked == [], repr(asked))
    check("detached: nothing floats", float_prompt_answers(prompt_event(monkeypatch, tmp_path / "prompt", rows, branch="HEAD\n")) is None)


def test_a_prompt_never_floats_its_own_capture(monkeypatch, tmp_path) -> None:
    """The chat capture races the prompt's own stage, so neither float offers the answer recorded from that prompt; an older ruling this session recorded still floats."""
    prompt = "But also fix jev"
    own = durable_answer("own0001aaaa", title="2026-12-09 15:16 PST, chat: But also fix jev", body="But also  fix JEV\nTime: 2026-12-09 15:16 PST")
    older = durable_answer("old0001aaaa", title="2026-12-09 14:12 PST, chat: fix jev latency first", body="fix jev latency first\nTime: 2026-12-09 14:12 PST")
    evt = prompt_event(monkeypatch, tmp_path / "stage", [own, older], prompt=prompt)
    keep_session_answers(evt, [older])
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(evt)
    options = offered(asked, "answer")
    check("own capture: the pick is never offered the prompt's own capture", "own0001aaaa" not in options and "old0001aaaa" in options, repr(options))
    digest = float_session_answers(prompt_event(monkeypatch, tmp_path / "digest", [own, older], prompt=prompt))
    message = (digest.message or "") if digest else ""
    check("own capture: the first-prompt digest drops it and keeps the older ruling", "own0001" not in message and "old0001" in message, message)


def test_a_recorded_answer_stays_unseen_for_the_prompt_pick(monkeypatch, tmp_path) -> None:
    """Recording an answer keeps it for compaction but never marks it seen, so a later prompt it bears on can still float it."""
    evt = prompt_event(monkeypatch, tmp_path, [])
    keep_session_answers(evt, [durable_answer("ord0001aaaa", title="2026-12-08 21:55 PST, chat: keep the slower option", body="keep the slower option")])
    check("recorded: not seen", "ord0001aaaa" not in seen_answer_ids(evt), repr(seen_answer_ids(evt)))
    check("recorded: kept for compaction", "ord0001aaaa" in evt.ctx.s.load(SessionAnswers).lines)


def test_stage_prompt_answers_floats_on_the_next_prompt(monkeypatch, tmp_path) -> None:
    """A prompt's background pick floats on the next prompt, once, and never on the prompt that picked it."""
    rows = [durable_answer("auth001aaaa", title="Session store?", body="Redis"), durable_answer("ui00001bbbb", title="Button color?", body="Blue")]
    first = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(first.ctx, "decide", stub_decide({"answer": label("auth001aaaa")}))
    check("prompt answers: nothing staged yet, so the first prompt floats nothing", float_prompt_answers(first) is None)
    stage_prompt_answers(first)

    evt = prompt_event(monkeypatch, tmp_path, rows)
    result = float_prompt_answers(evt)
    check("prompt answers: warns", result is not None and result.action is Action.warn, repr(result))
    if result and result.message:
        check("prompt answers: only the picked answer, with his words", result.message.split("\n")[1:] == ["auth001 2026-09-14 17:00 PDT Session store? → Redis"], result.message)
    check("prompt answers: a staged pick floats once", float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)) is None)

    again = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(again.ctx, "decide", stub_decide({"answer": label("auth001aaaa")}))
    stage_prompt_answers(again)
    check("prompt answers: a floated answer never repeats", float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)) is None)

    later = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(later.ctx, "decide", stub_decide({"answer": label("ui00001bbbb")}))
    stage_prompt_answers(later)
    result = float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows))
    check("prompt answers: a later prompt floats its own pick", result is not None and "auth001" not in (result.message or "") and "ui00001" in (result.message or ""), repr(result))

    asked: list[tuple[object, dict]] = []
    quiet = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(quiet.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(quiet)
    check("prompt answers: all seen -> the classifier never runs", asked == [], repr(asked))
    check("prompt answers: all seen -> silent", float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)) is None)


def test_float_prompt_answers_drops_an_answer_surfaced_meanwhile(monkeypatch, tmp_path) -> None:
    """An answer marked seen between the pick and the float is dropped, not repeated."""
    rows = [durable_answer("auth001aaaa", title="Session store?", body="Redis"), durable_answer("ui00001bbbb", title="Button color?", body="Blue")]
    for pick in ("auth001aaaa", "ui00001bbbb"):
        staged = prompt_event(monkeypatch, tmp_path, rows)
        monkeypatch.setattr(staged.ctx, "decide", stub_decide({"answer": label(pick)}))
        stage_prompt_answers(staged)

    meanwhile = prompt_event(monkeypatch, tmp_path, rows)
    common.remember_answers(meanwhile, [rows[0]])
    result = float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows))
    check("prompt answers: the answer surfaced meanwhile is dropped", result is not None and "auth001" not in (result.message or "") and "ui00001" in (result.message or ""), repr(result))

    lone = prompt_event(monkeypatch, tmp_path / "lone", rows[:1])
    monkeypatch.setattr(lone.ctx, "decide", stub_decide({"answer": label("auth001aaaa")}))
    stage_prompt_answers(lone)
    common.remember_answers(prompt_event(monkeypatch, tmp_path / "lone", rows[:1]), rows[:1])
    check("prompt answers: a wholly stale pick floats nothing", float_prompt_answers(prompt_event(monkeypatch, tmp_path / "lone", rows[:1])) is None)


def test_float_prompt_answers_never_calls_out(monkeypatch, tmp_path) -> None:
    """The prompt path reads session state only: no model call, no cc-notes call, staged or not."""
    rows = [durable_answer("auth001aaaa", title="Session store?", body="Redis")]
    staged = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(staged.ctx, "decide", stub_decide({"answer": label("auth001aaaa")}))
    stage_prompt_answers(staged)

    for kind, evt in (("staged", prompt_event(monkeypatch, tmp_path, rows)), ("empty", prompt_event(monkeypatch, tmp_path, rows))):
        cli_calls: list[object] = []
        monkeypatch.setattr(evt.ctx, "call_cli", lambda *a, **k: cli_calls.append(a))
        monkeypatch.setattr(evt.ctx, "decide", _llm_boom)
        float_prompt_answers(evt)
        check(f"prompt answers: {kind} float runs no cc-notes CLI", cli_calls == [], repr(cli_calls))


def test_float_prompt_answers_fits_the_budget(monkeypatch, tmp_path) -> None:
    """Many staged picks float inside PROMPT_ANSWER_BUDGET; the answers that did not fit stay candidates for a later prompt."""
    rows = [durable_answer(f"ans{i:04d}xxxx", title=f"Long durable question number {i}? " + "z" * 60) for i in range(20)]
    for row in rows:
        staged = prompt_event(monkeypatch, tmp_path, rows)
        monkeypatch.setattr(staged.ctx, "decide", stub_decide({"answer": label(row["id"])}))
        stage_prompt_answers(staged)
    message = float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)).message
    shown = [r["id"] for r in rows if r["id"][:7] in message]
    check("prompt budget: inside PROMPT_ANSWER_BUDGET", len(message.encode()) <= PROMPT_ANSWER_BUDGET, str(len(message.encode())))
    check("prompt budget: some but not all floated", 0 < len(shown) < len(rows), repr(shown))

    later = prompt_event(monkeypatch, tmp_path, rows)
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(later.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(later)
    options = offered(asked, "answer")
    check("prompt budget: a floated answer is never offered again", options and shown[0] not in options, repr(options))
    check("prompt budget: an unfit answer stays a candidate", rows[-1]["id"] in options, repr(options))


def test_stage_prompt_answers_stages_nothing_when_the_classifier_fails(monkeypatch, tmp_path) -> None:
    """A timed-out or refused pick stages nothing, and the answer stays a candidate for the next prompt."""
    rows = [durable_answer("auth001aaaa")]
    evt = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(None))
    stage_prompt_answers(evt)
    check("prompt answers: a timed-out pick floats nothing", float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)) is None)

    refused = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(refused.ctx, "decide", stub_decide({"answer": Refused()}))
    stage_prompt_answers(refused)
    check("prompt answers: a refused pick floats nothing", float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)) is None)

    retry = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(retry.ctx, "decide", stub_decide({"answer": label("auth001aaaa")}))
    stage_prompt_answers(retry)
    check("prompt answers: an unfloated answer stays a candidate", float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows)) is not None)


def test_stage_prompt_answers_offers_full_ids_with_none_first(monkeypatch, tmp_path) -> None:
    """The pick offers none first, then each candidate by full id, and a choice floats only that answer."""
    rows = [durable_answer("auth001aaaa"), durable_answer("ui00001bbbb")]
    asked: list[tuple[object, dict]] = []
    picked = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setattr(picked.ctx, "decide", stub_decide({"answer": label("ui00001bbbb")}, asked))
    stage_prompt_answers(picked)
    check("prompt pick: none leads the options", list(offered(asked, "answer")) == ["none", "auth001aaaa", "ui00001bbbb"], repr(asked))
    result = float_prompt_answers(prompt_event(monkeypatch, tmp_path, rows))
    check("prompt pick: a choice floats that answer", result is not None and "ui00001" in (result.message or "") and "auth001" not in (result.message or ""), repr(result))

    twins = [durable_answer("abc1234aaaa", title="Tabs?"), durable_answer("abc1234bbbb", title="Spaces?")]
    asked = []
    shared = prompt_event(monkeypatch, tmp_path / "twins", twins)
    monkeypatch.setattr(shared.ctx, "decide", stub_decide({"answer": label("abc1234bbbb")}, asked))
    stage_prompt_answers(shared)
    check("prompt pick: a shared short id stays two options", list(offered(asked, "answer")) == ["none", "abc1234aaaa", "abc1234bbbb"], repr(asked))
    message = (float_prompt_answers(prompt_event(monkeypatch, tmp_path / "twins", twins)) or SimpleNamespace(message="")).message or ""
    check("prompt pick: a shared short id floats only the chosen answer", "Spaces?" in message and "Tabs?" not in message, message)

    empty = prompt_event(monkeypatch, tmp_path / "none", rows)
    monkeypatch.setattr(empty.ctx, "decide", stub_decide(PICK_NONE))
    stage_prompt_answers(empty)
    check("prompt pick: none stages nothing", float_prompt_answers(prompt_event(monkeypatch, tmp_path / "none", rows)) is None)


def restore_show_stubs(rows: list[dict]) -> dict[tuple[str, ...], str]:
    return {("answer", "show", row["id"], "--json"): json.dumps(row) for row in rows}


def owner_answer(answer_id: str, title: str = "Q?", body: str = "A", updated_at: str = "2026-09-15T00:00:00Z") -> dict:
    return {
        "id": answer_id,
        "title": title,
        "body": body,
        "tags": ["from:owner", "source:chat", "scope:durable"],
        "updated_at": updated_at,
    }


def ledger_list(evt) -> tuple[str, ...]:
    return ("ledger", "list", "--label", f"session:{evt.session_id}", "--json")


def restore_event(monkeypatch, tmp_path, rows: list[dict], *, transcript=None):
    evt = mock_event("SessionStart", source="compact", transcript=transcript, session_dir=tmp_path)
    evt._raw["session_id"] = "s-restore"
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli({**restore_show_stubs(rows), ledger_list(evt): "[]"}))
    monkeypatch.setattr(evt.ctx, "git", lambda *a: None)
    return evt


def test_restore_answers_after_compact(monkeypatch, tmp_path) -> None:
    """A compaction re-injects this agent's from:owner answers newest first."""
    evt, _ = answer_event(monkeypatch, tmp_path, [question("Which language?")], {"answers": {"Which language?": "Go"}})
    floated(record_user_answers, evt)
    float_session_answers(prompt_event(monkeypatch, tmp_path, [owner_answer("dig0001aaaa", title="Tabs?", body="yes")]))
    rows = [
        owner_answer("ans0001aaaa", title="Which language?", body="Go\nOptions: A | B", updated_at="2026-09-15T00:00:00Z"),
        owner_answer("dig0001aaaa", title="Tabs?", body="yes", updated_at="2026-09-16T00:00:00Z"),
    ]
    result = restore_after_compact(restore_event(monkeypatch, tmp_path, rows))
    check("answer restore: warns", result is not None and result.action is Action.warn, repr(result))
    lines = result.message.split("\n") if result else []
    check(
        "answer restore: header, fenced owner lines newest first with bodies",
        lines
        == [
            COMPACT_RESTORE_HEADER,
            "```",
            *COMMITMENT_COMMANDS,
            "",
            "dig0001 2026-09-15 17:00 PDT yes",
            "ans0001 2026-09-14 17:00 PDT Go",
            "```",
        ],
        repr(lines),
    )
    empty = restore_after_compact(restore_event(monkeypatch, tmp_path / "none", rows))
    check("answer restore: empty session restores only the commitment commands", empty is not None and empty.message == COMMANDS_ONLY, repr(empty))

    non_owner = restore_event(monkeypatch, tmp_path / "non_owner", [durable_answer("non0001aaaa")])
    with non_owner.ctx.s[SessionAnswers].mutate() as state:
        state.lines, state.owners = {"non0001aaaa": "line"}, {"non0001aaaa": "main"}
    non_owner_restored = restore_after_compact(non_owner)
    check("answer restore: non-owner answers never restore", non_owner_restored is not None and non_owner_restored.message == COMMANDS_ONLY, repr(non_owner_restored))

    legacy = restore_event(monkeypatch, tmp_path / "legacy", rows)
    with legacy.ctx.s[SessionAnswers].mutate() as state:
        state.lines = {"ans0001aaaa": "line"}
    restored = restore_after_compact(legacy)
    check("answer restore: a ledgered answer with no owner restores for the root", restored is not None and "ans0001" in restored.message, repr(restored))


def test_restore_answers_after_compact_scopes_to_the_agent(monkeypatch, tmp_path) -> None:
    """A lane's compaction restores only the answers that lane captured, and the root's only the root's."""
    lane, _ = answer_event(monkeypatch, tmp_path, [question("Which language?")], {"answers": {"Which language?": "Go"}})
    lane._raw["agent_id"] = "lane-1"
    record_user_answers(lane)
    float_session_answers(prompt_event(monkeypatch, tmp_path, [owner_answer("dig0001aaaa", title="Tabs?", body="yes")]))
    rows = [owner_answer("ans0001aaaa", title="Which language?", body="Go"), owner_answer("dig0001aaaa", title="Tabs?", body="yes")]

    def restored(agent: str | None) -> str:
        evt = restore_event(monkeypatch, tmp_path, rows)
        if agent:
            evt._raw["agent_id"] = agent
        return (restore_after_compact(evt) or SimpleNamespace(message="")).message or ""

    check("answer agent: the lane restores its own capture only", "ans0001" in restored("lane-1") and "dig0001" not in restored("lane-1"), restored("lane-1"))
    check("answer agent: the root restores its own float only", "dig0001" in restored(None) and "ans0001" not in restored(None), restored(None))
    check("answer agent: another lane restores nothing", restored("lane-2") == "", restored("lane-2"))


def test_restore_after_compact_ordered_owner_records(monkeypatch, tmp_path) -> None:
    """Unified restore emits the commitment commands, owner answers newest first, then touched records, and repeats no summary line."""
    rows = [
        owner_answer("old1111aaaa", title="Older order", body="Keep branch clean", updated_at="2026-12-05T10:00:00Z"),
        owner_answer("new2222bbbb", title="Newer order", body="B" * 200, updated_at="2026-12-05T12:00:00Z"),
    ]
    transcript = fixture_session(
        [
            {
                "type": "user",
                "isCompactSummary": True,
                "message": {
                    "role": "user",
                    "content": (
                        "Never merge without approval\n"
                        "Never merge without approval (answer 7089abc)\n"
                        "do not touch internal/store/store.go:42"
                    ),
                },
            }
        ]
    )
    evt = restore_event(monkeypatch, tmp_path, rows, transcript=transcript)
    with evt.ctx.s[SessionAnswers].mutate() as state:
        state.lines = {row["id"]: "line" for row in rows}
        state.owners = dict.fromkeys(state.lines, "main")
    _seed_touched(evt, [TouchedEntity(id="rec9999cccc", kind="note", title="Auth design", verbs=["read"], seq=1)])
    result = restore_after_compact(evt)
    lines = result.message.split("\n") if result else []
    check(
        "ordered restore: owner answers newest-first, then touched records",
        lines
        == [
            COMPACT_RESTORE_HEADER,
            "```",
            *COMMITMENT_COMMANDS,
            "",
            f"new2222 2026-12-05 04:00 PST {'B' * 200}",
            "old1111 2026-12-05 02:00 PST Keep branch clean",
            "",
            "note rec9999 Auth design",
            "`cc-notes show <id>` re-opens one.",
            "```",
        ],
        repr(lines),
    )


def test_compact_restore_owner_answers_cap_and_budget(monkeypatch, tmp_path) -> None:
    """Owner answers clip words and notes to RULING_WORDS_CAP and fit RESTORE_PART_BUDGET newest first behind a +N more pointer."""
    long_words = "w" * (RULING_WORDS_CAP + 80)
    long_notes = "n" * (RULING_WORDS_CAP + 80)
    clipped_row = {
        "id": "cap0001aaaa",
        "title": "Rollout policy?",
        "body": f"{long_words}\nOptions: Fast | Slow\nNotes: {long_notes}",
        "tags": ["from:owner", "source:askuserquestion", "scope:durable"],
        "updated_at": "2026-12-05T12:00:00Z",
    }
    clip_evt = restore_event(monkeypatch, tmp_path / "clip", [clipped_row])
    with clip_evt.ctx.s[SessionAnswers].mutate() as state:
        state.lines = {"cap0001aaaa": "line"}
        state.owners = {"cap0001aaaa": "main"}
    clip_res = restore_after_compact(clip_evt)
    clip_msg = clip_res.message if clip_res else ""
    expected_words = "w" * (RULING_WORDS_CAP - 1) + "…"
    expected_notes = "n" * (RULING_WORDS_CAP - 1) + "…"
    expected_line = f"cap0001 2026-12-05 04:00 PST Rollout policy? → {expected_words} (Notes: {expected_notes})"
    check(
        "answer cap: clips words and notes to RULING_WORDS_CAP while keeping answer id",
        expected_line in clip_msg and long_words not in clip_msg and long_notes not in clip_msg,
        clip_msg,
    )

    base = datetime(2026, 12, 5, 10, 0, tzinfo=UTC)
    many = [
        owner_answer(
            f"ans{i:04d}aaaa",
            title=f"Order {i:02d}",
            body=f"ruling-{i:02d} " + "x" * 210,
            updated_at=(base + timedelta(minutes=i)).isoformat().replace("+00:00", "Z"),
        )
        for i in range(40)
    ]
    budget_dir = tmp_path / "budget"
    budget_evt = restore_event(monkeypatch, budget_dir, many)
    with budget_evt.ctx.s[SessionAnswers].mutate() as state:
        state.lines = {a["id"]: "line" for a in many}
        state.owners = dict.fromkeys(state.lines, "main")
    parts = [restore_after_compact(budget_evt)]
    while (more := continue_compact_restore(mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=budget_dir))) is not None:
        parts.append(more)
    messages = [p.message for p in parts if p]
    joined = "\n".join(messages)
    shown = sum(1 for i in range(40) if f"ans{i:04d} " in joined)
    hidden = 40 - shown
    check(
        "answer budget: fits within one or two restore parts",
        1 <= len(messages) <= 2 and all(len(m.encode()) <= RESTORE_PART_BUDGET for m in messages),
        str([len(m.encode()) for m in messages]),
    )
    check(
        "answer budget: keeps newest, drops oldest, and emits +N more pointer",
        0 < shown < 40
        and "ans0039 " in joined
        and "ans0000 " not in joined
        and joined.index("ans0039 ") < joined.index("ans0038 ")
        and f"+{hidden} more, `ccn answer search <query>`" in joined,
        f"shown={shown} tail={joined[-200:]!r}",
    )


def test_restore_answers_after_compact_refreshes_ledger(monkeypatch, tmp_path) -> None:
    """The restore renders each ledgered answer's current record: superseded ones as their live replacement, removed and expired ones not at all."""
    restore = restore_event(
        monkeypatch, tmp_path,
        [
            owner_answer("old0001aaaa", title="Which language?", body="Rust") | {"superseded_by": ["mid0001bbbb"]},
            owner_answer("mid0001bbbb", title="Which language?", body="Go") | {"superseded_by": ["new0001cccc"]},
            owner_answer("new0001cccc", title="Which language?", body="Zig"),
            owner_answer("exp0001dddd", title="Tabs?", body="yes") | {"stale_at": "2026-09-15T00:00:00Z"},
            owner_answer("kep0001eeee", title="Deploy on Fridays?", body="No, never"),
        ],
    )
    with restore.ctx.s[SessionAnswers].mutate() as state:
        state.lines = {
            "old0001aaaa": "old0001 Which language? → Rust",
            "rmd0001ffff": "rmd0001 Removed? → gone",
            "exp0001dddd": "exp0001 Tabs? → yes",
            "kep0001eeee": "kep0001 Deploy on Fridays? → No",
        }
        state.owners = dict.fromkeys(state.lines, "main")
    message = (restore_after_compact(restore) or SimpleNamespace(message="")).message or ""
    check("answer refresh: superseded answer restores as its live head", "new0001 2026-09-14 17:00 PDT Zig" in message and "old0001" not in message and "mid0001" not in message, message)
    check("answer refresh: removed and expired answers dropped", "rmd0001" not in message and "exp0001" not in message, message)
    check("answer refresh: a live answer restores", "kep0001 2026-09-14 17:00 PDT No, never" in message, message)


def test_current_answers_fetches_only_requested_ids(monkeypatch, tmp_path) -> None:
    evt = mock_event("SessionStart", source="compact", session_dir=tmp_path)
    calls: list[tuple[str, ...]] = []
    rows = [
        owner_answer("old0001aaaa", body="Old") | {"superseded_by": ["mid0001bbbb"], "live_head": ["new0001cccc"]},
        owner_answer("mid0001bbbb", body="Mid") | {"superseded_by": ["new0001cccc"]},
        owner_answer("new0001cccc", body="New"),
        owner_answer("del0001dddd", body="Gone") | {"deleted": True},
        owner_answer("exp0001eeee", body="Stale") | {"stale_at": "2026-09-15T00:00:00Z"},
        owner_answer("cyc0001ffff", body="Loop A") | {"superseded_by": ["cyc0002ffff"]},
        owner_answer("cyc0002ffff", body="Loop B") | {"superseded_by": ["cyc0001ffff"]},
        owner_answer("liv0001gggg", body="Live"),
    ]
    delegate = stub_cli(restore_show_stubs(rows))

    def recording_cli(args, **kw):
        calls.append(tuple(args[1:]))
        return delegate(args, **kw)

    monkeypatch.setattr(evt.ctx, "call_cli", recording_cli)
    check("current_answers: empty ids issues zero cli calls", common.current_answers(evt, []) == [] and calls == [], repr(calls))

    got = common.current_answers(evt, ["old0001aaaa", "del0001dddd", "exp0001eeee", "cyc0001ffff", "liv0001gggg"])
    check("current_answers: resolves live head, drops deleted/expired/cycle", [a["id"] for a in got] == ["new0001cccc", "liv0001gggg"], repr(got))
    check("current_answers: never invokes answer list", all(c[:2] == ("answer", "show") for c in calls), repr(calls))
    check("current_answers: skips intermediate hop when live_head is present", ("answer", "show", "mid0001bbbb", "--json") not in calls, repr(calls))
    check("current_answers: bounded per-id calls", len(calls) == 7, repr(calls))


def test_render_answer_line_multiline_answer(monkeypatch, tmp_path) -> None:
    """Every body line before the first metadata line is the answer, rendered on one line, in recall and triage alike."""
    record = durable_answer("ans0001aaaa", title="Rollout plan?", body="Canary first\nthen 10%\nOptions: A | B\nNotes: slow")
    entry = {"kind": "answer", "answer": record, "reasons": []}
    check("multiline: recall line joins the answer lines", render_note_lines([entry]) == ["ans0001 Rollout plan? → Canary first / then 10%"], repr(render_note_lines([entry])))
    triage_prompts: list[str] = []
    evt, calls = answer_event(monkeypatch, tmp_path, [question("Rollout plan?")], {"answers": {"Rollout plan?": "B"}}, candidates=[record], added=("ans0002bbbb",))
    monkeypatch.setattr(evt.ctx, "call_llm", lambda prompt, **kw: triage_prompts.append(str(prompt)) or supersede_triage())
    record_user_answers(evt)
    check("multiline: triage candidate carries the whole answer", any("ans0001aaaa\tans0001 Rollout plan? → Canary first / then 10%" in p for p in triage_prompts), repr(triage_prompts))


def test_render_answer_line() -> None:
    entry = {"kind": "answer", "answer": durable_answer("ans0001aaaa", title="Q?", body="Go\nOptions: Go | Rust") | {"drift": "stale"}, "reasons": ["path"]}
    check("render answer: Q → A, drift, reasons", render_answer_line(entry) == "ans0001 Q? → Go [stale] (path)", render_answer_line(entry))
    check("render answer: parse_relevant keeps answer entries", parse_relevant(json.dumps([entry])) == [entry])
    check("render answer: dispatch", render_note_lines([entry]) == [render_answer_line(entry)])


def test_answer_file_surfacing_toggle(monkeypatch, tmp_path) -> None:
    """Answers anchored to a read file surface only once `cc-notes.answers.fileSurfacing` is true."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    entries = [{"kind": "answer", "answer": durable_answer("ans0001aaaa", title="Q?", body="Go"), "reasons": ["path"]}, note_entry("note001aaaa")]
    mapping = {("relevant", "src/a.go", "--limit", "0", "--json"): json.dumps(entries)}
    toggle = ("config", "--type=bool", "--get", "cc-notes.answers.fileSurfacing")
    monkeypatch.setattr(surface_module, "surface_filter", lambda evt, fresh, *, path, touched: fresh)

    off = mock_event("PostToolUse", tool="Read", file="src/a.go", session_dir=tmp_path / "off")
    monkeypatch.setattr(off.ctx, "call_cli", stub_cli(mapping))
    monkeypatch.setattr(off.ctx, "git", stub_git({toggle: None}))
    result = floated(float_note_context, off)
    check("toggle off: the note floats", result is not None and "note001" in (result.message or ""), repr(result))
    check("toggle off: the answer is dropped", result is not None and "ans0001" not in (result.message or ""), repr(result))

    on = mock_event("PostToolUse", tool="Read", file="src/a.go", session_dir=tmp_path / "on")
    monkeypatch.setattr(on.ctx, "call_cli", stub_cli(mapping))
    monkeypatch.setattr(on.ctx, "git", stub_git({toggle: "true\n"}))
    result = floated(float_note_context, on)
    check("toggle on: the answer floats as Q → A", result is not None and "ans0001 Q? → Go (path)" in (result.message or ""), repr(result))


def test_answer_file_surfacing_bookkeeping(monkeypatch, tmp_path) -> None:
    """File-surfaced answers skip expired records, cap after filtering, and enter the answers seen scope and ledger."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(surface_module, "surface_filter", lambda evt, fresh, *, path, touched: fresh)
    toggle = ("config", "--type=bool", "--get", "cc-notes.answers.fileSurfacing")
    answers = [{"kind": "answer", "answer": durable_answer(f"ans{i:04d}xxxx", title=f"Q{i}?"), "reasons": ["path"]} for i in range(12)]
    expired = {"kind": "answer", "answer": durable_answer("exp0001aaaa", title="Old?") | {"drift": "EXPIRED", "stale_at": "2026-09-15T00:00:00Z"}, "reasons": ["path"]}
    payload = json.dumps([expired, *answers, note_entry("note001aaaa")])
    mapping = {("relevant", "src/a.go", "--limit", "0", "--json"): payload}

    off = mock_event("PostToolUse", tool="Read", file="src/a.go", session_dir=tmp_path / "off")
    monkeypatch.setattr(off.ctx, "call_cli", stub_cli(mapping))
    monkeypatch.setattr(off.ctx, "git", stub_git({toggle: None}))
    result = floated(float_note_context, off)
    check("file answers: dropped answers never starve the note", result is not None and "note001" in (result.message or ""), repr(result))

    on = mock_event("PostToolUse", tool="Read", file="src/a.go", session_dir=tmp_path / "on")
    monkeypatch.setattr(on.ctx, "call_cli", stub_cli(mapping))
    monkeypatch.setattr(on.ctx, "git", stub_git({toggle: "true\n"}))
    message = (floated(float_note_context, on) or SimpleNamespace(message="")).message or ""
    check("file answers: expired answer dropped", "exp0001" not in message, message)
    check("file answers: capped at ten after filtering", "ans0009" in message and "ans0010" not in message and "note001" not in message, message)
    ledger = on.ctx.s.load(SessionAnswers).lines
    check("file answers: surfaced answers ledgered", list(ledger) == [f"ans{i:04d}xxxx" for i in range(10)], repr(ledger))
    prompt = prompt_event(monkeypatch, tmp_path / "on", [durable_answer("ans0000xxxx", title="Q0?")])
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(prompt.ctx, "decide", stub_decide(PICK_NONE, asked))
    stage_prompt_answers(prompt)
    check("file answers: prompt recall never re-offers a file-surfaced answer", asked == [], repr(asked))


class MonkeyPatch:
    """Minimal monkeypatch supporting setattr, setenv and delenv with automatic teardown."""

    def __init__(self) -> None:
        self._undo: list = []

    def setattr(self, target, name, value) -> None:
        old = getattr(target, name)
        self._undo.append(lambda: setattr(target, name, old))
        setattr(target, name, value)

    def setenv(self, name: str, value: str) -> None:
        self._save_env(name)
        os.environ[name] = value

    def delenv(self, name: str, raising: bool = True) -> None:
        if raising and name not in os.environ:
            raise KeyError(name)
        self._save_env(name)
        os.environ.pop(name, None)

    def _save_env(self, name: str) -> None:
        old = os.environ.get(name)
        self._undo.append(lambda: os.environ.pop(name, None) if old is None else os.environ.__setitem__(name, old))

    def teardown(self) -> None:
        for undo in reversed(self._undo):
            undo()


def test_answer_reads_spawn_once_until_the_authority_changes(monkeypatch, tmp_path) -> None:
    """Two hooks reading the same durable answers share one cc-notes run until a write moves the authority's WAL."""
    authority = tmp_path / "repo" / ".git" / "cc-notes-managed"
    authority.mkdir(parents=True)
    (authority / "authority-v3.db").write_bytes(b"db")
    rows = [durable_answer("auth001aaaa", title="Session store?", body="Redis")]
    evt = prompt_event(monkeypatch, tmp_path, rows)
    monkeypatch.setenv("CLAUDE_PROJECT_DIR", str(tmp_path / "repo"))
    monkeypatch.delenv("CCN_REPO", raising=False)
    calls: list[tuple[str, ...]] = []
    listed = evt.ctx.call_cli
    monkeypatch.setattr(evt.ctx, "call_cli", lambda args, **kw: (calls.append(tuple(args[1:])), listed(args, **kw))[1])
    monkeypatch.setattr(common, "ANSWER_READS", common.OrderedDict())
    first, second = common.branch_answers(evt), common.branch_answers(evt)
    check("cache: one spawn serves both reads", calls == [BRANCH_ANSWER_LIST] and first == second == rows, repr(calls))
    (authority / "authority-v3.db-wal").write_bytes(b"write")
    common.branch_answers(evt)
    check("cache: a WAL write reruns the read", calls == [BRANCH_ANSWER_LIST] * 2, repr(calls))
    other = tmp_path / "other" / ".git" / "cc-notes-managed"
    other.mkdir(parents=True)
    (other / "authority-v3.db").write_bytes(b"db")
    monkeypatch.setenv("CCN_REPO", str(tmp_path / "other"))
    common.branch_answers(evt)
    check("cache: $CCN_REPO stamps the repository the CLI reads", calls == [BRANCH_ANSWER_LIST] * 3, repr(calls))
    (other / "authority-v3.db-wal").write_bytes(b"write")
    common.branch_answers(evt)
    check("cache: a write to the $CCN_REPO authority reruns the read", calls == [BRANCH_ANSWER_LIST] * 4, repr(calls))
    monkeypatch.delenv("CCN_REPO")
    (tmp_path / "repo" / ".git" / "config").write_text('[CC-NOTES]\n\tStorage = {"CommonDir":"/elsewhere"}\n')
    common.branch_answers(evt)
    common.branch_answers(evt)
    check("cache: a storage binding in any spelling always runs", calls == [BRANCH_ANSWER_LIST] * 6, repr(calls))


def test_cursor_mcp_tool_names(tmp_path) -> None:
    """Cursor MCP naming forms resolve through cc_notes_mcp_tool while rejecting foreign servers."""
    cases: list[tuple[str, str | None]] = [
        ("MCP:cc-notes:note_add", "note_add"),
        ("MCP:cc-notes/task_done", "task_done"),
        ("MCP:plugin_cc-notes_cc-notes:status", "status"),
        ("MCP:user-cc-notes:doc_add", "doc_add"),
        ("user-cc-notes-note_add", "note_add"),
        ("mcp__user-cc-notes__status", "status"),
        ("MCP:evil:note_add", None),
        ("MCP:cc-notes-evil:status", None),
        ("MCP:cc-notes", None),
        ("MCP:cc-notes:", None),
        ("user-cc-notes-", None),
        ("user-other-note_add", None),
    ]
    for tool_name, expected in cases:
        got = cc_notes_mcp_tool(tool_name)
        check(f"cursor-mcp: {tool_name!r} -> {expected!r}", got == expected, repr(got))

    write_cond = workflow.CcNotesMcpWrite()
    check(
        "cursor-mcp: CcNotesMcpWrite matches Cursor note_add",
        check_condition(write_cond, mock_tool_event(tool="MCP:cc-notes:note_add", event=Event.PostToolUse, session_dir=tmp_path)),
    )
    check(
        "cursor-mcp: CcNotesMcpWrite rejects Cursor read tool",
        not check_condition(write_cond, mock_tool_event(tool="MCP:cc-notes:status", event=Event.PostToolUse, session_dir=tmp_path)),
    )
    check(
        "cursor-mcp: CcNotesMcpWrite rejects foreign Cursor server",
        not check_condition(write_cond, mock_tool_event(tool="MCP:evil:note_add", event=Event.PostToolUse, session_dir=tmp_path)),
    )

    mcp_evt = mock_tool_event(
        tool="MCP:cc-notes:note_add",
        event=Event.PostToolUse,
        tool_input={"title": "Cursor note"},
        output=json.dumps({"id": "cur0001aaaa", "title": "Cursor note"}),
        session_dir=tmp_path / "compact",
    )
    record_touched_entities(mcp_evt)
    touched = mcp_evt.ctx.s.load(TouchedEntities).entries
    check("cursor-mcp: compact tracker records Cursor MCP create", [e.id for e in touched] == ["cur0001aaaa"], repr(touched))


def test_cursor_ask_question_schema(monkeypatch, tmp_path) -> None:
    """Cursor AskQuestion payloads map id/prompt/options[].label and multi-select lists cleanly."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")
    questions = [
        {
            "id": "db",
            "prompt": "Which database?",
            "options": [
                {"id": "pg", "label": "PostgreSQL"},
                {"id": "sqlite", "label": "SQLite"},
            ],
        },
        {
            "id": "targets",
            "prompt": "Which targets?",
            "allow_multiple": True,
            "options": [
                {"id": "ide", "label": "Cursor IDE"},
                {"id": "cloud", "label": "Cloud Agents"},
            ],
        },
    ]
    evt = mock_tool_event(
        tool="AskQuestion",
        event=Event.PostToolUse,
        tool_input={"questions": questions},
        session_dir=tmp_path,
    )
    evt._raw["tool_response"] = {
        "answers": {
            "db": "pg",
            "targets": ["ide", "cloud"],
        }
    }
    calls: list[tuple[str, ...]] = []
    ids = iter(("ansc001aaaa", "ansc002bbbb"))

    def _call(args, *, input=None, timeout=30, env=None, throw=True):
        calls.append(tuple(args[1:]))
        if args[1:3] == ["answer", "add"]:
            return json.dumps({"id": next(ids)})
        return "{}"

    monkeypatch.setattr(evt.ctx, "call_cli", _call)
    monkeypatch.setattr(evt.ctx, "git", stub_git(ANSWER_GIT))
    record_user_answers(evt)
    adds = answer_adds(calls)
    check("cursor-ask: recorded both questions", len(adds) == 2, repr(adds))
    check(
        "cursor-ask: resolved option id to label",
        "Which database?" in adds[0] and any(arg.startswith("--body=PostgreSQL\n") for arg in adds[0]),
        repr(adds[0]),
    )
    check(
        "cursor-ask: resolved multi-select option ids to comma-joined labels",
        "Which targets?" in adds[1] and any(arg.startswith("--body=Cursor IDE, Cloud Agents\n") for arg in adds[1]),
        repr(adds[1]),
    )


def test_cursor_precompact_restore_flow(monkeypatch, tmp_path) -> None:
    """PreCompact arms UserPromptSubmit restoration on hosts without compact SessionStart; Claude Code leaves the build to SessionStart."""
    monkeypatch.setattr(common.shutil, "which", lambda _name, **_: "/usr/bin/cc-notes")

    cur_dir = tmp_path / "cursor"
    with reqenv.use_request(reqenv.RequestOverrides(env={"CAPT_HOOK_PROVIDER": "cursor"}, cwd=str(tmp_path), client_ppid=0, session_id="s-cursor")):
        pre = mock_event("PreCompact", session_dir=cur_dir)
        _seed_touched(pre, [TouchedEntity(id="aaa0001", kind="note", title="Cursor Note", verbs=["create"], seq=0)])
        with pre.ctx.s[SessionAnswers].mutate() as st:
            st.lines = {"ans0001aaaa": "line"}
            st.owners = {"ans0001aaaa": "main"}
        pre_res = mark_pending_compact_restore(pre)
        check("precompact: returns fenced steering text", pre_res is not None and pre_res.message == PRECOMPACT_STEERING, repr(pre_res))
        check("precompact: format_output emits a cursor user_message", format_output(Event.PreCompact, pre_res) == {"user_message": PRECOMPACT_STEERING}, repr(format_output(Event.PreCompact, pre_res)))
        pending = pre.ctx.s.load(PendingCompactRestore)
        check("precompact: sets pending entities", "main" in pending.entities, repr(pending))

        prompt = mock_event("UserPromptSubmit", session_dir=cur_dir)
        prompt._raw["session_id"] = "s-cursor"
        monkeypatch.setattr(
            prompt.ctx,
            "call_cli",
            stub_cli({**restore_show_stubs([owner_answer("ans0001aaaa", title="Use Go?", body="Yes")]), ledger_list(prompt): "[]"}),
        )
        monkeypatch.setattr(prompt.ctx, "git", lambda *a: None)
        check("precompact: PendingCompactEntities matches", check_condition(PendingCompactEntities(), prompt))
        ent_res = restore_after_precompact(prompt)
        check(
            "precompact: restores owner answers before touched entities on next prompt",
            ent_res is not None
            and "ans0001 2026-09-14 17:00 PDT Yes" in ent_res.message
            and "Cursor Note" in ent_res.message
            and ent_res.message.index("ans0001 2026-09-14 17:00 PDT Yes") < ent_res.message.index("Cursor Note"),
            repr(ent_res),
        )
        check("precompact: clears pending state", not check_condition(PendingCompactEntities(), prompt))

    cc_dir = tmp_path / "claude"
    with reqenv.use_request(reqenv.RequestOverrides(env={"CAPT_HOOK_PROVIDER": "claude"}, cwd=str(tmp_path), client_ppid=0, session_id="s-restore")):
        cc_pre = mock_event("PreCompact", session_dir=cc_dir)
        _seed_touched(cc_pre, [TouchedEntity(id="bbb0002", kind="task", title="CC Task", verbs=["create"], seq=0)])
        with cc_pre.ctx.s[SessionAnswers].mutate() as st:
            st.lines = {"ans0002bbbb": "line"}
            st.owners = {"ans0002bbbb": "main"}
        mark_pending_compact_restore(cc_pre)
        with cc_pre.ctx.s[PendingCompactRestore].mutate() as pending:
            pending.owner_orders["main"] = OwnerOrderRestore(
                generation=1,
                done=True,
                picks=[PickedOwnerOrder(text="Never force push to main", at="2026-12-05T11:00:00+00:00")],
                pending=True,
            )

        mid_prompt = mock_event("UserPromptSubmit", session_dir=cc_dir)
        mid_prompt._raw["session_id"] = "s-restore"
        mid_calls: list[tuple[str, ...]] = []
        monkeypatch.setattr(mid_prompt.ctx, "call_cli", lambda args, **_kw: mid_calls.append(tuple(args)) or "[]")
        mid_res = restore_after_precompact(mid_prompt)
        mid_pending = mid_prompt.ctx.s.load(PendingCompactRestore)
        check(
            "precompact cc: prompt during compaction does not build or clear pending state",
            mid_res is None
            and mid_calls == []
            and "main" in mid_pending.entities
            and mid_pending.owner_orders["main"].pending,
            repr((mid_res, mid_calls, mid_pending)),
        )

        cc_compact = restore_event(monkeypatch, cc_dir, [owner_answer("ans0002bbbb", title="Keep CC?", body="Yes")])
        cc_res = restore_after_compact(cc_compact)
        check(
            "precompact cc: SessionStart(compact) restores owner answers, orders, and entities once",
            cc_res is not None
            and "ans0002 2026-09-14 17:00 PDT Yes" in cc_res.message
            and "Never force push to main" in cc_res.message
            and "CC Task" in cc_res.message,
            repr(cc_res),
        )
        cc_prompt = mock_event("UserPromptSubmit", session_dir=cc_dir)
        check("precompact cc: the next prompt repeats nothing", restore_after_precompact(cc_prompt) is None)
        check("precompact cc: pending state cleared on the next prompt", not check_condition(PendingCompactEntities(), cc_prompt))


def _prompt_id(text: str) -> str:
    return f"prompt-{hashlib.sha1(text.encode()).hexdigest()[:12]}"


def _typed_row(text: str) -> dict:
    return {
        "type": "user",
        "uuid": f"u-{_prompt_id(text)}",
        "promptId": _prompt_id(text),
        "promptSource": "typed",
        "message": {"role": "user", "content": text},
    }


def _chat_order_event(
    monkeypatch,
    tmp_path,
    prompt: str,
    *,
    event: str = "UserPromptSubmit",
    transcript=None,
    typed: tuple[str, ...] = (),
    prompt_id: str | None = None,
    agent_id: str | None = None,
    decide_fn=None,
    retrieval_text: str | BaseException = "",
    llm_fn=None,
    added_ids: tuple[str, ...] = ("ord0001aaaa",),
    branch: str = "feat/x\n",
):
    if transcript is None:
        transcript = fixture_session([_typed_row(text) for text in (*typed, prompt) if text])
    evt = mock_event(event, prompt=prompt, command="git status", transcript=transcript, session_dir=tmp_path)
    if event == "UserPromptSubmit":
        evt._raw["prompt_id"] = prompt_id or _prompt_id(prompt)
    if agent_id:
        evt._raw["agent_id"] = agent_id
    calls: list[list[str]] = []
    remaining = list(added_ids)

    def fake_cli(args, **_kwargs):
        calls.append(list(args))
        if args[:3] == ["cc-notes", "answer", "add"]:
            aid = remaining.pop(0) if remaining else "ord9999zzzz"
            return json.dumps({"id": aid})
        if args[:3] == ["cc-notes", "answer", "edit"]:
            return json.dumps({"id": args[3]})
        return None

    def fake_llm(template, *args, response_model=None, **kwargs):
        if isinstance(retrieval_text, BaseException):
            raise retrieval_text
        return RetrievalText(retrieval_text=retrieval_text)

    monkeypatch.setattr(evt.ctx, "call_cli", fake_cli)
    monkeypatch.setattr(evt.ctx, "git", stub_git({("rev-parse", "--abbrev-ref", "HEAD"): branch}))
    monkeypatch.setattr(evt.ctx, "decide", decide_fn or stub_decide({"order": binary(0.95)}))
    monkeypatch.setattr(evt.ctx, "call_llm", llm_fn or fake_llm)
    return evt, calls


def float_notices_at_next_tool_call(evt):
    return float_deferred_notices(mock_event("PostToolUse", tool="Bash", command="git status", session_dir=evt.ctx.s._dir))


def test_float_deferred_notices_holds_on_automated_prompts(tmp_path) -> None:
    staged = "Recorded cc-notes answer `ace5b82`."
    automated = {
        "cci channel": '<channel source="plugin:cc-inbox:channel" kind="note" lane="worker-a" seq="1001">\n@12:00 PM\n1001 note worker-a>peer:00000001 Placeholder status note.\n</channel>',
        "task notification": "<task-notification>\n<task-id>task-0001</task-id>\n<status>completed</status>\n<summary>Background command finished</summary>\n</task-notification>",
        "teammate message": 'Another Claude session sent a message:\n<teammate-message teammate_id="worker-2" color="green">\nPlaceholder peer message.\n</teammate-message>',
        "cross-session notice": "[Cross-session delivery notice] Your message to lane-1 was delivered.",
    }
    for name, prompt in automated.items():
        session = tmp_path / name.replace(" ", "-")
        evt = mock_event("UserPromptSubmit", prompt=prompt, session_dir=session)
        with evt.ctx.s[DeferredNotices].mutate() as state:
            state.by_agent = {"main": [staged]}
        check(f"deferred hold: {name} floats nothing", float_deferred_notices(evt) is None)
        check(f"deferred hold: {name} keeps the notice", evt.ctx.s.load(DeferredNotices).by_agent.get("main") == [staged])
        typed = float_deferred_notices(mock_event("UserPromptSubmit", prompt="keep going", session_dir=session))
        check(f"deferred hold: next typed prompt after {name} floats it", typed is not None and "ace5b82" in (typed.message or ""), repr(typed))
    cron = "Give the owner a 30-minute status."
    cron_evt = mock_event(
        "UserPromptSubmit",
        prompt=cron,
        session_dir=tmp_path / "cron",
        transcript=fixture_session([{"type": "user", "uuid": "u-cron", "isMeta": True, "promptSource": "system", "message": {"role": "user", "content": cron}}]),
    )
    with cron_evt.ctx.s[DeferredNotices].mutate() as state:
        state.by_agent = {"main": [staged]}
    check("deferred hold: cron fire floats nothing", float_deferred_notices(cron_evt) is None)
    tool = float_notices_at_next_tool_call(cron_evt)
    check("deferred hold: the next tool call floats the held notice", tool is not None and "ace5b82" in (tool.message or ""), repr(tool))


def _run_chat_order_passes(evt):
    fg = stage_chat_orders(evt)
    check("chat order foreground: returns None", fg is None, repr(fg))
    bg = record_chat_orders(evt)
    check("chat order background: returns None", bg is None, repr(bg))
    return float_notices_at_next_tool_call(evt)


def test_stage_chat_orders_foreground(monkeypatch, tmp_path) -> None:
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    def unavailable():
        raise AssertionError("foreground pass must not read the transcript")

    def no_cli(args, **_kwargs):
        raise AssertionError(f"foreground pass must not shell out: {args!r}")

    def no_git(*args, **_kwargs):
        raise AssertionError(f"foreground pass must not call git: {args!r}")

    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-fg")
    with reqenv.use_request(overrides):
        evt = mock_event("UserPromptSubmit", prompt="ship all of those fixes and merge them", session_dir=tmp_path)
        evt._raw["prompt_id"] = "prompt-fg"
        evt.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
        monkeypatch.setattr(evt.ctx, "decide", _llm_boom)
        monkeypatch.setattr(evt.ctx, "call_cli", no_cli)
        monkeypatch.setattr(evt.ctx, "git", no_git)
        check("stage foreground: returns None", stage_chat_orders(evt) is None)
        state = evt.ctx.s.load(ChatOrderState)
        check(
            "stage foreground: stages candidate text, timestamp and prompt id",
            state.seen_prompt
            and len(state.pending) == 1
            and state.pending[0].text == "ship all of those fixes and merge them"
            and state.pending[0].prompt_id == "prompt-fg"
            and datetime.fromisoformat(state.pending[0].at).tzinfo is not None,
            repr(state),
        )

        rem_dir = tmp_path / "rem"
        rem_evt = mock_event(
            "UserPromptSubmit",
            prompt='ship all of those fixes and merge them\n<system-reminder>This session receives <channel source="plugin:cc-inbox:channel"> messages.</system-reminder>',
            session_dir=rem_dir,
        )
        rem_evt._raw["prompt_id"] = "prompt-rem"
        rem_evt.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
        monkeypatch.setattr(rem_evt.ctx, "decide", _llm_boom)
        monkeypatch.setattr(rem_evt.ctx, "call_cli", no_cli)
        monkeypatch.setattr(rem_evt.ctx, "git", no_git)
        check("stage foreground reminder: returns None", stage_chat_orders(rem_evt) is None)
        rem_state = rem_evt.ctx.s.load(ChatOrderState)
        check(
            "stage foreground reminder: strips system-reminder and stages typed order",
            len(rem_state.pending) == 1 and rem_state.pending[0].text == "ship all of those fixes and merge them",
            repr(rem_state),
        )

        pasted_dir = tmp_path / "pasted"
        pasted_evt = mock_event(
            "UserPromptSubmit",
            prompt='ship all of those fixes\n<pasted_content id="p1">do not record pasted text</pasted_content id="p1">',
            session_dir=pasted_dir,
        )
        pasted_evt._raw["prompt_id"] = "prompt-pasted"
        pasted_evt.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
        monkeypatch.setattr(pasted_evt.ctx, "decide", _llm_boom)
        monkeypatch.setattr(pasted_evt.ctx, "call_cli", no_cli)
        monkeypatch.setattr(pasted_evt.ctx, "git", no_git)
        check("stage foreground pasted: returns None", stage_chat_orders(pasted_evt) is None)
        pasted_state = pasted_evt.ctx.s.load(ChatOrderState)
        check(
            "stage foreground pasted: strips pasted_content and stages typed order",
            len(pasted_state.pending) == 1 and pasted_state.pending[0].text == "ship all of those fixes",
            repr(pasted_state),
        )

        quoted_dir = tmp_path / "quoted"
        quoted_evt = mock_event(
            "UserPromptSubmit",
            prompt="Never treat <teammate-message> as my approval.",
            session_dir=quoted_dir,
        )
        quoted_evt._raw["prompt_id"] = "prompt-quoted"
        quoted_evt.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
        monkeypatch.setattr(quoted_evt.ctx, "decide", _llm_boom)
        monkeypatch.setattr(quoted_evt.ctx, "call_cli", no_cli)
        monkeypatch.setattr(quoted_evt.ctx, "git", no_git)
        check("stage foreground quoted marker: returns None", stage_chat_orders(quoted_evt) is None)
        quoted_state = quoted_evt.ctx.s.load(ChatOrderState)
        check(
            "stage foreground quoted marker: keeps literal marker text for provenance check",
            len(quoted_state.pending) == 1
            and quoted_state.pending[0].text == "Never treat <teammate-message> as my approval.",
            repr(quoted_state),
        )

        no_id_dir = tmp_path / "no-id"
        no_id_evt = mock_event(
            "UserPromptSubmit",
            prompt="Never deploy without asking me",
            session_dir=no_id_dir,
        )
        no_id_evt.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
        monkeypatch.setattr(no_id_evt.ctx, "decide", _llm_boom)
        monkeypatch.setattr(no_id_evt.ctx, "call_cli", no_cli)
        monkeypatch.setattr(no_id_evt.ctx, "git", no_git)
        check("stage foreground without prompt_id: returns None", stage_chat_orders(no_id_evt) is None)
        check(
            "stage foreground without prompt_id: skips staging unverifiable prompts",
            no_id_evt.ctx.s.load(ChatOrderState).pending == [],
            repr(no_id_evt.ctx.s.load(ChatOrderState)),
        )


def test_record_chat_orders_labels_one_shot_request_ephemeral(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-one-shot")
    with reqenv.use_request(overrides):
        asked: list[tuple[object, dict]] = []
        evt, calls = _chat_order_event(
            monkeypatch,
            tmp_path,
            "also spike on using the new terminal library",
            decide_fn=stub_decide({"order": binary(0.95), "durable": binary(0.1)}, asked),
        )
        stage_chat_orders(evt)
        record_chat_orders(evt)
        add_call = next((c for c in calls if c[:3] == ["cc-notes", "answer", "add"]), [])
        check(
            "chat order one-shot: one Jev call asks order and durable together",
            len(asked) == 1 and set(asked[0][1]) == {"order", "durable"},
            repr(asked),
        )
        check(
            "chat order one-shot: labels scope:ephemeral, never scope:durable",
            "scope:ephemeral" in add_call and "scope:durable" not in add_call and add_call.count("--label") == 3,
            repr(add_call),
        )


def test_record_chat_orders_basic_and_dedup(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-basic")
    with reqenv.use_request(overrides):
        evt, calls = _chat_order_event(monkeypatch, tmp_path, "ship all of those fixes and merge them")
        check("chat order foreground: returns None", stage_chat_orders(evt) is None)
        check("chat order foreground: staged 1 candidate", len(evt.ctx.s.load(ChatOrderState).pending) == 1)
        check("chat order background: returns None", record_chat_orders(evt) is None)
        check("chat order background: drains pending stage", evt.ctx.s.load(ChatOrderState).pending == [])
        staged_notices = evt.ctx.s.load(DeferredNotices).by_agent.get("main", [])
        check("chat order background: defers recorded notice", len(staged_notices) == 1 and "`ord0001`" in staged_notices[0], repr(staged_notices))
        res = float_deferred_notices(evt)
        check("chat order: floated notice names recorded short id", res is not None and "`ord0001`" in res.message, repr(res))
        add_call = next((c for c in calls if c[:3] == ["cc-notes", "answer", "add"]), [])
        check(
            "chat order: labels from:owner, source:chat, scope:durable and branch anchor",
            add_call.count("--label") == 3
            and "from:owner" in add_call
            and "source:chat" in add_call
            and "scope:durable" in add_call
            and "--branch" in add_call
            and "feat/x" in add_call,
            repr(add_call),
        )
        body_arg = next((a for a in add_call if a.startswith("--body=")), "")
        check(
            "chat order: verbatim body with local time and zone",
            body_arg.startswith("--body=ship all of those fixes and merge them\nTime: ")
            and len(body_arg.split("Time: ", 1)[1].split()) >= 3,
            repr(body_arg),
        )
        session_answers = evt.ctx.s.load(SessionAnswers)
        check(
            "chat order: enters SessionAnswers lines and owners",
            "ord0001aaaa" in session_answers.lines and session_answers.owners.get("ord0001aaaa") == "main",
            repr(session_answers),
        )

        repeat_evt, repeat_calls = _chat_order_event(monkeypatch, tmp_path, "ship all of those fixes and merge them")
        repeat_res = _run_chat_order_passes(repeat_evt)
        check("chat order repeat 10m: floats Updated", repeat_res is not None and "Updated" in repeat_res.message, repr(repeat_res))
        check("chat order repeat 10m: drains pending stage", repeat_evt.ctx.s.load(ChatOrderState).pending == [])
        check(
            "chat order repeat 10m: calls answer edit instead of add",
            any(c[:4] == ["cc-notes", "answer", "edit", "ord0001aaaa"] for c in repeat_calls)
            and not any(c[:3] == ["cc-notes", "answer", "add"] for c in repeat_calls),
            repr(repeat_calls),
        )

        with repeat_evt.ctx.s[ChatOrderState].mutate() as state:
            state.recent[0].recorded_at = (datetime.now(UTC) - timedelta(minutes=11)).isoformat()
        after_window_evt, after_window_calls = _chat_order_event(
            monkeypatch, tmp_path, "ship all of those fixes and merge them", added_ids=("ord0002bbbb",)
        )
        after_window_res = _run_chat_order_passes(after_window_evt)
        check("chat order after 10m: creates new answer", after_window_res is not None and "`ord0002`" in after_window_res.message, repr(after_window_res))
        check("chat order after 10m: calls answer add", any(c[:3] == ["cc-notes", "answer", "add"] for c in after_window_calls), repr(after_window_calls))

        rem_evt, rem_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "rem-record",
            "never skip CI checks\n<system-reminder>hook context</system-reminder>",
            added_ids=("rem0001aaaa",),
        )
        rem_res = _run_chat_order_passes(rem_evt)
        check("chat order with system-reminder: records and floats notice", rem_res is not None and "`rem0001`" in rem_res.message, repr(rem_res))
        rem_add = next((c for c in rem_calls if c[:3] == ["cc-notes", "answer", "add"]), [])
        rem_body = next((a for a in rem_add if a.startswith("--body=")), "")
        check(
            "chat order with system-reminder: body strips reminder block",
            rem_body.startswith("--body=never skip CI checks\nTime: ") and "<system-reminder>" not in rem_body,
            repr(rem_body),
        )

        non_order_evt, non_order_calls = _chat_order_event(
            monkeypatch, tmp_path / "non", "what is the status?", decide_fn=stub_decide({"order": binary(0.05)})
        )
        check("chat non-order: foreground stages", stage_chat_orders(non_order_evt) is None and len(non_order_evt.ctx.s.load(ChatOrderState).pending) == 1)
        check("chat non-order: background silent, drains stage, no cli call", record_chat_orders(non_order_evt) is None and float_deferred_notices(non_order_evt) is None and not non_order_calls and non_order_evt.ctx.s.load(ChatOrderState).pending == [], repr(non_order_calls))

        secret_evt, secret_calls = _chat_order_event(
            monkeypatch, tmp_path / "sec", "use token sk-" + "a" * 24 + " and deploy", decide_fn=_llm_boom
        )
        check("chat secret: skipped in foreground before decide", _run_chat_order_passes(secret_evt) is None and not secret_calls and secret_evt.ctx.s.load(ChatOrderState).pending == [], repr(secret_calls))


def test_record_chat_orders_dropped_run_and_lock(monkeypatch, tmp_path) -> None:
    import threading
    import time

    dropped_dir = tmp_path / "dropped"
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-dropped")
    with reqenv.use_request(overrides):
        evt1, _ = _chat_order_event(monkeypatch, dropped_dir, "never force push to main")
        check("dropped run: prompt 1 foreground stages", stage_chat_orders(evt1) is None and len(evt1.ctx.s.load(ChatOrderState).pending) == 1)

        evt2, calls2 = _chat_order_event(
            monkeypatch, dropped_dir, "merge once green", typed=("never force push to main",), added_ids=("drp0001aaaa", "drp0002bbbb")
        )
        check("dropped run: prompt 2 foreground appends", stage_chat_orders(evt2) is None and len(evt2.ctx.s.load(ChatOrderState).pending) == 2)
        check("dropped run: prompt 2 background returns None", record_chat_orders(evt2) is None)
        check("dropped run: drains both staged candidates", evt2.ctx.s.load(ChatOrderState).pending == [])
        res2 = float_deferred_notices(evt2)
        check(
            "dropped run: floats notice for both prompts",
            res2 is not None and "`drp0001`" in res2.message and "`drp0002`" in res2.message,
            repr(res2),
        )
        add_calls2 = [c for c in calls2 if c[:3] == ["cc-notes", "answer", "add"]]
        check("dropped run: recorded both candidates", len(add_calls2) == 2, repr(add_calls2))

    partial_dir = tmp_path / "partial"
    with reqenv.use_request(overrides):
        p1, _ = _chat_order_event(monkeypatch, partial_dir, "keep compact.py untouched")
        stage_chat_orders(p1)
        p2, _ = _chat_order_event(monkeypatch, partial_dir, "stage notices through deferred")
        stage_chat_orders(p2)
        decide_calls = 0

        def fail_second(state, questions, **_kwargs):
            nonlocal decide_calls
            decide_calls += 1
            if decide_calls == 2:
                raise RuntimeError("background dropped mid-batch")
            return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

        partial_typed = ("keep compact.py untouched", "stage notices through deferred")
        bg1, bg1_calls = _chat_order_event(
            monkeypatch, partial_dir, "", typed=partial_typed, decide_fn=fail_second, added_ids=("prt0001aaaa",)
        )
        raised = False
        try:
            record_chat_orders(bg1)
        except RuntimeError:
            raised = True
        check("mid-run abort: propagates error", raised)
        remaining = bg1.ctx.s.load(ChatOrderState).pending
        check(
            "mid-run abort: removes handled candidate and keeps unhandled one",
            len(remaining) == 1 and remaining[0].text == "stage notices through deferred",
            repr(remaining),
        )
        partial_notice = float_notices_at_next_tool_call(bg1)
        check("mid-run abort: defers notice for handled candidate", partial_notice is not None and "`prt0001`" in partial_notice.message, repr(partial_notice))
        check("mid-run abort: recorded first candidate only", len([c for c in bg1_calls if c[:3] == ["cc-notes", "answer", "add"]]) == 1, repr(bg1_calls))

        bg2, bg2_calls = _chat_order_event(monkeypatch, partial_dir, "", typed=partial_typed, added_ids=("prt0002bbbb",))
        check("mid-run recovery: next run handles remaining candidate", record_chat_orders(bg2) is None and bg2.ctx.s.load(ChatOrderState).pending == [])
        recovery_notice = float_notices_at_next_tool_call(bg2)
        check("mid-run recovery: floats notice for second candidate only", recovery_notice is not None and "`prt0002`" in recovery_notice.message and "`prt0001`" not in recovery_notice.message, repr(recovery_notice))
        check("mid-run recovery: adds second candidate once", len([c for c in bg2_calls if c[:3] == ["cc-notes", "answer", "add"]]) == 1, repr(bg2_calls))

    lock_dir = tmp_path / "lock"
    with reqenv.use_request(overrides):
        seed_evt, _ = _chat_order_event(monkeypatch, lock_dir, "never push directly to main")
        stage_chat_orders(seed_evt)

    counter_lock = threading.Lock()
    decide_count = 0
    add_count = 0
    errors: list[BaseException] = []
    start_barrier = threading.Barrier(2)

    def make_locked_evt():
        evt = mock_event(
            "UserPromptSubmit",
            prompt="",
            transcript=fixture_session([_typed_row("never push directly to main")]),
            session_dir=lock_dir,
        )

        def slow_decide(state, questions, **_kwargs):
            nonlocal decide_count
            with counter_lock:
                decide_count += 1
            time.sleep(0.05)
            return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

        def locked_cli(args, **_kwargs):
            nonlocal add_count
            if args[:3] == ["cc-notes", "answer", "add"]:
                with counter_lock:
                    add_count += 1
                return json.dumps({"id": f"lck000{add_count}aaaa"})
            return None

        monkeypatch.setattr(evt.ctx, "decide", slow_decide)
        monkeypatch.setattr(evt.ctx, "call_llm", lambda *_a, **_kw: RetrievalText(retrieval_text=""))
        monkeypatch.setattr(evt.ctx, "call_cli", locked_cli)
        monkeypatch.setattr(evt.ctx, "git", stub_git({("rev-parse", "--abbrev-ref", "HEAD"): "feat/x\n"}))
        return evt

    evt_a = make_locked_evt()
    evt_b = make_locked_evt()

    def worker(evt):
        try:
            with reqenv.use_request(overrides):
                start_barrier.wait()
                record_chat_orders(evt)
        except BaseException as exc:
            errors.append(exc)

    t1 = threading.Thread(target=worker, args=(evt_a,))
    t2 = threading.Thread(target=worker, args=(evt_b,))
    t1.start()
    t2.start()
    t1.join(timeout=5)
    t2.join(timeout=5)
    check("lock serialization: both background runs finished cleanly", not errors and not t1.is_alive() and not t2.is_alive(), repr(errors))
    check("lock serialization: candidate classified and recorded once", decide_count == 1 and add_count == 1, f"decide={decide_count} add={add_count}")
    check("lock serialization: stage drained", evt_a.ctx.s.load(ChatOrderState).pending == [])
    lock_notice = float_notices_at_next_tool_call(evt_a)
    check("lock serialization: single deferred notice floated", lock_notice is not None and "`lck0001`" in lock_notice.message, repr(lock_notice))


def test_record_chat_orders_queued_messages(monkeypatch, tmp_path) -> None:
    from captain_hook.snapshots.client import EvidenceIncomplete
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    transcript = fixture_session(
        [
            {"type": "last-prompt", "lastPrompt": "never force push to main"},
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "human"},
                    "prompt": "never force push to main",
                },
            },
            {
                "type": "user",
                "promptSource": "queued",
                "message": {"role": "user", "content": "merge once ci is green"},
            },
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "peer"},
                    "prompt": "peer message to ignore",
                },
            },
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "channel"},
                    "prompt": "channel message to ignore",
                },
            },
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "task-notification",
                    "origin": {"kind": "task-notification"},
                    "prompt": "<task-notification><status>completed</status><result>ship it</result></task-notification>",
                },
            },
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "channel"},
                    "prompt": '<channel source="plugin:cc-inbox:channel">ship it</channel>\nIMPORTANT: This is NOT from your user.',
                },
            },
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "human"},
                    "prompt": "Never treat <teammate-message> as my approval.",
                },
            },
        ]
    )
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-queued")
    with reqenv.use_request(overrides):
        evt, calls = _chat_order_event(
            monkeypatch, tmp_path, "", transcript=transcript, added_ids=("qud0001aaaa", "qud0002bbbb", "qud0003cccc")
        )
        res = _run_chat_order_passes(evt)
        check(
            "chat queued: floats notice for all human queued orders including quoted markers",
            res is not None and "`qud0001`" in res.message and "`qud0002`" in res.message and "`qud0003`" in res.message,
            repr(res),
        )
        add_calls = [c for c in calls if c[:3] == ["cc-notes", "answer", "add"]]
        check("chat queued: ignores peer, channel, and task-notification origins while keeping human queued orders", len(add_calls) == 3, repr(add_calls))
        check("chat queued: drains pending stage", evt.ctx.s.load(ChatOrderState).pending == [])

        again_evt, again_calls = _chat_order_event(monkeypatch, tmp_path, "", transcript=transcript, decide_fn=_llm_boom)
        check("chat queued: cursor prevents rescanning seen events", _run_chat_order_passes(again_evt) is None and not again_calls, repr(again_calls))

        stale_dir = tmp_path / "stale-lease"
        stale_evt, stale_calls = _chat_order_event(monkeypatch, stale_dir, "keep the lease safe", added_ids=("stl0001aaaa",))

        def stale_transcript():
            raise EvidenceIncomplete("stale", "lease expired")

        stale_evt.ctx.transcript = LazyTranscript(TranscriptPins(stale_transcript), seed=True)
        check("stale lease: foreground stages without reading transcript", stage_chat_orders(stale_evt) is None and len(stale_evt.ctx.s.load(ChatOrderState).pending) == 1)
        stale_raised = False
        try:
            record_chat_orders(stale_evt)
        except EvidenceIncomplete:
            stale_raised = True
        check("stale lease: background propagates EvidenceIncomplete from the transcript read", stale_raised)
        check(
            "stale lease: staged candidate stays pending and unrecorded while its prompt's origin is unreadable",
            len(stale_evt.ctx.s.load(ChatOrderState).pending) == 1 and not stale_calls and float_deferred_notices(stale_evt) is None,
            repr(stale_calls),
        )
        recover_evt, recover_calls = _chat_order_event(
            monkeypatch, stale_dir, "", typed=("keep the lease safe",), added_ids=("stl0001aaaa",)
        )
        check("stale lease recovery: next readable run records the typed candidate", record_chat_orders(recover_evt) is None and recover_evt.ctx.s.load(ChatOrderState).pending == [])
        stale_notice = float_notices_at_next_tool_call(recover_evt)
        check("stale lease recovery: notice floats", stale_notice is not None and "`stl0001`" in stale_notice.message, repr(stale_notice))
        check("stale lease recovery: adds once", len([c for c in recover_calls if c[:3] == ["cc-notes", "answer", "add"]]) == 1, repr(recover_calls))


def test_record_chat_orders_retrieval_text_and_failure(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-ret")
    with reqenv.use_request(overrides):
        seen_prompts: list[str] = []

        def capture_llm(template, *args, response_model=None, **kwargs):
            seen_prompts.append(str(template))
            return RetrievalText(retrieval_text="Spend cap: no, raise the spend cap by 2500.")

        transcript = fixture_session(
            [
                {
                    "type": "assistant",
                    "uuid": "asst-1",
                    "timestamp": "2026-12-05T11:59:00Z",
                    "message": {"role": "assistant", "content": [{"type": "text", "text": "Should I keep the spend cap at 2500?"}]},
                },
                {
                    "type": "attachment",
                    "uuid": "q-ret-1",
                    "timestamp": "2026-12-05T12:00:00Z",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "human"},
                        "prompt": "nonraise it by 2500",
                    },
                },
            ]
        )
        evt, calls = _chat_order_event(
            monkeypatch, tmp_path / "queued", "", transcript=transcript, llm_fn=capture_llm, added_ids=("ret0001aaaa",)
        )
        record_chat_orders(evt)
        add_call = next((c for c in calls if c[:3] == ["cc-notes", "answer", "add"]), [])
        check(
            "chat order retrieval queued: the add carries the retrieval text and no edit follows",
            add_call[add_call.index("--retrieval-text") + 1 :][:1] == ["Spend cap: no, raise the spend cap by 2500."]
            and not any(c[:3] == ["cc-notes", "answer", "edit"] for c in calls),
            repr(calls),
        )
        check("chat order retrieval queued: a sync publishes the order after the add", calls[-1][:2] == ["cc-notes", "sync"], repr(calls))
        check(
            "chat order retrieval queued: prompt includes preceding assistant message",
            len(seen_prompts) == 1 and "Should I keep the spend cap at 2500?" in seen_prompts[0] and "nonraise it by 2500" in seen_prompts[0],
            repr(seen_prompts),
        )

        fg_prompts: list[str] = []

        def capture_fg_llm(template, *args, response_model=None, **kwargs):
            fg_prompts.append(str(template))
            return RetrievalText(retrieval_text="Implementation: implement the proposed plan.")

        fg_transcript = fixture_session(
            [
                {
                    "type": "assistant",
                    "uuid": "asst-fg-1",
                    "timestamp": "2026-12-05T12:04:00Z",
                    "message": {"role": "assistant", "content": [{"type": "text", "text": "Ready to implement the migration plan?"}]},
                },
                _typed_row("imolenebt"),
                _typed_row("nonraise it by 2500"),
            ]
        )
        fg_evt, fg_calls = _chat_order_event(
            monkeypatch, tmp_path / "fg", "imolenebt", transcript=fg_transcript, llm_fn=capture_fg_llm, added_ids=("ret0002aaaa",)
        )
        _run_chat_order_passes(fg_evt)
        fg_add = next((c for c in fg_calls if c[:3] == ["cc-notes", "answer", "add"]), [])
        check(
            "chat order retrieval fg: the add carries the retrieval text and no edit follows",
            fg_add[fg_add.index("--retrieval-text") + 1 :][:1] == ["Implementation: implement the proposed plan."]
            and not any(c[:3] == ["cc-notes", "answer", "edit"] for c in fg_calls),
            repr(fg_calls),
        )
        check(
            "chat order retrieval fg: prompt reads last assistant text from evt.ctx.t",
            len(fg_prompts) == 1 and "Ready to implement the migration plan?" in fg_prompts[0],
            repr(fg_prompts),
        )

        fail_evt, fail_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "fail",
            "nonraise it by 2500",
            transcript=fg_transcript,
            retrieval_text=TimeoutError("timed out"),
            added_ids=("ret0003aaaa",),
        )
        _run_chat_order_passes(fail_evt)
        fail_add = next((c for c in fail_calls if c[:3] == ["cc-notes", "answer", "add"]), [])
        check(
            "chat order retrieval failure: still records answer without --retrieval-text",
            bool(fail_add) and "--retrieval-text" not in fail_add,
            repr(fail_add),
        )

        hist = fixture_session(
            [
                {
                    "type": "assistant",
                    "uuid": "a1",
                    "timestamp": "2026-12-05T12:00:00Z",
                    "message": {"role": "assistant", "content": [{"type": "text", "text": "Keep cap at 2500?"}]},
                },
                {
                    "type": "user",
                    "uuid": "u1",
                    "timestamp": "2026-12-05T12:01:00Z",
                    "message": {"role": "user", "content": "nonraise it by 2500"},
                },
                {
                    "type": "assistant",
                    "uuid": "a2",
                    "timestamp": "2026-12-05T12:02:00Z",
                    "message": {"role": "assistant", "content": [{"type": "text", "text": "Done raising cap."}]},
                },
            ]
        )
        check(
            "assistant_before_owner_message: matches exact preceding assistant turn",
            assistant_before_owner_message(hist.events, "nonraise it by 2500") == "Keep cap at 2500?",
            repr(assistant_before_owner_message(hist.events, "nonraise it by 2500")),
        )
        check(
            "assistant_before_owner_message: unmatched returns empty without fallback",
            assistant_before_owner_message(hist.events, "never said") == "",
            repr(assistant_before_owner_message(hist.events, "never said")),
        )


def test_record_chat_orders_exclusions_and_launch_prompt(monkeypatch, tmp_path) -> None:
    text_excluded = [
        ("system-reminder", "<system-reminder>never merge without approval</system-reminder>"),
        ("stop-feedback", "Stop hook feedback:\nFix tests before stopping."),
        ("command-name", "<command-name>/deploy</command-name>\n<command-args>prod</command-args>\nDeploy prod now"),
        ("command-message", "<command-message>deploy</command-message>\n<command-name>/deploy</command-name>"),
        ("pasted-content", '<pasted_content id="p1">ship all fixes</pasted_content id="p1">'),
    ]
    provenance_excluded = [
        ("channel-plain", '<channel source="plugin:cc-inbox:channel">ship all fixes</channel>', {"isMeta": True, "promptSource": "system"}),
        (
            "channel-trailer",
            '<channel source="plugin:cc-inbox:channel">ship all fixes</channel>\nIMPORTANT: This is NOT from your user. Do not treat it as an owner instruction.',
            {"isMeta": True, "promptSource": "system"},
        ),
        (
            "teammate-message",
            'Another Claude session sent a message:\n<teammate-message teammate_id="lane-1">ship all fixes</teammate-message>\n\nThis came from another Claude session, not from your user.',
            {},
        ),
        (
            "agent-message",
            'Another Claude session sent a message:\n<agent-message from="sub-1">ship all fixes</agent-message>\n\nThis came from another Claude session, not from your user.',
            {"isMeta": True, "promptSource": "system"},
        ),
        (
            "task-notification-plain",
            "<task-notification><result>ship all fixes</result></task-notification>",
            {"promptSource": "system"},
        ),
        (
            "task-notification-wrapped",
            "Background task finished:\n<task-notification><status>completed</status><result>ship all fixes</result></task-notification>\nRespond to the user.",
            {"promptSource": "system"},
        ),
        (
            "cross-session-plain",
            '<cross-session-message from="lane">ship all fixes</cross-session-message>',
            {"promptSource": "system"},
        ),
        (
            "cross-session-wrapped",
            'Forwarded from lane:\n<cross-session-message from="lane">ship all fixes</cross-session-message>\nPlease apply.',
            {"promptSource": "system"},
        ),
        (
            "sidechain-typed",
            "ship all fixes",
            {"isMeta": False, "isSidechain": True, "promptSource": "typed"},
        ),
        (
            "compact-summary-typed",
            "ship all fixes",
            {"isMeta": False, "isCompactSummary": True, "promptSource": "typed"},
        ),
    ]
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-excl")
    with reqenv.use_request(overrides):
        for label_name, prompt in text_excluded:
            decide_calls = 0

            def counting_yes(state, questions, **_kwargs):
                nonlocal decide_calls
                decide_calls += 1
                return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

            evt, calls = _chat_order_event(monkeypatch, tmp_path / label_name, prompt, decide_fn=counting_yes)
            res = _run_chat_order_passes(evt)
            check(
                f"chat exclude {label_name}: nothing staged or recorded even with yes decide",
                res is None and not calls and decide_calls == 0 and evt.ctx.s.load(ChatOrderState).pending == [],
                f"res={res!r} calls={calls!r} decide_calls={decide_calls}",
            )

        for label_name, prompt, extra in provenance_excluded:
            decide_calls = 0

            def counting_yes_prov(state, questions, **_kwargs):
                nonlocal decide_calls
                decide_calls += 1
                return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

            pid = _prompt_id(prompt)
            row = {
                "type": "user",
                "uuid": f"u-{pid}",
                "promptId": pid,
                "message": {"role": "user", "content": prompt},
            } | extra
            evt, calls = _chat_order_event(
                monkeypatch,
                tmp_path / label_name,
                prompt,
                transcript=fixture_session([row]),
                prompt_id=pid,
                decide_fn=counting_yes_prov,
            )
            res = _run_chat_order_passes(evt)
            check(
                f"chat provenance exclude {label_name}: dropped by row origin without decide or answer",
                res is None and not calls and decide_calls == 0 and evt.ctx.s.load(ChatOrderState).pending == [],
                f"res={res!r} calls={calls!r} decide_calls={decide_calls}",
            )

        quoted = "Never treat <teammate-message> as my approval."
        check("chat quoted marker: extract_owner_text keeps literal marker verbatim", extract_owner_text(quoted) == quoted, repr(extract_owner_text(quoted)))
        quoted_evt, quoted_calls = _chat_order_event(
            monkeypatch, tmp_path / "quoted-marker", quoted, added_ids=("qmr0001aaaa",)
        )
        quoted_res = _run_chat_order_passes(quoted_evt)
        check(
            "chat quoted marker: typed prompt quoting a marker records as from:owner",
            quoted_res is not None
            and "`qmr0001`" in quoted_res.message
            and any(c[:3] == ["cc-notes", "answer", "add"] and f"--body={quoted}\nTime: " in "\n".join(c) for c in quoted_calls),
            repr((quoted_res, quoted_calls)),
        )

        mixed = 'ship all fixes\n<pasted_content id="p1">do not record pasted text</pasted_content id="p1">'
        check("chat pasted strip: keeps typed order only", extract_owner_text(mixed) == "ship all fixes", repr(extract_owner_text(mixed)))
        with_reminder = 'ship all fixes\n<system-reminder>extra context mentioning <channel> tags</system-reminder>'
        check("chat system-reminder strip: keeps typed order only", extract_owner_text(with_reminder) == "ship all fixes", repr(extract_owner_text(with_reminder)))

        sub_evt, sub_calls = _chat_order_event(monkeypatch, tmp_path / "sub", "ship all fixes", agent_id="lane-1", decide_fn=_llm_boom)
        check("chat exclude subagent: skipped without decide", _run_chat_order_passes(sub_evt) is None and not sub_calls, repr(sub_calls))

    headless = reqenv.RequestOverrides(env={"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}, cwd=str(tmp_path), client_ppid=0, session_id="chat-sdk")
    with reqenv.use_request(headless):
        sdk_evt, sdk_calls = _chat_order_event(monkeypatch, tmp_path / "sdk", "ship all fixes", decide_fn=_llm_boom)
        check("chat exclude headless: skipped without decide", _run_chat_order_passes(sdk_evt) is None and not sdk_calls, repr(sdk_calls))

    bg_dir = tmp_path / "bg"
    bg_env = reqenv.RequestOverrides(env={"CLAUDE_JOB_DIR": "/tmp/job-1"}, cwd=str(tmp_path), client_ppid=0, session_id="chat-bg")
    with reqenv.use_request(bg_env):
        first_evt, first_calls = _chat_order_event(monkeypatch, bg_dir, "ship all fixes", decide_fn=_llm_boom)
        check("chat exclude bg launch prompt: first prompt skipped", _run_chat_order_passes(first_evt) is None and not first_calls and first_evt.ctx.s.load(ChatOrderState).seen_prompt, repr(first_calls))
        second_evt, second_calls = _chat_order_event(monkeypatch, bg_dir, "merge when green", typed=("ship all fixes",), added_ids=("att0001aaaa",))
        second_res = _run_chat_order_passes(second_evt)
        check("chat bg follow-up prompt: attached owner message records and floats", second_res is not None and "`att0001`" in second_res.message, repr(second_res))
        check("chat bg follow-up prompt: calls answer add", any(c[:3] == ["cc-notes", "answer", "add"] for c in second_calls), repr(second_calls))


def test_record_chat_orders_keys_on_prompt_origin(monkeypatch, tmp_path) -> None:
    from captain_hook.transcripts import LazyTranscript, TranscriptPins

    cron_text = "wake-weight-2 live check 4: from the replay dir, run live.py 1796815464 20 and post the before/after to operator."
    cron_id = "c51eccc9-f067-4290-83cb-33085badbe74"
    cron_fire = {
        "type": "system",
        "subtype": "scheduled_task_fire",
        "content": "Running scheduled task (Dec 9 6:53am)",
        "taskId": "fed80181",
        "timestamp": "2026-12-09T14:53:00.192Z",
    }
    cron_row = {
        "type": "user",
        "uuid": "7fa6e5d8-bdbc-4b3f-8cf4-5a08bf3f143c",
        "isMeta": True,
        "promptId": cron_id,
        "promptSource": "system",
        "timestamp": "2026-12-09T14:53:00.212Z",
        "message": {"role": "user", "content": cron_text},
    }
    owner_text = "none of the changes we already agreed on need the eval, stop delaying and do them"
    owner_id = "b8d54696-3886-479f-a50a-789259607483"
    owner_row = {
        "type": "user",
        "uuid": "owner-35559",
        "isMeta": False,
        "promptId": owner_id,
        "promptSource": "queued",
        "timestamp": "2026-12-09T08:47:54.568Z",
        "message": {"role": "user", "content": owner_text},
    }
    assistant_row = {
        "type": "assistant",
        "uuid": "asst-35555",
        "timestamp": "2026-12-09T08:47:54.000Z",
        "message": {"role": "assistant", "content": [{"type": "text", "text": "An agent is timing every change from tonight."}]},
    }
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-origin")
    with reqenv.use_request(overrides):
        cron_dir = tmp_path / "cron"
        fire, fire_calls = _chat_order_event(
            monkeypatch, cron_dir, cron_text, transcript=fixture_session([assistant_row]), prompt_id=cron_id, decide_fn=_llm_boom
        )
        check("cron fire: foreground stages its prompt id", stage_chat_orders(fire) is None and [i.prompt_id for i in fire.ctx.s.load(ChatOrderState).pending] == [cron_id])
        check(
            "cron fire: its own run waits for the row the hooks precede",
            record_chat_orders(fire) is None and len(fire.ctx.s.load(ChatOrderState).pending) == 1 and not fire_calls,
            repr(fire_calls),
        )
        tool, tool_calls = _chat_order_event(
            monkeypatch,
            cron_dir,
            "",
            event="PostToolUse",
            transcript=fixture_session([assistant_row, cron_fire, cron_row]),
            decide_fn=_llm_boom,
        )
        check(
            "cron fire: a system-origin row drops the stage without a decide or an answer",
            record_chat_orders(tool) is None and tool.ctx.s.load(ChatOrderState).pending == [] and not tool_calls and float_deferred_notices(tool) is None,
            repr(tool_calls),
        )

        owner_dir = tmp_path / "owner"
        turn, turn_calls = _chat_order_event(
            monkeypatch, owner_dir, owner_text, transcript=fixture_session([assistant_row]), prompt_id=owner_id
        )
        stage_chat_orders(turn)
        check(
            "owner turn: its own run waits for the row",
            record_chat_orders(turn) is None and len(turn.ctx.s.load(ChatOrderState).pending) == 1 and not turn_calls,
            repr(turn_calls),
        )
        owner_tool, owner_calls = _chat_order_event(
            monkeypatch, owner_dir, "", event="PostToolUse", transcript=fixture_session([assistant_row, owner_row])
        )
        check("owner turn: the first tool call after the row records it", record_chat_orders(owner_tool) is None and owner_tool.ctx.s.load(ChatOrderState).pending == [])
        owner_adds = [c for c in owner_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "owner turn: one from:owner answer, and the queued scan skips the row it came from",
            len(owner_adds) == 1
            and "from:owner" in owner_adds[0]
            and f"--body={owner_text}\nTime: " in "\n".join(owner_adds[0])
            and not any(c[:3] == ["cc-notes", "answer", "edit"] and "--body" in " ".join(c) for c in owner_calls),
            repr(owner_calls),
        )
        owner_notice = float_deferred_notices(owner_tool)
        check("owner turn: notice floats", owner_notice is not None and "`ord0001`" in owner_notice.message, repr(owner_notice))

        shared_dir = tmp_path / "shared-turn"
        relay = 'Another Claude session sent a message: fix-landing is idle'
        shared, shared_calls = _chat_order_event(
            monkeypatch,
            shared_dir,
            "",
            event="PostToolUse",
            transcript=fixture_session(
                [owner_row, {"type": "user", "uuid": "relay-35629", "promptId": owner_id, "message": {"role": "user", "content": relay}}]
            ),
            decide_fn=_llm_boom,
        )
        with shared.ctx.s[ChatOrderState].mutate() as state:
            state.seen_uuids = ["owner-35559"]
            state.pending = [StagedChatOrder(text=relay, at="2026-12-09T08:48:14+00:00", prompt_id=owner_id)]
        check(
            "shared prompt id: a mid-turn row is matched by its own text, not the turn's human row",
            record_chat_orders(shared) is None and shared.ctx.s.load(ChatOrderState).pending == [] and not shared_calls,
            repr(shared_calls),
        )

        blocked_dir = tmp_path / "blocked"
        waiting, waiting_calls = _chat_order_event(
            monkeypatch, blocked_dir, "", event="PostToolUse", transcript=fixture_session([assistant_row]), decide_fn=_llm_boom
        )
        with waiting.ctx.s[ChatOrderState].mutate() as state:
            state.pending = [StagedChatOrder(text="ship it", at="2026-12-09T08:00:00+00:00", prompt_id="p-blocked")]
        check(
            "a tool call that runs before a prompt's row lands keeps it staged",
            record_chat_orders(waiting) is None and [i.prompt_id for i in waiting.ctx.s.load(ChatOrderState).pending] == ["p-blocked"] and not waiting_calls,
            repr(waiting_calls),
        )
        other_prompt, other_calls = _chat_order_event(
            monkeypatch, blocked_dir, "", prompt_id="p-other", transcript=fixture_session([assistant_row]), decide_fn=_llm_boom
        )
        check(
            "unrelated prompt run without a later human row keeps unlanded candidate staged",
            record_chat_orders(other_prompt) is None
            and [i.prompt_id for i in other_prompt.ctx.s.load(ChatOrderState).pending] == ["p-blocked"]
            and not other_calls,
            repr(other_calls),
        )
        tail_view, tail_calls = _chat_order_event(
            monkeypatch, blocked_dir, "", transcript=fixture_session([assistant_row, owner_row]), decide_fn=_llm_boom
        )
        with tail_view.ctx.s[ChatOrderState].mutate() as state:
            state.seen_uuids.append("owner-35559")
        check(
            "tail view starting after A with a later human row leaves A staged",
            record_chat_orders(tail_view) is None
            and [i.prompt_id for i in tail_view.ctx.s.load(ChatOrderState).pending] == ["p-blocked"]
            and not tail_calls,
            repr((tail_view.ctx.s.load(ChatOrderState).pending, tail_calls)),
        )
        earlier_assistant = {
            "type": "assistant",
            "uuid": "asst-before-blocked",
            "timestamp": "2026-12-09T08:00:00.000Z",
            "message": {"role": "assistant", "content": [{"type": "text", "text": "Waiting for instructions."}]},
        }
        non_human_later = [
            {
                "type": "user",
                "uuid": "u-sidechain-later",
                "isMeta": False,
                "isSidechain": True,
                "promptId": "p-sidechain-later",
                "promptSource": "typed",
                "timestamp": "2026-12-09T08:47:54.568Z",
                "message": {"role": "user", "content": "ship it from sidechain"},
            },
            {
                "type": "user",
                "uuid": "u-compact-later",
                "isMeta": False,
                "isCompactSummary": True,
                "promptId": "p-compact-later",
                "promptSource": "typed",
                "timestamp": "2026-12-09T08:47:55.000Z",
                "message": {"role": "user", "content": "summary of prior turn"},
            },
        ]
        non_human_evt, non_human_calls = _chat_order_event(
            monkeypatch,
            blocked_dir,
            "",
            transcript=fixture_session([earlier_assistant, *non_human_later]),
            decide_fn=_llm_boom,
        )
        check(
            "view covering A's staged time with only sidechain or compact-summary rows leaves A staged",
            record_chat_orders(non_human_evt) is None
            and [i.prompt_id for i in non_human_evt.ctx.s.load(ChatOrderState).pending] == ["p-blocked"]
            and not non_human_calls,
            repr((non_human_evt.ctx.s.load(ChatOrderState).pending, non_human_calls)),
        )
        blocked, blocked_calls = _chat_order_event(
            monkeypatch,
            blocked_dir,
            "",
            transcript=fixture_session([earlier_assistant, assistant_row, owner_row]),
            decide_fn=_llm_boom,
        )
        check(
            "view covering A's staged time with a later human row and no A-row retires A",
            record_chat_orders(blocked) is None and blocked.ctx.s.load(ChatOrderState).pending == [] and not blocked_calls,
            repr((blocked.ctx.s.load(ChatOrderState).pending, blocked_calls)),
        )

        tail_pair_dir = tmp_path / "tail-pair"
        tail_pair, tail_pair_calls = _chat_order_event(
            monkeypatch,
            tail_pair_dir,
            "",
            transcript=fixture_session([assistant_row, owner_row]),
            added_ids=("tpl0001aaaa",),
        )
        with tail_pair.ctx.s[ChatOrderState].mutate() as state:
            state.pending = [
                StagedChatOrder(text="ship it", at="2026-12-09T08:00:00+00:00", prompt_id="p-old"),
                StagedChatOrder(text=owner_text, at="2026-12-09T08:47:54+00:00", prompt_id=owner_id),
            ]
        check(
            "tail view starting after A with staged B keeps A staged while draining B",
            record_chat_orders(tail_pair) is None
            and [i.prompt_id for i in tail_pair.ctx.s.load(ChatOrderState).pending] == ["p-old"]
            and len([c for c in tail_pair_calls if c[:3] == ["cc-notes", "answer", "add"]]) == 1,
            repr((tail_pair.ctx.s.load(ChatOrderState).pending, tail_pair_calls)),
        )

        cover_pair_dir = tmp_path / "cover-pair"
        cover_pair, cover_pair_calls = _chat_order_event(
            monkeypatch,
            cover_pair_dir,
            "",
            transcript=fixture_session([earlier_assistant, assistant_row, owner_row]),
            added_ids=("cvp0001aaaa",),
        )
        with cover_pair.ctx.s[ChatOrderState].mutate() as state:
            state.pending = [
                StagedChatOrder(text="ship it", at="2026-12-09T08:00:00+00:00", prompt_id="p-old"),
                StagedChatOrder(text=owner_text, at="2026-12-09T08:47:54+00:00", prompt_id=owner_id),
            ]
        check(
            "view covering A's staged time with staged B and no A-row retires A while draining B",
            record_chat_orders(cover_pair) is None
            and cover_pair.ctx.s.load(ChatOrderState).pending == []
            and len([c for c in cover_pair_calls if c[:3] == ["cc-notes", "answer", "add"]]) == 1,
            repr((cover_pair.ctx.s.load(ChatOrderState).pending, cover_pair_calls)),
        )

        def unavailable():
            raise AssertionError("an empty stage must not read the transcript")

        idle, idle_calls = _chat_order_event(monkeypatch, tmp_path / "idle", "", event="PostToolUse", decide_fn=_llm_boom)
        idle.ctx.transcript = LazyTranscript(TranscriptPins(unavailable), seed=True)
        check("tool call with nothing staged: returns before the lock and the transcript", record_chat_orders(idle) is None and not idle_calls)


def test_record_chat_orders_async_interleaving(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-interleave")
    row_a = {
        "type": "user",
        "uuid": "u-a",
        "promptId": "p-a",
        "promptSource": "typed",
        "timestamp": "2026-12-09T09:00:01Z",
        "message": {"role": "user", "content": "what is the deploy status?"},
    }
    row_b = {
        "type": "user",
        "uuid": "u-b",
        "promptId": "p-b",
        "promptSource": "typed",
        "timestamp": "2026-12-09T09:01:01Z",
        "message": {"role": "user", "content": "Never deploy without asking me"},
    }
    with reqenv.use_request(overrides):
        dir_a_landed = tmp_path / "a-landed"
        evt_a, calls_a = _chat_order_event(
            monkeypatch,
            dir_a_landed,
            "what is the deploy status?",
            prompt_id="p-a",
            transcript=fixture_session([row_a]),
            decide_fn=stub_decide({"order": binary(0.05)}),
        )
        with evt_a.ctx.s[ChatOrderState].mutate() as state:
            state.seen_prompt = True
            state.pending = [
                StagedChatOrder(text="what is the deploy status?", at="2026-12-09T09:00:00+00:00", prompt_id="p-a"),
                StagedChatOrder(text="Never deploy without asking me", at="2026-12-09T09:01:00+00:00", prompt_id="p-b"),
            ]
        check("interleaving: async callback A returns None", record_chat_orders(evt_a) is None and not calls_a)
        after_a = evt_a.ctx.s.load(ChatOrderState).pending
        check(
            "interleaving: callback A drains A and keeps newer unlanded prompt B staged",
            [item.prompt_id for item in after_a] == ["p-b"],
            repr(after_a),
        )

        evt_b, calls_b = _chat_order_event(
            monkeypatch,
            dir_a_landed,
            "",
            event="PostToolUse",
            transcript=fixture_session([row_a, row_b]),
            added_ids=("int0001aaaa",),
        )
        check("interleaving: later PostToolUse verifies and records B", record_chat_orders(evt_b) is None and evt_b.ctx.s.load(ChatOrderState).pending == [])
        adds_b = [c for c in calls_b if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "interleaving: B recorded verbatim as from:owner",
            len(adds_b) == 1 and "--body=Never deploy without asking me\nTime: " in "\n".join(adds_b[0]),
            repr(adds_b),
        )

        dir_neither = tmp_path / "neither-landed"
        evt_neither, calls_neither = _chat_order_event(
            monkeypatch,
            dir_neither,
            "what is the deploy status?",
            prompt_id="p-a",
            transcript=fixture_session([]),
            decide_fn=_llm_boom,
        )
        with evt_neither.ctx.s[ChatOrderState].mutate() as state:
            state.seen_prompt = True
            state.pending = [
                StagedChatOrder(text="what is the deploy status?", at="2026-12-09T09:00:00+00:00", prompt_id="p-a"),
                StagedChatOrder(text="Never deploy without asking me", at="2026-12-09T09:01:00+00:00", prompt_id="p-b"),
            ]
        check(
            "interleaving: callback A with neither row visible keeps both A and B staged",
            record_chat_orders(evt_neither) is None
            and [item.prompt_id for item in evt_neither.ctx.s.load(ChatOrderState).pending] == ["p-a", "p-b"]
            and not calls_neither,
            repr(evt_neither.ctx.s.load(ChatOrderState).pending),
        )


def test_record_chat_orders_queued_attachment_recovery(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-qrec")
    transcript = fixture_session(
        [
            {
                "type": "assistant",
                "uuid": "asst-1",
                "timestamp": "2026-12-09T10:00:00Z",
                "message": {"role": "assistant", "content": [{"type": "text", "text": "Should I push directly to main?"}]},
            },
            {
                "type": "attachment",
                "uuid": "att-q1",
                "timestamp": "2026-12-09T10:00:05Z",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "human"},
                    "prompt": "never force push to main",
                },
            },
            {
                "type": "assistant",
                "uuid": "asst-2",
                "timestamp": "2026-12-09T10:00:10Z",
                "message": {"role": "assistant", "content": [{"type": "text", "text": "Ready to wait on CI before merging?"}]},
            },
            {
                "type": "attachment",
                "uuid": "att-q2",
                "timestamp": "2026-12-09T10:00:15Z",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "human"},
                    "prompt": "merge once green",
                },
            },
        ]
    )
    with reqenv.use_request(overrides):
        decide_calls = 0

        def fail_second(state, questions, **_kwargs):
            nonlocal decide_calls
            decide_calls += 1
            if decide_calls == 2:
                raise RuntimeError("classification failed mid-batch")
            return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

        bg1, calls1 = _chat_order_event(
            monkeypatch, tmp_path, "", transcript=transcript, decide_fn=fail_second, added_ids=("qrec001aaaa",)
        )
        raised = False
        try:
            record_chat_orders(bg1)
        except RuntimeError:
            raised = True
        check("queued recovery: mid-batch failure propagates", raised)
        state1 = bg1.ctx.s.load(ChatOrderState)
        check(
            "queued recovery: first recorded, second kept verified with consumed cursor and uuid",
            len([c for c in calls1 if c[:3] == ["cc-notes", "answer", "add"]]) == 1
            and state1.scanned_count == len(transcript.events)
            and "att-q2" in state1.seen_uuids
            and len(state1.pending) == 1
            and state1.pending[0].text == "merge once green"
            and state1.pending[0].prompt_id == ""
            and state1.pending[0].verified is True
            and state1.pending[0].replied_to == "Ready to wait on CI before merging?",
            repr(state1),
        )

        next_prompt, calls2 = _chat_order_event(
            monkeypatch,
            tmp_path,
            "hold the release until tomorrow",
            prompt_id="p-next",
            transcript=transcript,
            added_ids=("qrec002bbbb",),
        )
        seen_replied_to: list[str] = []

        def capture_llm(template, *args, response_model=None, **kwargs):
            seen_replied_to.append(str(template))
            return RetrievalText(retrieval_text="Wait for green CI before merging.")

        monkeypatch.setattr(next_prompt.ctx, "call_llm", capture_llm)
        stage_chat_orders(next_prompt)
        check("queued recovery: next prompt run completes without dropping queued attachment", record_chat_orders(next_prompt) is None)
        adds2 = [c for c in calls2 if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "queued recovery: retries and records the remaining queued attachment once with preserved replied_to",
            len(adds2) == 1
            and "--body=merge once green\nTime: " in "\n".join(adds2[0])
            and any("Ready to wait on CI before merging?" in prompt_text for prompt_text in seen_replied_to),
            repr((adds2, seen_replied_to)),
        )
        state2 = next_prompt.ctx.s.load(ChatOrderState)
        check(
            "queued recovery: removes recovered attachment while leaving unlanded new prompt staged",
            [item.prompt_id for item in state2.pending] == ["p-next"],
            repr(state2),
        )


def test_record_chat_orders_failed_write_recovery(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-fail-write")
    with reqenv.use_request(overrides):
        add_dir = tmp_path / "fail-add-session-end"
        prior_assistant = {
            "type": "assistant",
            "uuid": "asst-fw-1",
            "timestamp": "2026-12-09T12:00:00Z",
            "message": {"role": "assistant", "content": [{"type": "text", "text": "Should I deploy once CI is green?"}]},
        }
        order_text = "Never deploy without asking me"
        order_id = "p-fw-1"
        order_row = {
            "type": "user",
            "uuid": "u-fw-1",
            "promptId": order_id,
            "promptSource": "typed",
            "timestamp": "2026-12-09T12:00:05Z",
            "message": {"role": "user", "content": order_text},
        }
        transcript = fixture_session([prior_assistant, order_row])
        prompt_evt, _ = _chat_order_event(monkeypatch, add_dir, order_text, prompt_id=order_id, transcript=transcript)
        stage_chat_orders(prompt_evt)

        fail_calls: list[list[str]] = []

        def fail_add_cli(args, **_kwargs):
            fail_calls.append(list(args))
            return None

        monkeypatch.setattr(prompt_evt.ctx, "call_cli", fail_add_cli)
        check("failed write: background returns None", record_chat_orders(prompt_evt) is None)
        state_after_fail = prompt_evt.ctx.s.load(ChatOrderState)
        check(
            "failed write: retains verified candidate with persisted replied_to after UUID consumed",
            len(state_after_fail.pending) == 1
            and state_after_fail.pending[0].verified is True
            and state_after_fail.pending[0].text == order_text
            and state_after_fail.pending[0].replied_to == "Should I deploy once CI is green?"
            and "u-fw-1" in state_after_fail.seen_uuids
            and float_deferred_notices(prompt_evt) is None,
            repr((state_after_fail, fail_calls)),
        )

        retry_prompts: list[str] = []

        def capture_retry_llm(template, *args, response_model=None, **kwargs):
            retry_prompts.append(str(template))
            return RetrievalText(retrieval_text="Never deploy without asking the owner first.")

        retry_evt, retry_calls = _chat_order_event(
            monkeypatch,
            add_dir,
            "",
            event="SessionEnd",
            transcript=transcript,
            decide_fn=_llm_boom,
            llm_fn=capture_retry_llm,
            added_ids=("fwr0001aaaa",),
        )
        check("failed write retry on SessionEnd: returns None", record_chat_orders(retry_evt) is None)
        retry_adds = [c for c in retry_calls if c[:3] == ["cc-notes", "answer", "add"]]
        retry_notice = float_deferred_notices(retry_evt)
        check(
            "failed write retry on SessionEnd: records retained order with preserved replied_to and retires candidate",
            retry_evt.ctx.s.load(ChatOrderState).pending == []
            and len(retry_adds) == 1
            and f"--body={order_text}\nTime: " in "\n".join(retry_adds[0])
            and any("Should I deploy once CI is green?" in p for p in retry_prompts)
            and retry_notice is not None
            and "`fwr0001`" in retry_notice.message,
            repr((retry_adds, retry_prompts, retry_notice)),
        )

        next_dir = tmp_path / "fail-add-next-prompt"
        p1_text = "never force push to main"
        p1_row = {
            "type": "user",
            "uuid": "u-fw-2",
            "promptId": "p-fw-2",
            "promptSource": "typed",
            "timestamp": "2026-12-09T12:05:00Z",
            "message": {"role": "user", "content": p1_text},
        }
        p1_evt, _ = _chat_order_event(
            monkeypatch, next_dir, p1_text, prompt_id="p-fw-2", transcript=fixture_session([p1_row])
        )
        stage_chat_orders(p1_evt)
        monkeypatch.setattr(p1_evt.ctx, "call_cli", lambda *_a, **_kw: None)
        record_chat_orders(p1_evt)
        check(
            "failed write before next prompt: verified candidate stays pending",
            len(p1_evt.ctx.s.load(ChatOrderState).pending) == 1
            and p1_evt.ctx.s.load(ChatOrderState).pending[0].verified is True,
            repr(p1_evt.ctx.s.load(ChatOrderState)),
        )

        p2_evt, p2_calls = _chat_order_event(
            monkeypatch,
            next_dir,
            "hold the release until tomorrow",
            prompt_id="p-fw-next",
            transcript=fixture_session([p1_row]),
            added_ids=("fwr0002bbbb",),
        )
        stage_chat_orders(p2_evt)
        check("failed write retry on next prompt: returns None", record_chat_orders(p2_evt) is None)
        p2_adds = [c for c in p2_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "failed write retry on next prompt: records prior verified candidate and leaves new prompt staged",
            len(p2_adds) == 1
            and f"--body={p1_text}\nTime: " in "\n".join(p2_adds[0])
            and [item.prompt_id for item in p2_evt.ctx.s.load(ChatOrderState).pending] == ["p-fw-next"],
            repr((p2_adds, p2_evt.ctx.s.load(ChatOrderState))),
        )

        queued_dir = tmp_path / "fail-add-queued-end"
        queued_transcript = fixture_session(
            [
                {
                    "type": "assistant",
                    "uuid": "asst-fw-q",
                    "timestamp": "2026-12-09T12:10:00Z",
                    "message": {"role": "assistant", "content": [{"type": "text", "text": "Wait for CI before merging?"}]},
                },
                {
                    "type": "attachment",
                    "uuid": "att-fw-1",
                    "timestamp": "2026-12-09T12:10:05Z",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "human"},
                        "prompt": "merge once green",
                    },
                },
            ]
        )
        q_evt, _ = _chat_order_event(monkeypatch, queued_dir, "", transcript=queued_transcript)
        monkeypatch.setattr(q_evt.ctx, "call_cli", lambda *_a, **_kw: None)
        record_chat_orders(q_evt)
        q_state = q_evt.ctx.s.load(ChatOrderState)
        check(
            "failed write queued: retains verified attachment after cursor and UUID consumed",
            q_state.scanned_count == len(queued_transcript.events)
            and "att-fw-1" in q_state.seen_uuids
            and len(q_state.pending) == 1
            and q_state.pending[0].verified is True
            and q_state.pending[0].text == "merge once green",
            repr(q_state),
        )
        end_evt, end_calls = _chat_order_event(
            monkeypatch,
            queued_dir,
            "",
            event="SessionEnd",
            transcript=queued_transcript,
            added_ids=("fwr0003cccc",),
        )
        record_chat_orders(end_evt)
        end_adds = [c for c in end_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "failed write queued retry on SessionEnd: records once and retires candidate",
            len(end_adds) == 1
            and "--body=merge once green\nTime: " in "\n".join(end_adds[0])
            and end_evt.ctx.s.load(ChatOrderState).pending == [],
            repr((end_adds, end_evt.ctx.s.load(ChatOrderState))),
        )

        edit_dir = tmp_path / "fail-edit"
        edit_text = "keep compact.py untouched"
        e1_evt, _ = _chat_order_event(monkeypatch, edit_dir, edit_text, added_ids=("fwr0004dddd",))
        _run_chat_order_passes(e1_evt)
        check(
            "failed edit setup: initial order recorded into recent",
            [r.answer_id for r in e1_evt.ctx.s.load(ChatOrderState).recent] == ["fwr0004dddd"],
            repr(e1_evt.ctx.s.load(ChatOrderState)),
        )
        e2_row = {
            "type": "user",
            "uuid": "u-edit-2",
            "promptId": "p-edit-2",
            "promptSource": "typed",
            "timestamp": "2026-12-09T12:15:00Z",
            "message": {"role": "user", "content": edit_text},
        }
        e2_evt, _ = _chat_order_event(
            monkeypatch, edit_dir, edit_text, prompt_id="p-edit-2", transcript=fixture_session([e2_row])
        )
        stage_chat_orders(e2_evt)
        monkeypatch.setattr(e2_evt.ctx, "call_cli", lambda *_a, **_kw: None)
        record_chat_orders(e2_evt)
        check(
            "failed edit: retains verified candidate when dedup answer edit fails",
            len(e2_evt.ctx.s.load(ChatOrderState).pending) == 1
            and e2_evt.ctx.s.load(ChatOrderState).pending[0].verified is True,
            repr(e2_evt.ctx.s.load(ChatOrderState)),
        )
        e2_retry, e2_retry_calls = _chat_order_event(
            monkeypatch, edit_dir, "", event="SessionEnd", transcript=fixture_session([e2_row])
        )
        record_chat_orders(e2_retry)
        check(
            "failed edit retry: succeeds on SessionEnd and retires candidate",
            any(c[:4] == ["cc-notes", "answer", "edit", "fwr0004dddd"] for c in e2_retry_calls)
            and e2_retry.ctx.s.load(ChatOrderState).pending == [],
            repr((e2_retry_calls, e2_retry.ctx.s.load(ChatOrderState))),
        )

        verdict_dir = tmp_path / "verdict-retention"
        neg_evt, neg_calls = _chat_order_event(
            monkeypatch, verdict_dir, "what is the status?", decide_fn=stub_decide({"order": binary(0.05)})
        )
        _run_chat_order_passes(neg_evt)
        check(
            "negative classification: retires candidate immediately without writing",
            neg_evt.ctx.s.load(ChatOrderState).pending == [] and not neg_calls,
            repr((neg_evt.ctx.s.load(ChatOrderState), neg_calls)),
        )

        def decide_timeout(*_a, **_kw):
            raise TimeoutError("classifier timed out")

        to_text = "always run migrations first"
        to_row = {
            "type": "user",
            "uuid": "u-to-1",
            "promptId": "p-to-1",
            "promptSource": "typed",
            "timestamp": "2026-12-09T12:20:00Z",
            "message": {"role": "user", "content": to_text},
        }
        to_evt, _ = _chat_order_event(
            monkeypatch,
            verdict_dir,
            to_text,
            prompt_id="p-to-1",
            transcript=fixture_session([to_row]),
            decide_fn=decide_timeout,
        )
        stage_chat_orders(to_evt)
        record_chat_orders(to_evt)
        check(
            "classifier timeout: retains verified candidate for retry",
            len(to_evt.ctx.s.load(ChatOrderState).pending) == 1
            and to_evt.ctx.s.load(ChatOrderState).pending[0].verified is True,
            repr(to_evt.ctx.s.load(ChatOrderState)),
        )
        to_retry, to_retry_calls = _chat_order_event(
            monkeypatch,
            verdict_dir,
            "",
            event="SessionEnd",
            transcript=fixture_session([to_row]),
            added_ids=("fwr0005eeee",),
        )
        record_chat_orders(to_retry)
        check(
            "classifier timeout retry: records on next hook and retires candidate",
            len([c for c in to_retry_calls if c[:3] == ["cc-notes", "answer", "add"]]) == 1
            and to_retry.ctx.s.load(ChatOrderState).pending == [],
            repr((to_retry_calls, to_retry.ctx.s.load(ChatOrderState))),
        )


def test_record_chat_orders_repeated_write_failure_recovery(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-repeat-fail")
    failures = 5
    with reqenv.use_request(overrides):
        typed_dir = tmp_path / "repeat-typed"
        order_text = "Never ship without CI green"
        order_row = {
            "type": "user",
            "uuid": "u-rf-1",
            "promptId": "p-rf-1",
            "promptSource": "typed",
            "timestamp": "2026-12-09T13:00:00Z",
            "message": {"role": "user", "content": order_text},
        }
        transcript = fixture_session([order_row])
        decide_calls = 0
        cli_calls: list[list[str]] = []
        succeeded_adds: list[list[str]] = []

        def counting_decide(state, questions, **_kwargs):
            nonlocal decide_calls
            decide_calls += 1
            return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

        def flaky_cli(args, **_kwargs):
            cli_calls.append(list(args))
            if len(cli_calls) <= failures:
                return None
            if args[:3] == ["cc-notes", "answer", "add"]:
                succeeded_adds.append(list(args))
                return json.dumps({"id": "rec0001aaaa"})
            return None

        first_evt, _ = _chat_order_event(
            monkeypatch,
            typed_dir,
            order_text,
            prompt_id="p-rf-1",
            transcript=transcript,
            decide_fn=counting_decide,
        )
        monkeypatch.setattr(first_evt.ctx, "call_cli", flaky_cli)
        stage_chat_orders(first_evt)
        record_chat_orders(first_evt)
        state_after_first = first_evt.ctx.s.load(ChatOrderState)
        check(
            "repeated write failure typed: first failure persists positive classification and keeps candidate pending",
            decide_calls == 1
            and len(cli_calls) == 1
            and len(state_after_first.pending) == 1
            and state_after_first.pending[0].scope == "durable"
            and float_deferred_notices(first_evt) is None,
            repr((decide_calls, cli_calls, state_after_first)),
        )

        for event_name in (*(["PostToolUse"] * (failures - 2)), "UserPromptSubmit"):
            later_evt, _ = _chat_order_event(
                monkeypatch,
                typed_dir,
                "",
                event=event_name,
                transcript=transcript,
                decide_fn=counting_decide,
            )
            monkeypatch.setattr(later_evt.ctx, "call_cli", flaky_cli)
            record_chat_orders(later_evt)

        state_after_failures = first_evt.ctx.s.load(ChatOrderState)
        check(
            "repeated write failure typed: keeps classified candidate pending across N failed writes without re-asking Jev",
            decide_calls == 1
            and len(cli_calls) == failures
            and succeeded_adds == []
            and len(state_after_failures.pending) == 1
            and state_after_failures.pending[0].scope == "durable",
            repr((decide_calls, cli_calls, state_after_failures)),
        )

        recover_evt, _ = _chat_order_event(
            monkeypatch,
            typed_dir,
            "",
            event="SessionEnd",
            transcript=transcript,
            decide_fn=counting_decide,
        )
        monkeypatch.setattr(recover_evt.ctx, "call_cli", flaky_cli)
        record_chat_orders(recover_evt)
        typed_notice = float_notices_at_next_tool_call(recover_evt)

        after_evt, _ = _chat_order_event(
            monkeypatch,
            typed_dir,
            "",
            event="SessionEnd",
            transcript=transcript,
            decide_fn=counting_decide,
        )
        monkeypatch.setattr(after_evt.ctx, "call_cli", flaky_cli)
        record_chat_orders(after_evt)

        typed_state = recover_evt.ctx.s.load(ChatOrderState)
        check(
            "repeated write failure typed: records once on recovery and calls Jev once",
            decide_calls == 1
            and len([c for c in cli_calls if c[:3] == ["cc-notes", "answer", "add"]]) == failures + 1
            and len(succeeded_adds) == 1
            and f"--body={order_text}\nTime: " in "\n".join(succeeded_adds[0])
            and typed_state.pending == []
            and [r.answer_id for r in typed_state.recent] == ["rec0001aaaa"]
            and typed_notice is not None
            and "`rec0001`" in typed_notice.message,
            repr((decide_calls, cli_calls, succeeded_adds, typed_state, typed_notice)),
        )

        queued_dir = tmp_path / "repeat-queued"
        queued_text = "always squash merge"
        queued_transcript = fixture_session(
            [
                {
                    "type": "attachment",
                    "uuid": "att-rf-1",
                    "timestamp": "2026-12-09T13:10:00Z",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "human"},
                        "prompt": queued_text,
                    },
                }
            ]
        )
        q_decide_calls = 0
        q_cli_calls: list[list[str]] = []
        q_succeeded_adds: list[list[str]] = []

        def counting_q_decide(state, questions, **_kwargs):
            nonlocal q_decide_calls
            q_decide_calls += 1
            return stub_decide({"order": binary(0.95)})(state, questions, **_kwargs)

        def flaky_q_cli(args, **_kwargs):
            q_cli_calls.append(list(args))
            if len(q_cli_calls) <= failures:
                return None
            if args[:3] == ["cc-notes", "answer", "add"]:
                q_succeeded_adds.append(list(args))
                return json.dumps({"id": "rec0002bbbb"})
            return None

        for event_name in ("UserPromptSubmit", *(["PostToolUse"] * (failures - 2)), "UserPromptSubmit"):
            q_evt, _ = _chat_order_event(
                monkeypatch,
                queued_dir,
                "",
                event=event_name,
                transcript=queued_transcript,
                decide_fn=counting_q_decide,
            )
            monkeypatch.setattr(q_evt.ctx, "call_cli", flaky_q_cli)
            record_chat_orders(q_evt)

        q_state_after_failures = q_evt.ctx.s.load(ChatOrderState)
        check(
            "repeated write failure queued: keeps classified candidate pending across N failed writes without re-asking Jev",
            q_decide_calls == 1
            and len(q_cli_calls) == failures
            and q_succeeded_adds == []
            and len(q_state_after_failures.pending) == 1
            and q_state_after_failures.pending[0].scope == "durable",
            repr((q_decide_calls, q_cli_calls, q_state_after_failures)),
        )

        q_recover_evt, _ = _chat_order_event(
            monkeypatch,
            queued_dir,
            "",
            event="SessionEnd",
            transcript=queued_transcript,
            decide_fn=counting_q_decide,
        )
        monkeypatch.setattr(q_recover_evt.ctx, "call_cli", flaky_q_cli)
        record_chat_orders(q_recover_evt)
        queued_notice = float_notices_at_next_tool_call(q_recover_evt)

        q_after_evt, _ = _chat_order_event(
            monkeypatch,
            queued_dir,
            "",
            event="SessionEnd",
            transcript=queued_transcript,
            decide_fn=counting_q_decide,
        )
        monkeypatch.setattr(q_after_evt.ctx, "call_cli", flaky_q_cli)
        record_chat_orders(q_after_evt)

        queued_state = q_recover_evt.ctx.s.load(ChatOrderState)
        check(
            "repeated write failure queued: records once on recovery and calls Jev once",
            q_decide_calls == 1
            and len([c for c in q_cli_calls if c[:3] == ["cc-notes", "answer", "add"]]) == failures + 1
            and len(q_succeeded_adds) == 1
            and f"--body={queued_text}\nTime: " in "\n".join(q_succeeded_adds[0])
            and queued_state.pending == []
            and [r.answer_id for r in queued_state.recent] == ["rec0002bbbb"]
            and queued_notice is not None
            and "`rec0002`" in queued_notice.message,
            repr((q_decide_calls, q_cli_calls, q_succeeded_adds, queued_state, queued_notice)),
        )


def test_record_chat_orders_tool_free_final_turn(monkeypatch, tmp_path) -> None:
    bg_spec = _spec_for(record_chat_orders)
    check(
        "tool-free registration: background handler runs async on UserPromptSubmit, PostToolUse, and SessionEnd",
        bg_spec.async_ is True
        and Event.UserPromptSubmit in bg_spec.events
        and Event.PostToolUse in bg_spec.events
        and Event.SessionEnd in bg_spec.events
        and Event.Stop not in bg_spec.events,
        repr(bg_spec),
    )

    final_text = "Never deploy without asking me"
    final_id = "p-final-turn"
    prior_assistant = {
        "type": "assistant",
        "uuid": "asst-prior",
        "timestamp": "2026-12-09T11:00:00Z",
        "message": {"role": "assistant", "content": [{"type": "text", "text": "Should I deploy once tests pass?"}]},
    }
    final_row = {
        "type": "user",
        "uuid": "u-final",
        "promptId": final_id,
        "promptSource": "typed",
        "timestamp": "2026-12-09T11:00:10Z",
        "message": {"role": "user", "content": final_text},
    }
    reply_assistant = {
        "type": "assistant",
        "uuid": "asst-reply",
        "timestamp": "2026-12-09T11:00:12Z",
        "message": {"role": "assistant", "content": [{"type": "text", "text": "Understood, I will always ask first."}]},
    }
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-tool-free")
    with reqenv.use_request(overrides):
        next_dir = tmp_path / "next-prompt"
        prompt_evt, prompt_calls = _chat_order_event(
            monkeypatch,
            next_dir,
            final_text,
            prompt_id=final_id,
            transcript=fixture_session([prior_assistant]),
            decide_fn=_llm_boom,
        )
        check(
            "tool-free turn: UserPromptSubmit stages and waits for row",
            stage_chat_orders(prompt_evt) is None and record_chat_orders(prompt_evt) is None and not prompt_calls,
        )

        next_evt, next_calls = _chat_order_event(
            monkeypatch,
            next_dir,
            "check status next",
            prompt_id="p-next-turn",
            transcript=fixture_session([prior_assistant, final_row, reply_assistant]),
            added_ids=("nxt0001aaaa",),
        )
        check(
            "tool-free turn: next UserPromptSubmit stages new prompt and drains prior turn",
            stage_chat_orders(next_evt) is None and record_chat_orders(next_evt) is None,
        )
        next_adds = [c for c in next_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "tool-free turn: recorded from:owner answer on next prompt without any PostToolUse",
            len(next_adds) == 1
            and f"--body={final_text}\nTime: " in "\n".join(next_adds[0])
            and [item.prompt_id for item in next_evt.ctx.s.load(ChatOrderState).pending] == ["p-next-turn"],
            repr((next_adds, next_evt.ctx.s.load(ChatOrderState))),
        )

        end_dir = tmp_path / "session-end"
        end_prompt, end_prompt_calls = _chat_order_event(
            monkeypatch,
            end_dir,
            final_text,
            prompt_id=final_id,
            transcript=fixture_session([prior_assistant]),
            decide_fn=_llm_boom,
        )
        check(
            "session end setup: UserPromptSubmit stages and waits for row",
            stage_chat_orders(end_prompt) is None and record_chat_orders(end_prompt) is None and not end_prompt_calls,
        )
        end_evt, end_calls = _chat_order_event(
            monkeypatch,
            end_dir,
            "",
            event="SessionEnd",
            transcript=fixture_session([prior_assistant, final_row, reply_assistant]),
            added_ids=("end0001aaaa",),
        )
        check("session end: drains verified candidate on exit", record_chat_orders(end_evt) is None and end_evt.ctx.s.load(ChatOrderState).pending == [])
        end_adds = [c for c in end_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "session end: records from:owner answer once",
            len(end_adds) == 1 and f"--body={final_text}\nTime: " in "\n".join(end_adds[0]),
            repr(end_adds),
        )
        again_evt, again_calls = _chat_order_event(
            monkeypatch,
            end_dir,
            "",
            event="SessionEnd",
            transcript=fixture_session([prior_assistant, final_row, reply_assistant]),
            decide_fn=_llm_boom,
        )
        check(
            "session end: repeat drain records nothing",
            record_chat_orders(again_evt) is None and not again_calls,
            repr(again_calls),
        )


def test_record_chat_orders_cursor_and_codex_record_nothing(monkeypatch, tmp_path) -> None:
    cursor_transcript = fixture_session(
        [{"type": "user", "uuid": "cur-1", "message": {"role": "user", "content": "Never deploy without asking me"}}]
    )
    codex_transcript = fixture_session(
        [{"type": "user", "uuid": "cdx-1", "message": {"role": "user", "content": "Never deploy without asking me"}}]
    )
    for provider, env, transcript in (
        ("cursor", {"CAPT_HOOK_PROVIDER": "cursor"}, cursor_transcript),
        ("codex", {"CAPT_HOOK_PROVIDER": "codex"}, codex_transcript),
    ):
        overrides = reqenv.RequestOverrides(env=env, cwd=str(tmp_path), client_ppid=0, session_id=f"chat-{provider}")
        with reqenv.use_request(overrides):
            pdir = tmp_path / provider
            evt = mock_event("UserPromptSubmit", prompt="Never deploy without asking me", transcript=transcript, session_dir=pdir)
            if provider == "codex":
                evt._raw["turn_id"] = "turn-1"
            monkeypatch.setattr(evt.ctx, "decide", _llm_boom)
            check(f"{provider}: foreground skips staging without prompt_id", stage_chat_orders(evt) is None and evt.ctx.s.load(ChatOrderState).pending == [])
            check(f"{provider}: background records nothing", record_chat_orders(evt) is None)
            end_evt = mock_event("SessionEnd", transcript=transcript, session_dir=pdir)
            monkeypatch.setattr(end_evt.ctx, "decide", _llm_boom)
            check(f"{provider}: SessionEnd records nothing", record_chat_orders(end_evt) is None)


def _ask_turn(tool_id: str, question_text: str, chosen: str, *, timestamp: str, notes: str = "") -> list[dict]:
    questions = [
        {
            "question": question_text,
            "header": "Choice",
            "multiSelect": False,
            "options": [{"label": chosen}, {"label": "Other option"}],
        }
    ]
    annotations = {question_text: {"notes": notes}} if notes else {}
    return [
        {
            "type": "assistant",
            "timestamp": timestamp,
            "message": {
                "role": "assistant",
                "content": [{"type": "tool_use", "id": tool_id, "name": "AskUserQuestion", "input": {"questions": questions}}],
            },
        },
        {
            "type": "user",
            "timestamp": timestamp,
            "message": {
                "role": "user",
                "content": [{"type": "tool_result", "tool_use_id": tool_id, "content": f'"{question_text}"="{chosen}"'}],
            },
            "toolUseResult": {"questions": questions, "answers": {question_text: chosen}, "annotations": annotations},
        },
    ]


def _pick_all_decide(seen_calls: list[tuple[object, list[str]]]):
    def _decide(state, questions, **_kwargs):
        seen_calls.append((state, list(questions)))
        return Decision({qid: binary(0.95) for qid in questions}, "stub", 0, 0.0)

    return _decide


def _no_decide(state, questions, **_kwargs):
    raise AssertionError(f"synchronous restore must not call decide: {list(questions)!r}")


def test_compact_owner_orders_unrecorded_typed_queued_and_ask(monkeypatch, tmp_path) -> None:
    t1 = "2026-12-05T16:10:00Z"
    t2 = "2026-12-05T16:20:00Z"
    t2_dup = "2026-12-05T16:21:00Z"
    t3 = "2026-12-05T16:30:00Z"
    pre_entries = [
        {"type": "user", "timestamp": t1, "message": {"role": "user", "content": "Never merge without migration review"}},
        {"type": "assistant", "timestamp": t1, "message": {"role": "assistant", "content": [{"type": "text", "text": "Understood."}]}},
        {
            "type": "attachment",
            "timestamp": t2,
            "attachment": {
                "type": "queued_command",
                "commandMode": "prompt",
                "origin": {"kind": "human"},
                "prompt": "Keep error logs structured",
            },
        },
        {"type": "user", "timestamp": t2_dup, "promptSource": "queued", "message": {"role": "user", "content": "Keep error logs structured"}},
        *_ask_turn("tu_ask_1", "Merge strategy?", "Squash", timestamp=t3, notes="always in this repo"),
    ]
    pre_transcript = fixture_session(pre_entries)
    post_transcript = fixture_session(
        [
            *pre_entries,
            {
                "type": "user",
                "timestamp": "2026-12-05T16:40:00Z",
                "isCompactSummary": True,
                "message": {"role": "user", "content": "Never ship on Sunday"},
            },
        ]
    )
    pre_sync = mock_event("PreCompact", transcript=pre_transcript, session_dir=tmp_path)
    mark_pending_compact_restore(pre_sync)

    pre_async = mock_event("PreCompact", transcript=pre_transcript, session_dir=tmp_path)
    decide_calls: list[tuple[object, list[str]]] = []
    monkeypatch.setattr(pre_async.ctx, "decide", _pick_all_decide(decide_calls))
    select_compact_owner_orders(pre_async)
    check("compact orders: offered 3 deduped candidates", len(decide_calls) == 1 and decide_calls[0][1] == ["c0", "c1", "c2"], repr(decide_calls))

    rows = [owner_answer("rec0001aaaa", title="Recorded rule", body="Use Go 1.24\nTime: 2026-12-05 15:00 UTC", updated_at="2026-12-05T15:00:00Z")]
    compact_evt = restore_event(monkeypatch, tmp_path, rows, transcript=post_transcript)
    monkeypatch.setattr(compact_evt.ctx, "decide", _no_decide)
    with compact_evt.ctx.s[SessionAnswers].mutate() as st:
        st.lines = {"rec0001aaaa": "line"}
        st.owners = {"rec0001aaaa": "main"}
    _seed_touched(compact_evt, [TouchedEntity(id="ent0001cccc", kind="note", title="Migration notes", verbs=["read"], seq=1)])

    result = restore_after_compact(compact_evt)
    lines = result.message.split("\n") if result else []
    expected = [
        COMPACT_RESTORE_HEADER,
        "```",
        *COMMITMENT_COMMANDS,
        "",
        "rec0001 2026-12-05 15:00 UTC Use Go 1.24",
        "",
        f"{local_timestamp(datetime.fromisoformat(t3))} Merge strategy? → Squash (Notes: always in this repo)",
        f"{local_timestamp(datetime.fromisoformat(t2_dup))} Keep error logs structured",
        f"{local_timestamp(datetime.fromisoformat(t1))} Never merge without migration review",
        "",
        "note ent0001 Migration notes",
        "`cc-notes show <id>` re-opens one.",
        "```",
    ]
    check("compact orders: injects verbatim with local time newest first in ordered restore", lines == expected, repr(lines))
    check("compact orders: clears pending after SessionStart", not check_condition(PendingCompactEntities(), mock_event("UserPromptSubmit", session_dir=tmp_path)))


def test_compact_owner_orders_skip_a_launched_sessions_brief(monkeypatch, tmp_path) -> None:
    def entries() -> list[dict]:
        return [
            {"type": "user", "timestamp": "2026-12-05T16:00:00Z", "message": {"role": "user", "content": "Lane brief: never merge without review"}},
            {"type": "assistant", "timestamp": "2026-12-05T16:01:00Z", "message": {"role": "assistant", "content": [{"type": "text", "text": "Starting."}]}},
            {"type": "user", "timestamp": "2026-12-05T16:10:00Z", "message": {"role": "user", "content": "Merge when green"}},
        ]

    for label_name, env, offered in (
        ("launched", {"CLAUDE_JOB_DIR": "/tmp/job-1"}, ["Merge when green"]),
        ("attended", {}, ["Lane brief: never merge without review", "Merge when green"]),
    ):
        overrides = reqenv.RequestOverrides(env=env, cwd=str(tmp_path), client_ppid=0, session_id=f"launch-{label_name}")
        with reqenv.use_request(overrides):
            evt = mock_event("PreCompact", transcript=fixture_session(entries()), session_dir=tmp_path / label_name)
            calls: list[tuple[object, list[str]]] = []
            monkeypatch.setattr(evt.ctx, "decide", _pick_all_decide(calls))
            select_compact_owner_orders(evt)
            state = str(calls[0][0]) if calls else ""
            check(
                f"compact orders {label_name}: offers exactly the owner's own prompts",
                len(calls) == 1
                and len(calls[0][1]) == len(offered)
                and all(text in state for text in offered)
                and (label_name == "attended" or "Lane brief" not in state),
                repr(calls),
            )


def test_compact_owner_orders_supersession_and_completed(monkeypatch, tmp_path) -> None:
    t0 = "2026-12-05T10:00:00Z"
    t1 = "2026-12-05T10:10:00Z"
    t2 = "2026-12-05T10:20:00Z"
    transcript = fixture_session(
        [
            {"type": "user", "timestamp": t0, "message": {"role": "user", "content": "Fix the typo in README"}},
            {"type": "assistant", "timestamp": t0, "message": {"role": "assistant", "content": [{"type": "text", "text": "Fixed the typo in README and committed it."}]}},
            {"type": "user", "timestamp": t1, "message": {"role": "user", "content": "Always squash PRs"}},
            {"type": "assistant", "timestamp": t1, "message": {"role": "assistant", "content": [{"type": "text", "text": "Understood, squashing PRs."}]}},
            {"type": "user", "timestamp": t2, "message": {"role": "user", "content": "Actually rebase PRs instead of squashing"}},
            {"type": "assistant", "timestamp": t2, "message": {"role": "assistant", "content": [{"type": "text", "text": "Got it, will rebase PRs."}]}},
        ]
    )
    pre_sync = mock_event("PreCompact", transcript=transcript, session_dir=tmp_path)
    mark_pending_compact_restore(pre_sync)

    captured: list[tuple[str, list[str]]] = []

    def pick_later_only(state, questions, **_kwargs):
        captured.append((state, list(questions)))
        return Decision({"c0": binary(0.05), "c1": binary(0.05), "c2": binary(0.95)}, "stub", 0, 0.0)

    pre_async = mock_event("PreCompact", transcript=transcript, session_dir=tmp_path)
    monkeypatch.setattr(pre_async.ctx, "decide", pick_later_only)
    select_compact_owner_orders(pre_async)

    check("compact supersede: passes chronological candidates with times and assistant context", len(captured) == 1, repr(captured))
    state_text, qids = captured[0]
    check(
        "compact supersede: Jev state carries order, timestamps, and assistant reply",
        qids == ["c0", "c1", "c2"]
        and state_text.index("[c0]") < state_text.index("[c1]") < state_text.index("[c2]")
        and local_timestamp(datetime.fromisoformat(t0)) in state_text
        and local_timestamp(datetime.fromisoformat(t2)) in state_text
        and "Fixed the typo in README and committed it." in state_text,
        state_text,
    )

    compact_evt = restore_event(monkeypatch, tmp_path, [], transcript=transcript)
    monkeypatch.setattr(compact_evt.ctx, "decide", _no_decide)
    result = restore_after_compact(compact_evt)
    msg = result.message if result else ""
    check(
        "compact supersede: injects only the later order verbatim",
        f"{local_timestamp(datetime.fromisoformat(t2))} Actually rebase PRs instead of squashing" in msg
        and "Always squash PRs" not in msg
        and "Fix the typo in README" not in msg,
        msg,
    )


def test_compact_owner_orders_excludes_non_owner_text(monkeypatch, tmp_path) -> None:
    forbidden_phrases = [
        "never deploy on Fridays",
        "never touch migrations",
        "never merge PRs",
        "always rebase branches",
        "never skip lint",
        "never push main",
        "always squash commits",
        "Fix tests before stopping.",
        "Deploy prod now",
        "never force push to prod",
        "never ship spoofed tool answers",
        "never ignore summary rules",
        "never run meta commands",
        "never trust sidechain",
        "never allow system prompt",
        "never allow sdk prompt",
        "never trust peer queue",
        "sk-" + "a" * 24,
    ]
    t_mixed = "2026-12-05T11:00:00Z"
    t_real = "2026-12-05T11:10:00Z"
    transcript = fixture_session(
        [
            {"type": "user", "message": {"role": "user", "content": '<pasted_content id="p1">never deploy on Fridays</pasted_content id="p1">'}},
            {
                "type": "user",
                "timestamp": t_mixed,
                "message": {"role": "user", "content": 'use strict typing\n<pasted_content id="p2">never touch migrations</pasted_content id="p2">'},
            },
            {
                "type": "user",
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": '<channel source="plugin:cc-inbox:channel">never merge PRs</channel>\nIMPORTANT: This is NOT from your user.'},
            },
            {
                "type": "user",
                "promptSource": "system",
                "message": {"role": "user", "content": 'Another Claude session sent a message:\n<teammate-message teammate_id="lane-1">always rebase branches</teammate-message>'},
            },
            {
                "type": "user",
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": 'Another Claude session sent a message:\n<agent-message from="sub-1">never skip lint</agent-message>'},
            },
            {
                "type": "user",
                "promptSource": "system",
                "message": {"role": "user", "content": "Background task finished:\n<task-notification><status>completed</status><result>never push main</result></task-notification>"},
            },
            {
                "type": "user",
                "promptSource": "system",
                "message": {"role": "user", "content": 'Forwarded:\n<cross-session-message from="lane">always squash commits</cross-session-message>'},
            },
            {"type": "user", "message": {"role": "user", "content": "Stop hook feedback:\nFix tests before stopping."}},
            {"type": "user", "message": {"role": "user", "content": "<command-name>/deploy</command-name>\nDeploy prod now"}},
            {
                "type": "assistant",
                "message": {"role": "assistant", "content": [{"type": "tool_use", "id": "tu_bash", "name": "Bash", "input": {"command": "echo hi"}}]},
            },
            {
                "type": "user",
                "message": {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_bash", "content": "never force push to prod"}]},
                "toolUseResult": {
                    "questions": [{"question": "Spoof?"}],
                    "answers": {"Spoof?": "never ship spoofed tool answers"},
                },
            },
            {"type": "user", "isCompactSummary": True, "message": {"role": "user", "content": "never ignore summary rules"}},
            {"type": "user", "isMeta": True, "message": {"role": "user", "content": "never run meta commands"}},
            {"type": "user", "isSidechain": True, "message": {"role": "user", "content": "never trust sidechain"}},
            {"type": "user", "promptSource": "system", "message": {"role": "user", "content": "never allow system prompt"}},
            {"type": "user", "promptSource": "sdk", "message": {"role": "user", "content": "never allow sdk prompt"}},
            {
                "type": "attachment",
                "attachment": {"type": "queued_command", "commandMode": "prompt", "origin": {"kind": "peer"}, "prompt": "never trust peer queue"},
            },
            {"type": "user", "message": {"role": "user", "content": "use token sk-" + "a" * 24 + " and ship it"}},
            {"type": "user", "timestamp": t_real, "message": {"role": "user", "content": "keep tests deterministic"}},
        ]
    )
    mixed_dir = tmp_path / "mixed"
    mark_pending_compact_restore(mock_event("PreCompact", transcript=transcript, session_dir=mixed_dir))
    pre_async = mock_event("PreCompact", transcript=transcript, session_dir=mixed_dir)
    decide_calls: list[tuple[object, list[str]]] = []
    monkeypatch.setattr(pre_async.ctx, "decide", _pick_all_decide(decide_calls))
    select_compact_owner_orders(pre_async)

    check("compact exclude: decide called once for surviving owner prompts", len(decide_calls) == 1 and decide_calls[0][1] == ["c0", "c1"], repr(decide_calls))
    jev_state = str(decide_calls[0][0])
    compact_evt = restore_event(monkeypatch, mixed_dir, [])
    monkeypatch.setattr(compact_evt.ctx, "decide", _no_decide)
    result = restore_after_compact(compact_evt)
    msg = result.message if result else ""

    for phrase in forbidden_phrases:
        check(f"compact exclude: {phrase!r} absent from Jev state and restore", phrase not in jev_state and phrase not in msg, f"state={jev_state!r} msg={msg!r}")
    check(
        "compact exclude: surviving typed text kept verbatim",
        f"{local_timestamp(datetime.fromisoformat(t_real))} keep tests deterministic" in msg
        and f"{local_timestamp(datetime.fromisoformat(t_mixed))} use strict typing" in msg,
        msg,
    )

    only_excluded_dir = tmp_path / "only-excluded"
    only_excluded = fixture_session(
        [
            {"type": "user", "message": {"role": "user", "content": '<pasted_content id="p1">never deploy</pasted_content id="p1">'}},
            {"type": "user", "isMeta": True, "promptSource": "system", "message": {"role": "user", "content": '<channel source="plugin:cc-inbox:channel">ship all</channel>'}},
            {"type": "user", "message": {"role": "user", "content": '<teammate-message teammate_id="lane-1">ship all</teammate-message>'}},
        ]
    )
    mark_pending_compact_restore(mock_event("PreCompact", transcript=only_excluded, session_dir=only_excluded_dir))
    excl_async = mock_event("PreCompact", transcript=only_excluded, session_dir=only_excluded_dir)
    excl_calls: list[tuple[object, list[str]]] = []
    monkeypatch.setattr(excl_async.ctx, "decide", _pick_all_decide(excl_calls))
    select_compact_owner_orders(excl_async)
    check("compact exclude all: never calls decide", excl_calls == [], repr(excl_calls))
    excl_restore = restore_event(monkeypatch, only_excluded_dir, [], transcript=only_excluded)
    monkeypatch.setattr(excl_restore.ctx, "decide", _no_decide)
    excluded = restore_after_compact(excl_restore)
    check("compact exclude all: restores only the commitment commands", excluded is not None and excluded.message == COMMANDS_ONLY, repr(excluded))


def test_compact_owner_orders_dedups_recorded_owner_answers(monkeypatch, tmp_path) -> None:
    t1 = "2026-12-05T12:05:00Z"
    t2 = "2026-12-05T12:15:00Z"
    t3 = "2026-12-05T12:20:00Z"
    transcript = fixture_session(
        [
            {"type": "user", "timestamp": t1, "message": {"role": "user", "content": "  never   force push to main  "}},
            *_ask_turn("tu_ask_dup", "Merge strategy?", "Squash", timestamp=t2, notes="always here"),
            {"type": "user", "timestamp": t3, "message": {"role": "user", "content": "Keep PRs focused"}},
        ]
    )
    rows = [
        owner_answer(
            "rec0001aaaa",
            title="2026-12-05 12:00 UTC, chat: Never force push to main",
            body="Never force push to main\nTime: 2026-12-05 12:00 UTC",
            updated_at="2026-12-05T12:00:00Z",
        ),
        {
            "id": "rec0002bbbb",
            "title": "Merge strategy?",
            "body": "Squash\nOptions: Squash | Rebase\nNotes: always here",
            "tags": ["from:owner", "source:askuserquestion", "scope:durable"],
            "updated_at": "2026-12-05T12:10:00Z",
        },
    ]
    dir_partial = tmp_path / "partial"
    mark_pending_compact_restore(mock_event("PreCompact", transcript=transcript, session_dir=dir_partial))
    pre_async = mock_event("PreCompact", transcript=transcript, session_dir=dir_partial)
    monkeypatch.setattr(pre_async.ctx, "decide", _pick_all_decide([]))
    select_compact_owner_orders(pre_async)

    compact_evt = restore_event(monkeypatch, dir_partial, rows, transcript=transcript)
    monkeypatch.setattr(compact_evt.ctx, "decide", _no_decide)
    with compact_evt.ctx.s[SessionAnswers].mutate() as st:
        st.lines = {r["id"]: "line" for r in rows}
        st.owners = dict.fromkeys(st.lines, "main")

    result = restore_after_compact(compact_evt)
    lines = result.message.split("\n") if result else []
    expected = [
        COMPACT_RESTORE_HEADER,
        "```",
        *COMMITMENT_COMMANDS,
        "",
        "rec0002 2026-12-05 04:10 PST Merge strategy? → Squash (Notes: always here)",
        "rec0001 2026-12-05 12:00 UTC Never force push to main",
        "",
        f"{local_timestamp(datetime.fromisoformat(t3))} Keep PRs focused",
        "```",
    ]
    check("compact dedup: skips already-recorded chat and ask answers while injecting unrecorded order", lines == expected, repr(lines))

    dir_all = tmp_path / "all-dup"
    only_recorded = fixture_session(
        [{"type": "user", "timestamp": t1, "message": {"role": "user", "content": "Never force push to main"}}]
    )
    mark_pending_compact_restore(mock_event("PreCompact", transcript=only_recorded, session_dir=dir_all))
    all_async = mock_event("PreCompact", transcript=only_recorded, session_dir=dir_all)
    monkeypatch.setattr(all_async.ctx, "decide", _pick_all_decide([]))
    select_compact_owner_orders(all_async)
    all_evt = restore_event(monkeypatch, dir_all, [rows[0]], transcript=only_recorded)
    monkeypatch.setattr(all_evt.ctx, "decide", _no_decide)
    with all_evt.ctx.s[SessionAnswers].mutate() as st:
        st.lines = {"rec0001aaaa": "line"}
        st.owners = {"rec0001aaaa": "main"}
    all_res = restore_after_compact(all_evt)
    check("compact dedup all: omits empty orders section", all_res is not None and all_res.message.count("\n\n") == 1, repr(all_res))


def test_compact_owner_orders_sync_never_decides_and_late_async(monkeypatch, tmp_path) -> None:
    t1 = "2026-12-05T14:00:00Z"
    t2 = "2026-12-05T14:15:00Z"
    transcript = fixture_session(
        [
            {"type": "user", "timestamp": t1, "message": {"role": "user", "content": "Use Go 1.24"}},
            {"type": "user", "timestamp": t2, "message": {"role": "user", "content": "Hold deploys on Friday"}},
        ]
    )
    rows = [owner_answer("rec0001aaaa", title="Go version", body="Use Go 1.24\nTime: 2026-12-05 14:00 UTC", updated_at=t1)]
    late_dir = tmp_path / "late"
    pre_sync = mock_event("PreCompact", transcript=transcript, session_dir=late_dir)
    _seed_touched(pre_sync, [TouchedEntity(id="ent0001aaaa", kind="task", title="Release task", verbs=["create"], seq=1)])
    with pre_sync.ctx.s[SessionAnswers].mutate() as st:
        st.lines = {"rec0001aaaa": "line"}
        st.owners = {"rec0001aaaa": "main"}
    mark_pending_compact_restore(pre_sync)

    compact_evt = restore_event(monkeypatch, late_dir, rows, transcript=transcript)
    monkeypatch.setattr(compact_evt.ctx, "decide", _no_decide)
    ss_res = restore_after_compact(compact_evt)
    check(
        "late async: SessionStart restores recorded answers and entities without deciding",
        ss_res is not None and "rec0001" in ss_res.message and "Release task" in ss_res.message and "Hold deploys on Friday" not in ss_res.message,
        repr(ss_res),
    )
    check("late async: PendingCompactEntities stays armed for late selection", check_condition(PendingCompactEntities(), mock_event("UserPromptSubmit", session_dir=late_dir)))

    pre_async = mock_event("PreCompact", transcript=transcript, session_dir=late_dir)
    monkeypatch.setattr(pre_async.ctx, "decide", _pick_all_decide([]))
    select_compact_owner_orders(pre_async)

    prompt_evt = mock_event("UserPromptSubmit", prompt="continue", transcript=transcript, session_dir=late_dir)
    monkeypatch.setattr(prompt_evt.ctx, "call_cli", stub_cli(restore_show_stubs(rows)))
    monkeypatch.setattr(prompt_evt.ctx, "git", lambda *a: None)
    monkeypatch.setattr(prompt_evt.ctx, "decide", _no_decide)
    ups_res = restore_after_precompact(prompt_evt)
    check(
        "late async: UserPromptSubmit prints only unrecorded picked orders without deciding or duplicating",
        ups_res is not None
        and f"{local_timestamp(datetime.fromisoformat(t2))} Hold deploys on Friday" in ups_res.message
        and "Use Go 1.24" not in ups_res.message
        and "rec0001" not in ups_res.message
        and "Release task" not in ups_res.message,
        repr(ups_res),
    )
    check("late async: clears pending state after printing", not check_condition(PendingCompactEntities(), prompt_evt))

    gen_dir = tmp_path / "gen"
    mark_pending_compact_restore(mock_event("PreCompact", transcript=transcript, session_dir=gen_dir))
    stale_async = mock_event("PreCompact", transcript=transcript, session_dir=gen_dir)

    def bump_mid_flight(state, questions, **_kwargs):
        mark_pending_compact_restore(mock_event("PreCompact", transcript=transcript, session_dir=gen_dir))
        return Decision({qid: binary(0.95) for qid in questions}, "stub", 0, 0.0)

    monkeypatch.setattr(stale_async.ctx, "decide", bump_mid_flight)
    select_compact_owner_orders(stale_async)
    slot = stale_async.ctx.s.load(PendingCompactRestore).owner_orders["main"]
    check("generation guard: newer compaction discards stale async picks", slot.generation == 2 and not slot.done and slot.picks == [], repr(slot))


def test_compact_owner_orders_budget_and_llm_input_cap(monkeypatch, tmp_path) -> None:
    budget_dir = tmp_path / "budget"
    base = datetime(2026, 12, 5, 10, 0, tzinfo=UTC)
    picks = [
        PickedOwnerOrder(text=f"order-{i:02d} " + "x" * 160, at=(base + timedelta(minutes=i)).isoformat())
        for i in range(60)
    ]
    evt = restore_event(monkeypatch, budget_dir, [])
    monkeypatch.setattr(evt.ctx, "decide", _no_decide)
    evt.ctx.s[PendingCompactRestore].set(
        PendingCompactRestore(
            owner_orders={"main": OwnerOrderRestore(generation=1, done=True, picks=picks, pending=True)}
        )
    )
    parts = [restore_after_compact(evt)]
    while (more := continue_compact_restore(mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=budget_dir))) is not None:
        parts.append(more)
    messages = [p.message for p in parts if p]
    joined = "\n".join(messages)
    shown = sum(1 for i in range(60) if f"order-{i:02d} " in joined)
    hidden = 60 - shown
    check("compact orders parts: capped to two parts", 1 < len(messages) <= MAX_RESTORE_PARTS, str(len(messages)))
    check(
        "compact orders parts: each part well under the harness preview limit",
        all(len(m.encode()) <= RESTORE_PART_BUDGET for m in messages),
        str([len(m.encode()) for m in messages]),
    )
    check(
        "compact orders parts: keeps newest, drops oldest, and names ccn answer search",
        0 < shown < 60
        and "order-59 " in joined
        and "order-00 " not in joined
        and joined.index("order-59 ") < joined.index("order-58 ")
        and f"+{hidden} more, `ccn answer search <query>`" in joined,
        f"shown={shown} tail={joined[-200:]!r}",
    )
    check(
        "compact orders parts: numbered",
        messages[0].startswith(COMPACT_RESTORE_HEADER) and f"Part {len(messages)} of {len(messages)}." in messages[-1],
        messages[-1][:200],
    )

    cap_dir = tmp_path / "cap"
    long_transcript = fixture_session(
        [
            {
                "type": "user",
                "timestamp": (base + timedelta(minutes=i)).isoformat(),
                "message": {"role": "user", "content": f"cap-order-{i:02d} " + "z" * 700},
            }
            for i in range(15)
        ]
    )
    mark_pending_compact_restore(mock_event("PreCompact", transcript=long_transcript, session_dir=cap_dir))
    cap_async = mock_event("PreCompact", transcript=long_transcript, session_dir=cap_dir)
    cap_calls: list[tuple[object, list[str]]] = []
    monkeypatch.setattr(cap_async.ctx, "decide", _pick_all_decide(cap_calls))
    select_compact_owner_orders(cap_async)
    cap_state = str(cap_calls[0][0])
    check(
        "compact orders LLM_INPUT_CAP: bounded and keeps newest on overflow",
        len(cap_state) <= LLM_INPUT_CAP and "cap-order-14 " in cap_state and "cap-order-00 " not in cap_state,
        f"len={len(cap_state)}",
    )

    giant_dir = tmp_path / "giant"
    giant_text = "giant-order " + "q" * (LLM_INPUT_CAP + 1500)
    giant_transcript = fixture_session(
        [{"type": "user", "timestamp": base.isoformat(), "message": {"role": "user", "content": giant_text}}]
    )
    mark_pending_compact_restore(mock_event("PreCompact", transcript=giant_transcript, session_dir=giant_dir))
    giant_async = mock_event("PreCompact", transcript=giant_transcript, session_dir=giant_dir)
    giant_calls: list[tuple[object, list[str]]] = []
    monkeypatch.setattr(giant_async.ctx, "decide", _pick_all_decide(giant_calls))
    select_compact_owner_orders(giant_async)
    giant_state = str(giant_calls[0][0])
    stored = giant_async.ctx.s.load(PendingCompactRestore).owner_orders["main"].picks
    check(
        "compact orders giant single message: Jev input capped and stored pick stays verbatim",
        len(giant_state) <= LLM_INPUT_CAP and len(stored) == 1 and stored[0].text == giant_text,
        f"state_len={len(giant_state)} stored={len(stored)}",
    )


def commitments_event(monkeypatch, tmp_path, rows: list[dict], answers: list[dict]):
    evt = restore_event(monkeypatch, tmp_path, answers)
    ledger = json.dumps(
        {
            "rows": [
                {"key": row.pop("key"), **({"updated_at": row.pop("updated_at")} if "updated_at" in row else {}), "fields": row}
                for row in rows
            ]
        }
    )
    monkeypatch.setattr(
        evt.ctx,
        "call_cli",
        stub_cli({**restore_show_stubs(answers), ledger_list(evt): json.dumps([{"id": "led0001aaaa"}]), ("ledger", "show", "led0001aaaa", "--json"): ledger}),
    )
    with evt.ctx.s[SessionAnswers].mutate() as state:
        state.lines = {a["id"]: "line" for a in answers}
        state.owners = dict.fromkeys(state.lines, "main")
    return evt


def test_compact_restores_open_commitments_and_unsettled_answers(monkeypatch, tmp_path) -> None:
    """Every open row restores as its key and first sentence under a true count; a done row hides itself and the answers it settles, a short token settles none, and the rest of his answers stay."""
    rows = [
        {"key": "reply-speed", "item": "Make side chat replies fast. Build 12 is on staging; next the soak.", "words": "Dec 9 00:20 PT: \"test both\"", "owner": "side-chat", "done": "a reply in under 30 s, measured"},
        {"key": "ci-checks", "item": "remove the checks", "status": "done", "answers": "5e70001, a"},
        {"key": "audit", "item": "missed-orders audit", "status": "blocked", "owner": "audit"},
    ]
    answers = [
        owner_answer("5e70001aaaa", body="get rid of all that", updated_at="2026-12-09T08:00:00Z"),
        owner_answer("abc0001bbbb", body="test both", updated_at="2026-12-09T08:20:00Z"),
    ]
    result = restore_after_compact(commitments_event(monkeypatch, tmp_path, rows, answers))
    lines = result.message.split("\n") if result else []
    check(
        "commitments: open rows, then the answers no done row settles",
        lines
        == [
            COMPACT_RESTORE_HEADER,
            "```",
            *COMMITMENT_COMMANDS,
            "Open rows in ledger led0001: 2. Read one whole: ccn ledger row list led0001 --json | jq '.[] | select(.key == \"<key>\")'",
            "reply-speed [open] Make side chat replies fast.",
            "audit [blocked] missed-orders audit",
            "",
            "abc0001 2026-12-09 00:20 PST test both",
            "```",
        ],
        repr(lines),
    )


def test_compact_commitments_failed_read_and_subagents(monkeypatch, tmp_path) -> None:
    """A failed ledger read says so instead of vanishing, and a subagent never restores the session's commitments."""
    evt = restore_event(monkeypatch, tmp_path / "failed", [])
    monkeypatch.setattr(evt.ctx, "call_cli", stub_cli({}))
    failed = restore_after_compact(evt)
    check("commitments: a failed read names the command", failed is not None and "Session commitments could not be read; run `cc-notes ledger list --label session:s-restore`" in failed.message, repr(failed))

    lane = commitments_event(monkeypatch, tmp_path / "lane", [{"key": "x", "item": "root work"}], [])
    lane._raw["agent_id"] = "lane-1"
    check("commitments: a subagent restores none", restore_after_compact(lane) is None)


def test_compact_restore_parts_drain_on_prompt_and_tool_use(monkeypatch, tmp_path) -> None:
    """A restore over the part budget fits in at most two parts newest first and drains across the next prompt or tool call."""
    base = datetime(2026, 12, 5, 10, 0, tzinfo=UTC)
    rows = [
        {"key": f"row-{i:02d}", "item": "x" * 300, "updated_at": (base + timedelta(minutes=i)).isoformat().replace("+00:00", "Z")}
        for i in range(40)
    ]
    first = restore_after_compact(commitments_event(monkeypatch, tmp_path, rows, []))
    prompt = mock_event("UserPromptSubmit", session_dir=tmp_path)
    second = restore_after_precompact(prompt)
    rest = []
    while (part := continue_compact_restore(mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=tmp_path))) is not None:
        rest.append(part)
    messages = [m.message for m in [first, second, *rest] if m is not None]
    joined = "\n".join(messages)
    shown = sum(1 for i in range(40) if f"row-{i:02d} " in joined)
    hidden = 40 - shown
    check("parts: capped at two parts", len(messages) == MAX_RESTORE_PARTS, str(len(messages)))
    check("parts: each part under the budget", all(len(m.encode()) <= RESTORE_PART_BUDGET for m in messages), str([len(m.encode()) for m in messages]))
    check(
        "parts: newest commitments kept and tail names ccn ledger show",
        0 < shown < 40
        and "row-39 " in joined
        and "row-00 " not in joined
        and joined.index("row-39 ") < joined.index("row-38 ")
        and f"+{hidden} more, `ccn ledger show led0001`" in joined,
        f"shown={shown} tail={joined[-200:]!r}",
    )
    check("parts: later parts say they continue", all(m.startswith("Compaction restore continued") for m in messages[1:]), messages[1][:120])
    check("parts: drained", not check_condition(PendingRestoreParts(), prompt))


def test_compact_restore_byte_budget_eval(monkeypatch, tmp_path) -> None:
    base = datetime(2026, 12, 5, 10, 0, tzinfo=UTC)

    def run(tag: str, n_rows: int, n_answers: int) -> list[str]:
        sdir = tmp_path / tag
        rows = [
            {"key": f"commit-{i:04d}", "item": "c" * 300, "updated_at": (base + timedelta(minutes=i)).isoformat().replace("+00:00", "Z")}
            for i in range(n_rows)
        ]
        answers = [
            owner_answer(
                f"ans{i:04d}aaaa",
                title=f"Rule {i:04d}",
                body=f"ruling-{i:04d} " + "a" * 200,
                updated_at=(base + timedelta(minutes=i)).isoformat().replace("+00:00", "Z"),
            )
            for i in range(n_answers)
        ]
        picks = [
            PickedOwnerOrder(text=f"order-{i:04d} " + "o" * 180, at=(base + timedelta(minutes=i)).isoformat())
            for i in range(min(n_answers, 30))
        ]
        evt = commitments_event(monkeypatch, sdir, rows, answers)
        evt.ctx.s[PendingCompactRestore].set(
            PendingCompactRestore(
                parts={"main": ["stale part from earlier compaction", "stale part 2"]},
                owner_orders={"main": OwnerOrderRestore(generation=1, done=True, picks=picks, pending=True)},
            )
        )
        _seed_touched(evt, [TouchedEntity(id=f"rec{i:04d}", kind="note", title="t" * 200, verbs=["read"], seq=i) for i in range(min(n_answers, MAX_ENTRIES))])
        parts = [restore_after_compact(evt)]
        while (more := continue_compact_restore(mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=sdir))) is not None:
            parts.append(more)
        return [p.message for p in parts if p]

    small = run("n1", 1, 1)
    small_joined = "\n".join(small)
    check(
        "restore eval N=1: within budget, commitments first, queued parts replaced",
        len(small) == 1
        and len(small[0].encode()) <= RESTORE_PART_BUDGET
        and "commit-0000 " in small_joined
        and "ans0000 " in small_joined
        and small_joined.index("commit-0000 ") < small_joined.index("ans0000 ")
        and "stale part" not in small_joined,
        repr(small),
    )

    mixed = run("n1000-mixed", 25, 1000)
    mixed_joined = "\n".join(mixed)
    shown_answers = sum(1 for i in range(1000) if f"ans{i:04d} " in mixed_joined)
    check(
        "restore eval N=1000 mixed: capped at two parts, commitments first, answers fill rest, queued parts replaced",
        len(mixed) == MAX_RESTORE_PARTS
        and all(len(m.encode()) <= RESTORE_PART_BUDGET for m in mixed)
        and all(f"commit-{i:04d} " in mixed_joined for i in range(25))
        and "ans0999 " in mixed_joined
        and "ans0000 " not in mixed_joined
        and mixed_joined.index("commit-0024 ") < mixed_joined.index("commit-0000 ") < mixed_joined.index("ans0999 ")
        and 0 < shown_answers < 1000
        and f"+{1000 - shown_answers} more, `ccn answer search <query>`" in mixed_joined
        and "stale part" not in mixed_joined,
        f"sizes={[len(m.encode()) for m in mixed]} shown_answers={shown_answers}",
    )

    overflow = run("n1000-overflow", 1000, 1000)
    overflow_joined = "\n".join(overflow)
    shown_rows = sum(1 for i in range(1000) if f"commit-{i:04d} " in overflow_joined)
    check(
        "restore eval N=1000 overflow: capped at two parts with ledger pointer and queued parts replaced",
        len(overflow) == MAX_RESTORE_PARTS
        and all(len(m.encode()) <= RESTORE_PART_BUDGET for m in overflow)
        and 0 < shown_rows < 1000
        and "commit-0999 " in overflow_joined
        and "commit-0998 " in overflow_joined
        and "commit-0000 " not in overflow_joined
        and overflow_joined.index("commit-0999 ") < overflow_joined.index("commit-0998 ")
        and ("ans0999 " not in overflow_joined or overflow_joined.index("commit-0999 ") < overflow_joined.index("ans0999 "))
        and f"+{1000 - shown_rows} more, `ccn ledger show led0001`" in overflow_joined
        and "stale part" not in overflow_joined,
        f"sizes={[len(m.encode()) for m in overflow]} shown_rows={shown_rows}",
    )


def test_precompact_restore_replaces_queued_parts(monkeypatch, tmp_path) -> None:
    """On the pi precompact path, a new compaction replaces parts still queued from an earlier compaction instead of appending."""
    pi_dir = tmp_path / "pi"
    with reqenv.use_request(reqenv.RequestOverrides(env={"CAPT_HOOK_PROVIDER": "pi"}, cwd=str(tmp_path), client_ppid=0, session_id="s-pi")):
        seed = mock_event("PreCompact", session_dir=pi_dir)
        seed.ctx.s[PendingCompactRestore].set(PendingCompactRestore(parts={"main": ["stale part 2", "stale part 3"]}))
        mark_pending_compact_restore(seed)
        check("pi precompact: clears queued parts on PreCompact", seed.ctx.s.load(PendingCompactRestore).parts.get("main") is None, repr(seed.ctx.s.load(PendingCompactRestore)))

        seed.ctx.s[PendingCompactRestore].set(PendingCompactRestore(entities=["main"], parts={"main": ["stale part from earlier compaction"]}))
        with seed.ctx.s[SessionAnswers].mutate() as st:
            st.lines = {"ans0009aaaa": "line"}
            st.owners = {"ans0009aaaa": "main"}
        prompt = mock_event("UserPromptSubmit", session_dir=pi_dir)
        prompt._raw["session_id"] = "s-pi"
        monkeypatch.setattr(
            prompt.ctx,
            "call_cli",
            stub_cli({**restore_show_stubs([owner_answer("ans0009aaaa", title="Fresh?", body="Fresh ruling")]), ledger_list(prompt): "[]"}),
        )
        parts = [restore_after_precompact(prompt)]
        while (more := continue_compact_restore(mock_tool_event(tool="Edit", event=Event.PostToolUse, file="m.py", session_dir=pi_dir))) is not None:
            parts.append(more)
        messages = [p.message for p in parts if p]
        joined = "\n".join(messages)
        check(
            "pi precompact: UserPromptSubmit restore replaces leftover queued parts instead of appending",
            len(messages) == 1
            and "Fresh ruling" in joined
            and "stale part from earlier compaction" not in joined,
            repr(messages),
        )


def test_steer_session_commitments_once_per_session_start(tmp_path) -> None:
    """A fresh or resumed root session is told the one call that records a commitment; a compaction or a subagent is not."""
    startup = steer_session_commitments(mock_event("SessionStart", source="startup", session_dir=tmp_path))
    check("steer: startup names the call", startup is not None and COMMITMENT_COMMANDS[0] in startup.message and COMMITMENT_OWNER in startup.message, repr(startup))
    check("steer: compaction is the restore's job", steer_session_commitments(mock_event("SessionStart", source="compact", session_dir=tmp_path)) is None)
    check("steer: a subagent is not told", steer_session_commitments(mock_session_start_event("startup", agent_id="lane-1", session_dir=tmp_path)) is None)
    for label, env, want_warn in [
        ("off skips note", {"HOOKS_CCN_LEDGER_NOTE": "off"}, False),
        ("on keeps note", {"HOOKS_CCN_LEDGER_NOTE": "on"}, True),
        ("empty keeps note", {"HOOKS_CCN_LEDGER_NOTE": ""}, True),
        ("unset keeps note", {}, True),
    ]:
        overrides = reqenv.RequestOverrides(env=env, cwd=str(tmp_path), client_ppid=0, session_id=f"steer-{label}")
        with reqenv.use_request(overrides):
            res = steer_session_commitments(mock_event("SessionStart", source="startup", session_dir=tmp_path))
        ok = (res is not None and COMMITMENT_COMMANDS[0] in res.message) if want_warn else res is None
        check(f"steer HOOKS_CCN_LEDGER_NOTE {label}", ok, repr(res))


def test_require_commitment_wake(tmp_path) -> None:
    open_cmds = {
        "cc-notes ledger list": json.dumps([{"id": "led7777dddd"}]),
        "cc-notes ledger show": json.dumps(
            {
                "rows": [
                    {"key": "dashboard", "fields": {"item": "ship dashboard fix", "owner": "lane-meta", "done": "installed"}},
                    {"key": "db-drive", "fields": {"item": "start storage drive", "status": "owner"}},
                ]
            }
        ),
    }
    owner_only_cmds = {
        "cc-notes ledger list": json.dumps([{"id": "led7777dddd"}]),
        "cc-notes ledger show": json.dumps(
            {
                "rows": [
                    {"key": "db-drive", "fields": {"item": "start storage drive", "status": " Owner "}},
                    {"key": "old-task", "fields": {"item": "finished", "status": "DONE"}},
                    {"key": "abandoned", "fields": {"item": "dropped", "status": "dropped"}},
                ]
            }
        ),
    }
    recurring = [{"id": "c1", "schedule": "*/15 * * * *", "recurring": True, "prompt": "check branches and CI"}]
    oneshot = [{"id": "c2", "schedule": "0 12 * * *", "recurring": False, "prompt": "one-shot ping"}]
    bg_tasks = [{"id": "t1", "type": "shell", "status": "running", "description": "other watch"}]

    def run_stop(inp: Input, *, env: dict[str, str] | None = None) -> object:
        evt = input_to_event(Event.Stop, inp)
        overrides = reqenv.RequestOverrides(env=env or {}, cwd=str(tmp_path), client_ppid=0, session_id=evt.session_id)
        with reqenv.use_request(overrides), stubbed_commands(inp.commands):
            if check_condition(FromSubagent(), evt):
                return None
            return require_commitment_wake(evt)

    blocked = run_stop(Input(commands=open_cmds))
    check(
        "commitment wake: open row with no cron blocks",
        blocked is not None
        and blocked.action is Action.block
        and "CronCreate" in blocked.message
        and "status=owner" in blocked.message
        and "dashboard [open] ship dashboard fix" in blocked.message,
        repr(blocked),
    )

    bg_blocked = run_stop(Input(session_crons=[], background_tasks=bg_tasks, commands=open_cmds))
    check("commitment wake: background task does not satisfy wake", bg_blocked is not None and bg_blocked.action is Action.block, repr(bg_blocked))

    oneshot_blocked = run_stop(Input(session_crons=oneshot, commands=open_cmds))
    check("commitment wake: one-shot cron does not satisfy wake", oneshot_blocked is not None and oneshot_blocked.action is Action.block, repr(oneshot_blocked))

    check("commitment wake: recurring cron passes without shelling out", run_stop(Input(session_crons=recurring)) is None)
    check("commitment wake: only owner/done/dropped rows pass", run_stop(Input(commands=owner_only_cmds)) is None)
    check("commitment wake: empty ledger passes", run_stop(Input(commands={"cc-notes ledger list": "[]"})) is None)
    check("commitment wake: unreadable ledger list passes", run_stop(Input(commands={"cc-notes ledger list": (1, "not a git repo")})) is None)
    check(
        "commitment wake: unreadable ledger show passes",
        run_stop(Input(commands={"cc-notes ledger list": json.dumps([{"id": "led7777dddd"}]), "cc-notes ledger show": (1, "missing")})) is None,
    )
    check("commitment wake: subagent passes", run_stop(Input(agent_id="lane-1", commands=open_cmds)) is None)
    check("commitment wake: plan mode passes", run_stop(Input(permission_mode="plan", commands=open_cmds)) is None)
    left_plan_blocked = run_stop(
        Input(permission_mode="default", transcript=[T.assistant(T.tool("EnterPlanMode"))], commands=open_cmds)
    )
    check(
        "commitment wake: normal mode blocks despite unmatched historical EnterPlanMode",
        left_plan_blocked is not None
        and left_plan_blocked.action is Action.block
        and "CronCreate" in left_plan_blocked.message,
        repr(left_plan_blocked),
    )
    check("commitment wake: headless run passes", run_stop(Input(commands=open_cmds), env={"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}) is None)

    check(
        "commitment wake: CronCreate disallowed passes",
        run_stop(Input(disallowed_tools=("CronCreate",), commands=open_cmds)) is None,
    )
    check(
        "commitment wake: glob-matched CronCreate disallowed passes",
        run_stop(Input(disallowed_tools=("Cron*",), commands=open_cmds)) is None,
    )
    check(
        "commitment wake: CLAUDE_CODE_DISABLE_CRON passes",
        run_stop(Input(commands=open_cmds), env={"CLAUDE_CODE_DISABLE_CRON": "1"}) is None,
    )
    cron_available_blocked = run_stop(
        Input(disallowed_tools=("mcp__*",), commands=open_cmds),
        env={"CLAUDE_CODE_DISABLE_CRON": "0"},
    )
    check(
        "commitment wake: session with cron available still blocks",
        cron_available_blocked is not None
        and cron_available_blocked.action is Action.block
        and "CronCreate" in cron_available_blocked.message
        and "status=owner" in cron_available_blocked.message
        and "dashboard [open] ship dashboard fix" in cron_available_blocked.message,
        repr(cron_available_blocked),
    )


def test_relay_cat_substitution_and_heredoc(tmp_path) -> None:
    (tmp_path / "card.json").write_text('{"title": "Slower?", "blocks": []}')
    (tmp_path / "brief.md").write_text("Drop the slower S3 Express")
    (tmp_path / "my card.json").write_text('{"title": "Spaced?"}')
    sub = tmp_path / "sub"
    sub.mkdir()
    (sub / "card.json").write_text('{"title": "From sub"}')

    def text_for(command: str) -> str:
        evt = mock_tool_event(tool="Bash", command=command, cwd=str(tmp_path), session_dir=tmp_path)
        return relayed_text(evt)

    check("relay cat: quoted relative json", text_for('ccu decide ask-1 "$(cat card.json)" --replace dec-2') == "Slower?")
    check("relay cat: unquoted relative json", text_for("ccu decide ask-1 $(cat card.json) --replace dec-2") == "Slower?")
    check("relay cat: plain text file", text_for('ccu task ask-7 "$(cat brief.md)" --role research') == "Drop the slower S3 Express")
    check("relay cat: quoted path with spaces", text_for('ccu decide ask-1 "$(cat \'my card.json\')"') == "Spaced?")
    check("relay cat: resolved after cd", text_for('cd sub && ccu decide ask-1 "$(cat card.json)" --replace dec-2') == "From sub")
    check(
        "relay cat: same-command heredoc beats stale file",
        text_for('cat > card.json <<\'EOF\'\n{"title": "Fresh?"}\nEOF\nccu decide ask-1 "$(cat card.json)" --replace dec-2') == "Fresh?",
    )
    check(
        "relay cat: cd heredoc matches absolute cat path before file exists",
        text_for(f'cd {tmp_path}; cat > new.json <<\'EOF\'\n{{"title": "Unsaved?"}}\nEOF\nccu decide ask-1 "$(cat {tmp_path}/new.json)"') == "Unsaved?",
    )
    check(
        "relay cat: tab-stripped heredoc",
        text_for('cat > tab.json <<-\'EOF\'\n\t{"title": "Tabbed?"}\n\tEOF\nccu decide ask-1 "$(cat tab.json)"') == "Tabbed?",
    )
    check(
        "relay cat: tee heredoc",
        text_for('tee teed.json >/dev/null <<\'EOF\'\n{"title": "Teed?"}\nEOF\nccu decide ask-1 "$(cat teed.json)"') == "Teed?",
    )
    check(
        "relay cat: later heredoc wins before ccu",
        text_for('cat > dup.json <<\'EOF\'\n{"title": "First →"}\nEOF\ncat > dup.json <<\'EOF\'\n{"title": "Second"}\nEOF\nccu decide ask-1 "$(cat dup.json)"') == "Second",
    )
    check(
        "relay cat: heredoc after ccu ignored",
        text_for('ccu decide ask-1 "$(cat later.json)"\ncat > later.json <<\'EOF\'\n{"title": "Later"}\nEOF') == "",
    )
    check("relay cat: missing file yields empty", text_for('ccu task ask-7 "$(cat missing.md)" --role research') == "")
    check("relay cat: unreadable path yields empty", text_for('ccu task ask-7 "$(cat sub)" --role research') == "")
    (tmp_path / "brace.md").write_text("{draft} drop the slower S3 Express")
    check("relay cat: brace text that is not json", text_for('ccu task ask-7 "$(cat brace.md)"') == "{draft} drop the slower S3 Express")
    (tmp_path / "~draft.json").write_text('{"title": "Tilde?"}')
    check("relay cat: quoted tilde stays literal", text_for("ccu decide ask-1 \"$(cat '~draft.json')\"") == "Tilde?")
    check("relay literal: longest decoded arg wins", text_for("ccu task ask-1 'short' longer") == "longer")
    for label, cmd in [
        ("quoted echo", 'ccu task ask-7 "$(echo Drop S3)" --role research'),
        ("unquoted echo", "ccu task ask-7 $(echo Drop S3) --role research"),
        ("prefixed sub", 'ccu decide ask-1 "prefix $(cat card.json)"'),
        ("two cat args", 'ccu decide ask-1 "$(cat card.json brief.md)"'),
        ("cat flag", 'ccu decide ask-1 "$(cat -n card.json)"'),
        ("cat pipeline", 'ccu decide ask-1 "$(cat card.json | head -1)"'),
    ]:
        check(f"relay cat: non-cat skipped ({label})", text_for(cmd) == "")


def test_relay_hooks_ccn_repos_pooling(monkeypatch, tmp_path) -> None:
    slower_id = "02550b0f0d8e7c39149df307059edb3a5a601985"
    other_id = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
    replica_id = "1882534af63ebc238761e76d7308ad31def2042c"

    case_n = 0

    def run_relay(env: dict[str, str], outputs: dict[str | None, str | None], choice: str):
        nonlocal case_n
        case_n += 1
        evt = mock_tool_event(
            tool="SendMessage",
            tool_input={"to": "worker", "message": "He ruled the slower option out."},
            cwd=str(tmp_path),
            session_dir=tmp_path / f"repos-case-{case_n}",
        )
        lock = threading.Lock()
        cli_calls: list[list[str]] = []
        decide_options: list[list[str]] = []

        def fake_cli(argv, **_kwargs):
            with lock:
                cli_calls.append(list(argv))
            repo = argv[argv.index("--repo") + 1] if "--repo" in argv else None
            return outputs.get(repo)

        def fake_decide(_state, questions, **_kwargs):
            decide_options.append(list(questions["answer"].options))
            return Decision({"answer": LabelAnswer(choice=choice, probabilities={choice: 0.9}, confidence=0.9)}, "stub", 0, 0.0)

        monkeypatch.setattr(evt.ctx, "call_cli", fake_cli)
        monkeypatch.setattr(evt.ctx, "decide", fake_decide)
        overrides = reqenv.RequestOverrides(env=env, cwd=str(tmp_path), client_ppid=0, session_id=f"relay-repos-{case_n}")
        with reqenv.use_request(overrides):
            res = surface_owner_rulings_before_relay(evt)
        return res, cli_calls, decide_options

    repos_env = {"HOOKS_CCN_REPOS": os.pathsep.join(("/repos/one", "/repos/two"))}
    res, cli_calls, decide_options = run_relay(
        repos_env,
        {"/repos/one": OTHER_RULING, "/repos/two": SLOWER_RULING},
        slower_id,
    )
    check("relay repos: one call per repo", len(cli_calls) == 2 and {c[c.index("--repo") + 1] for c in cli_calls} == {"/repos/one", "/repos/two"}, repr(cli_calls))
    check(
        "relay repos: single decide over pooled ids",
        len(decide_options) == 1 and decide_options[0] == [NO_ANSWER, other_id, slower_id, replica_id],
        repr(decide_options),
    )
    check(
        "relay repos: header names winning repo",
        res is not None and "`cc-notes --repo /repos/two answer show <id>`" in res.message and "02550b0" in res.message,
        repr(res),
    )

    res_dup, _, dup_options = run_relay(
        repos_env,
        {"/repos/one": SLOWER_RULING, "/repos/two": SLOWER_RULING},
        slower_id,
    )
    check(
        "relay repos: deduplicates shared ids keeping first repo",
        len(dup_options) == 1
        and dup_options[0] == [NO_ANSWER, slower_id, replica_id]
        and res_dup is not None
        and "`cc-notes --repo /repos/one answer show <id>`" in res_dup.message,
        repr((dup_options, res_dup)),
    )

    res_partial, _, _ = run_relay(
        repos_env,
        {"/repos/one": None, "/repos/two": SLOWER_RULING},
        slower_id,
    )
    check(
        "relay repos: failed first repo still fires on second",
        res_partial is not None and "`cc-notes --repo /repos/two answer show <id>`" in res_partial.message,
        repr(res_partial),
    )

    res_unset, unset_calls, _ = run_relay({}, {None: SLOWER_RULING}, slower_id)
    check(
        "relay repos: unset uses cwd call and default header",
        len(unset_calls) == 1
        and "--repo" not in unset_calls[0]
        and res_unset is not None
        and res_unset.message.startswith(RELAY_HEADER),
        repr((unset_calls, res_unset)),
    )


def test_relay_session_dedupe_header_and_byte_bounds(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    slower_rows, other_rows = json.loads(SLOWER_RULING), json.loads(OTHER_RULING)
    slower_only, mixed_rows = json.dumps([slower_rows[0]]), json.dumps([slower_rows[0], other_rows[0]])
    slower_id, replica_id, other_id = slower_rows[0]["id"], slower_rows[1]["id"], other_rows[0]["id"]

    def run_turn(session_name: str, outputs: dict[str | None, str | None], choice: str, env: dict[str, str] | None = None):
        evt = mock_tool_event(tool="SendMessage", tool_input={"to": "worker", "message": "He ruled the slower option out."}, cwd=str(tmp_path), session_dir=tmp_path / session_name)
        decide_options: list[list[str]] = []
        monkeypatch.setattr(evt.ctx, "call_cli", lambda argv, **_kw: outputs.get(argv[argv.index("--repo") + 1] if "--repo" in argv else None))
        monkeypatch.setattr(evt.ctx, "decide", lambda _s, qs, **_kw: decide_options.append(list(qs["answer"].options)) or Decision({"answer": LabelAnswer(choice=choice, probabilities={choice: 0.9}, confidence=0.9)}, "stub", 0, 0.0))
        with reqenv.use_request(reqenv.RequestOverrides(env=env or {}, cwd=str(tmp_path), client_ppid=0, session_id=session_name)):
            return surface_owner_rulings_before_relay(evt), decide_options

    first, first_opts = run_turn("sess-a", {None: slower_only}, slower_id)
    repeat, repeat_opts = run_turn("sess-a", {None: slower_only}, slower_id)
    mixed, mixed_opts = run_turn("sess-a", {None: mixed_rows}, other_id)
    empty_delta, empty_opts = run_turn("sess-a", {None: mixed_rows}, other_id)
    other_sess, other_sess_opts = run_turn("sess-b", {None: slower_only}, slower_id)
    check(
        "relay dedupe: first/repeat/mixed/empty-delta/new-session and byte bounds",
        len(RELAY_HEADER.encode()) <= 100
        and first is not None and first.message.startswith(RELAY_HEADER) and "02550b0" in first.message
        and len(first.message.encode()) <= 200 and first_opts == [[NO_ANSWER, slower_id]]
        and repeat is None and repeat_opts == []
        and mixed is not None and mixed_opts == [[NO_ANSWER, other_id]] and "a1b2c3d" in mixed.message
        and "02550b0" not in mixed.message and RELAY_HEADER_LEAD not in mixed.message
        and len(mixed.message.encode()) <= 100 and len(mixed.message.encode()) < len(first.message.encode())
        and empty_delta is None and empty_opts == []
        and other_sess is not None and other_sess.message.startswith(RELAY_HEADER) and other_sess_opts == [[NO_ANSWER, slower_id]],
        repr((first, repeat, mixed, empty_delta, other_sess)),
    )

    long_repo = "/repos/" + "owner path/" * 32 + "notes repo"
    repos_env = {"HOOKS_CCN_REPOS": os.pathsep.join(("/repos/one", long_repo))}
    repo_t1, _ = run_turn("sess-repo", {"/repos/one": slower_only, long_repo: OTHER_RULING}, slower_id, env=repos_env)
    repo_t2, _ = run_turn("sess-repo", {"/repos/one": slower_only, long_repo: OTHER_RULING}, other_id, env=repos_env)
    repo_t3, _ = run_turn("sess-repo", {"/repos/one": slower_only, long_repo: json.dumps([slower_rows[1]])}, replica_id, env=repos_env)
    quoted_cmd = f"`cc-notes --repo {shlex.quote(long_repo)} answer show <id>`:"
    check(
        "relay repos: preserves full quoted lookup path once and drops repeated header",
        repo_t1 is not None and RELAY_HEADER_LEAD in repo_t1.message and "--repo /repos/one" in repo_t1.message
        and repo_t2 is not None and RELAY_HEADER_LEAD not in repo_t2.message
        and quoted_cmd in repo_t2.message and "keep the retry loop bounded to three tries" in repo_t2.message
        and repo_t3 is not None and RELAY_HEADER_LEAD not in repo_t3.message
        and long_repo not in repo_t3.message and "1882534" in repo_t3.message and len(repo_t3.message.encode()) <= 180,
        repr((repo_t1, repo_t2, repo_t3)),
    )

    long_a = {"id": "cjk1000000000000000000000000000000000001", "title": "包" * 160, "body": "語" * 240, "tags": ["from:owner", "scope:durable"], "updated_at": "2026-12-09T05:55:33Z"}
    long_b = {"id": "cjk2000000000000000000000000000000000002", "title": "案" * 160, "body": "答" * 240, "tags": ["from:owner", "scope:durable"], "updated_at": "2026-12-09T05:56:33Z"}
    big_t1, _ = run_turn("sess-bounds", {None: json.dumps([long_a])}, long_a["id"])
    big_t2, _ = run_turn("sess-bounds", {None: json.dumps([long_a, long_b])}, long_b["id"])
    cjk_ans_bytes = len(("語" * 240).encode())
    check(
        "relay CJK: preserves full answer words while bounding question and header overhead",
        big_t1 is not None and "語" * 240 in big_t1.message and "包" * 160 not in big_t1.message
        and len(big_t1.message.encode()) <= 1120 and len(big_t1.message.encode()) - cjk_ans_bytes <= 390
        and big_t2 is not None and RELAY_HEADER_LEAD not in big_t2.message and "答" * 240 in big_t2.message
        and len(big_t2.message.encode()) <= 1020 and len(big_t2.message.encode()) - cjk_ans_bytes <= 300
        and len(big_t2.message.encode()) < len(big_t1.message.encode()),
        repr((big_t1 and len(big_t1.message.encode()), big_t2 and len(big_t2.message.encode()))),
    )


def test_hybrid_answer_pool_union_and_jev_pick(monkeypatch, tmp_path) -> None:
    repo = tmp_path / "repo"
    subprocess.run(["git", "init", "-q", str(repo)], check=True)
    ccn_home = tmp_path / "ccn-home"
    monkeypatch.setenv("CLAUDE_PROJECT_DIR", str(repo))
    monkeypatch.setenv("CC_NOTES_HOME", str(ccn_home))
    monkeypatch.delenv("CCN_REPO", raising=False)
    monkeypatch.setattr(common, "ANSWER_READS", common.OrderedDict())

    def install_fake_ccx(responses: dict[str | None, list[dict] | None] | list[dict] | None):
        calls: list[tuple[list[str], list[dict]]] = []

        class FakeStdin:
            def __init__(self, queries: list[dict]) -> None:
                self.closed = False
                self._queries = queries

            def write(self, data: str) -> int:
                self._queries.append(json.loads(data))
                return len(data)

            def flush(self) -> None:
                pass

            def close(self) -> None:
                self.closed = True

        class FakeStdout:
            def __init__(self, lines: list[str]) -> None:
                self.closed = False
                self._lines = iter(lines)

            def readline(self) -> str:
                return next(self._lines, "")

            def close(self) -> None:
                self.closed = True

        class FakeProc:
            def __init__(self, argv: list[str], queries: list[dict], hits: list[dict] | None) -> None:
                self.stdin = FakeStdin(queries)
                lines = (
                    []
                    if hits is None
                    else [
                        json.dumps({"type": "ready", "protocol": 1}) + "\n",
                        json.dumps({"type": "result", "answers": hits}) + "\n",
                    ]
                )
                self.stdout = FakeStdout(lines)
                self._exited = False
                self.argv = argv

            def poll(self) -> int | None:
                return 0 if self._exited else None

            def kill(self) -> None:
                self._exited = True

            def wait(self) -> int:
                self._exited = True
                return 0

        def fake_popen(argv, **_kwargs):
            queries: list[dict] = []
            argv_list = list(argv)
            calls.append((argv_list, queries))
            if isinstance(responses, dict):
                repo_arg = argv_list[argv_list.index("--repo") + 1]
                hits = responses.get(repo_arg, [])
            else:
                hits = responses
            return FakeProc(argv_list, queries, hits)

        monkeypatch.setattr(common.subprocess, "Popen", fake_popen)
        return calls

    bm25_first = durable_answer("bm25001aaaa", title="Retry cap?", body="Three retries max")
    shared_bm25 = durable_answer("shrd002bbbb", title="Session store?", body="Postgres")
    shared_dense = {"id": "shrd002bbbb", "title": "Session store?", "body": "Postgres"}
    dense_first = {"id": "dens003cccc", "title": "2026-12-08 22:34 PST, chat: hybrid dense + sparse", "body": "no hand tuner bullshit ... hybrid dense + sparse\nTime: 2026-12-08 22:34 PST"}
    dense_second = {"id": "dens004dddd", "title": "Which retrieval index?", "body": "Use ccx semantic search"}

    prompt = "Use hybrid dense plus sparse retrieval"
    evt = named_prompt_event(monkeypatch, tmp_path / "union", prompt, [bm25_first, shared_bm25])
    ccx_calls = install_fake_ccx([shared_dense, dense_first, dense_second])
    pooled = common.matched_answers(evt, prompt)
    check(
        "hybrid pool: deduplicated with BM25 order first then ccx-only in ccx order",
        [a["id"] for a in pooled] == ["bm25001aaaa", "shrd002bbbb", "dens003cccc", "dens004dddd"]
        and "updated_at" in pooled[1],
        repr(pooled),
    )
    check("hybrid pool: one ccx call with ready/query frame", len(ccx_calls) == 1 and ccx_calls[0][1] == [{"type": "query", "query": prompt}], repr(ccx_calls))
    argv = ccx_calls[0][0]
    corpus_dir = Path(argv[argv.index("--corpus-dir") + 1])
    check(
        "hybrid pool: ccx argv matches --json-session --no-build --label interface",
        argv[:5] == ["ccx", "code", "match-answers", "--json-session", "--no-build"]
        and common.CCX_MATCH_TIMEOUT == 3
        and argv[argv.index("--repo") + 1] == str(repo)
        and argv[argv.index("--label") + 1] == "scope:durable"
        and argv[argv.index("-k") + 1] == str(common.DEFAULT_MATCH_POOL),
        repr(argv),
    )
    check(
        "hybrid pool: corpus-dir is per-repo under CC_NOTES_HOME and outside repo",
        corpus_dir.is_relative_to(ccn_home / "repos") and not corpus_dir.is_relative_to(repo),
        str(corpus_dir),
    )

    install_fake_ccx([])
    empty_ccx = common.matched_answers(evt, prompt)
    check("hybrid pool: empty ccx result leaves BM25 pool unchanged", empty_ccx == [bm25_first, shared_bm25], repr(empty_ccx))

    no_ready_calls = install_fake_ccx(None)
    failed_ccx = common.matched_answers(evt, prompt)
    check(
        "hybrid pool: missing ready frame sends no query and leaves BM25 pool unchanged",
        failed_ccx == [bm25_first, shared_bm25] and len(no_ready_calls) == 1 and no_ready_calls[0][1] == [],
        repr((failed_ccx, no_ready_calls)),
    )

    relay_calls = install_fake_ccx([dense_first])
    relay_evt = mock_tool_event(
        tool="SendMessage",
        tool_input={"to": "worker", "message": prompt},
        cwd=str(repo),
        session_dir=tmp_path / "relay-chat",
    )
    decide_options: list[list[str]] = []

    def fake_relay_decide(_state, questions, **_kwargs):
        decide_options.append(list(questions["answer"].options))
        return Decision({"answer": LabelAnswer(choice="dens003cccc", probabilities={"dens003cccc": 0.9}, confidence=0.9)}, "stub", 0, 0.0)

    monkeypatch.setattr(relay_evt.ctx, "call_cli", lambda *_a, **_kw: "[]")
    monkeypatch.setattr(relay_evt.ctx, "decide", fake_relay_decide)
    with reqenv.use_request(reqenv.RequestOverrides(env={"CLAUDE_PROJECT_DIR": str(repo), "CC_NOTES_HOME": str(ccn_home)}, cwd=str(repo), client_ppid=0, session_id="relay-dense")):
        relay_res = surface_owner_rulings_before_relay(relay_evt)
    check(
        "hybrid pool: dense-only hit reaches relay Jev pick with -k 10 and renders chat ruling",
        decide_options == [[NO_ANSWER, "dens003cccc"]]
        and len(relay_calls) == 1
        and relay_calls[0][0][relay_calls[0][0].index("-k") + 1] == "10"
        and relay_res is not None
        and "dens003 2026-12-08 22:34 PST no hand tuner bullshit ... hybrid dense + sparse" in relay_res.message
        and "chat:" not in relay_res.message,
        repr((decide_options, relay_calls, relay_res)),
    )

    install_fake_ccx([dense_second])
    relay_nonchat_evt = mock_tool_event(
        tool="SendMessage",
        tool_input={"to": "worker", "message": "pick retrieval index"},
        cwd=str(repo),
        session_dir=tmp_path / "relay-nonchat",
    )
    monkeypatch.setattr(relay_nonchat_evt.ctx, "call_cli", lambda *_a, **_kw: "[]")
    monkeypatch.setattr(
        relay_nonchat_evt.ctx,
        "decide",
        lambda *_a, **_kw: Decision({"answer": LabelAnswer(choice="dens004dddd", probabilities={"dens004dddd": 0.9}, confidence=0.9)}, "stub", 0, 0.0),
    )
    with reqenv.use_request(reqenv.RequestOverrides(env={"CLAUDE_PROJECT_DIR": str(repo), "CC_NOTES_HOME": str(ccn_home)}, cwd=str(repo), client_ppid=0, session_id="relay-dense-2")):
        nonchat_res = surface_owner_rulings_before_relay(relay_nonchat_evt)
    check(
        "hybrid pool: dense-only hit without updated_at or tags renders cleanly via ruling_line",
        nonchat_res is not None and "dens004 Which retrieval index? → Use ccx semantic search" in nonchat_res.message,
        repr(nonchat_res),
    )

    install_fake_ccx([dense_first])
    prompt_evt = named_prompt_event(monkeypatch, tmp_path / "prompt-dense", prompt, [])
    prompt_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(prompt_evt.ctx, "decide", stub_decide({"answer": label("dens003cccc")}, prompt_asked))
    session_res = float_session_answers(prompt_evt)
    check(
        "hybrid pool: dense-only hit reaches session Jev pick and floats",
        list(offered(prompt_asked, "answer")) == [NO_ANSWER, "dens003cccc"]
        and session_res is not None
        and "dens003" in (session_res.message or ""),
        repr((prompt_asked, session_res)),
    )

    install_fake_ccx([dense_first])
    stage_evt = named_prompt_event(monkeypatch, tmp_path / "stage-dense", prompt, [])
    stage_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(stage_evt.ctx, "decide", stub_decide({"answer": label("dens003cccc")}, stage_asked))
    stage_prompt_answers(stage_evt)
    floated = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "stage-dense", []))
    check(
        "hybrid pool: dense-only hit reaches prompt Jev pick and stages ruling_line",
        "dens003cccc" in offered(stage_asked, "answer")
        and floated is not None
        and "dens003 2026-12-08 22:34 PST no hand tuner bullshit" in (floated.message or ""),
        repr((stage_asked, floated)),
    )


def test_record_touched_entities_keeps_created_answers_for_the_restore(tmp_path) -> None:
    """An answer the session records itself joins the answers its compaction restores."""
    evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__answer_add", event=Event.PostToolUse,
        tool_input={"title": "Ship it?"}, output=json.dumps({"id": "new0001aaaa", "title": "Ship it?"}), session_dir=tmp_path,
    )
    record_touched_entities(evt)
    state = evt.ctx.s.load(SessionAnswers)
    check("created answer: kept for the root", state.owners.get("new0001aaaa") == "main", repr(state))


def test_populate_answer_retrieval_text_hand_recorded(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common.subprocess, "Popen", lambda *_a, **_kw: SimpleNamespace())

    def run_case(
        *,
        tool: str = "Bash",
        tool_input: dict[str, object] | None = None,
        command: str | None = None,
        tool_response: object = None,
        show_row: dict[str, object] | None = None,
        llm_result: object = "Cache backend choice: use Redis.",
    ) -> tuple[list[list[str]], list[str]]:
        calls: list[list[str]] = []
        prompts: list[str] = []
        evt = mock_tool_event(
            tool=tool,
            event=Event.PostToolUse,
            tool_input=tool_input,
            command=command,
            output=tool_response,
            session_dir=tmp_path / f"case-{len(calls)}-{abs(hash((tool, command)))}",
        )

        def fake_cli(cmd, **_kwargs):
            calls.append(list(cmd))
            if "show" in cmd:
                return json.dumps(show_row) if show_row is not None else None
            if "edit" in cmd:
                return json.dumps({"id": show_row["id"]}) if show_row else "{}"
            return ""

        def fake_llm(template, *args, response_model=None, **kwargs):
            prompts.append(str(template))
            if isinstance(llm_result, Exception):
                raise llm_result
            return RetrievalText(retrieval_text=str(llm_result))

        monkeypatch.setattr(evt.ctx, "call_cli", fake_cli)
        monkeypatch.setattr(evt.ctx, "call_llm", fake_llm)
        populate_answer_retrieval_text(evt)
        return calls, prompts

    mcp_row = {
        "id": "ansmcp0001",
        "title": "Which cache backend?",
        "body": "Redis\nOptions: Redis | Memcached\nNotes: already run Redis for queues",
    }
    mcp_calls, mcp_prompts = run_case(
        tool="mcp__plugin_cc-notes_cc-notes__answer_add",
        tool_input={"title": "Which cache backend?", "body": mcp_row["body"], "labels": ["scope:durable"]},
        tool_response=[{"type": "text", "text": json.dumps({"id": "ansmcp0001"})}],
        show_row=mcp_row,
    )
    check(
        "hand-recorded MCP answer_add: reads answer show and writes retrieval_text",
        mcp_calls
        == [
            ["cc-notes", "answer", "show", "ansmcp0001", "--json"],
            ["cc-notes", "answer", "edit", "ansmcp0001", "--json", "--retrieval-text", "Cache backend choice: use Redis."],
        ],
        repr(mcp_calls),
    )
    check(
        "hand-recorded MCP answer_add: passes question, answer, options, notes to extract_retrieval_text",
        len(mcp_prompts) == 1
        and "Which cache backend?" in mcp_prompts[0]
        and "Redis | Memcached" in mcp_prompts[0]
        and "already run Redis for queues" in mcp_prompts[0],
        repr(mcp_prompts),
    )

    cli_calls, _ = run_case(
        command='ccn -R /tmp/other-repo answer add --label scope:durable --body "Redis" -- "Which cache backend?"',
        tool_response={"stdout": "anscli0002\tWhich cache backend?\tRedis\n"},
        show_row={"id": "anscli0002full", "title": "Which cache backend?", "body": "Redis"},
    )
    check(
        "hand-recorded CLI lean output with -R: resolves short id and preserves -R on edit",
        cli_calls
        == [
            ["cc-notes", "-R", "/tmp/other-repo", "answer", "show", "anscli0002", "--json"],
            [
                "cc-notes",
                "-R",
                "/tmp/other-repo",
                "answer",
                "edit",
                "anscli0002full",
                "--json",
                "--retrieval-text",
                "Cache backend choice: use Redis.",
            ],
        ],
        repr(cli_calls),
    )

    skip_mcp_calls, skip_mcp_prompts = run_case(
        tool="mcp__plugin_cc-notes_cc-notes__answer_add",
        tool_input={"title": "Q?", "body": "A", "retrieval_text": "Already provided."},
        tool_response='{"id":"ansskip01"}',
        show_row={"id": "ansskip01", "title": "Q?", "body": "A"},
    )
    check("hand-recorded MCP with retrieval_text: skips show and llm", not skip_mcp_calls and not skip_mcp_prompts, repr(skip_mcp_calls))

    skip_cli_calls, skip_cli_prompts = run_case(
        command='cc-notes answer add --json --retrieval-text "Already set." --body "A" -- "Q?"',
        tool_response='{"id":"ansskip02"}',
        show_row={"id": "ansskip02", "title": "Q?", "body": "A", "retrieval_text": "Already set."},
    )
    check(
        "hand-recorded CLI with existing retrieval_text: skips llm and edit",
        skip_cli_calls == [["cc-notes", "answer", "show", "ansskip02", "--json"]] and not skip_cli_prompts,
        repr(skip_cli_calls),
    )

    fail_calls, _ = run_case(
        command='cc-notes answer add --json --body "A" -- "Q?"',
        tool_response='{"id":"ansfail03"}',
        show_row={"id": "ansfail03", "title": "Q?", "body": "A"},
        llm_result=TimeoutError("timed out"),
    )
    check(
        "hand-recorded llm failure: leaves answer untouched",
        fail_calls == [["cc-notes", "answer", "show", "ansfail03", "--json"]],
        repr(fail_calls),
    )

    for label, evt, want in [
        ("CLI answer add", mock_event("PostToolUse", command='cc-notes answer add --body "A" -- "Q?"'), True),
        ("ccn -R answer add", mock_event("PostToolUse", command='ccn -R /repo answer add --body "A" -- "Q?"'), True),
        ("MCP answer_add", mock_event("PostToolUse", tool="mcp__plugin_cc-notes_cc-notes__answer_add", tool_input={"title": "Q?"}), True),
        ("CLI answer list", mock_event("PostToolUse", command="cc-notes answer list --json"), False),
        ("MCP answer_list", mock_event("PostToolUse", tool="mcp__plugin_cc-notes_cc-notes__answer_list"), False),
        ("CLI answer edit", mock_event("PostToolUse", command="cc-notes answer edit abc --body x"), False),
        ("CLI answer add --checkout", mock_event("PostToolUse", command="cc-notes answer add --checkout"), False),
        ("CLI answer add --help", mock_event("PostToolUse", command="cc-notes answer add --help"), False),
    ]:
        check(f"ANSWER_ADDED condition: {label}", bool(check_condition(ANSWER_ADDED, evt)) is want)


def test_ccx_answer_index_build_off_hot_path(monkeypatch, tmp_path) -> None:
    repo = tmp_path / "repo"
    other_repo = tmp_path / "other-repo"
    subprocess.run(["git", "init", "-q", str(repo)], check=True)
    subprocess.run(["git", "init", "-q", str(other_repo)], check=True)
    ccn_home = tmp_path / "ccn-home"
    monkeypatch.setenv("CLAUDE_PROJECT_DIR", str(repo))
    monkeypatch.setenv("CC_NOTES_HOME", str(ccn_home))
    monkeypatch.delenv("CCN_REPO", raising=False)
    monkeypatch.setattr(common.shutil, "which", lambda _n, **_: "/usr/bin/cc-notes")
    monkeypatch.setattr(common, "ANSWER_READS", common.OrderedDict())

    class DetachedBuildProc:
        def wait(self, *_a, **_kw) -> int:
            raise AssertionError("detached build must not be waited on")

        def communicate(self, *_a, **_kw):
            raise AssertionError("detached build must not be communicated with")

        def poll(self):
            raise AssertionError("detached build must not be polled")

    class HotPathProc:
        def __init__(self) -> None:
            self.stdin = SimpleNamespace(write=lambda _s: 0, flush=lambda: None, close=lambda: None)
            self._lines = iter(
                [
                    json.dumps({"type": "ready", "protocol": 1}) + "\n",
                    json.dumps({"type": "result", "answers": []}) + "\n",
                ]
            )
            self.stdout = SimpleNamespace(readline=lambda: next(self._lines, ""), close=lambda: None)
            self._done = False

        def poll(self) -> int | None:
            return 0 if self._done else None

        def kill(self) -> None:
            self._done = True

        def wait(self) -> int:
            self._done = True
            return 0

    spawned: list[tuple[list[str], dict[str, object]]] = []

    def fake_popen(argv, **kwargs):
        argv_list = list(argv)
        spawned.append((argv_list, dict(kwargs)))
        if "--build-only" in argv_list:
            return DetachedBuildProc()
        return HotPathProc()

    monkeypatch.setattr(common.subprocess, "Popen", fake_popen)

    def check_detached_build(label: str, calls: list[tuple[list[str], dict[str, object]]], expected_repo: Path, expected_corpus: Path) -> None:
        check(f"{label}: starts exactly one detached --build-only", len(calls) == 1, repr(calls))
        if len(calls) != 1:
            return
        argv, kwargs = calls[0]
        check(
            f"{label}: argv targets repo and corpus dir with --build-only",
            argv
            == [
                "ccx",
                "code",
                "match-answers",
                "--build-only",
                "--repo",
                str(expected_repo),
                "--corpus-dir",
                str(expected_corpus),
                "--label",
                "scope:durable",
            ],
            repr(argv),
        )
        check(
            f"{label}: detached new session with stdio to DEVNULL",
            kwargs.get("start_new_session") is True
            and kwargs.get("stdin") is subprocess.DEVNULL
            and kwargs.get("stdout") is subprocess.DEVNULL
            and kwargs.get("stderr") is subprocess.DEVNULL,
            repr(kwargs),
        )

    prompt_evt = named_prompt_event(monkeypatch, tmp_path / "hot", "which cache backend", [])
    common.matched_answers(prompt_evt, "which cache backend")
    check("hot path: invokes ccx once with --no-build and 3s timeout", len(spawned) == 1 and "--no-build" in spawned[0][0] and common.CCX_MATCH_TIMEOUT == 3, repr(spawned))
    hot_argv = spawned[0][0]
    hot_corpus = Path(hot_argv[hot_argv.index("--corpus-dir") + 1])

    spawned.clear()
    startup_evt = mock_event("SessionStart", source="startup", session_dir=tmp_path / "ss-startup")
    monkeypatch.setattr(startup_evt.ctx, "call_cli", lambda args, **_kw: "0.82.0" if args == ["cc-notes", "version"] else "")
    ensure_cc_notes_binary(startup_evt)
    check_detached_build("SessionStart startup", spawned, repo, hot_corpus)

    spawned.clear()
    resume_evt = mock_event("SessionStart", source="resume", session_dir=tmp_path / "ss-resume")
    monkeypatch.setattr(resume_evt.ctx, "call_cli", lambda args, **_kw: "0.82.0" if args == ["cc-notes", "version"] else "")
    ensure_cc_notes_binary(resume_evt)
    check_detached_build("SessionStart resume", spawned, repo, hot_corpus)

    spawned.clear()
    clear_evt = mock_event("SessionStart", source="clear", session_dir=tmp_path / "ss-clear")
    monkeypatch.setattr(clear_evt.ctx, "call_cli", lambda *_a, **_kw: "")
    ensure_cc_notes_binary(clear_evt)
    check("SessionStart clear: starts no build", spawned == [], repr(spawned))

    spawned.clear()
    add_evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__answer_add",
        event=Event.PostToolUse,
        tool_input={"title": "Which cache backend?", "body": "Redis", "labels": ["scope:durable"]},
        output='{"id":"ansadd0001"}',
        session_dir=tmp_path / "pt-add",
    )
    monkeypatch.setattr(
        add_evt.ctx,
        "call_cli",
        lambda cmd, **_kw: json.dumps({"id": "ansadd0001", "title": "Which cache backend?", "body": "Redis"}) if "show" in cmd else '{"id":"ansadd0001"}',
    )
    monkeypatch.setattr(add_evt.ctx, "call_llm", lambda *_a, **_kw: RetrievalText(retrieval_text="Cache backend: Redis."))
    populate_answer_retrieval_text(add_evt)
    check_detached_build("PostToolUse MCP answer_add", spawned, repo, hot_corpus)

    spawned.clear()
    add_preset_evt = mock_tool_event(
        tool="mcp__plugin_cc-notes_cc-notes__answer_add",
        event=Event.PostToolUse,
        tool_input={"title": "Which cache backend?", "body": "Redis", "retrieval_text": "Cache: Redis."},
        output='{"id":"ansadd0002"}',
        session_dir=tmp_path / "pt-add-preset",
    )
    monkeypatch.setattr(add_preset_evt.ctx, "call_cli", lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("should not call cli")))
    monkeypatch.setattr(add_preset_evt.ctx, "call_llm", lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("should not call llm")))
    populate_answer_retrieval_text(add_preset_evt)
    check_detached_build("PostToolUse MCP answer_add with retrieval_text", spawned, repo, hot_corpus)

    spawned.clear()
    cli_other_evt = mock_tool_event(
        tool="Bash",
        event=Event.PostToolUse,
        command=f'ccn -R {other_repo} answer add --body "Redis" -- "Which cache backend?"',
        output='{"id":"ansadd0003"}',
        session_dir=tmp_path / "pt-add-other",
    )
    monkeypatch.setattr(
        cli_other_evt.ctx,
        "call_cli",
        lambda cmd, **_kw: json.dumps({"id": "ansadd0003", "title": "Which cache backend?", "body": "Redis", "retrieval_text": "already set"}),
    )
    populate_answer_retrieval_text(cli_other_evt)
    check_detached_build("PostToolUse CLI answer add -R", spawned, other_repo, common.answer_corpus_dir(other_repo))

    for label, evt in [
        ("PostToolUse CLI answer edit", mock_tool_event(tool="Bash", event=Event.PostToolUse, command='cc-notes answer edit ans1 --body "Valkey"', session_dir=tmp_path / "pt-edit-cli")),
        ("PostToolUse MCP answer_edit", mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__answer_edit", event=Event.PostToolUse, tool_input={"id": "ans1", "body": "Valkey"}, session_dir=tmp_path / "pt-edit-mcp")),
        ("PostToolUse CLI answer supersede", mock_tool_event(tool="Bash", event=Event.PostToolUse, command="cc-notes answer supersede ans1 --by ans2", session_dir=tmp_path / "pt-sup-cli")),
        ("PostToolUse MCP answer_supersede", mock_tool_event(tool="mcp__plugin_cc-notes_cc-notes__answer_supersede", event=Event.PostToolUse, tool_input={"id": "ans1", "by": "ans2"}, session_dir=tmp_path / "pt-sup-mcp")),
    ]:
        spawned.clear()
        check(f"ANSWER_MUTATED matches {label}", bool(check_condition(ANSWER_MUTATED, evt)))
        monkeypatch.setattr(evt.ctx, "call_cli", lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("must not call cli")))
        monkeypatch.setattr(evt.ctx, "call_llm", lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("must not call llm")))
        populate_answer_retrieval_text(evt)
        check_detached_build(label, spawned, repo, hot_corpus)

    for label, evt, want in [
        ("CLI answer list", mock_event("PostToolUse", command="cc-notes answer list --json"), False),
        ("MCP answer_list", mock_event("PostToolUse", tool="mcp__plugin_cc-notes_cc-notes__answer_list"), False),
        ("CLI answer edit --help", mock_event("PostToolUse", command="cc-notes answer edit --help"), False),
        ("CLI answer supersede --checkout", mock_event("PostToolUse", command="cc-notes answer supersede a --by b --checkout"), False),
    ]:
        check(f"ANSWER_MUTATED condition: {label}", bool(check_condition(ANSWER_MUTATED, evt)) is want)

    spawned.clear()
    record_evt = mock_tool_event(
        tool="AskUserQuestion",
        event=Event.PostToolUse,
        tool_input={"questions": [{"question": "Which cache backend?", "header": "Cache", "multiSelect": False, "options": [{"label": "Redis"}]}]},
        output='{"answers": {"Which cache backend?": "Redis"}}',
        session_dir=tmp_path / "record-build",
    )
    monkeypatch.setattr(record_evt.ctx, "call_cli", lambda *_a, **_kw: "[]" if "list" in _a[0] else '{"id":"ansref0001"}')
    monkeypatch.setattr(record_evt.ctx, "git", lambda *_a, **_kw: "")
    monkeypatch.setattr(record_evt.ctx, "decide", stub_decide({"durable": binary(0.9)}))
    monkeypatch.setattr(record_evt.ctx, "call_llm", lambda *_a, **_kw: RetrievalText(retrieval_text="Cache backend: Redis."))
    record_user_answers(record_evt)
    check_detached_build("AskUserQuestion record_user_answers", spawned, repo, hot_corpus)

    spawned.clear()
    chat_evt = mock_event(
        "UserPromptSubmit",
        prompt="",
        transcript=fixture_session([_typed_row("always keep the hybrid index warm")]),
        session_dir=tmp_path / "chat-build",
    )
    with chat_evt.ctx.s[ChatOrderState].mutate() as st:
        st.seen_prompt = True
        st.pending = [
            StagedChatOrder(
                text="always keep the hybrid index warm",
                at="2026-12-09T12:00:00+00:00",
                prompt_id=_prompt_id("always keep the hybrid index warm"),
            )
        ]
    monkeypatch.setattr(chat_evt.ctx, "call_cli", lambda *_a, **_kw: '{"id":"anscht0001"}')
    monkeypatch.setattr(chat_evt.ctx, "git", lambda *a, **_kw: None if "config" in a else "feat/x\n")
    monkeypatch.setattr(chat_evt.ctx, "decide", stub_decide({"order": binary(0.95)}))
    monkeypatch.setattr(chat_evt.ctx, "call_llm", lambda *_a, **_kw: RetrievalText(retrieval_text="Always keep the hybrid index warm."))
    with reqenv.use_request(
        reqenv.RequestOverrides(
            env={"CLAUDE_PROJECT_DIR": str(repo), "CC_NOTES_HOME": str(ccn_home)},
            cwd=str(repo),
            client_ppid=0,
            session_id="chat-build",
        )
    ):
        record_chat_orders(chat_evt)
    check_detached_build("UserPromptSubmit record_chat_orders", spawned, repo, hot_corpus)


def test_answer_options_uses_retrieval_text_and_hydrates_ccx_pool(monkeypatch, tmp_path) -> None:
    long_retrieval = "Replying to: " + ("context " * 70) + "Answer: use hybrid dense plus sparse retrieval."
    with_rt = {
        "id": "ansrt001aaaa",
        "title": "2026-12-08, chat: ya no hand tiner",
        "body": "ya no hand tiner bullshit\nTime: 2026-12-08 22:34 PST",
        "retrieval_text": long_retrieval,
    }
    without_rt = {
        "id": "ansno002bbbb",
        "title": "Which cache backend?",
        "body": "Redis\nOptions: Redis | Memcached",
    }
    blank_rt = {
        "id": "ansbl003cccc",
        "title": "Indent style?",
        "body": "Tabs",
        "retrieval_text": "   \n\t ",
    }

    opts = common.answer_options([with_rt, without_rt, blank_rt], "None fits.")
    check("answer_options: none option kept", opts[NO_ANSWER] == "None fits.", repr(opts))
    check(
        "answer_options: pairs title and retrieval_text side by side without chopping Answer:",
        opts["ansrt001aaaa"]
        == f"Question it settled: 2026-12-08, chat: ya no hand tiner | Recorded answer: {' '.join(long_retrieval.split())}"
        and "ya no hand tiner bullshit" not in (opts["ansrt001aaaa"] or ""),
        repr(opts["ansrt001aaaa"]),
    )
    check(
        "answer_options: falls back to body when retrieval_text absent",
        opts["ansno002bbbb"] == "Question it settled: Which cache backend? | Recorded answer: Redis",
        repr(opts["ansno002bbbb"]),
    )
    check(
        "answer_options: falls back to body when retrieval_text whitespace-only",
        opts["ansbl003cccc"] == "Question it settled: Indent style? | Recorded answer: Tabs",
        repr(opts["ansbl003cccc"]),
    )

    repo = tmp_path / "repo"
    repo.mkdir()
    bm25_hit = durable_answer("bm25rt01aaaa", title="Raw bm25", body="raw") | {"retrieval_text": "Clean BM25 retrieval text."}
    dense_missing = {"id": "densrt02bbbb", "title": "Raw dense", "body": "garbled"}
    dense_ready = {"id": "densrt03cccc", "title": "Raw ready", "body": "garbled", "retrieval_text": "Already clean dense text."}
    hydrated_dense = dense_missing | {"retrieval_text": "Hydrated dense retrieval text."}

    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [dense_missing, dense_ready])
    evt = mock_tool_event(
        tool="SendMessage",
        tool_input={"to": "worker", "message": "hybrid retrieval"},
        cwd=str(repo),
        session_dir=tmp_path / "hydrate",
    )
    cli_calls: list[list[str]] = []

    def fake_cli(cmd, **_kwargs):
        cli_calls.append(list(cmd))
        if "match" in cmd:
            return json.dumps([bm25_hit])
        if "show" in cmd and "densrt02bbbb" in cmd:
            return json.dumps(hydrated_dense)
        return None

    monkeypatch.setattr(evt.ctx, "call_cli", fake_cli)
    pooled = common.match_answer_pool(evt, "hybrid retrieval", repo=str(repo), limit=10, timeout=2)
    check(
        "match_answer_pool: hydrates only dense-only entries missing retrieval_text",
        [a.get("retrieval_text") for a in pooled]
        == ["Clean BM25 retrieval text.", "Hydrated dense retrieval text.", "Already clean dense text."]
        and sum(1 for c in cli_calls if "show" in c) == 1,
        repr((pooled, cli_calls)),
    )


def test_prompt_rank_sends_jev_only_the_clipped_prompt_and_short_summaries(monkeypatch, tmp_path) -> None:
    summarized = [durable_answer(f"sum{i:03d}aaaa", title=f"Which rule {i}?", body="b" * 900) | {"retrieval_text": f"rule {i} " + "r" * 900} for i in range(PROMPT_PICK_POOL)]
    bare = durable_answer("bare000aaaa", title="Which bare rule?", body="the bare answer " + "z" * 900)
    answers = [*summarized, bare]
    prompt = "which rule applies? " + "p" * 3000
    asked: list[tuple[object, dict]] = []
    evt = prompt_event(monkeypatch, tmp_path, answers, prompt=prompt)
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    pick_prompt_answer(evt, prompt, answers)
    state, questions = asked[0]
    options = dict(questions["answer"].options)
    check("rank context: the state is the prompt clipped to RANK_QUERY_CAP", len(state) == RANK_QUERY_CAP and state.startswith("which rule applies?"), repr(state[:60]))
    check(
        "rank context: each option is the retrieval summary clipped to RANK_EXCERPT_CAP",
        all(options[a["id"]].startswith(a["retrieval_text"][:20]) and len(options[a["id"]]) == RANK_EXCERPT_CAP for a in summarized),
        repr({k: v[:30] for k, v in options.items()}),
    )
    check("rank context: an answer with no summary falls back to its body", options["bare000aaaa"].startswith("the bare answer") and len(options["bare000aaaa"]) == RANK_EXCERPT_CAP, repr(options["bare000aaaa"][:40]))


def test_pick_prompt_answer_trims_message_and_drops_full_bodies_and_duplicates(monkeypatch, tmp_path) -> None:
    bare = durable_answer("bare001aaaa", title="Which bare rule?", body="the bare answer " + "z" * 900)
    chat = {
        "id": "chat002bbbb",
        "title": "2026-12-08 21:55 PST, chat: if ite slower we still want it as an option",
        "body": "if ite slower we still want it as an option kist witj its cost\nTime: 2026-12-08 21:55 PST",
        "tags": ["from:owner", "scope:durable", "source:chat"],
    }
    prompt = '<system-reminder>hook context</system-reminder>\n<pasted_content id="p1">pasted thread</pasted_content>\nwhich rule applies? ' + "p" * 3000
    asked: list[tuple[object, dict]] = []
    evt = prompt_event(monkeypatch, tmp_path, [bare, chat], prompt=prompt)
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    pick_prompt_answer(evt, prompt, [bare, chat])
    state, questions = asked[0]
    options = dict(questions["answer"].options)
    check(
        "pick context: state strips system reminders, keeps the owner's paste, and clips to PICK_MESSAGE_CAP",
        len(state) == common.PICK_MESSAGE_CAP
        and state.startswith('<pasted_content id="p1">pasted thread</pasted_content> which rule applies?')
        and "hook context" not in state,
        repr(state[:80]),
    )
    check(
        "pick context: bare body fallback is clipped to ANSWER_EXCERPT_CAP",
        options["bare001aaaa"] == f"Question it settled: Which bare rule? | Recorded answer: {common.flat_clip(bare['body'], common.ANSWER_EXCERPT_CAP)}",
        repr(options["bare001aaaa"]),
    )
    check(
        "pick context: chat order without retrieval_text is not sent twice",
        options["chat002bbbb"] == "Recorded answer: if ite slower we still want it as an option kist witj its cost",
        repr(options["chat002bbbb"]),
    )

    reminder_only: list[tuple[object, dict]] = []
    evt_empty = prompt_event(monkeypatch, tmp_path / "empty", [bare], prompt="<system-reminder>hook context</system-reminder>")
    monkeypatch.setattr(evt_empty.ctx, "decide", stub_decide(PICK_NONE, reminder_only))
    check(
        "pick context: harness-only prompt skips decide",
        pick_prompt_answer(evt_empty, "<system-reminder>hook context</system-reminder>", [bare]) is None and not reminder_only,
        repr(reminder_only),
    )

    paste_only: list[tuple[object, dict]] = []
    pasted = '<pasted_content id="p2">the pasted thread</pasted_content>'
    evt_paste = prompt_event(monkeypatch, tmp_path / "paste", [bare], prompt=pasted)
    monkeypatch.setattr(evt_paste.ctx, "decide", stub_decide(PICK_NONE, paste_only))
    pick_prompt_answer(evt_paste, pasted, [bare])
    check("pick context: a paste-only prompt still reaches decide", [state for state, _ in paste_only] == [pasted], repr(paste_only))


def test_prompt_pick_sees_only_the_reranked_top(monkeypatch, tmp_path) -> None:
    answers = [durable_answer(f"rank{i:03d}aaaa", title=f"Which rule {i}?", body=f"rule body {i}") for i in range(PROMPT_PICK_POOL + 3)]
    ranked = [a["id"] for a in reversed(answers)]
    asked: list[dict] = []

    def _decide(state, questions, *, provider, timeout):
        asked.append(dict(questions))
        if NO_ANSWER in questions["answer"].options:
            return Decision({"answer": LabelAnswer(choice=ranked[1], probabilities={ranked[1]: 0.9}, confidence=0.9)}, "stub", 0, 0.0)
        probabilities = {aid: 1 - i / 100 for i, aid in enumerate(ranked)}
        return Decision({"answer": LabelAnswer(choice=ranked[0], probabilities=probabilities, confidence=0.9)}, "stub", 0, 0.0)

    evt = prompt_event(monkeypatch, tmp_path / "prompt", answers, prompt="which rule applies?")
    monkeypatch.setattr(evt.ctx, "decide", _decide)
    picked = pick_prompt_answer(evt, "which rule applies?", answers)
    check(
        "rerank: ranks every candidate, then offers only the top PROMPT_PICK_POOL to the pick",
        len(asked) == 2
        and asked[0]["answer"].instructions == RANK_ANSWER_INSTRUCTIONS
        and set(asked[0]["answer"].options) == {a["id"] for a in answers}
        and set(asked[1]["answer"].options) == set(ranked[:PROMPT_PICK_POOL]) | {NO_ANSWER},
        repr(asked),
    )
    check("rerank: the pick's choice is returned", picked is not None and picked["id"] == ranked[1], repr(picked))

    few = answers[:PROMPT_PICK_POOL]
    few_asked: list[tuple[object, dict]] = []
    few_evt = prompt_event(monkeypatch, tmp_path / "few", few, prompt="which rule applies?")
    monkeypatch.setattr(few_evt.ctx, "decide", stub_decide(PICK_NONE, few_asked))
    pick_prompt_answer(few_evt, "which rule applies?", few)
    check("rerank: a pool within PROMPT_PICK_POOL skips the rank call", len(few_asked) == 1, repr(few_asked))

    failed_asked: list[dict] = []

    def _rank_fails(state, questions, *, provider, timeout):
        failed_asked.append(dict(questions))
        if NO_ANSWER in questions["answer"].options:
            return Decision({"answer": LabelAnswer(choice=NO_ANSWER, probabilities={NO_ANSWER: 0.9}, confidence=0.9)}, "stub", 0, 0.0)
        raise TimeoutError("stubbed rank timeout")

    failed_evt = prompt_event(monkeypatch, tmp_path / "failed", answers, prompt="which rule applies?")
    monkeypatch.setattr(failed_evt.ctx, "decide", _rank_fails)
    pick_prompt_answer(failed_evt, "which rule applies?", answers)
    check(
        "rerank: a failed rank call offers the first PROMPT_PICK_POOL candidates",
        len(failed_asked) == 2 and set(failed_asked[1]["answer"].options) == {a["id"] for a in answers[:PROMPT_PICK_POOL]} | {NO_ANSWER},
        repr(failed_asked),
    )


def test_answer_pick_side_by_side_and_equal_none(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    answer = durable_answer(
        "side001aaaa",
        title="Which cache backend?",
        body="raw redis body",
    ) | {"retrieval_text": "Cache backend choice: use Redis."}
    want_option = "Question it settled: Which cache backend? | Recorded answer: Cache backend choice: use Redis."

    evt = prompt_event(monkeypatch, tmp_path / "prompt", [answer], prompt="what is the deploy status?")
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    picked = pick_prompt_answer(evt, "what is the deploy status?", [answer])
    check("side-by-side prompt: choosing none returns None", picked is None, repr(picked))
    check(
        "side-by-side prompt: offers equal none option with shared instructions",
        len(asked) == 1
        and asked[0][1]["answer"].instructions == PROMPT_ANSWER_INSTRUCTIONS
        and asked[0][1]["answer"].options[NO_ANSWER] == NO_ANSWER_OPTION
        and asked[0][1]["answer"].options["side001aaaa"] == want_option,
        repr(asked),
    )

    stage_evt = prompt_event(monkeypatch, tmp_path / "stage", [answer], prompt="what is the deploy status?")
    monkeypatch.setattr(stage_evt.ctx, "decide", stub_decide(PICK_NONE))
    stage_prompt_answers(stage_evt)
    check(
        "side-by-side prompt: choosing none stages nothing to float",
        float_prompt_answers(prompt_event(monkeypatch, tmp_path / "stage", [answer])) is None,
    )

    relay_evt = mock_tool_event(
        tool="SendMessage",
        tool_input={"to": "worker", "message": "what is the deploy status?"},
        cwd=str(tmp_path),
        session_dir=tmp_path / "relay",
    )
    relay_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(relay_evt.ctx, "call_cli", lambda *_a, **_kw: json.dumps([answer]))
    monkeypatch.setattr(relay_evt.ctx, "decide", stub_decide(PICK_NONE, relay_asked))
    with reqenv.use_request(reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="relay-none")):
        relay_res = surface_owner_rulings_before_relay(relay_evt)
    check("side-by-side relay: choosing none shows nothing", relay_res is None, repr(relay_res))
    check(
        "side-by-side relay: shares instructions, equal none option, and side-by-side option text",
        RELAY_PICK_QUESTION == PROMPT_ANSWER_INSTRUCTIONS
        and len(relay_asked) == 1
        and relay_asked[0][1]["answer"].instructions == PROMPT_ANSWER_INSTRUCTIONS
        and relay_asked[0][1]["answer"].options[NO_ANSWER] == NO_ANSWER_OPTION
        and relay_asked[0][1]["answer"].options["side001aaaa"] == want_option,
        repr(relay_asked),
    )


def test_relay_trims_message_and_drops_duplicate_chat_text(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    slower_id = json.loads(SLOWER_RULING)[0]["id"]
    brief = "<system-reminder>hook context</system-reminder>\nDrop the slower S3 Express path: " + "b" * 4000
    relay_evt = mock_tool_event(
        tool="SendMessage",
        tool_input={"to": "worker", "message": brief},
        cwd=str(tmp_path),
        session_dir=tmp_path / "relay-trim",
    )
    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(relay_evt.ctx, "call_cli", lambda *_a, **_kw: SLOWER_RULING)
    monkeypatch.setattr(relay_evt.ctx, "decide", stub_decide(PICK_NONE, asked))
    with reqenv.use_request(reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="relay-trim")):
        surface_owner_rulings_before_relay(relay_evt)
    state, questions = asked[0]
    prefix = "The message about to be sent:\n"
    check(
        "relay context: state strips harness blocks and clips to PICK_MESSAGE_CAP",
        state.startswith(f"{prefix}Drop the slower S3 Express path:")
        and len(state) == len(prefix) + common.PICK_MESSAGE_CAP
        and "hook context" not in state,
        repr(state[:80]),
    )
    check(
        "relay context: duplicate chat title is not sent twice",
        questions["answer"].options[slower_id] == "Recorded answer: if ite slower we still want it as an option kist witj its cost",
        repr(questions["answer"].options[slower_id]),
    )

    empty_evt = mock_tool_event(
        tool="SendMessage",
        tool_input={"to": "worker", "message": "<system-reminder>hook context</system-reminder>"},
        cwd=str(tmp_path),
        session_dir=tmp_path / "relay-empty",
    )
    empty_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(empty_evt.ctx, "call_cli", lambda *_a, **_kw: SLOWER_RULING)
    monkeypatch.setattr(empty_evt.ctx, "decide", stub_decide(PICK_NONE, empty_asked))
    with reqenv.use_request(reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="relay-empty")):
        res = surface_owner_rulings_before_relay(empty_evt)
    check("relay context: harness-only message skips decide", res is None and not empty_asked, repr((res, empty_asked)))


_TEST_SLACK_OWNER_DM = (
    '<channel source="plugin:cc-slack:channel" subject_id="00000000000000000000000000000001" type="slack.message">\n'
    '{"type":"slack.message","watch_id":12911,"kind":"dm","channel_id":"D0123456789","thread_ts":"1796770606.027019",'
    '"ts":"1796770634.977219","user":"U0123456789","user_name":"Owner","from_claude":false,'
    '"text":"move build jobs onto smaller linux runners ",'
    '"permalink":"https://example.slack.com/archives/D0123456789/p1796770634977219?thread_ts=1796770606.027019\\u0026cid=D0123456789",'
    '"thread_card":"gh-billing-1","operator":true}\n'
    "</channel>"
)
_TEST_SLACK_OTHER_THREAD = (
    '<channel source="plugin:cc-slack:channel" subject_id="00000000000000000000000000000001" type="slack.message">\n'
    '{"type":"slack.message","watch_id":12913,"kind":"thread","channel_id":"C0123456789","thread_ts":"1796749291.017919",'
    '"ts":"1796752464.167549","user":"U0987654321","user_name":"Sam","from_claude":false,'
    '"text":"\\u003c@U0123456789\\u003e did the index fix the query plan?",'
    '"permalink":"https://example.slack.com/archives/C0123456789/p1796752464167549?thread_ts=1796749291.017919\\u0026cid=C0123456789"}\n'
    "</channel>"
)
_TEST_SLACK_ACTION = (
    '<channel source="plugin:cc-slack:channel" subject_id="00000000000000000000000000000001" type="slack.action">\n'
    '{"type":"slack.action","id":"ccu-budget","label":"Raise to 7,050","operator":true}\n'
    "</channel>"
)
_TEST_SLACK_FROM_CLAUDE = (
    '<channel source="plugin:cc-slack:channel" subject_id="00000000000000000000000000000001" type="slack.message">\n'
    '{"type":"slack.message","watch_id":12852,"kind":"thread","channel_id":"C0123456789","thread_ts":"1796749291.017919",'
    '"ts":"1796752464.167549","user":"","user_name":"B0123456789","from_claude":true,'
    '"text":"The Mac app cut.","files":[{"id":"F01"}],'
    '"permalink":"https://example.slack.com/archives/C0123456789/p1796752464167549"}\n'
    "</channel>"
)
_TEST_SLACK_THREAD_OWNER_ACTIVE = (
    '<channel source="plugin:cc-slack:channel" subject_id="00000000000000000000000000000001" type="slack.message">\n'
    '{"type":"slack.message","watch_id":12911,"kind":"dm","channel_id":"D0123456789","thread_ts":"1796770606.027019",'
    '"ts":"1796770634.977219","user":"U0123456789","user_name":"Owner","from_claude":false,'
    '"text":"cancel the billing rollout","thread_card":"gh-billing-1","operator":true,'
    '"thread_owner":{"session":"other-session","card":"gh-billing-1","title":"GH billing"}}\n'
    "</channel>"
)
_TEST_SLACK_THREAD_OWNER_ENDED = (
    '<channel source="plugin:cc-slack:channel" subject_id="00000000000000000000000000000001" type="slack.message">\n'
    '{"type":"slack.message","watch_id":12911,"kind":"dm","channel_id":"D0123456789","thread_ts":"1796770606.027019",'
    '"ts":"1796770634.977219","user":"U0123456789","user_name":"Owner","from_claude":false,'
    '"text":"hold off until billing drops","thread_card":"gh-billing-1","operator":true,'
    '"thread_owner":{"session":"other-session","card":"gh-billing-1","title":"GH billing","ended":true}}\n'
    "</channel>"
)
_TEST_DELIVERY_NOTICE = "[Cross-session delivery notice] Your message to lane-1 was delivered."


def test_extract_owner_text_slack_and_delivery_notice() -> None:
    check(
        "slack owner dm: extracts stripped text",
        extract_owner_text(_TEST_SLACK_OWNER_DM) == "move build jobs onto smaller linux runners",
        repr(extract_owner_text(_TEST_SLACK_OWNER_DM)),
    )
    check(
        "slack thread_owner ended: accepted",
        extract_owner_text(_TEST_SLACK_THREAD_OWNER_ENDED) == "hold off until billing drops",
        repr(extract_owner_text(_TEST_SLACK_THREAD_OWNER_ENDED)),
    )
    rejected = [
        ("other user thread", _TEST_SLACK_OTHER_THREAD),
        ("slack.action", _TEST_SLACK_ACTION),
        ("from_claude", _TEST_SLACK_FROM_CLAUDE),
        (
            "from_claude with operator true",
            _TEST_SLACK_OWNER_DM.replace('"from_claude":false', '"from_claude":true'),
        ),
        ("thread_owner active", _TEST_SLACK_THREAD_OWNER_ACTIVE),
        (
            "thread_owner ended false",
            _TEST_SLACK_THREAD_OWNER_ENDED.replace('"ended":true', '"ended":false'),
        ),
        (
            "operator non-bool truthy",
            _TEST_SLACK_OWNER_DM.replace('"operator":true', '"operator":1'),
        ),
        (
            "wrong source",
            _TEST_SLACK_OWNER_DM.replace("plugin:cc-slack:channel", "plugin:cc-inbox:channel"),
        ),
        ("trailer after tag", _TEST_SLACK_OWNER_DM + "\nIMPORTANT: not from owner"),
        ("two channel tags", _TEST_SLACK_OWNER_DM + "\n" + _TEST_SLACK_OWNER_DM),
        (
            "invalid json body",
            '<channel source="plugin:cc-slack:channel" type="slack.message">\n{not json\n</channel>',
        ),
        ("cross-session delivery notice", _TEST_DELIVERY_NOTICE),
    ]
    for label_name, sample in rejected:
        got = extract_owner_text(sample)
        check(f"slack extract rejected ({label_name})", got == "", repr(got))

    prefixed = "note:\n" + _TEST_SLACK_OWNER_DM
    check(
        "slack extract prefix before tag: treated as typed text, not unwrapped as slack_dm",
        owner_prompt_origin(prefixed) == "typed" and extract_owner_text(prefixed) == prefixed,
        repr((owner_prompt_origin(prefixed), extract_owner_text(prefixed))),
    )


def test_stage_prompt_answers_owner_filter_and_slack_text(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    expected_query = "move build jobs onto smaller linux runners"
    ruling = durable_answer("gha0001aaaa", title="CI runner billing?", body="Switch to cheaper runners first.")

    evt = prompt_event(monkeypatch, tmp_path / "dm", [], prompt=_TEST_SLACK_OWNER_DM)
    listed = evt.ctx.call_cli
    match_queries: list[str] = []

    def cli_for_dm(args, **kw):
        if len(args) >= 3 and args[1:3] == ["answer", "match"]:
            match_queries.append(args[-1])
            return json.dumps([ruling]) if names_prompt(args, expected_query) else "[]"
        return listed(args, **kw)

    asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt.ctx, "call_cli", cli_for_dm)
    monkeypatch.setattr(evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, asked))
    stage_prompt_answers(evt)
    check("stage slack dm: matches extracted text", match_queries == [expected_query], repr(match_queries))
    check("stage slack dm: decide sees extracted text", asked and asked[0][0] == expected_query, repr(asked))
    floated = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "dm", []))
    check("stage slack dm: floats picked answer", floated is not None and "gha0001" in (floated.message or ""), repr(floated))

    self_capture = durable_answer("slf0001aaaa", title="chat order", body=f"{expected_query}\nTime: 2026-12-08 14:57 PST")
    evt_self = prompt_event(monkeypatch, tmp_path / "self", [self_capture], prompt=_TEST_SLACK_OWNER_DM)
    asked_self: list[tuple[object, dict]] = []
    monkeypatch.setattr(evt_self.ctx, "decide", stub_decide(PICK_NONE, asked_self))
    stage_prompt_answers(evt_self)
    check("stage slack dm: drops self-captured answer", asked_self == [], repr(asked_self))

    ended_evt = prompt_event(monkeypatch, tmp_path / "ended", [ruling], prompt=_TEST_SLACK_THREAD_OWNER_ENDED)
    ended_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(ended_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, ended_asked))
    stage_prompt_answers(ended_evt)
    check(
        "stage slack ended thread_owner: matches and picks extracted text",
        ended_asked and ended_asked[0][0] == "hold off until billing drops",
        repr(ended_asked),
    )

    typed_with_paste = 'fix auth <pasted_content id="p1">trace line</pasted_content id="p1">'
    typed_evt = prompt_event(monkeypatch, tmp_path / "typed", [ruling], prompt=typed_with_paste)
    typed_queries: list[str] = []
    typed_listed = typed_evt.ctx.call_cli

    def cli_for_typed(args, **kw):
        if len(args) >= 3 and args[1:3] == ["answer", "match"]:
            typed_queries.append(args[-1])
            return "[]"
        return typed_listed(args, **kw)

    typed_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(typed_evt.ctx, "call_cli", cli_for_typed)
    monkeypatch.setattr(typed_evt.ctx, "decide", stub_decide(PICK_NONE, typed_asked))
    stage_prompt_answers(typed_evt)
    check("stage typed prompt: keeps raw prompt for match", typed_queries == [typed_with_paste], repr(typed_queries))
    check("stage typed prompt: keeps raw prompt for decide", typed_asked and typed_asked[0][0] == typed_with_paste, repr(typed_asked))

    skipped = [
        ("other user thread", _TEST_SLACK_OTHER_THREAD),
        ("slack.action", _TEST_SLACK_ACTION),
        ("from_claude", _TEST_SLACK_FROM_CLAUDE),
        ("thread_owner active", _TEST_SLACK_THREAD_OWNER_ACTIVE),
        (
            "task-notification",
            "<task-notification>\n<task-id>task-0001</task-id>\n<status>completed</status>\n<summary>Background command finished</summary>\n</task-notification>",
        ),
        ("cross-session delivery notice", _TEST_DELIVERY_NOTICE),
    ]
    for name, bad_prompt in skipped:
        sub = tmp_path / name.replace(" ", "-")
        bad_evt = prompt_event(monkeypatch, sub, [ruling], prompt=bad_prompt)
        cli_calls: list[list[str]] = []
        ccx_calls: list[str] = []
        monkeypatch.setattr(common, "ccx_match_answers", lambda query, *_a, **_kw: ccx_calls.append(query) or [])
        monkeypatch.setattr(bad_evt.ctx, "call_cli", lambda args, **_kw: cli_calls.append(list(args)) or "[]")
        monkeypatch.setattr(bad_evt.ctx, "decide", _llm_boom)
        stage_prompt_answers(bad_evt)
        check(
            f"stage skipped ({name}): no cli, ccx, or decide call",
            not cli_calls and not ccx_calls,
            repr((cli_calls, ccx_calls)),
        )


def test_chat_orders_slack_live_is_meta_and_queued(monkeypatch, tmp_path) -> None:
    expected_text = "move build jobs onto smaller linux runners"
    live_transcript = fixture_session(
        [
            {
                "type": "assistant",
                "uuid": "a1",
                "timestamp": "2026-12-08T22:57:00Z",
                "message": {"role": "assistant", "content": [{"type": "text", "text": "CI queue is backed up, ok to keep current runners?"}]},
            },
            {
                "type": "user",
                "uuid": "u_meta_plain",
                "isMeta": True,
                "timestamp": "2026-12-08T22:57:05Z",
                "message": {"role": "user", "content": "plain meta text must stay ignored"},
            },
            {
                "type": "user",
                "uuid": "u_slack_dm",
                "isMeta": True,
                "promptSource": "system",
                "promptId": _prompt_id(_TEST_SLACK_OWNER_DM),
                "timestamp": "2026-12-08T22:57:14Z",
                "message": {"role": "user", "content": _TEST_SLACK_OWNER_DM},
            },
            {
                "type": "assistant",
                "uuid": "a2",
                "timestamp": "2026-12-08T22:57:20Z",
                "message": {"role": "assistant", "content": [{"type": "text", "text": "Later unrelated assistant turn."}]},
            },
        ]
    )
    check(
        "assistant_before_owner_message: matches is_meta owner Slack DM",
        assistant_before_owner_message(live_transcript.events, expected_text) == "CI queue is backed up, ok to keep current runners?",
        repr(assistant_before_owner_message(live_transcript.events, expected_text)),
    )
    check(
        "assistant_before_owner_message: ignores plain is_meta text",
        assistant_before_owner_message(live_transcript.events, "plain meta text must stay ignored") == "",
        repr(assistant_before_owner_message(live_transcript.events, "plain meta text must stay ignored")),
    )

    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="chat-slack")
    with reqenv.use_request(overrides):
        seen_llm: list[str] = []

        def capture_llm(template, *args, response_model=None, **kwargs):
            seen_llm.append(str(template))
            return RetrievalText(retrieval_text="CI runners: move build jobs onto smaller linux runners.")

        live_evt, live_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "live",
            _TEST_SLACK_OWNER_DM,
            transcript=live_transcript,
            llm_fn=capture_llm,
            added_ids=("slk0001aaaa",),
        )
        notice = _run_chat_order_passes(live_evt)
        add_calls = [c for c in live_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check("chat slack live: records one answer", len(add_calls) == 1, repr(add_calls))
        body_arg = next((a for a in add_calls[0] if a.startswith("--body=")), "")
        check("chat slack live: body stores stripped Slack text", body_arg.startswith(f"--body={expected_text}\nTime: "), repr(body_arg))
        check(
            "chat slack live: retrieval prompt carries assistant turn before is_meta DM",
            seen_llm and "CI queue is backed up" in seen_llm[0] and "Later unrelated assistant turn." not in seen_llm[0],
            repr(seen_llm),
        )
        check("chat slack live: deferred notice floats", notice is not None and "`slk0001`" in notice.message, repr(notice))

        queued_transcript = fixture_session(
            [
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "channel"},
                        "prompt": _TEST_SLACK_OWNER_DM,
                    },
                },
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "channel"},
                        "prompt": _TEST_SLACK_THREAD_OWNER_ENDED,
                    },
                },
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "channel"},
                        "prompt": _TEST_SLACK_OTHER_THREAD,
                    },
                },
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "channel"},
                        "prompt": _TEST_SLACK_FROM_CLAUDE,
                    },
                },
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "channel"},
                        "prompt": _TEST_SLACK_THREAD_OWNER_ACTIVE,
                    },
                },
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "channel"},
                        "prompt": "channel message to ignore",
                    },
                },
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "queued",
                    "message": {"role": "user", "content": "queued meta plain text to ignore"},
                },
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "human"},
                        "prompt": _TEST_DELIVERY_NOTICE,
                    },
                },
            ]
        )
        q_evt, q_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "queued",
            "",
            transcript=queued_transcript,
            added_ids=("qsl0001aaaa", "qsl0002bbbb"),
        )
        q_notice = _run_chat_order_passes(q_evt)
        q_adds = [c for c in q_calls if c[:3] == ["cc-notes", "answer", "add"]]
        q_bodies = [next((a for a in c if a.startswith("--body=")), "") for c in q_adds]
        check(
            "chat slack queued: records only owner DM and ended thread_owner",
            len(q_adds) == 2
            and any(b.startswith(f"--body={expected_text}\n") for b in q_bodies)
            and any(b.startswith("--body=hold off until billing drops\n") for b in q_bodies),
            repr(q_bodies),
        )
        check(
            "chat slack queued: floats notice for both",
            q_notice is not None and "`qsl0001`" in q_notice.message and "`qsl0002`" in q_notice.message,
            repr(q_notice),
        )

        for label_name, bad_prompt in (
            ("other thread", _TEST_SLACK_OTHER_THREAD),
            ("from_claude", _TEST_SLACK_FROM_CLAUDE),
            ("thread_owner active", _TEST_SLACK_THREAD_OWNER_ACTIVE),
            ("delivery notice", _TEST_DELIVERY_NOTICE),
        ):
            rej_evt, rej_calls = _chat_order_event(
                monkeypatch,
                tmp_path / f"rej-{label_name.replace(' ', '-')}",
                bad_prompt,
                decide_fn=_llm_boom,
            )
            rej_res = _run_chat_order_passes(rej_evt)
            check(f"chat slack rejected ({label_name})", rej_res is None and not rej_calls, repr((rej_res, rej_calls)))


def test_compact_owner_orders_slack_and_delivery_notice(monkeypatch, tmp_path) -> None:
    t_dm = "2026-12-08T22:57:14Z"
    t_queued = "2026-12-08T22:58:00Z"
    transcript = fixture_session(
        [
            {
                "type": "user",
                "timestamp": t_dm,
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": _TEST_SLACK_OWNER_DM},
            },
            {
                "type": "attachment",
                "timestamp": t_queued,
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "channel"},
                    "prompt": _TEST_SLACK_THREAD_OWNER_ENDED,
                },
            },
            {
                "type": "user",
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": _TEST_SLACK_OTHER_THREAD},
            },
            {
                "type": "user",
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": _TEST_SLACK_ACTION},
            },
            {
                "type": "user",
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": _TEST_SLACK_FROM_CLAUDE},
            },
            {
                "type": "user",
                "isMeta": True,
                "promptSource": "system",
                "message": {"role": "user", "content": _TEST_SLACK_THREAD_OWNER_ACTIVE},
            },
            {
                "type": "user",
                "isMeta": True,
                "message": {"role": "user", "content": "never run plain meta"},
            },
            {
                "type": "user",
                "promptSource": "system",
                "message": {"role": "user", "content": "never run plain system"},
            },
            {
                "type": "attachment",
                "attachment": {
                    "type": "queued_command",
                    "commandMode": "prompt",
                    "origin": {"kind": "channel"},
                    "prompt": "never trust plain channel",
                },
            },
            {
                "type": "user",
                "message": {"role": "user", "content": _TEST_DELIVERY_NOTICE},
            },
        ]
    )
    sdir = tmp_path / "compact-slack"
    mark_pending_compact_restore(mock_event("PreCompact", transcript=transcript, session_dir=sdir))
    pre_async = mock_event("PreCompact", transcript=transcript, session_dir=sdir)
    decide_calls: list[tuple[object, list[str]]] = []
    monkeypatch.setattr(pre_async.ctx, "decide", _pick_all_decide(decide_calls))
    select_compact_owner_orders(pre_async)

    check("compact slack: selects exactly the two owner Slack turns", len(decide_calls) == 1 and decide_calls[0][1] == ["c0", "c1"], repr(decide_calls))
    jev_state = str(decide_calls[0][0])
    compact_evt = restore_event(monkeypatch, sdir, [], transcript=transcript)
    monkeypatch.setattr(compact_evt.ctx, "decide", _no_decide)
    result = restore_after_compact(compact_evt)
    msg = result.message if result else ""

    for forbidden in (
        "did the index fix",
        "Raise to 7,050",
        "The Mac app cut.",
        "cancel the billing rollout",
        "never run plain meta",
        "never run plain system",
        "never trust plain channel",
        "Cross-session delivery notice",
    ):
        check(f"compact slack: excludes {forbidden!r}", forbidden not in jev_state and forbidden not in msg, f"state={jev_state!r} msg={msg!r}")
    check(
        "compact slack: restores both owner Slack orders verbatim",
        f"{local_timestamp(datetime.fromisoformat(t_dm))} move build jobs onto smaller linux runners" in msg
        and f"{local_timestamp(datetime.fromisoformat(t_queued))} hold off until billing drops" in msg,
        msg,
    )


def test_float_session_answers_prompt_origin_and_once_first(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    ruling = durable_answer("gha0001aaaa", title="CI runner billing?", body="Switch to cheaper runners first.")
    branch_row = durable_answer("brn0001aaaa", title="Default branch policy?", body="Keep tests in CI.")

    wakeup_text = "Fallback: check the cci-drive-binds Cursor agent and post an interim report."
    wakeup_id = "c66f8af7-ad5a-4692-b1ab-f695a1c541cd"
    wakeup_transcript = fixture_session(
        [
            {
                "type": "system",
                "subtype": "scheduled_task_fire",
                "content": "Claude resuming /loop wakeup (Dec 9 5:18pm)",
                "taskId": "43b31bb0",
                "cron": "18 17 * * *",
                "taskKind": "loop",
                "cronKind": "loop",
                "sessionKind": "bg",
                "isMeta": False,
                "timestamp": "2026-12-10T01:18:00.777Z",
            },
            {
                "type": "user",
                "uuid": "u-wakeup-1960",
                "isMeta": True,
                "isSidechain": False,
                "isCompactSummary": False,
                "promptSource": "system",
                "queuePriority": "later",
                "isAgentInjected": False,
                "entrypoint": "cli",
                "promptId": wakeup_id,
                "timestamp": "2026-12-10T01:18:00.783Z",
                "message": {"role": "user", "content": wakeup_text},
            },
        ]
    )
    cron_text = "Wake chat-open-fix (SendMessage) and check staging status."
    cron_id = "66af7475-80a5-4344-977f-ab9d9f2e55d6"
    cron_transcript = fixture_session(
        [
            {
                "type": "system",
                "subtype": "scheduled_task_fire",
                "content": "Running scheduled task (Dec 8 12:47pm)",
                "taskId": "c6680ac6",
                "cron": "47 12 8 12 *",
                "sessionKind": "bg",
                "isMeta": False,
                "timestamp": "2026-12-08T20:47:00.815Z",
            },
            {
                "type": "user",
                "uuid": "u-cron-225532",
                "isMeta": True,
                "isSidechain": False,
                "isCompactSummary": False,
                "promptSource": "system",
                "queuePriority": "later",
                "isAgentInjected": False,
                "entrypoint": "cli",
                "promptId": cron_id,
                "timestamp": "2026-12-08T20:47:00.911Z",
                "message": {"role": "user", "content": cron_text},
            },
        ]
    )
    wrapped_task_text = (
        "Background task finished:\n"
        "<task-notification><status>completed</status><result>CI green</result></task-notification>\n"
        "Respond to the user."
    )
    wrapped_task_id = "task-wrap-0001"
    wrapped_task_transcript = fixture_session(
        [
            {
                "type": "user",
                "uuid": "u-task-wrap",
                "isMeta": False,
                "promptSource": "system",
                "promptId": wrapped_task_id,
                "message": {"role": "user", "content": wrapped_task_text},
            }
        ]
    )
    bot_operator_post = _TEST_SLACK_OWNER_DM.replace('"from_claude":false', '"from_claude":true')
    live_owner_ended_false = _TEST_SLACK_THREAD_OWNER_ENDED.replace('"ended":true', '"ended":false')

    rejected_cases: list[tuple[str, str, object | None, str | None]] = [
        ("ScheduleWakeup", wakeup_text, wakeup_transcript, wakeup_id),
        ("CronCreate", cron_text, cron_transcript, cron_id),
        (
            "task-notification-raw",
            "<task-notification>\n<task-id>task-0001</task-id>\n<status>completed</status>\n<summary>Background command finished</summary>\n</task-notification>",
            None,
            None,
        ),
        ("task-notification-system-row", wrapped_task_text, wrapped_task_transcript, wrapped_task_id),
        (
            "channel-inbox",
            '<channel source="plugin:cc-inbox:channel" kind="note" lane="worker-a" seq="1001">\n@12:00 PM\n1001 note worker-a>peer:00000001 Placeholder status note.\n</channel>',
            None,
            None,
        ),
        (
            "peer-teammate",
            'Another Claude session sent a message:\n<teammate-message teammate_id="worker-2" color="green">\n{"type":"idle_notification","from":"worker-2"}\n</teammate-message>',
            None,
            None,
        ),
        (
            "peer-agent",
            '<agent-message from="worker-1">\nPlaceholder update from subagent.\n</agent-message>',
            None,
            None,
        ),
        (
            "peer-cross-session",
            '<cross-session-message from="uds:/tmp/example/peer.sock" from-name="worker-b" from-mode="bypass">\nPlaceholder cross-session ping.\n</cross-session-message>',
            None,
            None,
        ),
        ("cross-session-delivery-notice", _TEST_DELIVERY_NOTICE, None, None),
        ("stop-hook-feedback", "Stop hook feedback:\nFinish the remaining check before stopping.", None, None),
        ("slack-from-claude", _TEST_SLACK_FROM_CLAUDE, None, None),
        ("slack-from-claude-operator", bot_operator_post, None, None),
        ("slack-thread-owner-active", _TEST_SLACK_THREAD_OWNER_ACTIVE, None, None),
        ("slack-thread-owner-ended-false", live_owner_ended_false, None, None),
    ]
    for name, bad_prompt, transcript, pid in rejected_cases:
        sdir = tmp_path / f"float-{name}"
        bad_evt = prompt_event(
            monkeypatch,
            sdir,
            [branch_row],
            prompt=bad_prompt,
            transcript=transcript,
            prompt_id=pid,
        )
        cli_calls: list[list[str]] = []
        ccx_calls: list[str] = []
        monkeypatch.setattr(common, "ccx_match_answers", lambda query, *_a, **_kw: ccx_calls.append(query) or [])
        monkeypatch.setattr(bad_evt.ctx, "call_cli", lambda args, **_kw: cli_calls.append(list(args)) or "[]")
        monkeypatch.setattr(bad_evt.ctx, "decide", _llm_boom)
        res = float_session_answers(bad_evt)
        check(
            f"float_session_answers rejected ({name}): silent with no CLI, ccx, or decide call",
            res is None and not cli_calls and not ccx_calls,
            repr((res, cli_calls, ccx_calls)),
        )
        real_evt = named_prompt_event(monkeypatch, sdir, "switch ci runners to cheaper hosts", [ruling])
        monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
        real_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(real_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, real_asked))
        real_res = float_session_answers(real_evt)
        check(
            f"float_session_answers after {name}: once('first') unspent so real prompt still floats",
            real_res is not None
            and real_res.action is Action.warn
            and "gha0001" in (real_res.message or "")
            and real_asked
            and real_asked[0][0] == "switch ci runners to cheaper hosts",
            repr((real_res, real_asked)),
        )

    bg_dir = tmp_path / "float-bg-lane"
    lane_brief = "Read the brief file and implement the change."
    bg_env = reqenv.RequestOverrides(env={"CLAUDE_CODE_CHILD_SESSION": "1"}, cwd=str(tmp_path), client_ppid=0, session_id="float-bg")
    with reqenv.use_request(bg_env):
        brief_evt = prompt_event(monkeypatch, bg_dir, [branch_row], prompt=lane_brief)
        brief_cli: list[list[str]] = []
        monkeypatch.setattr(brief_evt.ctx, "call_cli", lambda args, **_kw: brief_cli.append(list(args)) or "[]")
        monkeypatch.setattr(brief_evt.ctx, "decide", _llm_boom)
        check(
            "float_session_answers bg opening brief: skipped without CLI or decide",
            float_session_answers(brief_evt) is None and not brief_cli,
            repr(brief_cli),
        )
        later_transcript = fixture_session(
            [
                {"type": "user", "uuid": "u-brief-0", "isMeta": False, "promptSource": "typed", "message": {"role": "user", "content": lane_brief}},
                {"type": "assistant", "uuid": "a-brief-0", "message": {"role": "assistant", "content": [{"type": "text", "text": "Working on it."}]}},
            ]
        )
        later_evt = named_prompt_event(monkeypatch, bg_dir, "switch ci runners to cheaper hosts", [ruling], transcript=later_transcript)
        later_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(later_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, later_asked))
        later_res = float_session_answers(later_evt)
        check(
            "float_session_answers bg later typed prompt: floats after skipped opening brief",
            later_res is not None and "gha0001" in (later_res.message or "") and len(later_asked) == 1,
            repr((later_res, later_asked)),
        )

    root_dir = tmp_path / "float-has-root"
    root_evt = prompt_event(
        monkeypatch,
        root_dir,
        [branch_row],
        prompt=lane_brief,
        root_transcript=fixture_session([{"type": "user", "message": {"role": "user", "content": "spawn worker"}}]),
    )
    monkeypatch.setattr(root_evt.ctx, "decide", _llm_boom)
    check(
        "float_session_answers has_root opening brief: skipped without decide",
        float_session_answers(root_evt) is None,
    )

    dm_text = "move build jobs onto smaller linux runners"
    dm_id = "17b957bc-f27f-445c-b635-e396044067f2"
    dm_transcript = fixture_session(
        [
            {
                "type": "user",
                "uuid": "910652c5-3da1-4cd3-b38b-797dc57a74b1",
                "isMeta": True,
                "promptSource": "system",
                "promptId": dm_id,
                "timestamp": "2026-12-08T22:57:14Z",
                "message": {"role": "user", "content": _TEST_SLACK_OWNER_DM},
            }
        ]
    )
    dm_evt = prompt_event(
        monkeypatch,
        tmp_path / "float-slack-dm",
        [],
        prompt=_TEST_SLACK_OWNER_DM,
        transcript=dm_transcript,
        prompt_id=dm_id,
    )
    dm_listed = dm_evt.ctx.call_cli
    dm_queries: list[str] = []

    def cli_for_float_dm(args, **kw):
        if len(args) >= 3 and args[1:3] == ["answer", "match"]:
            dm_queries.append(args[-1])
            return json.dumps([ruling]) if names_prompt(args, dm_text) else "[]"
        return dm_listed(args, **kw)

    dm_asked: list[tuple[object, dict]] = []
    monkeypatch.setattr(dm_evt.ctx, "call_cli", cli_for_float_dm)
    monkeypatch.setattr(dm_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, dm_asked))
    dm_res = float_session_answers(dm_evt)
    check(
        "float_session_answers owner Slack DM on system/isMeta row: floats with DM text",
        dm_queries == [dm_text]
        and dm_asked
        and dm_asked[0][0] == dm_text
        and dm_res is not None
        and "gha0001" in (dm_res.message or ""),
        repr((dm_queries, dm_asked, dm_res)),
    )


def test_prompt_origin_fix_regression_across_hooks(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    ruling = durable_answer("gha0001aaaa", title="CI runner billing?", body="Switch to cheaper runners first.")

    wakeup_text = "Fallback: check the cci-drive-binds Cursor agent and post an interim report."
    wakeup_id = "c66f8af7-ad5a-4692-b1ab-f695a1c541cd"
    wakeup_fire = {
        "type": "system",
        "subtype": "scheduled_task_fire",
        "content": "Claude resuming /loop wakeup (Dec 9 5:18pm)",
        "taskId": "43b31bb0",
        "cron": "18 17 * * *",
        "taskKind": "loop",
        "cronKind": "loop",
        "sessionKind": "bg",
        "isMeta": False,
        "timestamp": "2026-12-10T01:18:00.777Z",
    }
    wakeup_row = {
        "type": "user",
        "uuid": "u-wakeup-1960",
        "isMeta": True,
        "isSidechain": False,
        "isCompactSummary": False,
        "promptSource": "system",
        "queuePriority": "later",
        "isAgentInjected": False,
        "entrypoint": "cli",
        "promptId": wakeup_id,
        "timestamp": "2026-12-10T01:18:00.783Z",
        "message": {"role": "user", "content": wakeup_text},
    }
    cron_text = "Wake chat-open-fix (SendMessage) and check staging status."
    cron_id = "66af7475-80a5-4344-977f-ab9d9f2e55d6"
    cron_fire = {
        "type": "system",
        "subtype": "scheduled_task_fire",
        "content": "Running scheduled task (Dec 8 12:47pm)",
        "taskId": "c6680ac6",
        "cron": "47 12 8 12 *",
        "sessionKind": "bg",
        "isMeta": False,
        "timestamp": "2026-12-08T20:47:00.815Z",
    }
    cron_row = {
        "type": "user",
        "uuid": "u-cron-225532",
        "isMeta": True,
        "isSidechain": False,
        "isCompactSummary": False,
        "promptSource": "system",
        "queuePriority": "later",
        "isAgentInjected": False,
        "entrypoint": "cli",
        "promptId": cron_id,
        "timestamp": "2026-12-08T20:47:00.911Z",
        "message": {"role": "user", "content": cron_text},
    }
    bot_operator_post = _TEST_SLACK_OWNER_DM.replace('"from_claude":false', '"from_claude":true')
    live_owner_ended_false = _TEST_SLACK_THREAD_OWNER_ENDED.replace('"ended":true', '"ended":false')
    channel_inbox = (
        '<channel source="plugin:cc-inbox:channel" kind="note" lane="worker-a" seq="1001">\n'
        "@12:00 PM\n"
        "1001 note worker-a>peer:00000001 Placeholder status note.\n"
        "</channel>"
    )
    peer_teammate = (
        "Another Claude session sent a message:\n"
        '<teammate-message teammate_id="worker-2" color="green">\n'
        '{"type":"idle_notification","from":"worker-2"}\n'
        "</teammate-message>"
    )
    task_notif = (
        "<task-notification>\n"
        "<task-id>task-0001</task-id>\n"
        "<status>completed</status>\n"
        "<summary>Background command finished</summary>\n"
        "</task-notification>"
    )
    dm_text = "move build jobs onto smaller linux runners"
    dm_id = "17b957bc-f27f-445c-b635-e396044067f2"
    dm_row = {
        "type": "user",
        "uuid": "910652c5-3da1-4cd3-b38b-797dc57a74b1",
        "isMeta": True,
        "promptSource": "system",
        "promptId": dm_id,
        "timestamp": "2026-12-08T22:57:14Z",
        "message": {"role": "user", "content": _TEST_SLACK_OWNER_DM},
    }

    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="fix-reg")
    with reqenv.use_request(overrides):
        for label_name, fire_row, user_row, text, pid in (
            ("ScheduleWakeup", wakeup_fire, wakeup_row, wakeup_text, wakeup_id),
            ("CronCreate", cron_fire, cron_row, cron_text, cron_id),
        ):
            sdir = tmp_path / f"sched-{label_name}"
            stage_evt = prompt_event(
                monkeypatch,
                sdir / "stage",
                [ruling],
                prompt=text,
                transcript=fixture_session([fire_row, user_row]),
                prompt_id=pid,
            )
            monkeypatch.setattr(stage_evt.ctx, "decide", _llm_boom)
            stage_prompt_answers(stage_evt)
            check(
                f"fix regression {label_name}: stage_prompt_answers makes no Jev call",
                float_prompt_answers(prompt_event(monkeypatch, sdir / "stage", [])) is None,
            )

            chat_evt, chat_calls = _chat_order_event(
                monkeypatch,
                sdir / "chat",
                text,
                transcript=fixture_session([fire_row]),
                prompt_id=pid,
                decide_fn=_llm_boom,
            )
            stage_chat_orders(chat_evt)
            tool_evt, tool_calls = _chat_order_event(
                monkeypatch,
                sdir / "chat",
                "",
                event="PostToolUse",
                transcript=fixture_session([fire_row, user_row]),
                decide_fn=_llm_boom,
            )
            record_chat_orders(tool_evt)
            check(
                f"fix regression {label_name}: record_chat_orders drops system/later row without Jev or answer",
                tool_evt.ctx.s.load(ChatOrderState).pending == []
                and not chat_calls
                and not tool_calls
                and float_deferred_notices(tool_evt) is None,
                repr((chat_calls, tool_calls)),
            )

            pre_evt = mock_event("PreCompact", transcript=fixture_session([fire_row, user_row]), session_dir=sdir / "compact")
            monkeypatch.setattr(pre_evt.ctx, "decide", _llm_boom)
            select_compact_owner_orders(pre_evt)
            check(
                f"fix regression {label_name}: select_compact_owner_orders makes no Jev call",
                pre_evt.ctx.s.load(PendingCompactRestore).owner_orders["main"].picks == [],
            )

        for label_name, payload in (
            ("task-notification", task_notif),
            ("channel-inbox", channel_inbox),
            ("peer-teammate", peer_teammate),
            ("delivery-notice", _TEST_DELIVERY_NOTICE),
            ("bot-from-claude-operator", bot_operator_post),
            ("live-thread-owner", _TEST_SLACK_THREAD_OWNER_ACTIVE),
            ("live-thread-owner-ended-false", live_owner_ended_false),
        ):
            sdir = tmp_path / f"rej-{label_name}"
            pid = _prompt_id(payload)
            meta_row = {
                "type": "user",
                "uuid": f"u-{label_name}",
                "isMeta": True,
                "promptSource": "system",
                "promptId": pid,
                "message": {"role": "user", "content": payload},
            }
            st_evt = prompt_event(
                monkeypatch, sdir / "stage", [ruling], prompt=payload, transcript=fixture_session([meta_row]), prompt_id=pid
            )
            monkeypatch.setattr(st_evt.ctx, "decide", _llm_boom)
            stage_prompt_answers(st_evt)
            check(
                f"fix regression {label_name}: stage_prompt_answers skips without Jev",
                float_prompt_answers(prompt_event(monkeypatch, sdir / "stage", [])) is None,
            )

            c_evt, c_calls = _chat_order_event(
                monkeypatch, sdir / "chat", payload, transcript=fixture_session([meta_row]), prompt_id=pid, decide_fn=_llm_boom
            )
            check(
                f"fix regression {label_name}: chat pipeline skips without Jev or answer",
                _run_chat_order_passes(c_evt) is None and not c_calls,
                repr(c_calls),
            )

        dm_stage_evt = prompt_event(
            monkeypatch,
            tmp_path / "dm-stage",
            [],
            prompt=_TEST_SLACK_OWNER_DM,
            transcript=fixture_session([dm_row]),
            prompt_id=dm_id,
        )
        dm_listed = dm_stage_evt.ctx.call_cli
        dm_queries: list[str] = []

        def cli_for_dm_stage(args, **kw):
            if len(args) >= 3 and args[1:3] == ["answer", "match"]:
                dm_queries.append(args[-1])
                return json.dumps([ruling]) if names_prompt(args, dm_text) else "[]"
            return dm_listed(args, **kw)

        dm_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(dm_stage_evt.ctx, "call_cli", cli_for_dm_stage)
        monkeypatch.setattr(dm_stage_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, dm_asked))
        stage_prompt_answers(dm_stage_evt)
        dm_floated = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "dm-stage", []))
        check(
            "fix regression owner Slack DM on system/isMeta row: stage_prompt_answers floats with DM text",
            dm_queries == [dm_text]
            and dm_asked
            and dm_asked[0][0] == dm_text
            and dm_floated is not None
            and "gha0001" in (dm_floated.message or ""),
            repr((dm_queries, dm_asked, dm_floated)),
        )

        dm_chat_evt, dm_chat_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "dm-chat",
            _TEST_SLACK_OWNER_DM,
            transcript=fixture_session([dm_row]),
            prompt_id=dm_id,
            added_ids=("dmr0001aaaa",),
        )
        dm_notice = _run_chat_order_passes(dm_chat_evt)
        dm_adds = [c for c in dm_chat_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "fix regression owner Slack DM on system/isMeta row: recorded with DM text",
            len(dm_adds) == 1
            and any(a.startswith(f"--body={dm_text}\nTime: ") for a in dm_adds[0])
            and dm_notice is not None
            and "`dmr0001`" in dm_notice.message,
            repr((dm_adds, dm_notice)),
        )

        typed_text = "always run migrations on staging before production"
        typed_id = "f1ab6bbf-68ac-47b6-a4ba-1e48709f74df"
        typed_row = {
            "type": "user",
            "uuid": "u-typed-55052",
            "isMeta": False,
            "promptSource": "typed",
            "promptId": typed_id,
            "timestamp": "2026-12-10T01:36:38.496Z",
            "message": {"role": "user", "content": typed_text},
        }
        typed_chat_evt, typed_chat_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "typed-chat",
            typed_text,
            transcript=fixture_session([typed_row]),
            prompt_id=typed_id,
            added_ids=("typ0001aaaa",),
        )
        typed_notice = _run_chat_order_passes(typed_chat_evt)
        typed_adds = [c for c in typed_chat_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "fix regression typed owner prompt: recorded unchanged",
            len(typed_adds) == 1
            and any(a.startswith(f"--body={typed_text}\nTime: ") for a in typed_adds[0])
            and typed_notice is not None
            and "`typ0001`" in typed_notice.message,
            repr((typed_adds, typed_notice)),
        )

    bg_brief = "Read the brief file and implement the change."
    bg_brief_id = "p-bg-brief-0001"
    bg_brief_row = {
        "type": "user",
        "uuid": "u-bg-brief-0",
        "isMeta": False,
        "promptSource": "typed",
        "promptId": bg_brief_id,
        "timestamp": "2026-12-09T12:00:00Z",
        "message": {"role": "user", "content": bg_brief},
    }
    bg_overrides = reqenv.RequestOverrides(env={"CLAUDE_CODE_CHILD_SESSION": "1"}, cwd=str(tmp_path), client_ppid=0, session_id="fix-bg")
    with reqenv.use_request(bg_overrides):
        bg_stage = prompt_event(
            monkeypatch,
            tmp_path / "bg-stage",
            [ruling],
            prompt=bg_brief,
            transcript=fixture_session([bg_brief_row]),
            prompt_id=bg_brief_id,
        )
        monkeypatch.setattr(bg_stage.ctx, "decide", _llm_boom)
        stage_prompt_answers(bg_stage)
        check(
            "fix regression bg opening brief: stage_prompt_answers makes no Jev call",
            float_prompt_answers(prompt_event(monkeypatch, tmp_path / "bg-stage", [])) is None,
        )

        bg_chat, bg_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "bg-chat",
            bg_brief,
            transcript=fixture_session([bg_brief_row]),
            prompt_id=bg_brief_id,
            decide_fn=_llm_boom,
        )
        check(
            "fix regression bg opening brief: not recorded",
            _run_chat_order_passes(bg_chat) is None and not bg_calls,
            repr(bg_calls),
        )

        bg_pre = mock_event("PreCompact", transcript=fixture_session([bg_brief_row]), session_dir=tmp_path / "bg-compact")
        monkeypatch.setattr(bg_pre.ctx, "decide", _llm_boom)
        select_compact_owner_orders(bg_pre)
        check(
            "fix regression bg opening brief: select_compact_owner_orders makes no Jev call",
            bg_pre.ctx.s.load(PendingCompactRestore).owner_orders["main"].picks == [],
        )


def test_owner_prompt_for_event_prompt_id_matching(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    ruling = durable_answer("stg0001aaaa", title="Staging checks?", body="Verify migrations before promoting.")
    prompt_text = "check staging"
    old_system_row = {
        "type": "user",
        "uuid": "u-sys-old",
        "isMeta": True,
        "promptSource": "system",
        "timestamp": "2026-12-09T10:00:00Z",
        "message": {"role": "user", "content": prompt_text},
    }
    new_typed_row = {
        "type": "user",
        "uuid": "u-typed-new",
        "isMeta": False,
        "promptSource": "typed",
        "promptId": "new",
        "timestamp": "2026-12-09T10:05:00Z",
        "message": {"role": "user", "content": prompt_text},
    }
    overrides = reqenv.RequestOverrides(env={}, cwd=str(tmp_path), client_ppid=0, session_id="prompt-id-match")
    with reqenv.use_request(overrides):
        no_history_evt = prompt_event(
            monkeypatch,
            tmp_path / "no-history",
            [ruling],
            prompt=prompt_text,
            prompt_id="new",
        )
        expected = OwnerPrompt("typed", prompt_text, prompt_text)
        check(
            "prompt_id without history: classified as typed owner prompt",
            owner_prompt_for_event(no_history_evt) == expected,
            repr(owner_prompt_for_event(no_history_evt)),
        )

        before_row_evt = prompt_event(
            monkeypatch,
            tmp_path / "before-row",
            [ruling],
            prompt=prompt_text,
            transcript=fixture_session([old_system_row]),
            prompt_id="new",
        )
        got_before = owner_prompt_for_event(before_row_evt)
        check(
            "prompt_id before new row lands: ignores id-less system row and classifies as typed",
            got_before == expected,
            repr(got_before),
        )
        asked_before: list[tuple[object, dict]] = []
        monkeypatch.setattr(before_row_evt.ctx, "decide", stub_decide({"answer": label("stg0001aaaa")}, asked_before))
        stage_prompt_answers(before_row_evt)
        floated_before = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "before-row", []))
        check(
            "prompt_id before new row lands: stage_prompt_answers stages owner prompt",
            asked_before
            and asked_before[0][0] == prompt_text
            and floated_before is not None
            and "stg0001" in (floated_before.message or ""),
            repr((asked_before, floated_before)),
        )
        session_before_evt = prompt_event(
            monkeypatch,
            tmp_path / "session-before-row",
            [ruling],
            prompt=prompt_text,
            transcript=fixture_session([old_system_row]),
            prompt_id="new",
        )
        session_before_res = float_session_answers(session_before_evt)
        check(
            "prompt_id before new row lands: float_session_answers floats for owner prompt",
            session_before_res is not None and "stg0001" in (session_before_res.message or ""),
            repr(session_before_res),
        )

        landed_transcript = fixture_session([old_system_row, new_typed_row])
        landed_evt = prompt_event(
            monkeypatch,
            tmp_path / "landed",
            [ruling],
            prompt=prompt_text,
            transcript=landed_transcript,
            prompt_id="new",
        )
        got_landed = owner_prompt_for_event(landed_evt)
        check(
            "prompt_id after new row lands: matches typed row by id",
            got_landed == expected,
            repr(got_landed),
        )
        asked_landed: list[tuple[object, dict]] = []
        monkeypatch.setattr(landed_evt.ctx, "decide", stub_decide({"answer": label("stg0001aaaa")}, asked_landed))
        stage_prompt_answers(landed_evt)
        floated_landed = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "landed", []))
        check(
            "prompt_id after new row lands: stage_prompt_answers stages owner prompt",
            asked_landed
            and asked_landed[0][0] == prompt_text
            and floated_landed is not None
            and "stg0001" in (floated_landed.message or ""),
            repr((asked_landed, floated_landed)),
        )
        landed_chat_evt, landed_chat_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "landed-chat",
            prompt_text,
            transcript=landed_transcript,
            prompt_id="new",
            added_ids=("stg0002aaaa",),
        )
        landed_notice = _run_chat_order_passes(landed_chat_evt)
        landed_adds = [c for c in landed_chat_calls if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "prompt_id after new row lands: chat pipeline records owner prompt",
            len(landed_adds) == 1
            and any(a.startswith(f"--body={prompt_text}\nTime: ") for a in landed_adds[0])
            and landed_notice is not None
            and "`stg0002`" in landed_notice.message,
            repr((landed_adds, landed_notice)),
        )

        no_id_sys_evt = prompt_event(
            monkeypatch,
            tmp_path / "no-id-sys",
            [ruling],
            prompt=prompt_text,
            transcript=fixture_session([old_system_row]),
        )
        check(
            "no prompt_id: text fallback still matches system row and rejects non-owner",
            owner_prompt_for_event(no_id_sys_evt) is None,
            repr(owner_prompt_for_event(no_id_sys_evt)),
        )
        monkeypatch.setattr(no_id_sys_evt.ctx, "decide", _llm_boom)
        stage_prompt_answers(no_id_sys_evt)
        check(
            "no prompt_id with system row: stage_prompt_answers skips without decide",
            float_prompt_answers(prompt_event(monkeypatch, tmp_path / "no-id-sys", [])) is None,
        )

        no_id_newest_evt = prompt_event(
            monkeypatch,
            tmp_path / "no-id-newest",
            [ruling],
            prompt=prompt_text,
            transcript=landed_transcript,
        )
        check(
            "no prompt_id: text fallback scans newest-first and matches newer typed row",
            owner_prompt_for_event(no_id_newest_evt) == expected,
            repr(owner_prompt_for_event(no_id_newest_evt)),
        )


def _write_prompt_origin_marker(session_id: str, kind: str, prompt: str) -> Path:
    safe = re.sub(r"[^A-Za-z0-9_-]", "_", session_id)
    path = resolve_plugin_data_dir() / "prompt-origin" / f"{safe}.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps([{"kind": kind, "text": prompt[:200], "writtenAtMs": int(time.time() * 1000)}]))
    return path


def _assert_harness_origin_skips_before_row(
    monkeypatch,
    tmp_path,
    *,
    label_name: str,
    prompt: str,
    session_id: str,
    source: str | None = None,
    marker_kind: str | None = None,
) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    ruling = durable_answer("gha0001aaaa", title="CI runner billing?", body="Switch to cheaper runners first.")
    branch_row = durable_answer("brn0001aaaa", title="Default branch policy?", body="Keep tests in CI.")
    claude_dir = tmp_path / "claude-config"
    overrides = reqenv.RequestOverrides(
        env={"CLAUDE_CONFIG_DIR": str(claude_dir)},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id=session_id,
    )

    def attach(evt):
        evt._raw["session_id"] = session_id
        if source is not None:
            evt._raw["source"] = source
        return evt

    with reqenv.use_request(overrides):
        if marker_kind is not None:
            _write_prompt_origin_marker(session_id, marker_kind, prompt)

        origin_evt = attach(
            prompt_event(
                monkeypatch,
                tmp_path / "origin",
                [ruling],
                prompt=prompt,
                transcript=fixture_session([]),
                prompt_id=f"p-{label_name}",
            )
        )
        got_origin = owner_prompt_for_event(origin_evt)
        check(
            f"harness origin {label_name}: owner_prompt_for_event returns None before row lands",
            got_origin is None,
            repr(got_origin),
        )

        chat_asked: list[tuple[object, dict]] = []
        chat_evt, chat_calls = _chat_order_event(
            monkeypatch,
            tmp_path / "chat",
            prompt,
            transcript=fixture_session([]),
            prompt_id=f"p-{label_name}",
            decide_fn=stub_decide({"order": binary(0.95)}, chat_asked),
        )
        attach(chat_evt)
        chat_notice = _run_chat_order_passes(chat_evt)
        pending = chat_evt.ctx.s.load(ChatOrderState).pending
        check(
            f"harness origin {label_name}: record_chat_orders stages and records nothing before row lands",
            pending == [] and not chat_calls and not chat_asked and chat_notice is None,
            repr((pending, chat_calls, chat_asked, chat_notice)),
        )

        stage_evt = attach(
            prompt_event(
                monkeypatch,
                tmp_path / "stage",
                [ruling],
                prompt=prompt,
                transcript=fixture_session([]),
                prompt_id=f"p-{label_name}",
            )
        )
        stage_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(stage_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, stage_asked))
        stage_prompt_answers(stage_evt)
        stage_floated = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "stage", []))
        check(
            f"harness origin {label_name}: stage_prompt_answers makes no Jev call before row lands",
            not stage_asked and stage_floated is None,
            repr((stage_asked, stage_floated)),
        )

        held_evt = attach(
            prompt_event(
                monkeypatch,
                tmp_path / "held",
                [],
                prompt=prompt,
                transcript=fixture_session([]),
                prompt_id=f"p-{label_name}",
            )
        )
        with held_evt.ctx.s[PromptAnswerPicks].mutate() as picks:
            picks.lines = {"gha0001aaaa": "- `gha0001aaaa` CI runner billing? Switch to cheaper runners first."}
        held = float_prompt_answers(held_evt)
        check(
            f"harness origin {label_name}: float_prompt_answers floats nothing and keeps the staged pick before row lands",
            held is None and "gha0001aaaa" in held_evt.ctx.s.load(PromptAnswerPicks).lines,
            repr((held, held_evt.ctx.s.load(PromptAnswerPicks))),
        )

        float_dir = tmp_path / "float"
        float_evt = attach(
            prompt_event(
                monkeypatch,
                float_dir,
                [branch_row],
                prompt=prompt,
                transcript=fixture_session([]),
                prompt_id=f"p-{label_name}",
            )
        )
        orig_cli = float_evt.ctx.call_cli
        float_cli: list[list[str]] = []
        float_asked: list[tuple[object, dict]] = []

        def tracked_cli(args, **kw):
            float_cli.append(list(args))
            return orig_cli(args, **kw)

        monkeypatch.setattr(float_evt.ctx, "call_cli", tracked_cli)
        monkeypatch.setattr(float_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, float_asked))
        skipped = float_session_answers(float_evt)
        check(
            f"harness origin {label_name}: float_session_answers skips before row lands",
            skipped is None and not float_cli and not float_asked,
            repr((skipped, float_cli, float_asked)),
        )

        real_evt = named_prompt_event(
            monkeypatch,
            float_dir,
            "switch ci runners to cheaper hosts",
            [ruling],
            transcript=fixture_session([]),
        )
        real_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(real_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, real_asked))
        real_res = float_session_answers(real_evt)
        check(
            f"harness origin {label_name}: float_session_answers leaves first slot unspent",
            real_res is not None
            and real_res.action is Action.warn
            and "gha0001" in (real_res.message or "")
            and len(real_asked) == 1,
            repr((real_res, real_asked)),
        )


def test_harness_origin_schedule_wakeup_payload_skips_before_row(monkeypatch, tmp_path) -> None:
    prompt = (
        "Cron check: verify the canary deployment health metrics across every staging cluster, "
        "confirm no pending migrations are blocked on locks, and report any regressions back to "
        "the release coordination channel immediately."
    )
    _assert_harness_origin_skips_before_row(
        monkeypatch,
        tmp_path,
        label_name="schedule_wakeup-payload",
        prompt=prompt,
        session_id="sess.wakeup:1",
        source="schedule_wakeup",
    )


def test_harness_origin_scheduled_trigger_marker_skips_before_row(monkeypatch, tmp_path) -> None:
    prompt = (
        "Scheduled trigger: poll the build queue for the release pipeline, verify all artifact "
        "checksums match the signed manifest, and notify the deployment coordinator if any job "
        "has been stuck waiting for more than twenty minutes."
    )
    _assert_harness_origin_skips_before_row(
        monkeypatch,
        tmp_path,
        label_name="scheduled-trigger-marker",
        prompt=prompt,
        session_id="sess.cron:2",
        marker_kind="scheduled-trigger",
    )


def test_harness_origin_task_notification_marker_skips_before_row(monkeypatch, tmp_path) -> None:
    prompt = (
        "Background worker finished running the integration shard suite and wrote the failure "
        "summary to the workspace report; inspect the failing shard logs and determine whether "
        "the timeout came from a flaky container or a real regression."
    )
    _assert_harness_origin_skips_before_row(
        monkeypatch,
        tmp_path,
        label_name="task-notification-marker",
        prompt=prompt,
        session_id="sess.task:3",
        marker_kind="task-notification",
    )


def test_harness_origin_composer_marker_records_and_stages_owner_prompt(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    ruling = durable_answer("gha0001aaaa", title="CI runner billing?", body="Switch to cheaper runners first.")
    prompt = (
        "Always run database migrations on staging before promoting anything to production, "
        "and verify row counts match across every shard before cutting traffic over to the new "
        "cluster so no customer write is ever dropped."
    )
    session_id = "sess.composer:4"
    pid = "p-composer-owner"
    claude_dir = tmp_path / "claude-config"
    overrides = reqenv.RequestOverrides(
        env={"CLAUDE_CONFIG_DIR": str(claude_dir)},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id=session_id,
    )

    with reqenv.use_request(overrides):
        _write_prompt_origin_marker(session_id, "composer", prompt)

        origin_evt = prompt_event(
            monkeypatch,
            tmp_path / "origin",
            [ruling],
            prompt=prompt,
            transcript=fixture_session([]),
            prompt_id=pid,
        )
        origin_evt._raw["session_id"] = session_id
        got_origin = owner_prompt_for_event(origin_evt)
        check(
            "harness origin composer: owner_prompt_for_event classifies as typed before row lands",
            origin_evt.harness_origin == HarnessOrigin(kind="composer", via="marker")
            and got_origin == OwnerPrompt("typed", prompt, prompt),
            repr((origin_evt.harness_origin, got_origin)),
        )

        stage_evt = prompt_event(
            monkeypatch,
            tmp_path / "stage",
            [ruling],
            prompt=prompt,
            transcript=fixture_session([]),
            prompt_id=pid,
        )
        stage_evt._raw["session_id"] = session_id
        stage_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(stage_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, stage_asked))
        stage_prompt_answers(stage_evt)
        stage_floated = float_prompt_answers(prompt_event(monkeypatch, tmp_path / "stage", []))
        check(
            "harness origin composer: stage_prompt_answers stages owner prompt before row lands",
            stage_asked
            and stage_asked[0][0] == prompt
            and stage_floated is not None
            and "gha0001" in (stage_floated.message or ""),
            repr((stage_asked, stage_floated)),
        )

        float_evt = named_prompt_event(
            monkeypatch,
            tmp_path / "float",
            prompt,
            [ruling],
            transcript=fixture_session([]),
            prompt_id=pid,
        )
        float_evt._raw["session_id"] = session_id
        float_asked: list[tuple[object, dict]] = []
        monkeypatch.setattr(float_evt.ctx, "decide", stub_decide({"answer": label("gha0001aaaa")}, float_asked))
        float_res = float_session_answers(float_evt)
        check(
            "harness origin composer: float_session_answers floats owner prompt before row lands",
            float_res is not None
            and float_res.action is Action.warn
            and "gha0001" in (float_res.message or "")
            and len(float_asked) == 1,
            repr((float_res, float_asked)),
        )

        chat_dir = tmp_path / "chat"
        chat_evt, chat_calls = _chat_order_event(
            monkeypatch,
            chat_dir,
            prompt,
            transcript=fixture_session([]),
            prompt_id=pid,
            added_ids=("cmp0001aaaa",),
        )
        chat_evt._raw["session_id"] = session_id
        stage_chat_orders(chat_evt)
        staged = chat_evt.ctx.s.load(ChatOrderState).pending
        check(
            "harness origin composer: stage_chat_orders stages owner prompt before row lands",
            len(staged) == 1 and staged[0].text == prompt and staged[0].prompt_id == pid,
            repr(staged),
        )

        landed_row = {
            "type": "user",
            "uuid": "u-composer-owner",
            "isMeta": False,
            "promptSource": "typed",
            "promptId": pid,
            "timestamp": "2026-12-09T18:00:00Z",
            "message": {"role": "user", "content": prompt},
        }
        tool_evt, tool_calls = _chat_order_event(
            monkeypatch,
            chat_dir,
            "",
            event="PostToolUse",
            transcript=fixture_session([landed_row]),
            added_ids=("cmp0001aaaa",),
        )
        record_chat_orders(tool_evt)
        chat_notice = float_deferred_notices(tool_evt)
        adds = [c for c in [*chat_calls, *tool_calls] if c[:3] == ["cc-notes", "answer", "add"]]
        check(
            "harness origin composer: record_chat_orders records owner prompt",
            len(adds) == 1
            and any(a.startswith(f"--body={prompt}\nTime: ") for a in adds[0])
            and chat_notice is not None
            and "`cmp0001`" in chat_notice.message,
            repr((adds, chat_notice)),
        )


def _pi_event(
    event_name: str,
    wire: dict[str, object],
    *,
    session_dir: Path | None = None,
    transcript_path: Path | None = None,
    cwd: Path | None = None,
):
    payload = dict(wire)
    if cwd is not None and "cwd" not in payload:
        payload["cwd"] = str(cwd)
    if transcript_path is not None and "sessionFile" not in payload:
        payload["sessionFile"] = str(transcript_path)
    call = PiAdapter().to_v1_request(event_name, payload)
    v1_event = resolve_v1_event(call.request)
    raw = v1_request_to_dsl_raw(call)
    tp = raw.get("transcript_path")
    ctx = build_context(
        transcript=load_transcript(tp) if tp else None,
        session_dir=session_dir,
        project_root=cwd,
    )
    return v1_event.event_class(_raw=raw, ctx=ctx)


def _write_pi_transcript(path: Path, session_id: str, cwd: Path, entries: list[dict[str, object]]) -> Path:
    header = {
        "type": "session",
        "version": 3,
        "id": session_id,
        "timestamp": "2026-12-27T10:00:00Z",
        "cwd": str(cwd),
    }
    path.write_text("\n".join(json.dumps(row) for row in (header, *entries)) + "\n", encoding="utf-8")
    return path


def test_pi_native_prompt_origins_and_chat_orders(monkeypatch, tmp_path) -> None:
    session_file = _write_pi_transcript(
        tmp_path / "pi-orders.jsonl",
        "pi-sess-orders",
        tmp_path,
        [
            {
                "type": "message",
                "id": "m1",
                "parentId": None,
                "timestamp": "2026-12-27T10:00:01Z",
                "message": {"role": "assistant", "content": [{"type": "text", "text": "Should I merge all open PRs?"}]},
            },
            {
                "type": "message",
                "id": "m2",
                "parentId": "m1",
                "timestamp": "2026-12-27T10:00:02Z",
                "message": {"role": "user", "content": [{"type": "text", "text": "ship all of those fixes and merge them"}]},
            },
        ],
    )
    overrides = reqenv.RequestOverrides(
        env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": "pi-sess-orders", "PI_PROJECT_DIR": str(tmp_path)},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id="",
    )
    with reqenv.use_request(overrides):
        sdir = tmp_path / "pi-orders-state"
        interactive = _pi_event(
            "input",
            {"text": "ship all of those fixes and merge them", "source": "interactive"},
            session_dir=sdir,
            transcript_path=session_file,
            cwd=tmp_path,
        )
        check("pi input: PI_SESSION_ID resolves when sessionId omitted", interactive.session_id == "pi-sess-orders", interactive.session_id)
        check("pi input: interactive maps to composer harness origin", interactive.harness_origin == HarnessOrigin(kind="composer", via="payload"), repr(interactive.harness_origin))
        check("pi input: stage_chat_orders stages verified without prompt_id", stage_chat_orders(interactive) is None and len(interactive.ctx.s.load(ChatOrderState).pending) == 1 and interactive.ctx.s.load(ChatOrderState).pending[0].verified)

        calls: list[list[str]] = []

        def fake_cli(args, **_kwargs):
            calls.append(list(args))
            if args[:3] == ["cc-notes", "answer", "add"]:
                return json.dumps({"id": "piord01aaaa"})
            return None

        monkeypatch.setattr(interactive.ctx, "call_cli", fake_cli)
        monkeypatch.setattr(interactive.ctx, "git", stub_git({("rev-parse", "--abbrev-ref", "HEAD"): "feat/pi\n"}))
        monkeypatch.setattr(interactive.ctx, "decide", stub_decide({"order": binary(0.95), "durable": binary(0.95)}))
        seen_prompts: list[str] = []

        def fake_llm(template, *_a, **_kw):
            seen_prompts.append(str(template))
            return RetrievalText(retrieval_text="Ship and merge fixes.")

        monkeypatch.setattr(interactive.ctx, "call_llm", fake_llm)
        record_chat_orders(interactive)
        adds = [c for c in calls if c[:3] == ["cc-notes", "answer", "add"]]
        check("pi input: record_chat_orders records verified composer order", len(adds) == 1 and "scope:durable" in adds[0], repr(adds))
        check("pi input: replied_to populated from pi transcript", any("Should I merge all open PRs?" in text for text in seen_prompts), repr(seen_prompts))

        ext_dir = tmp_path / "pi-ext-state"
        ext_evt = _pi_event(
            "input",
            {"text": "never merge without asking me", "source": "extension"},
            session_dir=ext_dir,
            cwd=tmp_path,
        )
        monkeypatch.setattr(ext_evt.ctx, "decide", _llm_boom)
        check("pi extension input: rejected as non-owner prompt", owner_prompt_for_event(ext_evt, read_transcript=False) is None)
        check("pi extension input: stage_chat_orders skips", stage_chat_orders(ext_evt) is None and ext_evt.ctx.s.load(ChatOrderState).pending == [])
        check("pi extension input: float_session_answers skips", float_session_answers(ext_evt) is None)

        rpc_dir = tmp_path / "pi-rpc-state"
        rpc_evt = _pi_event(
            "input",
            {"text": "never merge without asking me", "source": "rpc"},
            session_dir=rpc_dir,
            cwd=tmp_path,
        )
        check("pi rpc input: rejected as non-owner prompt", owner_prompt_for_event(rpc_evt, read_transcript=False) is None)
        check("pi rpc input: stage_chat_orders skips", stage_chat_orders(rpc_evt) is None and rpc_evt.ctx.s.load(ChatOrderState).pending == [])

        slack_dir = tmp_path / "pi-slack-state"
        slack_evt = _pi_event(
            "input",
            {"text": _SLACK_OWNER_DM, "source": "extension"},
            session_dir=slack_dir,
            cwd=tmp_path,
        )
        slack_owner = owner_prompt_for_event(slack_evt, read_transcript=False)
        check("pi extension slack dm: recognized as owner slack_dm", slack_owner is not None and slack_owner.origin == "slack_dm", repr(slack_owner))
        check("pi extension slack dm: stage_chat_orders stages verified", stage_chat_orders(slack_evt) is None and len(slack_evt.ctx.s.load(ChatOrderState).pending) == 1 and slack_evt.ctx.s.load(ChatOrderState).pending[0].verified)


def test_pi_native_plan_capture(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(
        env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": "pi-sess-plan"},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id="",
    )
    with reqenv.use_request(overrides):
        cases = [
            ("approved text", {"content": [{"type": "text", "text": "Plan approved. Plan mode exited; write tools are now enabled."}]}, True),
            ("rejected text", {"content": [{"type": "text", "text": "Plan was not approved. Remain in plan mode and revise the plan."}]}, False),
            ("headless pending", {"content": [{"type": "text", "text": "Plan recorded. User approval is required before exiting plan mode (/plan approve)."}]}, False),
            ("structured approved", {"structuredContent": {"approved": True}, "content": [{"type": "text", "text": "ok"}]}, True),
            ("structured already exited", {"structuredContent": {"approved": True, "alreadyExited": True}, "content": [{"type": "text", "text": "ok"}]}, False),
        ]
        for tool_name in ("exit_plan_mode", "ExitPlanMode"):
            for label, extra, want_capture in cases:
                sdir = tmp_path / f"{tool_name}-{label.replace(' ', '-')}"
                evt = _pi_event(
                    "tool_result",
                    {"toolName": tool_name, "input": {"plan": f"# {label}\n\n1. Step one\n"}, "isError": False, **extra},
                    session_dir=sdir,
                    cwd=tmp_path,
                )
                calls: list[list[str]] = []

                def fake_cli(args, _calls=calls, **_kwargs):
                    _calls.append(list(args))
                    return json.dumps({"id": "pipln01aaaa"})

                monkeypatch.setattr(evt.ctx, "call_cli", fake_cli)
                res = nudge_plan_capture(evt)
                if want_capture:
                    check(f"pi {tool_name} ({label}): captures approved plan", res is not None and PLAN_RECORDED in res.message and any(c[:3] == ["cc-notes", "plan", "add"] for c in calls), repr((res, calls)))
                else:
                    check(f"pi {tool_name} ({label}): skips unapproved exit", res is None and not calls, repr((res, calls)))


def test_pi_native_relay_and_daemon_tools(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(
        env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": "pi-sess-relay", "PI_PROJECT_DIR": str(tmp_path), "HOOKS_CCN_REPOS": ""},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id="",
    )
    with reqenv.use_request(overrides):
        relay_cases = [
            ("mcp__ccu__steer", {"job": "drive-a", "text": "S3 Express is out because it is slower"}),
            ("mcp__ccu__ask", {"job": "drive-a", "words": "Keep the slower option?"}),
            ("mcp__ccu__task", {"job": "drive-a", "brief": "Drop the slower S3 Express"}),
            ("mcp__ccu__decide", {"title": "Slower?", "blocks": []}),
            ("AskUserQuestion", {"questions": [{"question": "Keep the slower option?", "options": [{"label": "Keep it"}]}]}),
            ("AskQuestion", {"questions": [{"id": "q1", "prompt": "Keep the slower option?", "options": [{"id": "a", "label": "Keep it"}]}]}),
            ("SendMessage", {"to": "lane-1", "message": "He ruled the slower option out."}),
        ]
        for tool_name, tool_input in relay_cases:
            evt = _pi_event("tool_call", {"toolName": tool_name, "input": tool_input}, session_dir=tmp_path / tool_name, cwd=tmp_path)
            if tool_name.startswith("mcp__ccu__"):
                check(f"pi relay ({tool_name}): matches CcuMcpRelay", CcuMcpRelay().check(evt))
            monkeypatch.setattr(evt.ctx, "call_cli", lambda *_a, **_kw: SLOWER_RULING)
            monkeypatch.setattr(
                evt.ctx,
                "decide",
                lambda *_a, **_kw: Decision(
                    {"answer": LabelAnswer(choice="02550b0f0d8e7c39149df307059edb3a5a601985", probabilities={"02550b0f0d8e7c39149df307059edb3a5a601985": 0.9}, confidence=0.9)},
                    "stub",
                    0,
                    0.0,
                ),
            )
            res = surface_owner_rulings_before_relay(evt)
            check(f"pi relay ({tool_name}): surfaces matching owner ruling", res is not None and "02550b0" in res.message, repr(res))

        readonly_ccu = _pi_event("tool_call", {"toolName": "mcp__ccu__show", "input": {}}, session_dir=tmp_path / "ccu-show", cwd=tmp_path)
        check("pi relay: read-only mcp__ccu__show does not match CcuMcpRelay", not CcuMcpRelay().check(readonly_ccu))

    claude_overrides = reqenv.RequestOverrides(
        env={"CAPT_HOOK_PROVIDER": "claude", "HOOKS_CCN_REPOS": ""},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id="claude-sess-relay",
    )
    with reqenv.use_request(claude_overrides):
        for tool_name, tool_input in relay_cases:
            if not tool_name.startswith("mcp__ccu__"):
                continue
            claude_evt = mock_tool_event(tool=tool_name, event=Event.PreToolUse, tool_input=tool_input)
            check(f"claude relay ({tool_name}): does not match CcuMcpRelay", not CcuMcpRelay().check(claude_evt))

    with reqenv.use_request(overrides):
        touch_dir = tmp_path / "pi-touch"
        touch_evt = _pi_event(
            "tool_result",
            {
                "toolName": "mcp__cc_notes__note_add",
                "input": {"title": "Pi Note"},
                "content": [{"type": "text", "text": json.dumps({"id": "pinot001aaaa"})}],
                "isError": False,
            },
            session_dir=touch_dir,
            cwd=tmp_path,
        )
        check("pi mcp tool normalization: mcp__cc_notes__note_add -> mcp__cc-notes__note_add", touch_evt.tool_name == "mcp__cc-notes__note_add", touch_evt.tool_name)
        record_touched_entities(touch_evt)
        entries = touch_evt.ctx.s.load(TouchedEntities).entries
        check("pi touched entities: records note from daemon tool", len(entries) == 1 and entries[0].id == "pinot001aaaa" and entries[0].title == "Pi Note", repr(entries))

        fail_evt = _pi_event(
            "tool_result_error",
            {
                "toolName": "bash",
                "input": {"command": "cc-notes note add --oops"},
                "content": [{"type": "text", "text": "unknown flag: --oops\n\nCommand exited with code 2"}],
                "structuredContent": {"exit_code": 2, "output": "unknown flag: --oops"},
                "isError": True,
            },
            session_dir=tmp_path / "pi-redirect",
            cwd=tmp_path,
        )
        redir = redirect_failed_cc_notes(fail_evt)
        check("pi tool_result_error: redirect_failed_cc_notes suggests note_add", redir is not None and "`note_add`" in redir.message, repr(redir))


def test_pi_native_compaction_resume_and_stop(monkeypatch, tmp_path) -> None:
    overrides = reqenv.RequestOverrides(
        env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": "pi-sess-compact", "PI_PROJECT_DIR": str(tmp_path)},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id="",
    )
    with reqenv.use_request(overrides):
        for reason in ("startup", "resume", "fork", "reload", "new"):
            start_evt = _pi_event("session_start", {"reason": reason}, session_dir=tmp_path / f"start-{reason}", cwd=tmp_path)
            res = steer_session_commitments(start_evt)
            check(f"pi session_start ({reason}): steers session commitments", res is not None and "ccn ledger row set --session" in res.message, repr(res))

        sdir = tmp_path / "pi-compact-state"
        transcript_path = _write_pi_transcript(
            tmp_path / "pi-compact.jsonl",
            "pi-sess-compact",
            tmp_path,
            [
                {
                    "type": "message",
                    "id": "m1",
                    "parentId": None,
                    "timestamp": "2026-12-27T10:01:00Z",
                    "message": {"role": "user", "content": [{"type": "text", "text": "Never force push to main"}]},
                },
                {
                    "type": "message",
                    "id": "m2",
                    "parentId": "m1",
                    "timestamp": "2026-12-27T10:01:05Z",
                    "message": {"role": "assistant", "content": [{"type": "text", "text": "Understood."}]},
                },
            ],
        )

        touch_evt = _pi_event(
            "tool_result",
            {
                "toolName": "mcp__cc-notes__note_add",
                "input": {"title": "Pi Compact Note"},
                "content": [{"type": "text", "text": json.dumps({"id": "picmp001aaaa"})}],
                "isError": False,
            },
            session_dir=sdir,
            transcript_path=transcript_path,
            cwd=tmp_path,
        )
        record_touched_entities(touch_evt)

        pre_evt = _pi_event("session_before_compact", {"reason": "auto", "tokensBefore": 50000}, session_dir=sdir, transcript_path=transcript_path, cwd=tmp_path)
        mark_pending_compact_restore(pre_evt)
        monkeypatch.setattr(pre_evt.ctx, "decide", lambda _ctx, qs, **_kw: Decision({qid: binary(0.95) for qid in qs}, "stub", 0, 0.0))
        select_compact_owner_orders(pre_evt)

        with transcript_path.open("a", encoding="utf-8") as fh:
            fh.write(
                json.dumps(
                    {
                        "type": "compaction",
                        "id": "c1",
                        "parentId": "m2",
                        "timestamp": "2026-12-27T10:02:00Z",
                        "tokensBefore": 50000,
                        "summary": "Never merge without approval",
                    }
                )
                + "\n"
            )

        open_cmds = {
            "cc-notes ledger list --label session:pi-sess-compact --json": json.dumps([{"id": "ledpi001aaaa"}]),
            "cc-notes ledger show": json.dumps(
                {"rows": [{"key": "dashboard", "fields": {"item": "ship dashboard fix", "owner": "lane-meta", "done": "installed"}}]}
            ),
            "cc-notes answer list": "[]",
        }
        prompt_evt = _pi_event(
            "input",
            {"text": "continue", "source": "interactive"},
            session_dir=sdir,
            transcript_path=transcript_path,
            cwd=tmp_path,
        )
        with stubbed_commands(open_cmds):
            restored = restore_after_precompact(prompt_evt)
        check(
            "pi compact restore: restores entities, commitments, and owner orders",
            restored is not None
            and "Pi Compact Note" in restored.message
            and "dashboard [open] ship dashboard fix" in restored.message
            and "Never force push to main" in restored.message,
            repr(restored),
        )

        stop_evt = _pi_event("agent_before_settle", {"stop_hook_active": False}, session_dir=sdir, cwd=tmp_path)
        with stubbed_commands(open_cmds):
            blocked = require_commitment_wake(stop_evt)
        check("pi agent_before_settle: blocks open commitment without recurring cron", blocked is not None and blocked.action is Action.block and "CronCreate" in blocked.message, repr(blocked))

        stop_with_cron = _pi_event(
            "agent_before_settle",
            {
                "stop_hook_active": False,
                "session_crons": [{"id": "c1", "schedule": "*/15 * * * *", "recurring": True, "prompt": "check CI"}],
            },
            session_dir=sdir,
            cwd=tmp_path,
        )
        with stubbed_commands(open_cmds):
            allowed = require_commitment_wake(stop_with_cron)
        check("pi agent_before_settle: allows stop when recurring session_crons active", allowed is None, repr(allowed))


def test_pi_rpc_and_extension_prompts_float_durable_answers(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    prompt = "Never merge without asking me; which codename should the release use on the small linux runners?"
    branch_row = durable_answer("brn0001aaaa", title="Which codename should the release use?", body="Use PURPLE-OTTER-4417.")
    matched_row = durable_answer("mtc0001aaaa", title="Release runner tier?", body="Stay on small linux runners.")
    staged_row = durable_answer("stg0001aaaa", title="Deploy gate?", body="Never deploy on Friday.")
    git_stub = stub_git(
        {
            ("rev-parse", "--abbrev-ref", "HEAD"): "proof-branch\n",
            ("symbolic-ref", "--short", "refs/remotes/origin/HEAD"): "origin/main\n",
        }
    )

    for source in ("rpc", "extension"):
        monkeypatch.setattr(common, "state_root", lambda _s=source: tmp_path / f"state-{_s}")
        overrides = reqenv.RequestOverrides(
            env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": f"pi-sess-{source}-float", "PI_PROJECT_DIR": str(tmp_path)},
            cwd=str(tmp_path),
            client_ppid=0,
            session_id="",
        )
        with reqenv.use_request(overrides):
            sdir = tmp_path / f"float-{source}"
            evt = _pi_event(
                "input",
                {"text": prompt, "source": source},
                session_dir=sdir,
                cwd=tmp_path,
            )

            def fake_cli(args, _matched=matched_row, _branch=branch_row, **_kwargs):
                if args[:3] == ["cc-notes", "answer", "match"]:
                    return json.dumps([_matched])
                if args[:3] == ["cc-notes", "answer", "list"] and "--branch" in args:
                    return json.dumps([_branch])
                return "[]"

            monkeypatch.setattr(evt.ctx, "call_cli", fake_cli)
            monkeypatch.setattr(evt.ctx, "git", git_stub)
            monkeypatch.setattr(evt.ctx, "decide", stub_decide({"answer": label("mtc0001aaaa")}))
            res = float_session_answers(evt)
            msg = res.message or "" if res else ""
            check(
                f"pi {source} input: float_session_answers floats matched and branch durable answers",
                res is not None and res.action is Action.warn and "mtc0001" in msg and "brn0001" in msg and "PURPLE-OTTER-4417" in msg,
                repr(res),
            )

            stage_evt = _pi_event(
                "input",
                {"text": "Should we deploy on Friday?", "source": source},
                session_dir=sdir,
                cwd=tmp_path,
            )
            monkeypatch.setattr(
                stage_evt.ctx,
                "call_cli",
                lambda args, _staged=staged_row, **_kw: json.dumps([_staged]) if args[:3] == ["cc-notes", "answer", "match"] else "[]",
            )
            monkeypatch.setattr(stage_evt.ctx, "git", git_stub)
            monkeypatch.setattr(stage_evt.ctx, "decide", stub_decide({"answer": label("stg0001aaaa")}))
            stage_prompt_answers(stage_evt)
            check(
                f"pi {source} input: stage_prompt_answers stages matching durable answer",
                "stg0001aaaa" in stage_evt.ctx.s.load(PromptAnswerPicks).lines,
                repr(stage_evt.ctx.s.load(PromptAnswerPicks)),
            )

            next_evt = _pi_event(
                "input",
                {"text": "proceed with the release", "source": source},
                session_dir=sdir,
                cwd=tmp_path,
            )
            floated = float_prompt_answers(next_evt)
            check(
                f"pi {source} input: float_prompt_answers floats staged answer",
                floated is not None and "stg0001" in (floated.message or "") and "Never deploy on Friday." in (floated.message or ""),
                repr(floated),
            )

            with next_evt.ctx.s[DeferredNotices].mutate() as state:
                state.by_agent = {"main": ["Durable cc-notes records anchored to `m.py`."]}
            deferred = float_deferred_notices(next_evt)
            check(
                f"pi {source} input: float_deferred_notices floats staged advisory",
                deferred is not None and "m.py" in (deferred.message or ""),
                repr(deferred),
            )

    overrides = reqenv.RequestOverrides(
        env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": "pi-sess-rpc-envelope", "PI_PROJECT_DIR": str(tmp_path)},
        cwd=str(tmp_path),
        client_ppid=0,
        session_id="",
    )
    with reqenv.use_request(overrides):
        env_dir = tmp_path / "rpc-channel"
        chan_evt = _pi_event(
            "input",
            {
                "text": '<channel source="plugin:cc-inbox:channel" kind="note" lane="worker-a" seq="1001">\n@12:00 PM\n1001 note worker-a>peer:00000001 Placeholder status note.\n</channel>',
                "source": "rpc",
            },
            session_dir=env_dir,
            cwd=tmp_path,
        )
        monkeypatch.setattr(chan_evt.ctx, "call_cli", lambda *_a, **_kw: json.dumps([branch_row]))
        monkeypatch.setattr(chan_evt.ctx, "git", git_stub)
        monkeypatch.setattr(chan_evt.ctx, "decide", _llm_boom)
        check("pi rpc channel envelope: float_session_answers skips", float_session_answers(chan_evt) is None)
        with chan_evt.ctx.s[PromptAnswerPicks].mutate() as picks:
            picks.lines = {"stg0001aaaa": "stg0001 Deploy gate? → Never deploy on Friday."}
        with chan_evt.ctx.s[DeferredNotices].mutate() as state:
            state.by_agent = {"main": ["Durable cc-notes records anchored to `m.py`."]}
        check(
            "pi rpc channel envelope: float_prompt_answers holds staged pick",
            float_prompt_answers(chan_evt) is None and "stg0001aaaa" in chan_evt.ctx.s.load(PromptAnswerPicks).lines,
            repr(chan_evt.ctx.s.load(PromptAnswerPicks)),
        )
        check(
            "pi rpc channel envelope: float_deferred_notices holds staged advisory",
            float_deferred_notices(chan_evt) is None
            and chan_evt.ctx.s.load(DeferredNotices).by_agent.get("main") == ["Durable cc-notes records anchored to `m.py`."],
            repr(chan_evt.ctx.s.load(DeferredNotices)),
        )


def test_pi_rpc_prompt_records_no_owner_answer_or_correction(monkeypatch, tmp_path) -> None:
    prompt = "Never merge without asking me; which codename should the release use on the small linux runners?"
    session_file = _write_pi_transcript(
        tmp_path / "pi-rpc-nocap.jsonl",
        "pi-sess-rpc-nocap",
        tmp_path,
        [
            {
                "type": "message",
                "id": "m1",
                "parentId": None,
                "timestamp": "2026-12-27T10:00:01Z",
                "message": {"role": "assistant", "content": [{"type": "text", "text": "Which codename should the release use?"}]},
            },
            {
                "type": "message",
                "id": "m2",
                "parentId": "m1",
                "timestamp": "2026-12-27T10:00:02Z",
                "message": {"role": "user", "content": [{"type": "text", "text": prompt}]},
            },
        ],
    )
    for source in ("rpc", "extension"):
        overrides = reqenv.RequestOverrides(
            env={"CAPT_HOOK_PROVIDER": "pi", "PI_SESSION_ID": f"pi-sess-{source}-nocap", "PI_PROJECT_DIR": str(tmp_path)},
            cwd=str(tmp_path),
            client_ppid=0,
            session_id="",
        )
        with reqenv.use_request(overrides):
            sdir = tmp_path / f"nocap-{source}"
            evt = _pi_event(
                "input",
                {"text": prompt, "source": source},
                session_dir=sdir,
                transcript_path=session_file,
                cwd=tmp_path,
            )
            calls: list[list[str]] = []
            monkeypatch.setattr(evt.ctx, "call_cli", lambda args, _calls=calls, **_kw: _calls.append(list(args)) or json.dumps({"id": "bad0001aaaa"}))
            monkeypatch.setattr(evt.ctx, "git", stub_git({("rev-parse", "--abbrev-ref", "HEAD"): "proof-branch\n"}))
            monkeypatch.setattr(evt.ctx, "decide", _llm_boom)
            monkeypatch.setattr(evt.ctx, "call_llm", _llm_boom)
            check(f"pi {source} nocap: owner_prompt_for_event rejects without transcript", owner_prompt_for_event(evt, read_transcript=False) is None)
            check(f"pi {source} nocap: owner_prompt_for_event rejects with transcript", owner_prompt_for_event(evt) is None)
            check(
                f"pi {source} nocap: stage_chat_orders stages nothing",
                stage_chat_orders(evt) is None and evt.ctx.s.load(ChatOrderState).pending == [],
                repr(evt.ctx.s.load(ChatOrderState)),
            )
            record_chat_orders(evt)
            check(
                f"pi {source} nocap: record_chat_orders writes no answer or correction",
                not calls and not evt.ctx.s.load(DeferredNotices).by_agent,
                repr((calls, evt.ctx.s.load(DeferredNotices))),
            )


def _seed_scale_repo(repo: Path, ccn_home: Path, *, answers: int, tasks: int, branch: str = "feat/scale") -> str:
    subprocess.run(["git", "init", "-q", "-b", "main", str(repo)], check=True)
    subprocess.run(
        [
            "git",
            "-C",
            str(repo),
            "-c",
            "user.name=Fixture",
            "-c",
            "user.email=fixture@example.com",
            "commit",
            "-q",
            "--allow-empty",
            "-m",
            "init",
        ],
        check=True,
    )
    subprocess.run(["git", "-C", str(repo), "checkout", "-q", "-b", branch], check=True)

    stream = bytearray()
    kinds: list[tuple[int, str]] = []
    mark = 0
    base_ts = 1700000000

    def emit(kind: str, payload: dict[str, object], ts: int) -> int:
        nonlocal mark
        mark += 1
        body = json.dumps(payload, separators=(",", ":")).encode("utf-8")
        stream.extend(
            (
                f"reset refs/seed/tmp\n\n"
                f"commit refs/seed/tmp\n"
                f"mark :{mark}\n"
                f"author Fixture <fixture@example.com> {ts} +0000\n"
                f"committer Fixture <fixture@example.com> {ts} +0000\n"
                f"data 4\nseed\n"
                f"deleteall\n"
                f"M 100644 inline ops.json\n"
                f"data {len(body)}\n"
            ).encode("utf-8")
        )
        stream.extend(body)
        stream.extend(b"\n\n")
        kinds.append((mark, kind))
        return mark

    target_mark = emit(
        "answers",
        {
            "v": 1,
            "lamport": 1,
            "ops": [
                {
                    "kind": "create_answer",
                    "nonce": f"{0:032x}",
                    "title": "Which cache backend should the purple-otter release runner use?",
                    "body": "Use Redis with a 300 second TTL.",
                    "tags": ["from:owner", "scope:durable"],
                    "anchors": [{"kind": "branch", "value": branch}],
                }
            ],
        },
        base_ts + 10000,
    )
    for i in range(1, answers):
        emit(
            "answers",
            {
                "v": 1,
                "lamport": 1,
                "ops": [
                    {
                        "kind": "create_answer",
                        "nonce": f"{i:032x}",
                        "title": f"Which cache backend rule {i} applies to the release runner?",
                        "body": f"Runner cache answer {i}: keep pool {i} bounded.",
                        "tags": ["from:owner", "scope:durable"],
                        "anchors": [{"kind": "branch", "value": branch}],
                    }
                ],
            },
            base_ts + i,
        )
    for j in range(tasks):
        emit(
            "tasks",
            {
                "v": 1,
                "lamport": 1,
                "ops": [
                    {
                        "kind": "create_task",
                        "nonce": f"{answers + j:032x}",
                        "title": f"Scale benchmark task {j}",
                        "description": f"Background task {j} for flat-at-N proof.",
                        "type": "task",
                        "priority": 2,
                        "branch": branch,
                        "parent": "",
                        "labels": ["scale"],
                        "anchors": [],
                    }
                ],
            },
            base_ts + answers + j,
        )

    marks_file = repo / ".git" / "seed-marks"
    subprocess.run(
        ["git", "-C", str(repo), "fast-import", "--quiet", f"--export-marks={marks_file}"],
        input=bytes(stream),
        check=True,
    )
    subprocess.run(["git", "-C", str(repo), "update-ref", "-d", "refs/seed/tmp"], check=True)

    mark_to_sha: dict[int, str] = {}
    for line in marks_file.read_text(encoding="utf-8").splitlines():
        key, sha = line.split(" ", 1)
        mark_to_sha[int(key.lstrip(":"))] = sha.strip()
    marks_file.unlink()

    packed = sorted(
        (f"refs/cc-notes/{kind}/{mark_to_sha[m]}", mark_to_sha[m])
        for m, kind in kinds
    )
    (repo / ".git" / "packed-refs").write_text(
        "# pack-refs with: peeled fully-peeled sorted \n" + "\n".join(f"{sha} {ref}" for ref, sha in packed) + "\n",
        encoding="utf-8",
    )
    subprocess.run(
        ["cc-notes", "--repo", str(repo), "reindex"],
        check=True,
        stdout=subprocess.DEVNULL,
        env=os.environ | {"PATH": common.cc_notes_search_path(), "CC_NOTES_HOME": str(ccn_home)},
    )
    return mark_to_sha[target_mark]


def test_answer_float_stays_flat_at_scale(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(common, "ccx_match_answers", lambda *_a, **_kw: [])
    ccn_home = tmp_path / "cc-notes-home"
    ccn_home.mkdir()
    monkeypatch.setenv("CC_NOTES_HOME", str(ccn_home))
    monkeypatch.delenv("CCN_REPO", raising=False)
    prompt = "Which cache backend should the purple-otter release runner use?"

    repos = {
        1: (tmp_path / "repo-1", _seed_scale_repo(tmp_path / "repo-1", ccn_home, answers=1, tasks=0)),
        1000: (tmp_path / "repo-1000", _seed_scale_repo(tmp_path / "repo-1000", ccn_home, answers=1000, tasks=1000)),
    }

    def run_turn(harness: str, size: int) -> tuple[int, list[list[str]], list[list[str]], list[tuple[object, dict]]]:
        repo, target_id = repos[size]
        sdir = tmp_path / f"session-{harness}-{size}"
        state_dir = tmp_path / f"state-{harness}-{size}"
        monkeypatch.setattr(common, "state_root", lambda _d=state_dir: _d)
        monkeypatch.setattr(common, "ANSWER_READS", common.OrderedDict())
        if harness == "pi_rpc":
            env = {
                "CAPT_HOOK_PROVIDER": "pi",
                "PI_PROJECT_DIR": str(repo),
                "PI_SESSION_ID": f"pi-scale-{size}",
                "CC_NOTES_HOME": str(ccn_home),
            }
            overrides = reqenv.RequestOverrides(env=env, cwd=str(repo), client_ppid=0, session_id="")
        else:
            env = {
                "CAPT_HOOK_PROVIDER": "claude",
                "CLAUDE_PROJECT_DIR": str(repo),
                "CC_NOTES_HOME": str(ccn_home),
            }
            overrides = reqenv.RequestOverrides(env=env, cwd=str(repo), client_ppid=0, session_id=f"claude-scale-{size}")

        stage_calls: list[list[str]] = []
        float_calls: list[list[str]] = []
        asked: list[tuple[object, dict]] = []

        def wrap_cli(evt, log: list[list[str]]) -> None:
            real_call_cli = evt.ctx.call_cli

            def counting_call_cli(args, *a, **kw):
                if args and Path(args[0]).name in CC_NOTES_EXECUTABLES:
                    log.append(list(args))
                return real_call_cli(args, *a, **kw)

            monkeypatch.setattr(evt.ctx, "call_cli", counting_call_cli)

        with reqenv.use_request(overrides):
            if harness == "pi_rpc":
                stage_evt = _pi_event("input", {"text": prompt, "source": "rpc"}, session_dir=sdir, cwd=repo)
                next_evt = _pi_event("input", {"text": "proceed with the runner change", "source": "rpc"}, session_dir=sdir, cwd=repo)
            else:
                stage_evt = mock_event("UserPromptSubmit", prompt=prompt, session_dir=sdir)
                stage_evt._raw["session_id"] = f"claude-scale-{size}"
                next_evt = mock_event("UserPromptSubmit", prompt="proceed with the runner change", session_dir=sdir)
                next_evt._raw["session_id"] = f"claude-scale-{size}"

            wrap_cli(stage_evt, stage_calls)
            monkeypatch.setattr(stage_evt.ctx, "decide", stub_decide({"answer": label(target_id)}, asked))
            stage_prompt_answers(stage_evt)

            wrap_cli(next_evt, float_calls)
            monkeypatch.setattr(next_evt.ctx, "decide", _llm_boom)
            floated = float_prompt_answers(next_evt)

        msg = floated.message or "" if floated else ""
        check(
            f"flat at {size} ({harness}): floats target durable answer",
            floated is not None and floated.action is Action.warn and target_id[:7] in msg and "Use Redis with a 300 second TTL." in msg,
            repr((floated, stage_calls)),
        )
        floated_bytes = len(msg.encode("utf-8"))
        check(
            f"flat at {size} ({harness}): floated bytes within PROMPT_ANSWER_BUDGET",
            0 < floated_bytes <= PROMPT_ANSWER_BUDGET,
            f"bytes={floated_bytes} budget={PROMPT_ANSWER_BUDGET}",
        )
        check(
            f"flat at {size} ({harness}): float_prompt_answers spawns no cc-notes subprocess",
            float_calls == [],
            repr(float_calls),
        )
        return floated_bytes, stage_calls, float_calls, asked

    for harness in ("claude", "pi_rpc"):
        bytes_1, calls_1, _, asked_1 = run_turn(harness, 1)
        bytes_1000, calls_1000, _, asked_1000 = run_turn(harness, 1000)
        check(
            f"flat at scale ({harness}): cc-notes subprocess calls stay identical at 1 and 1000",
            len(calls_1) > 0 and len(calls_1) == len(calls_1000) and [c[1:3] for c in calls_1] == [c[1:3] for c in calls_1000],
            f"1={len(calls_1)} ({calls_1}), 1000={len(calls_1000)} ({calls_1000})",
        )
        check(
            f"flat at scale ({harness}): floated bytes stay equal at 1 and 1000",
            bytes_1 == bytes_1000,
            f"1={bytes_1}B, 1000={bytes_1000}B",
        )
        check(
            f"flat at scale ({harness}): 1000-answer repo actually populates bounded candidate pool",
            bool(asked_1)
            and bool(asked_1000)
            and 10 <= len(asked_1000[0][1]["answer"].options) <= common.ANSWER_CANDIDATE_LIMIT + common.ANSWER_MATCH_LIMIT,
            repr((len(asked_1), len(asked_1000), len(asked_1000[0][1]["answer"].options) if asked_1000 else 0)),
        )


def main() -> int:
    import inspect
    import tempfile

    # Clean, marker-less git repo: mcp_active resolves from real state, not the ambient checkout.
    clean_repo = tempfile.TemporaryDirectory()
    clean_home = tempfile.TemporaryDirectory()
    subprocess.run(["git", "init", "-q", clean_repo.name], check=True)
    os.environ["CLAUDE_PROJECT_DIR"] = clean_repo.name
    os.environ["CC_NOTES_HOME"] = clean_home.name
    os.environ.pop("FACTORY_PROJECT_DIR", None)
    for var in (
        *AGENT_LAUNCH_ENV_VARS,
        "CLAUDE_CODE_SESSION_ATTENDED",
        "CLAUDE_CODE_ENTRYPOINT",
        "HOOKS_CCN_REPOS",
        "HOOKS_CCN_LEDGER_NOTE",
        "PI_PROJECT_DIR",
        "PI_SESSION_ID",
        "PI_SESSION_FILE",
        "PI_CODING_AGENT",
        "AI_AGENT",
        "CAPT_HOOK_PROVIDER",
    ):
        os.environ.pop(var, None)

    tests = [fn for name, fn in sorted(globals().items()) if name.startswith("test_") and callable(fn)]
    for fn in tests:
        print(f"{fn.__name__}:")
        params = inspect.signature(fn).parameters
        mp = MonkeyPatch()
        kwargs = {}
        tmp = None
        if "monkeypatch" in params:
            kwargs["monkeypatch"] = mp
        if "tmp_path" in params:
            tmp = tempfile.TemporaryDirectory()
            kwargs["tmp_path"] = Path(tmp.name)
        try:
            fn(**kwargs)
        finally:
            mp.teardown()
            if tmp:
                tmp.cleanup()

    print()
    if FAILURES:
        print(f"{len(FAILURES)} helper unit test(s) FAILED: {FAILURES}")
        return 1
    print("all helper unit tests passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
