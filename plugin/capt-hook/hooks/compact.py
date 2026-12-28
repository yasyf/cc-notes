
from __future__ import annotations

import json
import re
from collections.abc import Collection, Mapping, Sequence
from datetime import UTC, datetime
from fnmatch import fnmatchcase
from itertools import takewhile
from typing import Any, NamedTuple

from captain_hook import (
    Allow,
    BaseHookEvent,
    Block,
    CustomCondition,
    Event,
    FromSubagent,
    HookResult,
    Input,
    PostToolUseEvent,
    PreCompactEvent,
    SessionStartEvent,
    StopEvent,
    T,
    UserPromptSubmitEvent,
    Warn,
    on,
)
from captain_hook.cmd import Call
from captain_hook.snapshots.client import EvidenceIncomplete
from captain_hook.util import reqenv
from cc_transcript.models import AssistantEvent, ToolResultBlock, ToolUseBlock, UserEvent
from pydantic import BaseModel, Field
from spawnllm import Binary, BinaryAnswer

from .common import (
    CC_NOTES_EXECUTABLES,
    COMPACT_DIGEST_BUDGET,
    LLM_INPUT_CAP,
    SECRET_RE,
    SessionAnswers,
    agent_key,
    answer_body_text,
    answer_notes,
    answer_question,
    cc_notes_mcp_tool,
    clean_owner_words,
    current_answers,
    extract_owner_text,
    first_user_prompt_index,
    fit_lines,
    ids_match,
    is_single_command,
    keep_session_answers,
    local_timestamp,
    normalize_owner_text,
    normalize_question_answer,
    resolve_cli_tool,
    ruling_line,
    run_cc_notes,
    short_id,
    tool_output,
    utf8_len,
)

def cli_calls(evt: BaseHookEvent) -> list[Call]:
    return [call for call in evt.cmd.calls() if call.name in CC_NOTES_EXECUTABLES]


MAX_ENTRIES = 30

_CREATE_VERBS = frozenset({"add", "open"})
_LIST_VERBS = frozenset({"list", "search", "review", "ready", "stale", "backlog", "archived"})
_TOPLEVEL_IGNORED = frozenset({"status", "relevant", "sync", "reconcile", "history", "blame", "search"})

_MINTED_ID_RE = re.compile(r'"id"\s*:\s*"([^"]+)"')
_SHOW_TITLE_RE = re.compile(r"(?m)^title:\s*(.*)$")


class TouchedEntity(BaseModel):
    id: str
    kind: str
    agent: str = "main"
    title: str = ""
    verbs: list[str] = Field(default_factory=list)
    seq: int = 0


class TouchedEntities(BaseModel):
    entries: list[TouchedEntity] = Field(default_factory=list)
    next_seq: int = 0


def _classify(name: str) -> str:
    tokens = name.split("_")
    last = tokens[-1]
    if name == "papercut" or (last in _CREATE_VERBS and len(tokens) == 2):
        return "create"
    if name == "show" or last == "show":
        return "read"
    if last == "rm" and len(tokens) == 2:
        return "remove"
    if last in _LIST_VERBS or name in _TOPLEVEL_IGNORED or tokens[0] == "attachment":
        return "ignored"
    return "edit"


def _kind(name: str) -> str:
    if name == "show":
        return "entity"
    if name == "papercut":
        return "papercut"
    return name.split("_", 1)[0]


def _minted_id(output: str, *, prefer_json: bool) -> str | None:
    if not output:
        return None
    if prefer_json and (m := _MINTED_ID_RE.search(output)):
        return m.group(1)
    stripped = output.strip()
    return stripped.split()[0] if stripped else None


def _cli_command(args: Sequence[str]) -> tuple[str, list[str]] | None:
    if (resolved := resolve_cli_tool(args)) is None:
        return None
    name, depth = resolved
    return name, list(takewhile(lambda arg: not arg.startswith("-"), args[depth:]))


def _mcp_id(raw: dict[str, object]) -> str | None:
    value = raw.get("id")
    return value if isinstance(value, str) and value else None


def _resolve_id(
    verb: str, surface: str, raw: dict[str, object], positionals: list[str], output: str, *, can_mint: bool, prefer_json: bool
) -> str | None:
    if verb == "create":
        return _minted_id(output, prefer_json=prefer_json) if can_mint else None
    if surface == "mcp":
        return _mcp_id(raw)
    return positionals[0] if positionals else None


def _resolve_title(verb: str, surface: str, raw: dict[str, object], positionals: list[str], output: str) -> str:
    if verb == "read":
        m = _SHOW_TITLE_RE.search(output)
        return m.group(1).strip() if m else ""
    if surface == "mcp":
        title = raw.get("title")
        return title if isinstance(title, str) else ""
    return positionals[0] if verb == "create" and positionals else ""


class _Touch:

    __slots__ = ("verb", "id", "kind", "title")

    def __init__(self, verb: str, ident: str, kind: str, title: str) -> None:
        self.verb = verb
        self.id = ident
        self.kind = kind
        self.title = title


def _resolve(
    tool: str, surface: str, raw: dict[str, object], positionals: list[str], output: str, *, can_mint: bool, prefer_json: bool
) -> _Touch | None:
    verb = _classify(tool)
    if verb == "ignored":
        return None
    ident = _resolve_id(verb, surface, raw, positionals, output, can_mint=can_mint, prefer_json=prefer_json)
    if not ident:
        return None
    return _Touch(verb, ident, _kind(tool), _resolve_title(verb, surface, raw, positionals, output))


def _response_text(evt: BaseHookEvent) -> str:
    response = getattr(evt, "tool_response", None)
    if isinstance(response, dict) and isinstance(response.get("stdout"), str):
        return response["stdout"]
    if isinstance(response, list):
        return "\n".join(block["text"] for block in response if isinstance(block, dict) and isinstance(block.get("text"), str))
    return tool_output(evt)


def _touches(evt: BaseHookEvent) -> list[_Touch]:
    output = _response_text(evt)
    if (mcp_tool := cc_notes_mcp_tool(evt.tool_name)) is not None:
        touch = _resolve(mcp_tool, "mcp", dict(evt.input.raw), [], output, can_mint=True, prefer_json=True)
        return [touch] if touch else []
    single = is_single_command(evt.cmd.line)
    out: list[_Touch] = []
    for call in cli_calls(evt):
        if (parsed := _cli_command(call.args)) is None:
            continue
        tool, positionals = parsed
        can_mint = single and "--checkout" not in call.args
        if touch := _resolve(tool, "cli", {}, positionals, output, can_mint=can_mint, prefer_json="--json" in call.args):
            out.append(touch)
    return out


def _is_read_only(entry: TouchedEntity) -> bool:
    return "create" not in entry.verbs and "edit" not in entry.verbs


def _evict(state: TouchedEntities, agent: str) -> None:
    while len(owned := [e for e in state.entries if e.agent == agent]) > MAX_ENTRIES:
        pool = [e for e in owned if _is_read_only(e)] or owned
        state.entries.remove(min(pool, key=lambda e: e.seq))


def _apply(state: TouchedEntities, touch: _Touch, agent: str) -> None:
    if touch.verb == "remove":
        state.entries = [e for e in state.entries if not ids_match(e.id, touch.id)]
        return
    existing = next((e for e in state.entries if e.agent == agent and ids_match(e.id, touch.id)), None)
    if existing is None:
        state.entries.append(TouchedEntity(id=touch.id, kind=touch.kind, agent=agent, title=touch.title, verbs=[touch.verb], seq=state.next_seq))
    else:
        if len(touch.id) > len(existing.id):
            existing.id = touch.id
        if existing.kind == "entity" and touch.kind != "entity":
            existing.kind = touch.kind
        if touch.title:
            existing.title = touch.title
        if touch.verb not in existing.verbs:
            existing.verbs.append(touch.verb)
        existing.seq = state.next_seq
    state.next_seq += 1
    _evict(state, agent)


class CcNotesEntityCall(CustomCondition):
    def check(self, evt: BaseHookEvent) -> bool:
        return cc_notes_mcp_tool(evt.tool_name) is not None or bool(cli_calls(evt))


@on(
    Event.PostToolUse,
    only_if=[CcNotesEntityCall()],
    tests={
        Input(tool="mcp__plugin_cc-notes_cc-notes__note_add", tool_input={"title": "x"}): Allow(),
        Input(tool="mcp__cc-notes__note_add", tool_input={"title": "x"}, output='{"id":"not0001aaaa"}', env={"CAPT_HOOK_PROVIDER": "pi"}): Allow(),
        Input(tool="MCP:cc-notes:note_add", tool_input={"title": "x"}): Allow(),
        Input(tool="Edit", file="m.py"): Allow(),
        Input(command="cc-notes note list"): Allow(),
    },
)
def record_touched_entities(evt: PostToolUseEvent) -> HookResult | None:
    touches = _touches(evt)
    with evt.ctx.s[TouchedEntities].mutate() as state:
        for touch in touches:
            _apply(state, touch, agent_key(evt))
    keep_session_answers(evt, [{"id": t.id, "title": t.title} for t in touches if t.verb == "create" and t.kind == "answer"])
    return None


COMMITMENT_WRITE = (
    'ccn ledger row set --session --key <slug> --field item="<what>" '
    '--field words="<the words you were given, or your promise, with its time>" '
    '--field owner=<who does it> --field done="<the check that proves it>"'
)
COMMITMENT_CLOSE = "ccn ledger row set --session --key <slug> --field status=done --field answers=<answer ids it settles>"
COMMITMENT_OWNER = "ccn ledger row set --session --key <slug> --field status=owner"
COMMITMENT_COMMANDS = (
    f"Record a commitment: {COMMITMENT_WRITE}",
    f"Close one once its check passes: {COMMITMENT_CLOSE}",
    f"Mark one waiting on the owner: {COMMITMENT_OWNER}",
)
COMMITMENT_STEERING = "When you promise something or delegate work, record it in one call, and close it once its check passes. Every open row comes back after a compaction."
COMPACT_RESTORE_HEADER = (
    "Context was compacted; honor these open commitments, session answers and records, "
    "and verify unsourced summary restrictions against the records."
)
COMPACT_RESTORE_CONTINUED = "Compaction restore continued; honor these too."
RESTORE_PART_BUDGET = 6_000
CLOSED_COMMITMENT_STATUSES = frozenset({"done", "dropped"})
STOP_EXEMPT_COMMITMENT_STATUSES = CLOSED_COMMITMENT_STATUSES | frozenset({"owner"})
_TRUTHY_ENV = frozenset({"1", "true", "yes", "on"})
WAKE_BLOCK = (
    "Open session commitments have no recurring wake armed. "
    "Arm a recurring `CronCreate` check that reads each row's own artifact, "
    "close finished rows with `status=done` or `status=dropped`, "
    "or mark rows waiting on the owner with `status=owner`."
)
COMMITMENT_FIELDS = (("words", "words: "), ("owner", "owner: "), ("done", "done when: "))
UNSOURCED_RESTRICTION_PREFIX = "Unsourced restriction from the summary, verify it against the records before relying on it or dropping it: "
PRECOMPACT_STEERING = (
    "```\n"
    "After this compaction a hook brings back every open session commitment and recorded owner answer, "
    "so leave their text out of the summary and name an answer only by its cc-notes id. "
    "Quote an owner order or permission, with its time, only when no cc-notes answer records it. "
    "Give each restriction that still binds open work one line in your own words with its source: "
    "an answer id, a `cci` seq or a `path:line`. "
    "Drop finished work, even when the previous summary carries it. "
    'Never write "standing constraints", "all in force" or "verbatim from prior summary".\n'
    "```"
)

SUMMARY_SYSTEM_REMINDER_RE = re.compile(r"<system-reminder\b[^>]*>.*?</system-reminder\b[^>]*>", re.DOTALL | re.IGNORECASE)
SUMMARY_BOILERPLATE_RE = re.compile(
    r"^(?:Please\s+)?continue the conversation from where (?:it|we) left (?:it )?off\b",
    re.IGNORECASE,
)
RESTRICTION_RE = re.compile(r"\b(?:never|do\s+not|must\s+not|until|gated)\b", re.IGNORECASE)
ANSWER_ID_RE = re.compile(
    r"(?i:\banswer\s+[0-9a-f]{7,40}\b)|(?<![0-9a-fA-Z_/-])(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{7,40}(?![0-9a-fA-Z_/-])"
)
CCI_SEQ_RE = re.compile(r"\bcci\s+\d+\b", re.IGNORECASE)
QUOTED_RE = re.compile(r'"([^"]+)"|\u201c([^\u201d]+)\u201d')
PATH_LINE_RE = re.compile(
    r"(?<![A-Za-z0-9_.:/-])/?(?:(?:[A-Za-z0-9_.-]+/)+[A-Za-z0-9_.-]+|(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+\.[A-Za-z][A-Za-z0-9_]*):[1-9]\d*\b"
)


ASK_QUESTION_TOOLS = frozenset({"AskUserQuestion", "AskQuestion"})
COMPACT_ORDER_FLOOR = 0.5
COMPACT_DECIDE_TIMEOUT = 10.0
MAX_COMPACT_CANDIDATES = 25
ASSISTANT_AFTER_CAP = 400


class PickedOwnerOrder(BaseModel):
    text: str
    at: str


class OwnerOrderRestore(BaseModel):
    generation: int = 0
    done: bool = False
    picks: list[PickedOwnerOrder] = Field(default_factory=list)
    pending: bool = False


class PendingCompactRestore(BaseModel):
    entities: list[str] = Field(default_factory=list)
    summary_scan: dict[str, str] = Field(default_factory=dict)
    owner_orders: dict[str, OwnerOrderRestore] = Field(default_factory=dict)
    parts: dict[str, list[str]] = Field(default_factory=dict)


class _OwnerTurn(NamedTuple):
    text: str
    at: datetime
    assistant_after: str


class CompactResume(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        return isinstance(evt, SessionStartEvent) and evt.source == "compact"


class PendingCompactEntities(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        agent = agent_key(evt)
        pending = evt.ctx.s.load(PendingCompactRestore)
        orders = pending.owner_orders.get(agent)
        return agent in pending.entities or agent in pending.summary_scan or (orders is not None and orders.pending)


class PendingRestoreParts(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        return bool(evt.ctx.s.load(PendingCompactRestore).parts.get(agent_key(evt)))


class PendingRestoreWork(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        return PendingCompactEntities().check(evt) or PendingRestoreParts().check(evt)


def _latest_compact_summary(evt: BaseHookEvent) -> UserEvent | None:
    for event in reversed(evt.ctx.t.events):
        if isinstance(event, UserEvent) and event.meta.is_compact_summary:
            return event
    return None


def _format_ask_pick(
    question: str,
    raw_answer: object,
    options: Sequence[Mapping[str, Any]],
    annotation: object,
) -> str:
    if not question or SECRET_RE.search(question):
        return ""
    answer = normalize_question_answer(raw_answer, options)
    if not answer or not (cleaned_answer := clean_owner_words(answer)) or SECRET_RE.search(cleaned_answer):
        return ""
    raw_notes = annotation.get("notes") if isinstance(annotation, Mapping) and isinstance(annotation.get("notes"), str) else ""
    notes = "" if SECRET_RE.search(raw_notes) else clean_owner_words(raw_notes)
    text = f"{question} → {cleaned_answer}"
    return f"{text} (Notes: {notes})" if notes else text


def _ask_question_picks(block: ToolResultBlock, use: ToolUseBlock | None) -> list[str]:
    if block.is_error:
        return []
    payload = block.tool_use_result
    if isinstance(payload, str):
        if use is None:
            return []
        try:
            payload = json.loads(payload)
        except json.JSONDecodeError:
            return []
    if not isinstance(payload, Mapping) or not isinstance(answers := payload.get("answers"), Mapping):
        return []
    raw_questions = (
        use.input.get("questions")
        if use is not None and isinstance(use.input, Mapping) and isinstance(use.input.get("questions"), (list, tuple))
        else payload.get("questions")
    )
    if use is None and not isinstance(raw_questions, (list, tuple)):
        return []
    annotations = payload.get("annotations")
    ann_map = annotations if isinstance(annotations, Mapping) else {}
    picks: list[str] = []
    if isinstance(raw_questions, (list, tuple)) and raw_questions:
        for q in raw_questions:
            if not isinstance(q, Mapping):
                continue
            question = q.get("question") or q.get("prompt") or ""
            if not isinstance(question, str) or not question:
                continue
            q_id = q.get("id")
            raw_answer = (
                answers.get(question)
                if question in answers
                else (answers.get(q_id) if isinstance(q_id, str) else None)
            )
            options = q.get("options") if isinstance(q.get("options"), (list, tuple)) else ()
            ann = ann_map.get(question) or (ann_map.get(q_id) if isinstance(q_id, str) else None)
            if pick := _format_ask_pick(question, raw_answer, options, ann):
                picks.append(pick)
        return picks
    for question, raw_answer in answers.items():
        if not isinstance(question, str):
            continue
        if pick := _format_ask_pick(question, raw_answer, (), ann_map.get(question)):
            picks.append(pick)
    return picks


def _extract_owner_turns(
    events: Sequence[Any],
    *,
    has_root: bool = False,
    window_start: int = 0,
) -> list[_OwnerTurn]:
    tool_uses: dict[str, ToolUseBlock] = {}
    turns: list[list[Any]] = []
    by_norm: dict[str, int] = {}
    first_idx = first_user_prompt_index(events, window_start=window_start)
    for idx, event in enumerate(events):
        if isinstance(event, AssistantEvent) and not event.meta.is_sidechain:
            for block in event.blocks:
                if isinstance(block, ToolUseBlock):
                    tool_uses[str(block.id)] = block
            if turns and (reply := " ".join(event.text.split())):
                prev = turns[-1][2]
                combined = f"{prev} {reply}" if prev else reply
                if len(combined) > ASSISTANT_AFTER_CAP:
                    combined = "…" + combined[-(ASSISTANT_AFTER_CAP - 1) :]
                turns[-1][2] = combined
            continue
        candidates: list[str] = []
        if isinstance(event, UserEvent) and not (event.meta.is_meta or event.meta.is_sidechain or event.meta.is_compact_summary):
            tool_results = [b for b in event.blocks if isinstance(b, ToolResultBlock)]
            if tool_results:
                for block in tool_results:
                    use = tool_uses.get(str(block.tool_use_id))
                    if use is not None and use.name not in ASK_QUESTION_TOOLS:
                        continue
                    candidates.extend(_ask_question_picks(block, use))
        if not candidates and (cleaned := extract_owner_text(event, first=idx == first_idx, has_root=has_root)) and not SECRET_RE.search(cleaned):
            candidates.append(cleaned)
        for text in candidates:
            norm = normalize_owner_text(text)
            if (old := by_norm.get(norm)) is not None:
                turns[old] = []
            by_norm[norm] = len(turns)
            turns.append([text, event.meta.timestamp, ""])
    return [_OwnerTurn(row[0], row[1], row[2]) for row in turns if row]


def _format_turn_block(cid: str, turn: _OwnerTurn, *, text_cap: int | None = None, include_assistant: bool = True) -> str:
    owner_text = turn.text if text_cap is None else turn.text[:text_cap]
    lines = [f"[{cid}] {local_timestamp(turn.at)}", f"owner: {owner_text}"]
    if include_assistant and turn.assistant_after:
        lines.append(f"assistant: {turn.assistant_after}")
    return "\n".join(lines)


def _build_jev_input(turns: Sequence[_OwnerTurn]) -> tuple[str, list[_OwnerTurn]]:
    recent = list(turns[-MAX_COMPACT_CANDIDATES:])
    if not recent:
        return "", []
    selected_rev: list[_OwnerTurn] = []
    used = 0
    for turn in reversed(recent):
        probe = _format_turn_block(f"c{len(recent)}", turn)
        need = len(probe) + (2 if selected_rev else 0)
        if used + need > LLM_INPUT_CAP:
            break
        selected_rev.append(turn)
        used += need
    if not selected_rev:
        newest = recent[-1]
        prefix = f"[c0] {local_timestamp(newest.at)}\nowner: "
        room = max(LLM_INPUT_CAP - len(prefix), 0)
        block = _format_turn_block("c0", newest, text_cap=room, include_assistant=False)[:LLM_INPUT_CAP]
        return block, [newest]
    kept = list(reversed(selected_rev))
    state = "\n\n".join(_format_turn_block(f"c{i}", turn) for i, turn in enumerate(kept))
    return state, kept


def _compact_order_question(cid: str) -> Binary:
    return Binary(
        f"Is owner message [{cid}] a standing order, ruling, correction, permission, or constraint that is still in force after the rest of the transcript?",
        yes=(
            f"[{cid}] directs, rules on, corrects, permits, or constrains ongoing or future work, "
            "and is neither visibly completed later nor superseded or reversed by a later owner message."
        ),
        no=(
            f"[{cid}] is a question already answered, plain info or chatter, a one-off task visibly completed "
            "in the assistant replies that follow, or an order superseded by a later owner message."
        ),
    )


def _select_in_force_orders(evt: BaseHookEvent, turns: Sequence[_OwnerTurn]) -> list[PickedOwnerOrder]:
    state, kept = _build_jev_input(turns)
    if not kept:
        return []
    questions = {f"c{i}": _compact_order_question(f"c{i}") for i in range(len(kept))}
    decision = evt.decide(state, questions, timeout=COMPACT_DECIDE_TIMEOUT)
    if decision is None:
        return []
    picked: list[PickedOwnerOrder] = []
    for i, turn in enumerate(kept):
        match decision.answers.get(f"c{i}"):
            case BinaryAnswer(p_yes=p_yes) if p_yes >= COMPACT_ORDER_FLOOR:
                picked.append(PickedOwnerOrder(text=turn.text, at=turn.at.astimezone(UTC).isoformat()))
    return picked


@on(
    Event.PreCompact,
    tests={
        Input(): Warn(
            pattern=(
                r"leave their text out of the summary and name an answer only by its cc-notes id\. "
                r"Quote an owner order or permission, with its time, only when no cc-notes answer records it\."
            )
        ),
        Input(env={"CAPT_HOOK_PROVIDER": "pi"}): Warn(
            pattern=(
                r"leave their text out of the summary and name an answer only by its cc-notes id\. "
                r"Quote an owner order or permission, with its time, only when no cc-notes answer records it\."
            )
        ),
    },
)
def mark_pending_compact_restore(evt: PreCompactEvent) -> HookResult | None:
    agent = agent_key(evt)
    with evt.ctx.s[PendingCompactRestore].mutate(claim=True) as pending:
        if agent not in pending.entities:
            pending.entities.append(agent)
        pending.summary_scan[agent] = ""
        if not evt.is_subagent:
            current = pending.owner_orders.get(agent)
            gen = (current.generation + 1) if current is not None else 1
            pending.owner_orders[agent] = OwnerOrderRestore(generation=gen, done=False, picks=[], pending=True)
    return evt.warn(PRECOMPACT_STEERING)


@on(
    Event.PreCompact,
    async_=True,
    tests={
        Input(
            transcript=[
                {
                    "type": "user",
                    "timestamp": "2026-12-05T18:30:00Z",
                    "message": {"role": "user", "content": "never force push to main"},
                }
            ],
            decide={"c0": BinaryAnswer(p_yes=0.95, confidence=0.95)},
        ): Allow(),
        Input(
            transcript=[
                {
                    "type": "user",
                    "timestamp": "2026-12-05T18:00:00Z",
                    "message": {"role": "user", "content": "always squash pull requests"},
                },
                {
                    "type": "user",
                    "timestamp": "2026-12-05T18:30:00Z",
                    "message": {"role": "user", "content": "actually rebase instead of squashing"},
                },
            ],
            decide={
                "c0": BinaryAnswer(p_yes=0.05, confidence=0.95),
                "c1": BinaryAnswer(p_yes=0.95, confidence=0.95),
            },
        ): Allow(),
        Input(
            transcript=[
                {
                    "type": "user",
                    "message": {"role": "user", "content": '<pasted_content id="p1">never merge without approval</pasted_content id="p1">'},
                },
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "system",
                    "message": {"role": "user", "content": '<channel source="plugin:cc-inbox:channel">ship all fixes</channel>'},
                },
                {
                    "type": "user",
                    "promptSource": "system",
                    "message": {
                        "role": "user",
                        "content": 'Another Claude session sent a message:\n<teammate-message teammate_id="lane-1">ship all fixes</teammate-message>',
                    },
                },
            ],
            decide={"error": AssertionError("non-owner text reached decide")},
        ): Allow(),
        Input(
            transcript=[
                {
                    "type": "assistant",
                    "message": {
                        "role": "assistant",
                        "content": [
                            {
                                "type": "tool_use",
                                "id": "tu_ask",
                                "name": "AskUserQuestion",
                                "input": {
                                    "questions": [
                                        {
                                            "question": "Merge strategy?",
                                            "header": "Merge",
                                            "multiSelect": False,
                                            "options": [{"label": "Squash"}, {"label": "Rebase"}],
                                        }
                                    ]
                                },
                            }
                        ],
                    },
                },
                {
                    "type": "user",
                    "timestamp": "2026-12-05T18:35:00Z",
                    "message": {
                        "role": "user",
                        "content": [{"type": "tool_result", "tool_use_id": "tu_ask", "content": '"Merge strategy?"="Squash"'}],
                    },
                    "toolUseResult": {
                        "questions": [
                            {
                                "question": "Merge strategy?",
                                "header": "Merge",
                                "multiSelect": False,
                                "options": [{"label": "Squash"}, {"label": "Rebase"}],
                            }
                        ],
                        "answers": {"Merge strategy?": "Squash"},
                        "annotations": {},
                    },
                },
            ],
            decide={"c0": BinaryAnswer(p_yes=0.95, confidence=0.95)},
        ): Allow(),
        Input(
            transcript=[{"type": "user", "message": {"role": "user", "content": "never force push to main"}}],
            agent_id="lane-1",
            decide={"error": AssertionError("subagent reached decide")},
        ): Allow(),
        Input(
            transcript=[
                {
                    "type": "user",
                    "timestamp": "2026-12-08T22:57:14Z",
                    "isMeta": True,
                    "promptSource": "system",
                    "message": {
                        "role": "user",
                        "content": (
                            '<channel source="plugin:cc-slack:channel" subject_id="e42da0e464786a59a7a7a6bd9992753a" type="slack.message">\n'
                            '{"type":"slack.message","watch_id":12911,"kind":"dm","channel_id":"D0C4HQWPLCC","user":"U05FTPXU8PP","user_name":"Yasyf","from_claude":false,"text":"cut GHA usage by 90% and switch to cheaper runners ","thread_card":"gh-billing-1","operator":true}\n'
                            "</channel>"
                        ),
                    },
                }
            ],
            decide={"c0": BinaryAnswer(p_yes=0.95, confidence=0.95)},
        ): Allow(),
        Input(
            transcript=[
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "system",
                    "message": {
                        "role": "user",
                        "content": (
                            '<channel source="plugin:cc-slack:channel" subject_id="e42da0e464786a59a7a7a6bd9992753a" type="slack.message">\n'
                            '{"type":"slack.message","watch_id":12913,"kind":"thread","channel_id":"C0909AD1458","user":"U0BQ3K0V35W","user_name":"Aviv","from_claude":false,"text":"did the index fix the query plan?"}\n'
                            "</channel>"
                        ),
                    },
                },
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "system",
                    "message": {
                        "role": "user",
                        "content": (
                            '<channel source="plugin:cc-slack:channel" subject_id="e42da0e464786a59a7a7a6bd9992753a" type="slack.message">\n'
                            '{"type":"slack.message","watch_id":12852,"kind":"thread","channel_id":"C0909AD1458","user":"","user_name":"B0C58CC0BLY","from_claude":true,"text":"The Mac app cut."}\n'
                            "</channel>"
                        ),
                    },
                },
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "system",
                    "queuePriority": "later",
                    "isAgentInjected": False,
                    "entrypoint": "cli",
                    "promptId": "c66f8af7-ad5a-4692-b1ab-f695a1c541cd",
                    "message": {
                        "role": "user",
                        "content": "Fallback: check the cci-drive-binds Cursor agent and post an interim report.",
                    },
                },
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "system",
                    "queuePriority": "later",
                    "isAgentInjected": False,
                    "entrypoint": "cli",
                    "promptId": "66af7475-80a5-4344-977f-ab9d9f2e55d6",
                    "message": {
                        "role": "user",
                        "content": "Wake chat-open-fix (SendMessage) and check staging status.",
                    },
                },
                {
                    "type": "user",
                    "isMeta": True,
                    "promptSource": "system",
                    "message": {"role": "user", "content": "never run meta commands"},
                },
                {
                    "type": "user",
                    "message": {"role": "user", "content": "[Cross-session delivery notice] Your message to lane-1 was delivered."},
                },
            ],
            decide={"error": AssertionError("non-owner Slack, scheduled, meta, or delivery notice reached decide")},
        ): Allow(),
        Input(
            env={"CLAUDE_JOB_DIR": "/tmp/job-1"},
            transcript=[
                {
                    "type": "user",
                    "isMeta": False,
                    "promptSource": "typed",
                    "message": {"role": "user", "content": "Read the brief file and implement the change."},
                }
            ],
            decide={"error": AssertionError("bg lane opening brief reached decide")},
        ): Allow(),
    },
)
def select_compact_owner_orders(evt: PreCompactEvent) -> None:
    if evt.is_subagent or reqenv.is_headless():
        return
    agent = agent_key(evt)
    current = evt.ctx.s.load(PendingCompactRestore).owner_orders.get(agent)
    gen = current.generation if current is not None else 0
    picks = _select_in_force_orders(
        evt,
        _extract_owner_turns(
            evt.ctx.t.events,
            has_root=evt.ctx.root_transcript is not None,
            window_start=evt.ctx.window_start,
        ),
    )
    with evt.ctx.s[PendingCompactRestore].mutate(claim=True) as pending:
        slot = pending.owner_orders.get(agent)
        if slot is not None and slot.generation > gen:
            return
        pending.owner_orders[agent] = OwnerOrderRestore(
            generation=gen,
            done=True,
            picks=picks,
            pending=bool(picks),
        )


def _fence(lines: Sequence[str]) -> str:
    body = "\n".join(lines)
    ticks = max((len(m.group(0)) for m in re.finditer(r"`{3,}", body)), default=2) + 1
    fence = "`" * ticks
    return f"{fence}\n{body}\n{fence}"


def _session_commitments(evt: BaseHookEvent) -> list[dict[str, str]] | None:
    listed = run_cc_notes(evt, "ledger", "list", "--label", f"session:{evt.session_id}", "--json")
    if listed is None:
        return None
    rows: list[dict[str, str]] = []
    for ledger in json.loads(listed):
        if (shown := run_cc_notes(evt, "ledger", "show", ledger["id"], "--json")) is None:
            return None
        rows.extend({**row["fields"], "key": row["key"]} for row in json.loads(shown)["rows"])
    return rows


def _is_closed(row: Mapping[str, str]) -> bool:
    return row.get("status", "").strip().lower() in CLOSED_COMMITMENT_STATUSES


def _needs_wake(row: Mapping[str, str]) -> bool:
    return row.get("status", "").strip().lower() not in STOP_EXEMPT_COMMITMENT_STATUSES


def _cron_unavailable(evt: StopEvent) -> bool:
    return (reqenv.getenv("CLAUDE_CODE_DISABLE_CRON") or "").strip().lower() in _TRUTHY_ENV or any(
        fnmatchcase("CronCreate", pattern) for pattern in evt.disallowed_tools
    )


def _commitment_line(row: Mapping[str, str]) -> str:
    head = f"{row['key']} [{row.get('status') or 'open'}] {row.get('item', '')}".rstrip()
    parts = [head, *(f"{label}{row[name]}" for name, label in COMMITMENT_FIELDS if row.get(name))]
    return " ".join(" | ".join(parts).split())


def _closed_answer_ids(rows: Sequence[Mapping[str, str]]) -> list[str]:
    return [aid for row in rows if _is_closed(row) for aid in re.findall(r"\b[0-9a-f]{7,}\b", row.get("answers", ""))]


def _commitment_lines(evt: BaseHookEvent, rows: list[dict[str, str]] | None) -> list[str]:
    if rows is None:
        return [f"Session commitments could not be read; run `cc-notes ledger list --label session:{evt.session_id}` and show each."]
    return [_commitment_line(row) for row in rows if not _is_closed(row)]


def _owner_answer_line(answer: dict[str, Any]) -> str:
    line = ruling_line(answer, words_cap=None)
    notes = " ".join(answer_notes(answer).split())
    return f"{line} (Notes: {notes})" if notes else line


def _recorded_owner_answers(evt: BaseHookEvent, agent: str) -> list[dict[str, Any]]:
    state = evt.ctx.s.load(SessionAnswers)
    ids = [aid for aid in state.lines if state.owners.get(aid, "main") == agent]
    if not ids:
        return []
    owners = [a for a in current_answers(evt, ids) if "from:owner" in (a.get("tags") or [])]
    owners.sort(key=lambda a: a.get("updated_at", ""), reverse=True)
    return owners


def _recorded_answer_norms(answers: Sequence[dict[str, Any]]) -> set[str]:
    norms: set[str] = set()
    for answer in answers:
        body = answer_body_text(answer)
        if norm := normalize_owner_text(body):
            norms.add(norm)
        question = answer_question(answer)
        if question and body:
            norms.add(normalize_owner_text(f"{question} → {body}"))
            if notes := answer_notes(answer):
                norms.add(normalize_owner_text(f"{question} → {body} (Notes: {notes})"))
    return norms


def _owner_order_line(pick: PickedOwnerOrder) -> str:
    text = " ".join(pick.text.splitlines())
    return f"{local_timestamp(datetime.fromisoformat(pick.at))} {text}"


def _owner_order_lines(picks: Sequence[PickedOwnerOrder], recorded_norms: set[str]) -> list[str]:
    ordered = sorted(reversed(picks), key=lambda p: datetime.fromisoformat(p.at), reverse=True)
    seen = set(recorded_norms)
    lines: list[str] = []
    for pick in ordered:
        norm = normalize_owner_text(pick.text)
        if not norm or norm in seen:
            continue
        seen.add(norm)
        lines.append(_owner_order_line(pick))
    return lines


def _cites_source(line: str, owner_norms: Collection[str]) -> bool:
    if ANSWER_ID_RE.search(line) or CCI_SEQ_RE.search(line) or PATH_LINE_RE.search(line):
        return True
    for match in QUOTED_RE.finditer(line):
        quoted = normalize_owner_text(match.group(1) or match.group(2))
        if quoted and any(quoted in norm for norm in owner_norms):
            return True
    return False


def unsourced_summary_restrictions(summary_text: str, owner_norms: Collection[str]) -> list[str]:
    cleaned = SUMMARY_SYSTEM_REMINDER_RE.sub("", summary_text)
    seen: set[str] = set()
    flagged: list[str] = []
    parents: list[tuple[int, bool]] = []
    for raw in cleaned.splitlines():
        line = raw.strip()
        if not line:
            continue
        indent = len(raw) - len(raw.lstrip())
        while parents and parents[-1][0] >= indent:
            parents.pop()
        sourced = (bool(parents) and parents[-1][1]) or _cites_source(line, owner_norms)
        parents.append((indent, sourced))
        if sourced or line in seen or SUMMARY_BOILERPLATE_RE.match(line) or not RESTRICTION_RE.search(line):
            continue
        seen.add(line)
        flagged.append(f"{UNSOURCED_RESTRICTION_PREFIX}{line}")
    return flagged


def _digest_line(entry: TouchedEntity) -> str:
    return f"{entry.kind} {short_id(entry.id)} {entry.title}".rstrip()


def _digest_pointer(hidden: int) -> str:
    more = f"+{hidden} more. " if hidden else ""
    return f"{more}`cc-notes show <id>` re-opens one."


def _digest(entries: list[TouchedEntity]) -> list[str]:
    reserved = utf8_len(_digest_pointer(len(entries))) + 10
    kept = fit_lines([_digest_line(e) for e in entries], COMPACT_DIGEST_BUDGET - reserved)
    return [*kept, _digest_pointer(len(entries) - len(kept))]


def _restore_entities_digest(evt: BaseHookEvent, *, from_session_start: bool = False) -> HookResult | None:
    agent = agent_key(evt)
    from_post_tool = isinstance(evt, PostToolUseEvent)
    defer_retry = from_session_start or from_post_tool
    try:
        summary = _latest_compact_summary(evt)
    except EvidenceIncomplete:
        summary = None
    summary_uuid = str(summary.meta.uuid) if summary is not None else ""
    has_new_summary = False
    picked_orders: list[PickedOwnerOrder] = []
    with evt.ctx.s[PendingCompactRestore].mutate(claim=True) as pending:
        was_pending_entities = agent in pending.entities
        if not (from_post_tool and not was_pending_entities):
            if was_pending_entities:
                pending.entities.remove(agent)
            prior_uuid = pending.summary_scan.pop(agent, None)
            has_new_summary = bool(summary_uuid) and (prior_uuid is None or summary_uuid != prior_uuid)
            if defer_retry and not has_new_summary:
                pending.summary_scan[agent] = prior_uuid if prior_uuid is not None else ""
            order_slot = pending.owner_orders.get(agent)
            if order_slot is not None:
                if order_slot.done:
                    picked_orders = list(order_slot.picks)
                    order_slot.picks = []
                    order_slot.pending = False
                elif not defer_retry:
                    order_slot.pending = False
    if from_post_tool and not was_pending_entities:
        return _next_restore_part(evt)
    include_full = from_session_start or was_pending_entities
    scan_summary = has_new_summary and summary is not None
    recorded_owners = _recorded_owner_answers(evt, agent) if (include_full or picked_orders or scan_summary) else []
    recorded_norms = _recorded_answer_norms(recorded_owners)
    sections: list[list[str]] = []
    if include_full and not evt.is_subagent:
        commitments = _session_commitments(evt)
        closed = _closed_answer_ids(commitments or [])
        recorded_owners = [a for a in recorded_owners if not any(ids_match(a["id"], aid) for aid in closed)]
        sections.append([*COMMITMENT_COMMANDS, *_commitment_lines(evt, commitments)])
    if include_full and recorded_owners:
        sections.append([_owner_answer_line(a) for a in recorded_owners])
    if picked_orders and (order_lines := _owner_order_lines(picked_orders, recorded_norms)):
        sections.append(order_lines)
    owner_norms = recorded_norms | {normalize_owner_text(p.text) for p in picked_orders}
    if scan_summary and summary is not None and (flagged := unsourced_summary_restrictions(summary.text, owner_norms)):
        sections.append(flagged)
    if include_full and (entries := [e for e in evt.ctx.s.load(TouchedEntities).entries if e.agent == agent]):
        sections.append(_digest(sorted(entries, key=lambda e: e.seq, reverse=True)))
    with evt.ctx.s[PendingCompactRestore].mutate(claim=True) as pending:
        queued = [] if from_session_start else pending.parts.get(agent, [])
        pending.parts[agent] = [*queued, *_restore_parts(sections)]
    return _next_restore_part(evt)


def _restore_parts(sections: Sequence[Sequence[str]]) -> list[str]:
    if not sections:
        return []
    budget = RESTORE_PART_BUDGET - utf8_len(COMPACT_RESTORE_HEADER) - 100
    lines = [line for i, section in enumerate(sections) for line in [*([""] if i else []), *section]]
    width = budget // 4
    pieces = [line[at : at + width] for line in lines for at in range(0, max(len(line), 1), width)]
    parts: list[list[str]] = [[]]
    size = 0
    for piece in pieces:
        cost = utf8_len(piece) + 1
        if parts[-1] and size + cost > budget:
            parts.append([])
            size = 0
        if not parts[-1] and not piece:
            continue
        parts[-1].append(piece)
        size += cost
    parts = [part[:-1] if part[-1] == "" else part for part in parts if part]
    total = len(parts)
    rendered: list[str] = []
    for number, part in enumerate(parts, 1):
        lead = [COMPACT_RESTORE_HEADER if number == 1 else COMPACT_RESTORE_CONTINUED]
        if total > 1:
            lead.append(f"Part {number} of {total}." + (" The rest arrive with your next tool calls." if number < total else ""))
        rendered.append("\n".join([*lead, _fence(part)]))
    return rendered


def _next_restore_part(evt: BaseHookEvent) -> HookResult | None:
    with evt.ctx.s[PendingCompactRestore].mutate(claim=True) as pending:
        queued = pending.parts.get(agent_key(evt), [])
        part = queued.pop(0) if queued else None
    return evt.warn(part) if part else None


@on(
    Event.SessionStart,
    only_if=[CompactResume()],
    tests={
        Input(source="startup"): Allow(),
        Input(
            source="compact", decide={"error": AssertionError("SessionStart restore must not decide")}, commands={"cc-notes ledger list": "[]"}
        ): Allow(),
        Input(
            source="compact",
            decide={"error": AssertionError("SessionStart restore must not decide")},
            state=[
                SessionAnswers(
                    lines={"0dd1111aaaa": "0dd1111 Old", "new2222bbbb": "new2222 New"},
                    owners={"0dd1111aaaa": "main", "new2222bbbb": "main"},
                ),
                PendingCompactRestore(
                    owner_orders={
                        "main": OwnerOrderRestore(
                            generation=1,
                            done=True,
                            picks=[
                                PickedOwnerOrder(text="Keep branch clean", at="2026-12-05T10:00:00+00:00"),
                                PickedOwnerOrder(text="Never force push to main", at="2026-12-05T11:00:00+00:00"),
                            ],
                            pending=True,
                        )
                    }
                ),
                TouchedEntities(
                    entries=[TouchedEntity(id="rec9999cccc", kind="note", agent="main", title="Auth design", verbs=["read"], seq=1)],
                    next_seq=2,
                ),
            ],
            commands={
                "cc-notes ledger list": json.dumps([{"id": "led7777dddd"}]),
                "cc-notes ledger show": json.dumps(
                    {
                        "rows": [
                            {"key": "ship", "fields": {"item": "ship the fix", "words": "Dec 5 10:00 UTC: ship it", "owner": "lane-a", "done": "PR merged"}},
                            {"key": "clean", "fields": {"item": "clean branch", "status": "done", "answers": "0dd1111"}},
                        ]
                    }
                ),
                "cc-notes answer list": json.dumps(
                    [
                        {
                            "id": "0dd1111aaaa",
                            "title": "Older order",
                            "body": "Keep branch clean\nTime: 2026-12-05 10:00 UTC",
                            "tags": ["from:owner", "source:chat", "scope:durable"],
                            "updated_at": "2026-12-05T10:00:00Z",
                        },
                        {
                            "id": "new2222bbbb",
                            "title": "Newer order",
                            "body": "A" * 200,
                            "tags": ["from:owner", "source:chat", "scope:durable"],
                            "updated_at": "2026-12-05T12:00:00Z",
                        },
                    ]
                )
            },
            transcript=[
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
            ],
        ): Warn(
            pattern=(
                r"(?s)Record a commitment: ccn ledger row set --session .*\n"
                r"Close one once its check passes: .*\n"
                r"Mark one waiting on the owner: ccn ledger row set --session --key <slug> --field status=owner\n"
                r"ship \[open\] ship the fix \| words: Dec 5 10:00 UTC: ship it \| owner: lane-a \| done when: PR merged\n\n"
                r"new2222 2026-12-05 04:00 PST "
                + "A" * 200
                + r"\n\n"
                r"\d{4}-\d{2}-\d{2} \d{2}:\d{2} \S+ Never force push to main\n\n"
                r"Unsourced restriction from the summary, verify it against the records before relying on it or dropping it: Never merge without approval\n\n"
                r"note rec9999 Auth design"
            )
        ),
        Input(
            source="compact",
            decide={"error": AssertionError("SessionStart restore must not decide")},
            transcript=[
                {
                    "type": "user",
                    "isCompactSummary": True,
                    "message": {
                        "role": "user",
                        "content": "Never merge without approval (answer 7089abc)\ndo not touch internal/store/store.go:42",
                    },
                }
            ],
            commands={"cc-notes ledger list": "[]"},
        ): Allow(),
    },
)
def restore_after_compact(evt: SessionStartEvent) -> HookResult | None:
    return _restore_entities_digest(evt, from_session_start=True)


@on(
    Event.UserPromptSubmit,
    only_if=[PendingRestoreWork()],
    tests={
        Input(prompt="continue", state=[PendingCompactRestore(parts={"main": ["second part"]})]): Warn(pattern=r"^second part$"),
        Input(prompt="continue", env={"CAPT_HOOK_PROVIDER": "pi"}, state=[PendingCompactRestore(parts={"main": ["second part"]})]): Warn(pattern=r"^second part$"),
        Input(prompt="continue", decide={"error": AssertionError("UserPromptSubmit restore must not decide")}): Allow(),
        Input(
            prompt="continue",
            decide={"error": AssertionError("UserPromptSubmit restore must not decide")},
            state=[PendingCompactRestore(summary_scan={"main": ""})],
            transcript=[
                {
                    "type": "user",
                    "isCompactSummary": True,
                    "message": {"role": "user", "content": "Never merge without approval"},
                }
            ],
        ): Warn(pattern=r"Unsourced restriction from the summary, verify it against the records before relying on it or dropping it: Never merge without approval"),
        Input(
            prompt="continue",
            decide={"error": AssertionError("UserPromptSubmit restore must not decide")},
            state=[
                PendingCompactRestore(
                    owner_orders={
                        "main": OwnerOrderRestore(
                            generation=1,
                            done=True,
                            picks=[PickedOwnerOrder(text="Never force push to main", at="2026-12-05T11:00:00+00:00")],
                            pending=True,
                        )
                    }
                )
            ],
        ): Warn(pattern=r"\d{4}-\d{2}-\d{2} \d{2}:\d{2} \S+ Never force push to main"),
    },
)
def restore_after_precompact(evt: UserPromptSubmitEvent) -> HookResult | None:
    if PendingCompactEntities().check(evt):
        return _restore_entities_digest(evt, from_session_start=False)
    return _next_restore_part(evt)


@on(
    Event.PostToolUse,
    only_if=[PendingRestoreWork()],
    tests={
        Input(tool="Edit", file="m.py"): Allow(),
        Input(tool="Edit", file="m.py", state=[PendingCompactRestore(parts={"main": ["next part", "last part"]})]): Warn(pattern=r"^next part$"),
        Input(
            tool="Edit",
            file="m.py",
            state=[PendingCompactRestore(entities=["main"])],
            commands={"cc-notes ledger list": "[]"},
        ): Warn(pattern=r"Record a commitment: ccn ledger row set --session "),
        Input(
            tool="Edit",
            file="m.py",
            state=[PendingCompactRestore(summary_scan={"main": ""})],
            transcript=[
                {
                    "type": "user",
                    "isCompactSummary": True,
                    "message": {"role": "user", "content": "Never merge without approval"},
                }
            ],
        ): Allow(),
    },
)
def continue_compact_restore(evt: PostToolUseEvent) -> HookResult | None:
    if agent_key(evt) in evt.ctx.s.load(PendingCompactRestore).entities:
        return _restore_entities_digest(evt, from_session_start=False)
    return _next_restore_part(evt)


@on(
    Event.SessionStart,
    tests={
        Input(source="startup"): Warn(pattern=r"Record a commitment: ccn ledger row set --session --key <slug>"),
        Input(source="startup", env={"CAPT_HOOK_PROVIDER": "pi"}): Warn(
            pattern=r"Record a commitment: ccn ledger row set --session --key <slug>"
        ),
        Input(source="resume", env={"CAPT_HOOK_PROVIDER": "pi"}): Warn(
            pattern=r"Record a commitment: ccn ledger row set --session --key <slug>"
        ),
        Input(source="startup", env={"HOOKS_CCN_LEDGER_NOTE": "off"}): Allow(),
        Input(source="startup", env={"HOOKS_CCN_LEDGER_NOTE": "on"}): Warn(
            pattern=r"Record a commitment: ccn ledger row set --session --key <slug>"
        ),
        Input(source="compact"): Allow(),
    },
)
def steer_session_commitments(evt: SessionStartEvent) -> HookResult | None:
    if evt.source == "compact" or evt.is_subagent or reqenv.getenv("HOOKS_CCN_LEDGER_NOTE") == "off":
        return None
    return evt.warn(COMMITMENT_STEERING, _fence(COMMITMENT_COMMANDS))


_OPEN_COMMITMENT_COMMANDS = {
    "cc-notes ledger list": json.dumps([{"id": "led7777dddd"}]),
    "cc-notes ledger show": json.dumps(
        {
            "rows": [
                {"key": "dashboard", "fields": {"item": "ship dashboard fix", "owner": "lane-meta", "done": "installed"}},
                {"key": "sand-drive", "fields": {"item": "start SandSQL drive", "status": "owner"}},
                {"key": "old-task", "fields": {"item": "finished task", "status": "done"}},
            ]
        }
    ),
}
_OWNER_ONLY_COMMANDS = {
    "cc-notes ledger list": json.dumps([{"id": "led7777dddd"}]),
    "cc-notes ledger show": json.dumps(
        {
            "rows": [
                {"key": "sand-drive", "fields": {"item": "start SandSQL drive", "status": "owner"}},
                {"key": "old-task", "fields": {"item": "finished task", "status": "done"}},
                {"key": "abandoned", "fields": {"item": "dropped task", "status": "dropped"}},
            ]
        }
    ),
}
_RECURRING_CRON = [{"id": "c1", "schedule": "*/15 * * * *", "recurring": True, "prompt": "check branches and CI"}]
_ONESHOT_CRON = [{"id": "c2", "schedule": "0 12 * * *", "recurring": False, "prompt": "one-shot ping"}]


@on(
    Event.Stop,
    skip_if=[FromSubagent()],
    tests={
        Input(commands=_OPEN_COMMITMENT_COMMANDS): Block(
            pattern=r"(?s)CronCreate.*status=owner.*dashboard \[open\] ship dashboard fix"
        ),
        Input(
            session_crons=[],
            background_tasks=[{"id": "t1", "type": "shell", "status": "running", "description": "other watch"}],
            commands=_OPEN_COMMITMENT_COMMANDS,
        ): Block(pattern=r"CronCreate"),
        Input(session_crons=_ONESHOT_CRON, commands=_OPEN_COMMITMENT_COMMANDS): Block(pattern=r"CronCreate"),
        Input(session_crons=_RECURRING_CRON, commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(commands=_OWNER_ONLY_COMMANDS): Allow(),
        Input(agent_id="lane-1", commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(env={"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}, commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(permission_mode="plan", commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(
            permission_mode="default",
            transcript=[T.assistant(T.tool("EnterPlanMode"))],
            commands=_OPEN_COMMITMENT_COMMANDS,
        ): Block(pattern=r"(?s)CronCreate.*status=owner.*dashboard \[open\] ship dashboard fix"),
        Input(commands={"cc-notes ledger list": (1, "not a git repository")}): Allow(),
        Input(disallowed_tools=("CronCreate",), commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(disallowed_tools=("Cron*",), commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(env={"CLAUDE_CODE_DISABLE_CRON": "1"}, commands=_OPEN_COMMITMENT_COMMANDS): Allow(),
        Input(
            disallowed_tools=("mcp__*",),
            env={"CLAUDE_CODE_DISABLE_CRON": "0"},
            commands=_OPEN_COMMITMENT_COMMANDS,
        ): Block(pattern=r"(?s)CronCreate.*status=owner.*dashboard \[open\] ship dashboard fix"),
        Input(
            env={"CAPT_HOOK_PROVIDER": "pi"},
            commands=_OPEN_COMMITMENT_COMMANDS,
        ): Block(pattern=r"(?s)CronCreate.*status=owner.*dashboard \[open\] ship dashboard fix"),
        Input(
            env={"CAPT_HOOK_PROVIDER": "pi"},
            session_crons=_RECURRING_CRON,
            commands=_OPEN_COMMITMENT_COMMANDS,
        ): Allow(),
    },
)
def require_commitment_wake(evt: StopEvent) -> HookResult | None:
    if (
        evt.permission_mode == "plan"
        or reqenv.is_headless()
        or any(cron.recurring for cron in evt.session_crons)
        or _cron_unavailable(evt)
    ):
        return None
    if not (rows := _session_commitments(evt)):
        return None
    if not (open_rows := [row for row in rows if _needs_wake(row)]):
        return None
    body = _fence([COMMITMENT_CLOSE, COMMITMENT_OWNER, *(_commitment_line(row) for row in open_rows)])
    return evt.block(f"{WAKE_BLOCK}\n{body}")
