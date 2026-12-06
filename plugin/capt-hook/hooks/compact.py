
from __future__ import annotations

import json
import re
from collections.abc import Sequence
from itertools import takewhile
from typing import Any

from captain_hook import (
    Allow,
    BaseHookEvent,
    CustomCondition,
    Event,
    HookResult,
    Input,
    PostToolUseEvent,
    PreCompactEvent,
    SessionStartEvent,
    UserPromptSubmitEvent,
    Warn,
    on,
)
from captain_hook.cmd import Call
from cc_transcript.models import UserEvent
from pydantic import BaseModel, Field

from .common import (
    CC_NOTES_EXECUTABLES,
    COMPACT_DIGEST_BUDGET,
    SessionAnswers,
    agent_key,
    cc_notes_mcp_tool,
    current_answers,
    fit_lines,
    flat_clip,
    ids_match,
    is_single_command,
    resolve_cli_tool,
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
        Input(tool="MCP:cc-notes:note_add", tool_input={"title": "x"}): Allow(),
        Input(tool="Edit", file="m.py"): Allow(),
        Input(command="cc-notes note list"): Allow(),
    },
)
def record_touched_entities(evt: PostToolUseEvent) -> HookResult | None:
    with evt.ctx.s[TouchedEntities].mutate() as state:
        for touch in _touches(evt):
            _apply(state, touch, agent_key(evt))
    return None


OWNER_ANSWER_BODY_CAP = 160
COMPACT_RESTORE_HEADER = "Context was compacted; honor these session answers and records, and drop unsourced summary restrictions."
UNSOURCED_RESTRICTION_PREFIX = "Unsourced restriction from the summary, drop it unless the owner set it: "
PRECOMPACT_STEERING = (
    "```\n"
    "Carry every owner order and permission verbatim, with its time and cc-notes answer id. "
    "Carry a restriction only with its source, an answer id or a `path:line`; drop any restriction without one. "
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
PATH_LINE_RE = re.compile(
    r"(?<![A-Za-z0-9_.:/-])/?(?:(?:[A-Za-z0-9_.-]+/)+[A-Za-z0-9_.-]+|(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+\.[A-Za-z][A-Za-z0-9_]*):[1-9]\d*\b"
)


class PendingCompactRestore(BaseModel):
    entities: list[str] = Field(default_factory=list)
    summary_scan: dict[str, str] = Field(default_factory=dict)


class CompactResume(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        return isinstance(evt, SessionStartEvent) and evt.source == "compact"


class PendingCompactEntities(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        agent = agent_key(evt)
        pending = evt.ctx.s.load(PendingCompactRestore)
        return agent in pending.entities or agent in pending.summary_scan


def _latest_compact_summary(evt: BaseHookEvent) -> UserEvent | None:
    for event in reversed(evt.ctx.t.events):
        if isinstance(event, UserEvent) and event.meta.is_compact_summary:
            return event
    return None


def _latest_compact_summary_uuid(evt: BaseHookEvent) -> str:
    summary = _latest_compact_summary(evt)
    return str(summary.meta.uuid) if summary is not None else ""


@on(
    Event.PreCompact,
    tests={
        Input(): Warn(
            pattern=(
                r"Carry every owner order and permission verbatim, with its time and cc-notes answer id\. "
                r"Carry a restriction only with its source, an answer id or a `path:line`; drop any restriction without one\. "
                r'Never write "standing constraints", "all in force" or "verbatim from prior summary"\.'
            )
        ),
    },
)
def mark_pending_compact_restore(evt: PreCompactEvent) -> HookResult | None:
    agent = agent_key(evt)
    latest = _latest_compact_summary_uuid(evt)
    with evt.ctx.s[PendingCompactRestore].mutate() as pending:
        if agent not in pending.entities:
            pending.entities.append(agent)
        pending.summary_scan[agent] = latest
    return evt.warn(PRECOMPACT_STEERING)


def _fence(lines: Sequence[str]) -> str:
    body = "\n".join(lines)
    ticks = max((len(m.group(0)) for m in re.finditer(r"`{3,}", body)), default=2) + 1
    fence = "`" * ticks
    return f"{fence}\n{body}\n{fence}"


def _owner_answer_line(answer: dict[str, Any]) -> str:
    head = f"{short_id(answer['id'])} {answer.get('title', '')}".rstrip()
    snippet = flat_clip(answer.get("body") or "", OWNER_ANSWER_BODY_CAP)
    return f"{head}: {snippet}" if snippet else head


def _owner_answer_lines(evt: BaseHookEvent, agent: str) -> list[str]:
    state = evt.ctx.s.load(SessionAnswers)
    ids = [aid for aid in state.lines if state.owners.get(aid, "main") == agent]
    if not ids:
        return []
    owners = [a for a in current_answers(evt, ids) if "from:owner" in (a.get("tags") or [])]
    owners.sort(key=lambda a: a.get("updated_at", ""), reverse=True)
    return [_owner_answer_line(a) for a in owners]


def unsourced_summary_restrictions(summary_text: str) -> list[str]:
    cleaned = SUMMARY_SYSTEM_REMINDER_RE.sub("", summary_text)
    seen: set[str] = set()
    flagged: list[str] = []
    for raw in cleaned.splitlines():
        line = raw.strip()
        if not line or line in seen or SUMMARY_BOILERPLATE_RE.match(line):
            continue
        if not RESTRICTION_RE.search(line):
            continue
        if ANSWER_ID_RE.search(line) or PATH_LINE_RE.search(line):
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
    reserved = utf8_len(COMPACT_RESTORE_HEADER) + utf8_len(_digest_pointer(len(entries))) + 10
    kept = fit_lines([_digest_line(e) for e in entries], COMPACT_DIGEST_BUDGET - reserved)
    return [*kept, _digest_pointer(len(entries) - len(kept))]


def _restore_entities_digest(evt: BaseHookEvent, *, from_session_start: bool = False) -> HookResult | None:
    agent = agent_key(evt)
    summary = _latest_compact_summary(evt)
    summary_uuid = str(summary.meta.uuid) if summary is not None else ""
    with evt.ctx.s[PendingCompactRestore].mutate() as pending:
        was_pending_entities = agent in pending.entities
        if was_pending_entities:
            pending.entities.remove(agent)
        prior_uuid = pending.summary_scan.pop(agent, None)
        has_new_summary = bool(summary_uuid) and (prior_uuid is None or summary_uuid != prior_uuid)
        if from_session_start and not has_new_summary:
            pending.summary_scan[agent] = prior_uuid if prior_uuid is not None else ""
    include_full = from_session_start or was_pending_entities
    sections: list[list[str]] = []
    if include_full and (owner_lines := _owner_answer_lines(evt, agent)):
        sections.append(owner_lines)
    if has_new_summary and summary is not None and (flagged := unsourced_summary_restrictions(summary.text)):
        sections.append(flagged)
    if include_full and (entries := [e for e in evt.ctx.s.load(TouchedEntities).entries if e.agent == agent]):
        sections.append(_digest(sorted(entries, key=lambda e: e.seq, reverse=True)))
    if not sections:
        return None
    body: list[str] = []
    for i, section in enumerate(sections):
        if i:
            body.append("")
        body.extend(section)
    return evt.warn(COMPACT_RESTORE_HEADER, _fence(body))


@on(
    Event.SessionStart,
    only_if=[CompactResume()],
    tests={
        Input(source="startup"): Allow(),
        Input(source="compact"): Allow(),
        Input(
            source="compact",
            state=[
                SessionAnswers(
                    lines={"old1111aaaa": "old1111 Old", "new2222bbbb": "new2222 New"},
                    owners={"old1111aaaa": "main", "new2222bbbb": "main"},
                ),
                TouchedEntities(
                    entries=[TouchedEntity(id="rec9999cccc", kind="note", agent="main", title="Auth design", verbs=["read"], seq=1)],
                    next_seq=2,
                ),
            ],
            commands={
                "cc-notes answer list": json.dumps(
                    [
                        {
                            "id": "old1111aaaa",
                            "title": "Older order",
                            "body": "Keep branch clean",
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
                r"(?s)new2222 Newer order: "
                + "A" * 159
                + r"…\n"
                r"old1111 Older order: Keep branch clean\n\n"
                r"Unsourced restriction from the summary, drop it unless the owner set it: Never merge without approval\n\n"
                r"note rec9999 Auth design"
            )
        ),
        Input(
            source="compact",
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
        ): Allow(),
    },
)
def restore_after_compact(evt: SessionStartEvent) -> HookResult | None:
    return _restore_entities_digest(evt, from_session_start=True)


@on(
    Event.UserPromptSubmit,
    only_if=[PendingCompactEntities()],
    tests={
        Input(prompt="continue"): Allow(),
        Input(
            prompt="continue",
            state=[PendingCompactRestore(summary_scan={"main": ""})],
            transcript=[
                {
                    "type": "user",
                    "isCompactSummary": True,
                    "message": {"role": "user", "content": "Never merge without approval"},
                }
            ],
        ): Warn(pattern=r"Unsourced restriction from the summary, drop it unless the owner set it: Never merge without approval"),
    },
)
def restore_after_precompact(evt: UserPromptSubmitEvent) -> HookResult | None:
    return _restore_entities_digest(evt, from_session_start=False)
