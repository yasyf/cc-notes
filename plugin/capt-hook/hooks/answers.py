
from __future__ import annotations

import json
import re
from collections.abc import Sequence
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any, Literal, NamedTuple

from captain_hook import (
    Allow,
    BaseHookEvent,
    Event,
    HookResult,
    Input,
    PostToolUseEvent,
    Prompt,
    SessionStartEvent,
    Tool,
    UserPromptSubmitEvent,
    Warn,
    on,
)
from captain_hook.util import reqenv
from cc_transcript.models import AttachmentEvent, QueuedCommand, UserEvent
from pydantic import BaseModel, Field
from spawnllm import Binary, BinaryAnswer, Label, LabelAnswer

from .common import (
    COMPACT_ANSWER_BUDGET,
    LLM_INPUT_CAP,
    PROMPT_ANSWER_BUDGET,
    CcNotesAvailable,
    SessionAnswers,
    agent_key,
    answer_line,
    answer_question,
    answer_text,
    branch_answers,
    matched_answers,
    clamp_title,
    current_branch,
    durable_answers,
    fit_lines,
    flat_clip,
    json_field,
    parse_answers,
    remember_answer_lines,
    remember_answers,
    repeats_recent_prompts,
    run_cc_notes,
    seen_answer_ids,
    short_id,
    unseen_answers,
    utf8_len,
)
from .compact import CompactResume, PendingCompactAnswers, clear_pending_compact

MAX_ANSWER_PATHS = 10
RECENT_ANSWER_LIMIT = 100
DEDUP_WINDOW = timedelta(hours=24)
PROMPT_ANSWERS_HEADER = "Durable answers bear on this prompt; honor them. `cc-notes answer show <id>` reads one:"
RESTORE_ANSWERS_HEADER = "Durable answers from this session; honor them:"
CAPTURE_LABELS = ("from:owner", "source:askuserquestion")
CHAT_CAPTURE_LABELS = ("from:owner", "source:chat", "scope:durable")
CHAT_ORDER_DEDUP_WINDOW = timedelta(minutes=10)
CHAT_ORDER_FLOOR = 0.5
STANDING_ASK_RE = re.compile(r"\b(?:rules?|standing|always|never)\b", re.IGNORECASE)
STANDING_REPLY_RE = re.compile(r"\b(?:always|never|going forward)\b", re.IGNORECASE)

EXCLUDED_PROMPT_PREFIX_RE = re.compile(
    r"\A\s*(?:<(?:command-name|command-message|local-command-[a-z-]+|teammate-message|agent-message)\b|Stop hook feedback:)",
    re.IGNORECASE,
)
STRIPPED_PROMPT_BLOCK_RE = re.compile(
    r"<(pasted_content|channel|cross-session-message|task-notification|system-reminder)\b[^>]*>.*?</\1\b[^>]*>",
    re.DOTALL | re.IGNORECASE,
)
EXCLUDED_BLOCK_PREFIX_RE = re.compile(
    r"\A\s*<(?:pasted_content|channel|cross-session-message|task-notification|system-reminder)\b",
    re.IGNORECASE,
)
AGENT_LAUNCH_ENV_VARS = ("CLAUDE_JOB_DIR", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_LONG_RUNNING_LANE")

SECRET_RE = re.compile(
    r"-----BEGIN [A-Z ]*PRIVATE KEY-----"
    r"|\b(?:sk|pk|rk)-[A-Za-z0-9_-]{20,}"
    r"|\bgh[pousr]_[A-Za-z0-9]{36,}"
    r"|\bxox[abprs]-[A-Za-z0-9-]{10,}"
    r"|\bAKIA[0-9A-Z]{16}\b"
    r"|\bAIza[0-9A-Za-z_-]{35}"
    r"|(?i:\b(?:password|passwd|secret|token|api[_-]?key)\s*[:=]\s*\S{8,})"
)

NO_ANSWER = "none"
OPTION_DESCRIPTION_CAP = 400
DURABLE_FLOOR = 0.4
ANSWER_SCOPE_QUESTION = Binary(
    "Does the user's answer set a preference, convention, or decision that should hold beyond the task at hand?",
    yes="A standing preference, convention, rule, or design decision later work must respect.",
    no="A one-off pick that only steers the current task, such as which item to do first or whether to proceed now.",
)
CHAT_ORDER_QUESTION = Binary(
    "Does this message order, permit, or forbid something?",
    yes="An instruction, directive, approval, permission, grant, prohibition, constraint, or standing rule from the owner.",
    no="A question, status check, greeting, acknowledgement, or plain information that neither directs, permits, nor forbids action.",
)
ANSWER_SUPERSEDE_SYSTEM = (
    "A user just answered questions a coding agent asked. Earlier durable answers are listed as candidates. "
    "When an answer replaces a candidate that asks the same question, name that candidate's id in supersedes; "
    "otherwise leave supersedes empty. Return one verdict per answer, keyed by its index."
)
PROMPT_ANSWER_INSTRUCTIONS = (
    "The state is a prompt a user just sent a coding agent. Each option other than none is a durable answer the "
    "user gave to an earlier question on this branch. Pick the answer the agent, acting on this prompt, would have "
    "to honor because it would make the very decision that answer settled, or would contradict it. Sharing a word, "
    "a system, or a topic is not enough; status reports, notifications, and progress updates almost never bear on one."
)


class AnsweredQuestion(NamedTuple):

    question: str
    header: str
    answer: str
    options: list[str]
    notes: str
    asked: str
    preview: str


class AnswerVerdict(NamedTuple):
    """The triage verdict for one answer: its scope, None when unjudged, and the candidate id it replaces."""

    scope: Literal["durable", "ephemeral"] | None
    supersedes: str


class SupersedeVerdict(BaseModel):
    """The supersede verdict for the answer at ``index``: the candidate id it replaces, or empty."""

    index: int
    supersedes: str = ""


class SupersedeTriage(BaseModel):
    """The supersede pass's verdicts; an answer with no verdict supersedes nothing."""

    verdicts: list[SupersedeVerdict] = []


class AnswerCaptureLock(BaseModel):
    """Empty state whose file lock serializes one session's background answer refinements.

    A refinement lists the durable candidates, triages against them, and retires the candidate
    its verdict supersedes. Two refinements overlapping would both list candidates before either
    superseded, so both answers would stay live.
    """


class CapturedAnswers(BaseModel):
    """Answer ids the foreground capture recorded, keyed by question, awaiting background refinement."""

    ids: dict[str, str] = {}


class PromptAnswerPicks(BaseModel):
    """The answers a prompt's background pick staged for the next prompt to float, id to rendered line."""

    lines: dict[str, str] = {}


class RecordedChatOrder(BaseModel):
    answer_id: str
    normalized: str
    recorded_at: str


class ChatOrderState(BaseModel):
    seen_prompt: bool = False
    scanned_count: int = 0
    seen_uuids: list[str] = Field(default_factory=list)
    recent: list[RecordedChatOrder] = Field(default_factory=list)


def _normalize_answer(raw_answer: object, options: list[dict[str, Any]]) -> str | None:
    by_id = {str(o["id"]): str(o["label"]) for o in options if o.get("id") and o.get("label")}
    labels = {str(o["label"]) for o in options if o.get("label")}
    if isinstance(raw_answer, str):
        return by_id[raw_answer] if raw_answer in by_id and raw_answer not in labels else raw_answer
    if isinstance(raw_answer, list):
        parts = [
            by_id[item] if item in by_id and item not in labels else item
            for item in raw_answer
            if isinstance(item, str) and item
        ]
        return ", ".join(parts) if parts else None
    return None


def answered_questions(evt: PostToolUseEvent) -> list[AnsweredQuestion]:
    response = evt.tool_response
    if isinstance(response, str):
        response = json.loads(response)
    if not isinstance(response, dict) or not isinstance(answers := response.get("answers"), dict):
        return []
    annotations = response.get("annotations") or {}
    pairs = []
    for q in evt.input.raw.get("questions", []):
        question = q.get("question") or q.get("prompt") or ""
        if not isinstance(question, str) or not question:
            continue
        q_id = q.get("id")
        raw_answer = answers.get(question) if question in answers else (answers.get(q_id) if isinstance(q_id, str) else None)
        options = q.get("options", [])
        answer = _normalize_answer(raw_answer, options)
        if not isinstance(answer, str) or SECRET_RE.search(answer):
            continue
        annotation = annotations.get(question) or (annotations.get(q_id) if isinstance(q_id, str) else None) or {}
        notes = annotation.get("notes") or ""
        preview = annotation.get("preview") or ""
        pairs.append(
            AnsweredQuestion(
                question=question,
                header=q.get("header", ""),
                answer=answer,
                options=[o["label"] for o in options],
                notes="" if SECRET_RE.search(notes) else notes.strip(),
                asked="\n".join([q.get("header", ""), *(f"{o['label']} {o.get('description', '')}" for o in options)]),
                preview="" if SECRET_RE.search(preview) else preview.strip(),
            )
        )
    return pairs


def typed_reply(pair: AnsweredQuestion) -> str:
    picked = [part.strip() for part in pair.answer.split(",")]
    return "" if all(label in pair.options for label in picked) else pair.answer


def heuristic_scope(pair: AnsweredQuestion) -> str:
    standing = STANDING_ASK_RE.search(pair.asked) or STANDING_REPLY_RE.search(f"{pair.notes}\n{typed_reply(pair)}")
    return "durable" if standing else "ephemeral"


def answer_body(pair: AnsweredQuestion) -> str:
    lines = [pair.answer]
    if clamp_title(pair.question) != pair.question:
        lines.append(f"Question: {pair.question}")
    if pair.options:
        lines.append("Options: " + " | ".join(pair.options))
    if pair.notes:
        lines.append(f"Notes: {pair.notes}")
    if pair.preview:
        lines.append(f"Preview: {pair.preview}")
    return "\n".join(lines)


def answer_options(answers: list[dict[str, Any]], none: str) -> dict[str, str | None]:
    return {NO_ANSWER: none, **{a["id"]: flat_clip(f"{answer_question(a)} → {answer_text(a)}", OPTION_DESCRIPTION_CAP) for a in answers}}


def answered_state(pair: AnsweredQuestion) -> str:
    lines = [f"Question: {pair.question}"]
    if pair.header:
        lines.append(f"Header: {pair.header}")
    if pair.options:
        lines.append("Options offered: " + " | ".join(pair.options))
    lines.append(f"User's answer: {pair.answer}")
    if pair.notes:
        lines.append(f"User's notes: {pair.notes}")
    return "\n".join(lines)[:LLM_INPUT_CAP]


def answer_scope(evt: PostToolUseEvent, pair: AnsweredQuestion) -> Literal["durable", "ephemeral"] | None:
    match (decision := evt.decide(answered_state(pair), {"durable": ANSWER_SCOPE_QUESTION})) and decision.answers["durable"]:
        case BinaryAnswer(p_yes=p_yes):
            return "durable" if p_yes >= DURABLE_FLOOR else "ephemeral"
    return None


def supersede_triage(evt: PostToolUseEvent, pairs: list[AnsweredQuestion], candidates: list[dict[str, Any]]) -> dict[int, str]:
    if not candidates:
        return {}
    prompt = (
        Prompt()
        .system(ANSWER_SUPERSEDE_SYSTEM)
        .context("answers", "\n".join(f"{i}\t{p.question} → {p.answer}" for i, p in enumerate(pairs))[:LLM_INPUT_CAP])
        .context("candidates", "\n".join(f"{a['id']}\t{answer_line(a)}" for a in candidates)[:LLM_INPUT_CAP])
        .ask("For each answer index: which candidate id, if any, does it supersede?")
    )
    triage = evt.ctx.call_llm(prompt, response_model=SupersedeTriage, model="small", agent=False, transcript=False)
    return {v.index: v.supersedes for v in triage.verdicts if v.supersedes}


def triage_answers(evt: PostToolUseEvent, pairs: list[AnsweredQuestion], candidates: list[dict[str, Any]]) -> dict[int, AnswerVerdict]:
    supersedes = supersede_triage(evt, pairs, candidates)
    scopes = {i: answer_scope(evt, pair) for i, pair in enumerate(pairs)}
    return {i: AnswerVerdict(scope, supersedes.get(i, "")) for i, scope in scopes.items() if scope or i in supersedes}


def candidate_id(named: str, candidates: list[dict[str, Any]]) -> str:
    if not named:
        return ""
    matches = [a["id"] for a in candidates if a["id"].startswith(named)]
    if named in matches:
        return named
    return matches[0] if len(matches) == 1 else ""


def superseded_id(verdict: AnswerVerdict | None, candidates: list[dict[str, Any]]) -> str:
    return candidate_id(verdict.supersedes, candidates) if verdict else ""


def session_paths(evt: PostToolUseEvent) -> list[str]:
    root = (evt.ctx.git("rev-parse", "--show-toplevel") or "").strip()
    if not root:
        return []
    base = Path(root).resolve()
    paths: list[str] = []
    for ref in reversed(evt.ctx.transcript.files_touched):
        path = Path(str(ref))
        if not path.is_absolute():
            path = (evt.cwd or base) / path
        try:
            rel = path.resolve().relative_to(base).as_posix()
        except ValueError:
            continue
        if rel not in paths:
            paths.append(rel)
        if len(paths) == MAX_ANSWER_PATHS:
            break
    return paths


def branch_args(evt: BaseHookEvent) -> list[str]:
    branch = current_branch(evt)
    return ["--branch", branch] if branch else []


def recent_titles(evt: PostToolUseEvent) -> set[str]:
    since = datetime.now(UTC) - DEDUP_WINDOW
    rows = parse_answers(run_cc_notes(evt, "answer", "list", "--json", "--limit", str(RECENT_ANSWER_LIMIT)))
    return {a["title"] for a in rows if datetime.fromisoformat(a["updated_at"]) >= since}


def add_answer(evt: PostToolUseEvent, pair: AnsweredQuestion, anchors: list[str]) -> str:
    labels = [*CAPTURE_LABELS, f"scope:{heuristic_scope(pair)}"]
    if pair.header:
        labels.append(f"header:{pair.header}")
    flags = [arg for label in labels for arg in ("--label", label)]
    out = run_cc_notes(evt, "answer", "add", "--json", *flags, *anchors, f"--body={answer_body(pair)}", "--", clamp_title(pair.question))
    return json_field(out, "id")


@on(
    Event.PostToolUse,
    only_if=[Tool("AskUserQuestion", "AskQuestion"), CcNotesAvailable()],
    max_fires=None,
    tests={
        Input(tool="AskUserQuestion", tool_input={"questions": [{"question": "Q?", "header": "h", "multiSelect": False, "options": [{"label": "A"}]}]}): Allow(),
        Input(tool="AskQuestion", tool_input={"questions": [{"id": "q1", "prompt": "Q?", "options": [{"id": "a", "label": "A"}]}]}): Allow(),
        Input(tool="Edit", file="m.py"): Allow(),
    },
)
def record_user_answers(evt: PostToolUseEvent) -> None:
    if not (pairs := answered_questions(evt)):
        return
    seen = recent_titles(evt)
    anchors = branch_args(evt)
    recorded: list[dict[str, Any]] = []
    captured: dict[str, str] = {}
    for pair in pairs:
        title = clamp_title(pair.question)
        if title in seen:
            continue
        seen.add(title)
        if answer_id := add_answer(evt, pair, anchors):
            captured[pair.question] = answer_id
            recorded.append({"id": answer_id, "title": title, "body": answer_body(pair)})
    if not recorded:
        return
    with evt.ctx.s[CapturedAnswers].mutate() as state:
        state.ids.update(captured)
    remember_answers(evt, recorded)


def scope_edit(scope: str, verdict: AnswerVerdict | None) -> list[str]:
    if verdict is None or verdict.scope in (None, scope):
        return []
    return ["--rm-label", f"scope:{scope}", "--add-label", f"scope:{verdict.scope}"]


def refine_captured_answers(evt: PostToolUseEvent) -> None:
    pairs = answered_questions(evt)
    with evt.ctx.s[CapturedAnswers].mutate() as state:
        captured = {p.question: state.ids.pop(p.question) for p in pairs if p.question in state.ids}
    if not (pairs := [p for p in pairs if p.question in captured]):
        return
    fresh = set(captured.values())
    candidates = [a for a in durable_answers(evt) if a["id"] not in fresh]
    paths = [arg for path in session_paths(evt) for arg in ("--add-path", path)]
    verdicts = triage_answers(evt, pairs, candidates)
    for i, pair in enumerate(pairs):
        answer_id = captured[pair.question]
        verdict = verdicts.get(i)
        if edits := [*scope_edit(heuristic_scope(pair), verdict), *paths]:
            run_cc_notes(evt, "answer", "edit", answer_id, "--json", *edits)
        old = superseded_id(verdict, candidates)
        if old and old != answer_id:
            run_cc_notes(evt, "answer", "supersede", old, "--by", answer_id, "--json")


@on(
    Event.PostToolUse,
    only_if=[Tool("AskUserQuestion", "AskQuestion"), CcNotesAvailable()],
    max_fires=None,
    async_=True,
    tests={
        Input(tool="AskUserQuestion", tool_input={"questions": [{"question": "Q?", "header": "h", "multiSelect": False, "options": [{"label": "A"}]}]}): Allow(),
        Input(tool="AskQuestion", tool_input={"questions": [{"id": "q1", "prompt": "Q?", "options": [{"id": "a", "label": "A"}]}]}): Allow(),
        Input(tool="Edit", file="m.py"): Allow(),
    },
)
def refine_user_answers(evt: PostToolUseEvent) -> None:
    with evt.ctx.s[AnswerCaptureLock].mutate():
        refine_captured_answers(evt)


def title_line(answer: dict[str, Any]) -> str:
    return f"{short_id(answer['id'])} {answer.get('title', '')}"


def pick_prompt_answer(evt: BaseHookEvent, text: str, fresh: list[dict[str, Any]]) -> dict[str, Any] | None:
    asked = {"answer": Label(PROMPT_ANSWER_INSTRUCTIONS, answer_options(fresh, "The prompt bears on none of these answers."))}
    match (decision := evt.decide(text[:LLM_INPUT_CAP], asked)) and decision.answers["answer"]:
        case LabelAnswer(choice=choice) if choice != NO_ANSWER:
            return next((a for a in fresh if a["id"] == choice), None)
    return None


@on(
    Event.UserPromptSubmit,
    only_if=[CcNotesAvailable()],
    max_fires=None,
    async_=True,
)
def stage_prompt_answers(evt: UserPromptSubmitEvent) -> None:
    prompt = evt.user_prompt or ""
    if repeats_recent_prompts(evt, prompt):
        return
    named = matched_answers(evt, prompt)
    if not (fresh := unseen_answers(evt, list({a["id"]: a for a in [*branch_answers(evt), *named]}.values()))):
        return
    if not (picked := pick_prompt_answer(evt, prompt, fresh)):
        return
    with evt.ctx.s[PromptAnswerPicks].mutate() as state:
        state.lines[picked["id"]] = title_line(picked)


@on(
    Event.UserPromptSubmit,
    only_if=[CcNotesAvailable()],
)
def float_prompt_answers(evt: UserPromptSubmitEvent) -> HookResult | None:
    with evt.ctx.s[PromptAnswerPicks].mutate() as state:
        staged, state.lines = state.lines, {}
    seen = seen_answer_ids(evt)
    fresh = [aid for aid in staged if aid not in seen]
    shown = fit_lines([staged[aid] for aid in fresh], PROMPT_ANSWER_BUDGET - utf8_len(PROMPT_ANSWERS_HEADER) - 1)
    if not (lines := remember_answer_lines(evt, dict(zip(fresh, shown)))):
        return None
    return evt.warn(PROMPT_ANSWERS_HEADER, *lines)


def extract_owner_text(raw: str) -> str:
    if not raw or EXCLUDED_PROMPT_PREFIX_RE.match(raw):
        return ""
    cleaned = STRIPPED_PROMPT_BLOCK_RE.sub("", raw).strip()
    if not cleaned or EXCLUDED_PROMPT_PREFIX_RE.match(cleaned) or EXCLUDED_BLOCK_PREFIX_RE.match(cleaned):
        return ""
    return cleaned


def _is_agent_launched(evt: BaseHookEvent) -> bool:
    if evt.ctx.root_transcript is not None:
        return True
    if any(reqenv.getenv(var) for var in AGENT_LAUNCH_ENV_VARS):
        return True
    if reqenv.getenv("CLAUDE_CODE_SESSION_ATTENDED") == "0":
        return True
    entrypoint = reqenv.getenv("CLAUDE_CODE_ENTRYPOINT") or ""
    return bool(entrypoint) and entrypoint != "cli"


def _has_prior_user_turn(events: Sequence[Any]) -> bool:
    return any(
        isinstance(event, UserEvent)
        and not event.meta.is_meta
        and not event.meta.is_sidechain
        and not event.meta.is_compact_summary
        and not event.is_agent_injected
        and event.source_tool_use_id is None
        and not event.mcp_meta
        and bool(extract_owner_text(event.text))
        for event in events
    )


def _queued_owner_messages(events: Sequence[Any], state: ChatOrderState) -> tuple[list[tuple[str, datetime]], list[str]]:
    start = state.scanned_count if state.scanned_count <= len(events) else 0
    seen = set(state.seen_uuids)
    found: list[tuple[str, datetime]] = []
    new_uuids: list[str] = []
    for event in events[start:]:
        uuid = str(event.meta.uuid)
        if uuid in seen:
            continue
        raw = ""
        if (
            isinstance(event, AttachmentEvent)
            and not event.meta.is_sidechain
            and isinstance(event.detail, QueuedCommand)
            and event.detail.origin == "human"
            and event.detail.command_mode in (None, "prompt")
        ):
            raw = event.detail.prompt or ""
        elif (
            isinstance(event, UserEvent)
            and event.prompt_source == "queued"
            and not event.meta.is_meta
            and not event.meta.is_sidechain
            and not event.meta.is_compact_summary
            and not event.is_agent_injected
            and event.source_tool_use_id is None
            and not event.mcp_meta
        ):
            raw = event.text
        else:
            continue
        seen.add(uuid)
        new_uuids.append(uuid)
        if (cleaned := extract_owner_text(raw)) and not SECRET_RE.search(cleaned):
            found.append((cleaned, event.meta.timestamp))
    return found, new_uuids


def is_chat_order(evt: BaseHookEvent, text: str) -> bool:
    match (decision := evt.decide(text[:LLM_INPUT_CAP], {"order": CHAT_ORDER_QUESTION})) and decision.answers["order"]:
        case BinaryAnswer(p_yes=p_yes):
            return p_yes >= CHAT_ORDER_FLOOR
    return False


def _local_timestamp(at: datetime) -> str:
    local = at.astimezone()
    zone = local.strftime("%Z") or local.strftime("%z")
    return f"{local:%Y-%m-%d %H:%M} {zone}"


def chat_order_body(text: str, at: datetime) -> str:
    return f"{text}\nTime: {_local_timestamp(at)}"


def chat_order_title(text: str, at: datetime) -> str:
    return clamp_title(f"{_local_timestamp(at)}, chat: {' '.join(text.split())}")


def _normalize_chat_order(text: str) -> str:
    return " ".join(text.lower().split())


def _chat_order_notice(added: list[str], updated: list[str]) -> str:
    def fmt(ids: list[str]) -> str:
        return ", ".join(f"`{short_id(aid)}`" for aid in ids)

    if added and updated:
        return f"Recorded cc-notes answers {fmt(added)}; updated {fmt(updated)}."
    if added:
        noun = "answer" if len(added) == 1 else "answers"
        return f"Recorded cc-notes {noun} {fmt(added)}."
    noun = "answer" if len(updated) == 1 else "answers"
    return f"Updated cc-notes {noun} {fmt(updated)}."


def _record_chat_order(
    evt: BaseHookEvent,
    text: str,
    at: datetime,
    anchors: list[str] | None,
) -> tuple[str, bool, list[str] | None] | None:
    normalized = _normalize_chat_order(text)
    cutoff = at - CHAT_ORDER_DEDUP_WINDOW
    with evt.ctx.s[ChatOrderState].mutate() as state:
        state.recent = [r for r in state.recent if datetime.fromisoformat(r.recorded_at) >= cutoff]
        match = next(
            (
                r
                for r in reversed(state.recent)
                if r.normalized == normalized and abs(at - datetime.fromisoformat(r.recorded_at)) <= CHAT_ORDER_DEDUP_WINDOW
            ),
            None,
        )
    body = chat_order_body(text, at)
    title = chat_order_title(text, at)
    if match is not None:
        if run_cc_notes(evt, "answer", "edit", match.answer_id, "--json", f"--body={body}") is None:
            return None
        with evt.ctx.s[ChatOrderState].mutate() as state:
            for item in state.recent:
                if item.answer_id == match.answer_id:
                    item.recorded_at = at.astimezone(UTC).isoformat()
        with evt.ctx.s[SessionAnswers].mutate() as answers_state:
            answers_state.lines[match.answer_id] = answer_line({"id": match.answer_id, "title": title, "body": body})
            answers_state.owners[match.answer_id] = agent_key(evt)
        return match.answer_id, True, anchors
    if anchors is None:
        anchors = branch_args(evt)
    flags = [arg for label in CHAT_CAPTURE_LABELS for arg in ("--label", label)]
    out = run_cc_notes(evt, "answer", "add", "--json", *flags, *anchors, f"--body={body}", "--", title)
    if not (answer_id := json_field(out, "id")):
        return None
    with evt.ctx.s[ChatOrderState].mutate() as state:
        state.recent.append(
            RecordedChatOrder(answer_id=answer_id, normalized=normalized, recorded_at=at.astimezone(UTC).isoformat())
        )
    remember_answers(evt, [{"id": answer_id, "title": title, "body": body}])
    return answer_id, False, anchors


@on(
    Event.UserPromptSubmit,
    only_if=[CcNotesAvailable()],
    max_fires=None,
    tests={
        Input(
            prompt="ship all of those fixes and merge them",
            decide={"order": BinaryAnswer(p_yes=0.95, confidence=0.95)},
            commands={"cc-notes answer add": '{"id":"ord0001aaaa"}', "git rev-parse": "feat/x\n"},
        ): Warn(pattern=r"Recorded cc-notes answer `ord0001`\."),
        Input(
            prompt="what is the current build status?",
            decide={"order": BinaryAnswer(p_yes=0.05, confidence=0.95)},
        ): Allow(),
        Input(
            prompt="ship all of those fixes and merge them",
            state=[
                ChatOrderState(
                    seen_prompt=True,
                    recent=[
                        RecordedChatOrder(
                            answer_id="ord0001aaaa",
                            normalized="ship all of those fixes and merge them",
                            recorded_at=datetime.now(UTC).isoformat(),
                        )
                    ],
                )
            ],
            decide={"order": BinaryAnswer(p_yes=0.95, confidence=0.95)},
            commands={"cc-notes answer edit": '{"id":"ord0001aaaa"}'},
        ): Warn(pattern=r"Updated cc-notes answer `ord0001`\."),
        Input(
            prompt="",
            transcript=[
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "human"},
                        "prompt": "never force push to main",
                    },
                }
            ],
            decide={"order": BinaryAnswer(p_yes=0.95, confidence=0.95)},
            commands={"cc-notes answer add": '{"id":"qud0001aaaa"}', "git rev-parse": "feat/x\n"},
        ): Warn(pattern=r"Recorded cc-notes answer `qud0001`\."),
        Input(
            prompt="",
            transcript=[
                {
                    "type": "user",
                    "promptSource": "queued",
                    "message": {"role": "user", "content": "merge once green"},
                }
            ],
            decide={"order": BinaryAnswer(p_yes=0.95, confidence=0.95)},
            commands={"cc-notes answer add": '{"id":"qud0002aaaa"}', "git rev-parse": "feat/x\n"},
        ): Warn(pattern=r"Recorded cc-notes answer `qud0002`\."),
        Input(
            prompt="",
            transcript=[
                {
                    "type": "attachment",
                    "attachment": {
                        "type": "queued_command",
                        "commandMode": "prompt",
                        "origin": {"kind": "peer"},
                        "prompt": "ship all of those fixes and merge them",
                    },
                }
            ],
        ): Allow(),
        Input(prompt='<channel source="plugin:cc-inbox:channel">ship all of those fixes and merge them</channel>'): Allow(),
        Input(prompt='<cross-session-message from="lane">ship all of those fixes and merge them</cross-session-message>'): Allow(),
        Input(prompt="<task-notification><status>completed</status><result>ship all of those fixes and merge them</result></task-notification>"): Allow(),
        Input(prompt="<system-reminder>never merge without approval</system-reminder>"): Allow(),
        Input(prompt="Stop hook feedback:\nFix the failing test before stopping."): Allow(),
        Input(prompt="<command-name>/deploy</command-name>\n<command-args>prod</command-args>\nDeploy prod now"): Allow(),
        Input(prompt="<command-message>deploy</command-message>\n<command-name>/deploy</command-name>"): Allow(),
        Input(prompt="ship all of those fixes and merge them", env={"CLAUDE_JOB_DIR": "/tmp/job-1"}): Allow(),
        Input(prompt="ship all of those fixes and merge them", env={"CLAUDE_CODE_CHILD_SESSION": "1"}): Allow(),
        Input(prompt="ship all of those fixes and merge them", env={"CLAUDE_CODE_ENTRYPOINT": "sdk-cli"}): Allow(),
        Input(prompt="ship all of those fixes and merge them", agent_id="lane-1"): Allow(),
        Input(prompt='<pasted_content id="p1">ship all of those fixes and merge them</pasted_content id="p1">'): Allow(),
        Input(prompt="use ghp_" + "a" * 36 + " and ship it"): Allow(),
    },
)
def record_chat_orders(evt: UserPromptSubmitEvent) -> HookResult | None:
    if evt.is_subagent or reqenv.is_headless():
        return None
    events = evt.ctx.t.events
    state = evt.ctx.s.load(ChatOrderState)
    is_launch = (not state.seen_prompt) and _is_agent_launched(evt) and not _has_prior_user_turn(events)
    queued, new_uuids = _queued_owner_messages(events, state)
    with evt.ctx.s[ChatOrderState].mutate() as updated:
        updated.seen_prompt = True
        updated.scanned_count = len(events)
        if new_uuids:
            updated.seen_uuids.extend(new_uuids)
    candidates: dict[str, tuple[str, datetime]] = {}
    for text, at in queued:
        candidates[_normalize_chat_order(text)] = (text, at)
    if not is_launch:
        current = extract_owner_text(evt.user_prompt or "")
        if current and not SECRET_RE.search(current):
            candidates[_normalize_chat_order(current)] = (current, datetime.now(UTC))
    if not candidates:
        return None
    added: list[str] = []
    updated_ids: list[str] = []
    anchors: list[str] | None = None
    for text, at in candidates.values():
        if not is_chat_order(evt, text):
            continue
        if (recorded := _record_chat_order(evt, text, at, anchors)) is None:
            continue
        answer_id, edited, anchors = recorded
        (updated_ids if edited else added).append(answer_id)
    if not added and not updated_ids:
        return None
    return evt.warn(_chat_order_notice(added, updated_ids))


def current_answers(evt: BaseHookEvent, ids: list[str]) -> list[dict[str, Any]]:
    rows = {a["id"]: a for a in parse_answers(run_cc_notes(evt, "answer", "list", "--json", "--include-superseded"))}

    def heads(answer_id: str, visited: set[str]) -> list[dict[str, Any]]:
        if answer_id in visited or (row := rows.get(answer_id)) is None:
            return []
        visited.add(answer_id)
        if replacements := row.get("superseded_by"):
            return [head for by in replacements for head in heads(by, visited)]
        return [] if row.get("stale_at") else [row]

    current: dict[str, dict[str, Any]] = {}
    for answer_id in ids:
        for head in heads(answer_id, set()):
            current.pop(head["id"], None)
            current[head["id"]] = head
    return list(current.values())


def is_durable(answer: dict[str, Any]) -> bool:
    return "scope:durable" in (answer.get("tags") or [])


def restore_pointer(hidden: int) -> str:
    more = f"+{hidden} more. " if hidden else ""
    return f"{more}`cc-notes answer list --label scope:durable` lists them with their answers."


def restore_digest(answers: list[dict[str, Any]]) -> list[str]:
    durable = sorted(filter(is_durable, answers), key=lambda a: a.get("updated_at", ""), reverse=True)
    if not durable:
        return []
    reserved = utf8_len(RESTORE_ANSWERS_HEADER) + utf8_len(restore_pointer(len(durable))) + 2
    kept = fit_lines([title_line(a) for a in durable], COMPACT_ANSWER_BUDGET - reserved)
    return [RESTORE_ANSWERS_HEADER, *kept, restore_pointer(len(durable) - len(kept))]


def _restore_answers_digest(evt: BaseHookEvent) -> HookResult | None:
    clear_pending_compact(evt, answers=True)
    state = evt.ctx.s.load(SessionAnswers)
    ids = [aid for aid in state.lines if state.owners.get(aid, "main") == agent_key(evt)]
    if not ids or not (lines := restore_digest(current_answers(evt, ids))):
        return None
    return evt.warn(*lines)


@on(
    Event.SessionStart,
    only_if=[CompactResume(), CcNotesAvailable()],
    tests={
        Input(source="startup"): Allow(),
        Input(source="compact"): Allow(),
    },
)
def restore_answers_after_compact(evt: SessionStartEvent) -> HookResult | None:
    return _restore_answers_digest(evt)


@on(
    Event.UserPromptSubmit,
    only_if=[PendingCompactAnswers(), CcNotesAvailable()],
    tests={Input(prompt="continue"): Allow()},
)
def restore_answers_after_precompact(evt: UserPromptSubmitEvent) -> HookResult | None:
    return _restore_answers_digest(evt)
