
from __future__ import annotations

import contextvars
import hashlib
import json
import os
import re
import shutil
import subprocess
import threading
import time
from collections import OrderedDict
from collections.abc import Mapping, Sequence
from concurrent.futures import ThreadPoolExecutor
from contextlib import suppress
from datetime import datetime
from itertools import takewhile
from pathlib import Path
from typing import Any, NamedTuple
from zoneinfo import ZoneInfo

from captain_hook import BaseHookEvent, CommandLine, CustomCondition, HarnessOrigin, SessionSlot, UserPromptSubmitEvent, prompt_origin
from captain_hook.session import state_root
from captain_hook.state import SeenKeys
from captain_hook.util import reqenv
from captain_hook.util.paths import resolve_project_dir
from cc_transcript.models import AttachmentEvent, QueuedCommand, ToolResultBlock, UserEvent
from pydantic import BaseModel, Field

SESSION_TASK_CAP = 7
SESSION_ANSWER_CAP = 8
ANSWER_CANDIDATE_LIMIT = 12
RECENT_PROMPT_LIMIT = 20
SHINGLE_WORDS = 4
TEMPLATE_SHARE = 0.5
ANSWERS_SCOPE = "answers"
OWNER_PROMPT_ORIGINS = frozenset({"typed", "queued", "slack_dm"})
ANSWER_METADATA_PREFIXES = ("Question: ", "Options: ", "Notes: ", "Preview: ", "Time: ")
NUDGE_MAX_FIRES = 3
LLM_INPUT_CAP = 6000
NO_ANSWER = "none"
OPTION_DESCRIPTION_CAP = 1000
ANSWER_EXCERPT_CAP = 400
PICK_MESSAGE_CAP = 1000
COMPACT_DIGEST_BUDGET = 1200
PROMPT_ANSWER_BUDGET = 600
RULING_QUESTION_CAP = 80
RULING_WORDS_CAP = 240
PACIFIC = ZoneInfo("America/Los_Angeles")
ANSWER_READ_CACHE_SIZE = 128
ANSWER_READ_TTL = 600
DEFAULT_MATCH_POOL = 25
ANSWER_MATCH_LIMIT = 10
CCX_MATCH_TIMEOUT = 3
CC_NOTES_KEY_DOMAIN = "cc-notes.index.v1\x00"
CC_NOTES_KEY_LEN = 32
AUTHORITY_FILES = ("authority-v3.db", "authority-v3.db-wal")
STORAGE_KEY = "storage"

CHANNEL_BODY_RE = re.compile(
    r"\A\s*<channel\s+[^>]*>(?P<body>.*)</channel>\s*\Z",
    re.DOTALL,
)
STRIPPED_PROMPT_BLOCK_RE = re.compile(
    r"<(pasted_content|system-reminder)\b[^>]*>.*?</\1\b[^>]*>",
    re.DOTALL | re.IGNORECASE,
)
SYSTEM_REMINDER_BLOCK_RE = re.compile(
    r"<system-reminder\b[^>]*>.*?</system-reminder\b[^>]*>",
    re.DOTALL | re.IGNORECASE,
)
EXCLUDED_BLOCK_PREFIX_RE = re.compile(
    r"\A\s*<(?:pasted_content|system-reminder)\b",
    re.IGNORECASE,
)
SECRET_RE = re.compile(
    r"-----BEGIN [A-Z ]*PRIVATE KEY-----"
    r"|\b(?:sk|pk|rk)-[A-Za-z0-9_-]{20,}"
    r"|\bgh[pousr]_[A-Za-z0-9]{36,}"
    r"|\bxox[abprs]-[A-Za-z0-9-]{10,}"
    r"|\bAKIA[0-9A-Z]{16}\b"
    r"|\bAIza[0-9A-Za-z_-]{35}"
    r"|(?i:\b(?:password|passwd|secret|token|api[_-]?key)\s*[:=]\s*\S{8,})"
)

MAX_TITLE_BYTES = 256

RECORD_KINDS = ("note", "doc", "log", "task", "papercut")

CC_NOTES_SERVERS = frozenset({"cc-notes", "plugin_cc-notes_cc-notes", "user-cc-notes"})
MCP_TOOL_PREFIX = "mcp__plugin_cc-notes_cc-notes__"

type FileStamp = tuple[int, int, int] | None

ANSWER_READS: OrderedDict[tuple[str, tuple[FileStamp, ...], tuple[str, ...], int], str] = OrderedDict()
ANSWER_READS_LOCK = threading.Lock()


class SessionAnswers(BaseModel):
    lines: dict[str, str] = Field(default_factory=dict)
    owners: dict[str, str] = Field(default_factory=dict)


class RecentPrompt(BaseModel):
    session: str
    shingles: list[str]


class RecentPrompts(BaseModel):
    prompts: list[RecentPrompt] = Field(default_factory=list)


def agent_key(evt: BaseHookEvent) -> str:
    return evt.agent_id or "main"


def is_single_command(cl: CommandLine) -> bool:
    return len(cl.parts) == 1 and not cl.q.uses_redirect()


CC_NOTES_EXECUTABLES = frozenset({"cc-notes", "ccn"})
CC_NOTES_INSTALL_DIRS = (Path("/opt/homebrew/bin"), Path("/usr/local/bin"), Path.home() / ".local" / "bin")


CC_NOTES_TOOLS = frozenset(
    {
        "status", "relevant", "search", "show",
        "note_add",
        "answer_add", "answer_show", "answer_list", "answer_search",
        "log_add", "log_append",
        "papercut",
        "task_add",
        "ledger_show", "ledger_row_set", "ledger_row_list",
        "plan_add", "plan_comment",
    }
)

CC_NOTES_CLI_COMMANDS = frozenset(
    {
        "status", "relevant", "sync", "reconcile", "history", "search", "show", "blame",
        "attachment_get", "attachment_path", "local_list", "local_mark", "local_unmark",
        "note_add", "note_edit", "note_rm", "note_show", "note_list", "note_search",
        "note_review", "note_verify", "note_supersede", "note_expire",
        "doc_add", "doc_edit", "doc_rm", "doc_show", "doc_list", "doc_search",
        "doc_review", "doc_verify", "doc_supersede", "doc_expire",
        "answer_add", "answer_edit", "answer_rm", "answer_show", "answer_list", "answer_search", "answer_match",
        "answer_review", "answer_verify", "answer_supersede", "answer_expire",
        "log_add", "log_append", "log_edit", "log_rm", "log_show", "log_list", "log_search",
        "log_entry_list",
        "papercut", "papercut_list", "papercut_show",
        "task_add", "task_edit", "task_show", "task_list", "task_claim", "task_start",
        "task_done", "task_cancel", "task_comment", "task_dep", "task_undep", "task_ready",
        "task_stale", "task_backlog", "task_archived", "task_renew", "task_validate",
        "task_comment_list", "task_link", "task_unlink",
        "task_criterion_add", "task_criterion_rm", "task_criterion_list", "task_criterion_met",
        "task_criterion_failed", "task_criterion_pending", "task_criterion_script",
        "sprint_add", "sprint_edit", "sprint_show", "sprint_list", "sprint_activate",
        "sprint_cancel", "sprint_comment", "sprint_complete",
        "project_add", "project_edit", "project_show", "project_list", "project_activate",
        "project_archive", "project_cancel", "project_comment", "project_complete",
        "runbook_add", "runbook_edit", "runbook_rm", "runbook_show", "runbook_list",
        "runbook_search", "runbook_activate", "runbook_archive", "runbook_comment",
        "runbook_step_add", "runbook_step_edit", "runbook_step_rm", "runbook_step_move", "runbook_step_list",
        "runbook_run_start", "runbook_run_list", "runbook_run_show", "runbook_run_done",
        "runbook_run_skip", "runbook_run_fail", "runbook_run_finish",
        "ledger_add", "ledger_edit", "ledger_rm", "ledger_show", "ledger_list",
        "ledger_search", "ledger_activate", "ledger_archive", "ledger_comment", "ledger_sync",
        "ledger_row_set", "ledger_row_rm", "ledger_row_list",
        "investigation_open", "investigation_list", "investigation_show", "investigation_append",
        "investigation_entry_list",
        "investigation_finding_add", "investigation_finding_edit", "investigation_finding_clear",
        "investigation_finding_confirm", "investigation_finding_rm", "investigation_finding_list",
        "investigation_root_cause", "investigation_fix", "investigation_confirm",
        "investigation_exonerate", "investigation_abandon", "investigation_reopen",
        "investigation_edit", "investigation_search", "investigation_rm",
        "investigation_follow_up", "investigation_supersede",
        "plan_add", "plan_edit", "plan_rm", "plan_show", "plan_list", "plan_search",
        "plan_approve", "plan_start", "plan_reopen", "plan_done", "plan_abandon",
        "plan_comment", "plan_supersede",
    }
)

_MAX_DEPTH = 3

_TOOL_PATH_ALIASES: dict[tuple[str, ...], tuple[str, ...]] = {
    ("investigation", "add"): ("investigation", "open"),
    ("investigation", "history"): ("history",),
}


def _tool_name(tokens: list[str]) -> str:
    canon = [tok.replace("-", "_") for tok in tokens]
    for src, dst in _TOOL_PATH_ALIASES.items():
        if tuple(canon[: len(src)]) == src:
            canon = [*dst, *canon[len(src) :]]
            break
    return "_".join(canon)


def resolve_cli_tool(args: Sequence[str]) -> tuple[str, int] | None:
    tokens = list(takewhile(lambda arg: not arg.startswith("-"), args))
    return next(
        (
            (name, depth)
            for depth in range(min(len(tokens), _MAX_DEPTH), 0, -1)
            if (name := _tool_name(tokens[:depth])) in CC_NOTES_CLI_COMMANDS
        ),
        None,
    )


def mapped_tool(args: Sequence[str]) -> str | None:
    resolved = resolve_cli_tool(args)
    return resolved[0] if resolved and resolved[0] in CC_NOTES_TOOLS else None


def cc_notes_mcp_tool(tool_name: str | None) -> str | None:
    if not tool_name:
        return None
    if tool_name.startswith("mcp__"):
        match tool_name.split("__", 2):
            case ["mcp", server, tool] if server in CC_NOTES_SERVERS and tool:
                return tool
            case _:
                return None
    if tool_name.startswith("MCP:"):
        rest = tool_name[4:]
        for sep in (":", "/"):
            if sep in rest:
                server, tool = rest.split(sep, 1)
                return tool if server in CC_NOTES_SERVERS and tool else None
        return None
    if tool_name.startswith("user-cc-notes-"):
        tool = tool_name[len("user-cc-notes-") :]
        return tool if tool in CC_NOTES_TOOLS else None
    return None


class CcNotesMcpTool(CustomCondition):
    def __init__(self, *tools: str) -> None:
        self._tools = frozenset(tools)

    def check(self, evt: BaseHookEvent) -> bool:
        tool = cc_notes_mcp_tool(evt.tool_name)
        return tool is not None and (not self._tools or tool in self._tools)


def cc_notes_search_path() -> str:
    return os.pathsep.join([os.environ.get("PATH", ""), *map(str, CC_NOTES_INSTALL_DIRS)])


def cc_notes_installed() -> bool:
    return shutil.which("cc-notes", path=cc_notes_search_path()) is not None


def run_cc_notes(evt: BaseHookEvent, *args: str) -> str | None:
    return evt.ctx.call_cli(["cc-notes", *args], timeout=10, env={"PATH": cc_notes_search_path()}, throw=False)


def common_dir(start: Path) -> Path | None:
    for dot_git in (directory / ".git" for directory in (start, *start.parents)):
        if dot_git.is_dir():
            git = dot_git
        elif dot_git.is_file():
            git = (dot_git.parent / dot_git.read_text().removeprefix("gitdir:").strip()).resolve()
        else:
            continue
        return (git / (git / "commondir").read_text().strip()).resolve() if (git / "commondir").is_file() else git
    return None


def config_text(common: Path) -> str:
    try:
        return (common / "config").read_text(errors="replace")
    except OSError:
        return ""


def file_stamp(path: Path) -> FileStamp:
    try:
        info = path.stat()
    except OSError:
        return None
    return info.st_ino, info.st_mtime_ns, info.st_size


def target_repo(repo: str | Path | None = None) -> Path:
    return Path(repo) if repo else Path(resolve_project_dir() or reqenv.cwd()) / (reqenv.getenv("CCN_REPO") or "")


def cc_notes_home() -> Path:
    if home := reqenv.getenv("CC_NOTES_HOME"):
        return Path(home)
    return Path(reqenv.getenv("HOME") or Path.home()) / ".cc-notes"


def answer_corpus_dir(repo: Path) -> Path:
    anchor = (common_dir(repo) or repo).resolve()
    key = hashlib.sha256((CC_NOTES_KEY_DOMAIN + os.fspath(anchor)).encode()).hexdigest()[:CC_NOTES_KEY_LEN]
    return cc_notes_home() / "repos" / key / "answer-corpus"


def authority_stamp() -> tuple[str, tuple[FileStamp, ...]] | None:
    repo = target_repo()
    if (common := common_dir(repo)) is None or STORAGE_KEY in config_text(common).lower():
        return None
    authority = common / "cc-notes-managed"
    stamps = tuple(file_stamp(authority / name) for name in AUTHORITY_FILES)
    return None if stamps[0] is None else (os.fspath(authority), stamps)


def read_answers(evt: BaseHookEvent, *args: str) -> str | None:
    if (stamp := authority_stamp()) is None:
        return run_cc_notes(evt, *args)
    key = (*stamp, args, int(time.time() // ANSWER_READ_TTL))
    with ANSWER_READS_LOCK:
        if key in ANSWER_READS:
            ANSWER_READS.move_to_end(key)
            return ANSWER_READS[key]
    if (out := run_cc_notes(evt, *args)) is not None:
        with ANSWER_READS_LOCK:
            ANSWER_READS[key] = out
            while len(ANSWER_READS) > ANSWER_READ_CACHE_SIZE:
                ANSWER_READS.popitem(last=False)
    return out


def json_field(out: str | None, key: str) -> str:
    if not out or not out.strip():
        return ""
    try:
        parsed = json.loads(out)
    except json.JSONDecodeError:
        return ""
    return parsed.get(key, "") if isinstance(parsed, dict) else ""


def tool_output(evt: BaseHookEvent) -> str:
    response = getattr(evt, "tool_response", None)
    if not response:
        return ""
    return response if isinstance(response, str) else json.dumps(response, default=str)


def clamp_title(title: str, max_bytes: int = MAX_TITLE_BYTES) -> str:
    encoded = title.encode()
    if len(encoded) <= max_bytes:
        return title
    return encoded[:max_bytes].decode(errors="ignore")


def parse_relevant(out: str | None) -> list[dict[str, Any]]:
    if not out or not out.strip():
        return []
    try:
        parsed = json.loads(out)
    except json.JSONDecodeError:
        return []
    if not isinstance(parsed, list):
        return []
    return [e for e in parsed if well_shaped_entry(e)]


def entry_kind(entry: dict[str, Any]) -> str:
    kind = entry.get("kind")
    return kind if kind in ("doc", "log", "runbook", "investigation", "plan", "answer") else "note"


def entry_payload(entry: dict[str, Any]) -> dict[str, Any]:
    payload = entry.get(entry_kind(entry))
    return payload if isinstance(payload, dict) else {}


def well_shaped_entry(entry: Any) -> bool:
    if not isinstance(entry, dict):
        return False
    payload = entry.get(entry_kind(entry))
    return isinstance(payload, dict) and isinstance(payload.get("id"), str) and bool(payload["id"])


def parse_tasks(out: str | None) -> list[dict[str, Any]]:
    if not out or not out.strip():
        return []
    try:
        parsed = json.loads(out)
    except json.JSONDecodeError:
        return []
    if not isinstance(parsed, list):
        return []
    return [t for t in parsed if isinstance(t, dict)]


def parse_status(out: str | None) -> dict[str, Any]:
    if not out or not out.strip():
        return {}
    try:
        parsed = json.loads(out)
    except json.JSONDecodeError:
        return {}
    return parsed if isinstance(parsed, dict) else {}


def status_tasks(report: dict[str, Any], key: str) -> list[dict[str, Any]]:
    rows = report.get(key)
    if not isinstance(rows, list):
        return []
    return [t for t in rows if isinstance(t, dict)]


def stale_leases(report: dict[str, Any]) -> list[dict[str, Any]]:
    leases: list[dict[str, Any]] = []
    groups = report.get("in_progress")
    if not isinstance(groups, list):
        return leases
    for group in groups:
        if not isinstance(group, dict):
            continue
        tasks = group.get("tasks")
        if not isinstance(tasks, list):
            continue
        leases += [t for t in tasks if isinstance(t, dict) and t.get("stale")]
    return leases


def short_id(full: str) -> str:
    return full[:7]


def utf8_len(text: str) -> int:
    return len(text.encode())


def flat_clip(text: str, cap: int) -> str:
    flat = " ".join(text.split())
    return flat if len(flat) <= cap else flat[: cap - 1] + "…"


def fit_lines(lines: list[str], budget: int) -> list[str]:
    kept: list[str] = []
    for line in lines:
        if (budget := budget - utf8_len(line) - 1) < 0:
            break
        kept.append(line)
    return kept


def ids_match(a: str, b: str) -> bool:
    return a == b or a.startswith(b) or b.startswith(a)


def render_note_lines(entries: list[dict[str, Any]]) -> list[str]:
    dispatch = {
        "doc": render_doc_line,
        "log": render_log_line,
        "runbook": render_runbook_line,
        "investigation": render_investigation_line,
        "plan": render_plan_line,
        "answer": render_answer_line,
    }
    return [dispatch.get(entry_kind(e), render_note_line)(e) for e in entries]


def drift_suffix(payload: dict[str, Any]) -> str:
    parts = []
    if reason := payload.get("stale_reason"):
        parts.append(f"reason: {reason}")
    if commit := payload.get("verified_commit"):
        parts.append(f"diff against {short_id(commit)}")
    return f" ({'; '.join(parts)})" if parts else ""


def render_note_line(entry: dict[str, Any]) -> str:
    note = entry.get("note", {})
    reasons = ", ".join(entry.get("reasons", []))
    line = f"{short_id(note.get('id', ''))} {note.get('title', '')}"
    if reasons:
        line += f" ({reasons})"
    if drift := note.get("drift"):
        line += f" [{drift}]{drift_suffix(note)}"
    return line


def render_doc_line(entry: dict[str, Any]) -> str:
    doc = entry.get("doc", {})
    short = short_id(doc.get("id", ""))
    line = f"{short} {doc.get('title', '')}"
    if when := doc.get("when"):
        line += f" — when: {when}"
    if drift := doc.get("drift"):
        line += f" [{str(drift).lower()}]{drift_suffix(doc)}"
    if reasons := ", ".join(entry.get("reasons", [])):
        line += f" ({reasons})"
    line += f" — cc-notes doc show {short}"
    return line


def render_log_line(entry: dict[str, Any]) -> str:
    log = entry.get("log", {})
    short = short_id(log.get("id", ""))
    line = f"{short} {log.get('title', '')}"
    if reasons := ", ".join(entry.get("reasons", [])):
        line += f" ({reasons})"
    line += f" — cc-notes log show {short}"
    return line


def render_runbook_line(entry: dict[str, Any]) -> str:
    runbook = entry.get("runbook", {})
    short = short_id(runbook.get("id", ""))
    line = f"{short} {runbook.get('title', '')}"
    if reasons := ", ".join(entry.get("reasons", [])):
        line += f" ({reasons})"
    line += f" — cc-notes runbook show {short}"
    return line


def render_investigation_line(entry: dict[str, Any]) -> str:
    investigation = entry.get("investigation", {})
    short = short_id(investigation.get("id", ""))
    line = f"{short} {investigation.get('title', '')}"
    if status := investigation.get("status"):
        line += f" [{status}]"
    if reasons := ", ".join(entry.get("reasons", [])):
        line += f" ({reasons})"
    line += f" — cc-notes investigation show {short}"
    return line


def render_plan_line(entry: dict[str, Any]) -> str:
    plan = entry.get("plan", {})
    short = short_id(plan.get("id", ""))
    line = f"{short} {plan.get('title', '')}"
    if status := plan.get("status"):
        line += f" [{status}]"
    if reasons := ", ".join(entry.get("reasons", [])):
        line += f" ({reasons})"
    line += f" — cc-notes plan show {short}"
    return line


def answer_question(answer: dict[str, Any]) -> str:
    for line in answer.get("body", "").split("\n")[1:]:
        if line.startswith("Question: "):
            return line.removeprefix("Question: ")
    return answer.get("title", "")


def answer_body_text(answer: dict[str, Any]) -> str:
    chosen: list[str] = []
    for line in (answer.get("body") or "").split("\n"):
        if line.startswith(ANSWER_METADATA_PREFIXES):
            break
        chosen.append(line)
    return "\n".join(chosen)


def answer_notes(answer: dict[str, Any]) -> str:
    for line in (answer.get("body") or "").split("\n")[1:]:
        if line.startswith("Notes: "):
            return line.removeprefix("Notes: ").strip()
    return ""


def answer_text(answer: dict[str, Any]) -> str:
    return " / ".join(answer_body_text(answer).split("\n"))


class OwnerPrompt(NamedTuple):
    origin: str
    text: str
    query: str


def _slack_dm_text(raw: str) -> str:
    if not (match := CHANNEL_BODY_RE.match(raw)):
        return ""
    payload = json.loads(match.group("body"))
    text = payload.get("text")
    return text.strip() if isinstance(text, str) else ""


def clean_owner_words(raw: str) -> str:
    cleaned = STRIPPED_PROMPT_BLOCK_RE.sub("", raw).strip()
    if not cleaned or EXCLUDED_BLOCK_PREFIX_RE.match(cleaned):
        return ""
    return cleaned


def _source_raw_text(source: str | UserEvent | AttachmentEvent) -> str:
    match source:
        case str():
            return source
        case UserEvent():
            return source.text
        case AttachmentEvent():
            return source.detail.prompt or "" if isinstance(source.detail, QueuedCommand) else ""
    return ""


def is_user_prompt_row(event: Any) -> bool:
    return (
        isinstance(event, UserEvent)
        and not event.meta.is_meta
        and not event.meta.is_sidechain
        and not event.meta.is_compact_summary
        and not event.is_agent_injected
        and not event.mcp_meta
        and event.prompt_source != "system"
        and event.source_tool_use_id is None
        and not any(isinstance(b, ToolResultBlock) for b in event.blocks)
    )


def first_user_prompt_index(events: Sequence[Any], *, window_start: int = 0) -> int | None:
    if window_start > 0:
        return None
    return next((i for i, event in enumerate(events) if is_user_prompt_row(event)), None)


def owner_prompt_origin(
    source: str | UserEvent | AttachmentEvent,
    *,
    first: bool = False,
    has_root: bool = False,
    harness: HarnessOrigin | None = None,
) -> str | None:
    origin = prompt_origin(source, first=first, has_root=has_root, harness=harness)
    if harness is not None and harness.via == "payload" and harness.kind in ("extension", "rpc") and origin != "slack_dm":
        return None
    return origin if origin in OWNER_PROMPT_ORIGINS else None


def prompt_match_text(raw: str) -> str:
    if prompt_origin(raw) == "slack_dm":
        return _slack_dm_text(raw)
    return clean_owner_words(raw)


def _find_prompt_row(
    events: Sequence[Any],
    raw: str,
    prompt_id: str | None,
) -> tuple[int, UserEvent] | None:
    target = normalize_owner_text(prompt_match_text(raw))
    if not target:
        return None
    if prompt_id:
        for idx, event in enumerate(events):
            if (
                isinstance(event, UserEvent)
                and event.prompt_id == prompt_id
                and normalize_owner_text(prompt_match_text(event.text)) == target
            ):
                return idx, event
        return None
    for idx in range(len(events) - 1, -1, -1):
        event = events[idx]
        if isinstance(event, UserEvent) and normalize_owner_text(prompt_match_text(event.text)) == target:
            return idx, event
    return None


def owner_prompt_for_event(
    evt: UserPromptSubmitEvent,
    *,
    first: bool | None = None,
    read_transcript: bool = True,
) -> OwnerPrompt | None:
    raw = evt.user_prompt or ""
    has_root = evt.ctx.root_transcript is not None
    source: str | UserEvent = raw
    if read_transcript:
        events = evt.ctx.t.events
        first_idx = first_user_prompt_index(events, window_start=evt.ctx.window_start)
        if (found := _find_prompt_row(events, raw, evt._raw.get("prompt_id"))) is not None:
            row_idx, source = found
            is_first = evt.ctx.window_start == 0 and (first_idx is None or row_idx <= first_idx)
        else:
            is_first = evt.ctx.window_start == 0 and first_idx is None
    else:
        is_first = bool(first)
    if not (origin := owner_prompt_origin(source, first=is_first, has_root=has_root, harness=evt.harness_origin)):
        return None
    if origin == "slack_dm":
        return OwnerPrompt(origin, text, text) if (text := _slack_dm_text(raw)) else None
    return OwnerPrompt(origin, cleaned, raw) if (cleaned := clean_owner_words(raw)) else None


def extract_owner_text(
    source: str | UserEvent | AttachmentEvent,
    *,
    first: bool = False,
    has_root: bool = False,
) -> str:
    if not isinstance(source, (str, UserEvent, AttachmentEvent)):
        return ""
    if not (origin := owner_prompt_origin(source, first=first, has_root=has_root)):
        return ""
    raw = _source_raw_text(source)
    if origin == "slack_dm":
        return _slack_dm_text(raw)
    return clean_owner_words(raw)


def local_timestamp(at: datetime) -> str:
    local = at.astimezone()
    zone = local.strftime("%Z") or local.strftime("%z")
    return f"{local:%Y-%m-%d %H:%M} {zone}"


def normalize_owner_text(text: str) -> str:
    return " ".join(text.lower().split())


def normalize_question_answer(raw_answer: object, options: Sequence[Mapping[str, Any]]) -> str | None:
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


def pick_message(text: str) -> str:
    return flat_clip(SYSTEM_REMINDER_BLOCK_RE.sub("", text), PICK_MESSAGE_CAP)


def _duplicates_recorded(question: str, recorded: str) -> bool:
    q = " ".join(question.split())
    r = " ".join(recorded.split())
    if not q or not r:
        return False
    if q.casefold() == r.casefold():
        return True
    _, sep, chat = q.partition(", chat: ")
    chat = chat.removesuffix("…")
    return bool(sep) and bool(chat) and (r.casefold().startswith(chat.casefold()) or chat.casefold().startswith(r.casefold()))


def answer_option_text(answer: dict[str, Any]) -> str:
    question = answer_question(answer)
    if retrieval := (answer.get("retrieval_text") or "").strip():
        recorded = " ".join(retrieval.split())
    else:
        recorded = flat_clip(answer_text(answer), ANSWER_EXCERPT_CAP)
    if _duplicates_recorded(question, recorded):
        return flat_clip(f"Recorded answer: {recorded}", OPTION_DESCRIPTION_CAP)
    return flat_clip(f"Question it settled: {question} | Recorded answer: {recorded}", OPTION_DESCRIPTION_CAP)


def answer_options(answers: list[dict[str, Any]], none: str) -> dict[str, str | None]:
    return {NO_ANSWER: none, **{a["id"]: answer_option_text(a) for a in answers}}


def answer_line(answer: dict[str, Any]) -> str:
    return f"{short_id(answer.get('id', ''))} {answer_question(answer)} → {answer_text(answer)}"


def ruling_line(answer: dict[str, Any]) -> str:
    body = answer.get("body", "")
    said = next((line.removeprefix("Time: ") for line in body.split("\n") if line.startswith("Time: ")), None)
    updated = answer.get("updated_at")
    when = said or (f"{datetime.fromisoformat(updated).astimezone(PACIFIC):%Y-%m-%d %H:%M %Z}" if updated else "")
    asked = "" if said is not None or "source:chat" in answer.get("tags", []) else f"{flat_clip(answer_question(answer), RULING_QUESTION_CAP)} → "
    return f"{short_id(answer['id'])}{f' {when}' if when else ''} {asked}{flat_clip(answer_text(answer), RULING_WORDS_CAP)}"


def render_answer_line(entry: dict[str, Any]) -> str:
    answer = entry.get("answer", {})
    line = answer_line(answer)
    if drift := answer.get("drift"):
        line += f" [{drift}]{drift_suffix(answer)}"
    if reasons := ", ".join(entry.get("reasons", [])):
        line += f" ({reasons})"
    return line


def parse_answers(out: str | None) -> list[dict[str, Any]]:
    return [a for a in parse_tasks(out) if isinstance(a.get("id"), str) and a["id"]]


def _parse_answer(raw: str | None, answer_id: str) -> dict[str, Any] | None:
    if not raw or not raw.strip():
        return None
    try:
        parsed = json.loads(raw)
    except json.JSONDecodeError:
        return None
    return parsed if isinstance(parsed, dict) and parsed.get("id") == answer_id else None


def current_answers(evt: BaseHookEvent, ids: list[str]) -> list[dict[str, Any]]:
    if not ids:
        return []
    rows: dict[str, dict[str, Any] | None] = {}

    def fetch(answer_id: str) -> dict[str, Any] | None:
        return _parse_answer(run_cc_notes(evt, "answer", "show", answer_id, "--json"), answer_id)

    frontier = list(dict.fromkeys(ids))
    while frontier:
        if len(frontier) == 1:
            rows[frontier[0]] = fetch(frontier[0])
        else:
            with ThreadPoolExecutor(max_workers=min(len(frontier), 8)) as pool:
                futures = {aid: pool.submit(contextvars.copy_context().run, fetch, aid) for aid in frontier}
                for aid, future in futures.items():
                    rows[aid] = future.result()
        next_ids: list[str] = []
        for aid in frontier:
            row = rows[aid]
            if row is None or row.get("deleted"):
                continue
            for nxt in row.get("live_head") or row.get("superseded_by") or ():
                if isinstance(nxt, str) and nxt and nxt not in rows:
                    next_ids.append(nxt)
        frontier = list(dict.fromkeys(next_ids))

    def heads(answer_id: str, visited: set[str]) -> list[dict[str, Any]]:
        if answer_id in visited or (row := rows.get(answer_id)) is None or row.get("deleted"):
            return []
        visited.add(answer_id)
        if replacements := row.get("live_head") or row.get("superseded_by"):
            return [head for by in replacements for head in heads(by, visited)]
        return [] if row.get("stale_at") else [row]

    current: dict[str, dict[str, Any]] = {}
    for answer_id in ids:
        for head in heads(answer_id, set()):
            current.pop(head["id"], None)
            current[head["id"]] = head
    return list(current.values())


def current_branch(evt: BaseHookEvent) -> str:
    branch = (evt.ctx.git("rev-parse", "--abbrev-ref", "HEAD") or "").strip()
    return "" if branch == "HEAD" else branch


def durable_answers(evt: BaseHookEvent, *anchors: str) -> list[dict[str, Any]]:
    out = read_answers(evt, "answer", "list", "--json", "--label", "scope:durable", *anchors, "--limit", str(ANSWER_CANDIDATE_LIMIT))
    return [a for a in parse_answers(out) if not a.get("stale_at")]


def trunk_branch(evt: BaseHookEvent) -> str:
    if remote := (evt.ctx.git("symbolic-ref", "--short", "refs/remotes/origin/HEAD") or "").strip():
        return remote.removeprefix("origin/")
    return next((name for name in ("main", "master") if evt.ctx.git("rev-parse", "--verify", "--quiet", f"refs/heads/{name}")), "")


def branch_answers(evt: BaseHookEvent) -> list[dict[str, Any]]:
    branch = current_branch(evt)
    return durable_answers(evt, "--branch", branch) if branch and branch != trunk_branch(evt) else []


def recent_prompts() -> SessionSlot[RecentPrompts]:
    return SessionSlot(state_root() / "cc-notes", RecentPrompts)


def prompt_shingles(text: str) -> set[str]:
    words = text[:LLM_INPUT_CAP].lower().split()
    return {
        hashlib.blake2b(" ".join(words[i : i + SHINGLE_WORDS]).encode(), digest_size=4).hexdigest()
        for i in range(len(words) - SHINGLE_WORDS + 1)
    }


def repeats_another_session(evt: BaseHookEvent, shingles: set[str], prompts: list[RecentPrompt]) -> bool:
    return bool(shingles) and any(
        p.session != evt.session_id and len(shingles.intersection(p.shingles)) >= TEMPLATE_SHARE * len(shingles) for p in prompts
    )


def repeats_recent_prompts(evt: BaseHookEvent, text: str) -> bool:
    return repeats_another_session(evt, prompt_shingles(text), recent_prompts().get(RecentPrompts()).prompts)


def remember_first_prompt(evt: BaseHookEvent, text: str) -> bool:
    shingles = prompt_shingles(text)
    with recent_prompts().mutate() as state:
        repeated = repeats_another_session(evt, shingles, state.prompts)
        state.prompts = [*state.prompts, RecentPrompt(session=evt.session_id, shingles=sorted(shingles))][-RECENT_PROMPT_LIMIT:]
    return repeated


def build_answer_index(repo: str | Path | None = None, *, env: dict[str, str] | None = None) -> None:
    resolved = target_repo(repo)
    argv = [
        "ccx",
        "code",
        "match-answers",
        "--build-only",
        "--repo",
        os.fspath(resolved),
        "--corpus-dir",
        os.fspath(answer_corpus_dir(resolved)),
        "--label",
        "scope:durable",
    ]
    proc_env = os.environ | {"PATH": cc_notes_search_path()} | (env or {})
    with suppress(OSError):
        subprocess.Popen(
            argv,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            start_new_session=True,
            env=proc_env,
        )


def ccx_match_answers(query: str, repo: Path, pool: int, *, env: dict[str, str] | None = None) -> list[dict[str, Any]]:
    argv = [
        "ccx",
        "code",
        "match-answers",
        "--json-session",
        "--no-build",
        "--repo",
        os.fspath(repo),
        "--corpus-dir",
        os.fspath(answer_corpus_dir(repo)),
        "--label",
        "scope:durable",
        "-k",
        str(pool),
    ]
    proc_env = os.environ | {"PATH": cc_notes_search_path()} | (env or {})
    try:
        proc = subprocess.Popen(
            argv,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            text=True,
            env=proc_env,
        )
    except OSError:
        return []
    timer = threading.Timer(CCX_MATCH_TIMEOUT, proc.kill)
    timer.start()
    try:
        ready_line = proc.stdout.readline()
        if not ready_line:
            return []
        ready = json.loads(ready_line)
        if not isinstance(ready, dict) or ready.get("type") != "ready":
            return []
        proc.stdin.write(json.dumps({"type": "query", "query": query}) + "\n")
        proc.stdin.flush()
        proc.stdin.close()
        result_line = proc.stdout.readline()
        if not result_line:
            return []
        frame = json.loads(result_line)
    except (OSError, json.JSONDecodeError):
        return []
    finally:
        timer.cancel()
        with suppress(OSError):
            proc.stdin.close()
        proc.stdout.close()
        if proc.poll() is None:
            proc.kill()
        proc.wait()
    if not isinstance(frame, dict) or frame.get("type") != "result":
        return []
    answers = frame.get("answers")
    if not isinstance(answers, list):
        return []
    return [a for a in answers if isinstance(a, dict) and isinstance(a.get("id"), str) and a["id"]]


def _show_answer(
    evt: BaseHookEvent,
    answer_id: str,
    *,
    repo: str | None = None,
    timeout: int | None = None,
    env: dict[str, str] | None = None,
) -> dict[str, Any] | None:
    if repo is None and timeout is None and env is None:
        raw = read_answers(evt, "answer", "show", answer_id, "--json")
    else:
        argv = [
            "cc-notes",
            *(("--repo", repo) if repo else ()),
            "answer",
            "show",
            answer_id,
            "--json",
        ]
        raw = evt.ctx.call_cli(argv, timeout=timeout or 10, env=env or {"PATH": cc_notes_search_path()}, throw=False)
    return _parse_answer(raw, answer_id)


def _hydrate_dense_answers(
    evt: BaseHookEvent,
    answers: list[dict[str, Any]],
    *,
    repo: str | None = None,
    timeout: int | None = None,
    env: dict[str, str] | None = None,
) -> list[dict[str, Any]]:
    missing = [a for a in answers if not (a.get("retrieval_text") or "").strip()]
    if not missing:
        return answers
    if len(missing) == 1:
        hydrated = {missing[0]["id"]: _show_answer(evt, missing[0]["id"], repo=repo, timeout=timeout, env=env)}
    else:
        with ThreadPoolExecutor(max_workers=len(missing)) as pool:
            futures = {
                a["id"]: pool.submit(
                    contextvars.copy_context().run,
                    _show_answer,
                    evt,
                    a["id"],
                    repo=repo,
                    timeout=timeout,
                    env=env,
                )
                for a in missing
            }
            hydrated = {aid: future.result() for aid, future in futures.items()}
    return [hydrated.get(a["id"]) or a for a in answers]


def match_answer_pool(
    evt: BaseHookEvent,
    text: str,
    *,
    repo: str | None = None,
    limit: int | None = None,
    timeout: int | None = None,
    env: dict[str, str] | None = None,
) -> list[dict[str, Any]]:
    query = text[:LLM_INPUT_CAP]
    if not query.strip():
        return []
    if repo is None and limit is None and timeout is None and env is None:
        raw = read_answers(evt, "answer", "match", "--json", "--label", "scope:durable", "--limit", str(ANSWER_MATCH_LIMIT), "--", query)
    else:
        argv = [
            "cc-notes",
            "answer",
            "match",
            "--json",
            "--label",
            "scope:durable",
            *(("--limit", str(limit)) if limit is not None else ()),
            *(("--repo", repo) if repo else ()),
            "--",
            query,
        ]
        raw = evt.ctx.call_cli(argv, timeout=timeout or 10, env=env or {"PATH": cc_notes_search_path()}, throw=False)
    bm25 = parse_answers(raw)
    dense = ccx_match_answers(query, target_repo(repo), limit or DEFAULT_MATCH_POOL, env=env)
    seen: set[str] = set()
    pooled: list[dict[str, Any]] = []
    for answer in bm25:
        aid = answer["id"]
        if aid in seen:
            continue
        seen.add(aid)
        pooled.append(answer)
    dense_only: list[dict[str, Any]] = []
    for answer in dense:
        aid = answer["id"]
        if aid in seen:
            continue
        seen.add(aid)
        dense_only.append(answer)
    if dense_only:
        pooled.extend(_hydrate_dense_answers(evt, dense_only, repo=repo, timeout=timeout, env=env))
    return pooled


def matched_answers(evt: BaseHookEvent, text: str) -> list[dict[str, Any]]:
    return match_answer_pool(evt, text)


def seen_answer_ids(evt: BaseHookEvent) -> set[str]:
    return set(evt.ctx.s.load(SeenKeys).seen.get(ANSWERS_SCOPE, []))


def unseen_answers(evt: BaseHookEvent, answers: list[dict[str, Any]]) -> list[dict[str, Any]]:
    seen = seen_answer_ids(evt)
    return [a for a in answers if a["id"] not in seen]


def drop_prompt_capture(prompt: str, answers: list[dict[str, Any]]) -> list[dict[str, Any]]:
    if not (own := normalize_owner_text(clean_owner_words(prompt))):
        return answers
    return [a for a in answers if normalize_owner_text(answer_body_text(a)) != own]


def remember_answers(evt: BaseHookEvent, answers: list[dict[str, Any]]) -> list[str]:
    return remember_answer_lines(evt, {a["id"]: answer_line(a) for a in answers})


def keep_session_answers(evt: BaseHookEvent, answers: list[dict[str, Any]]) -> None:
    with evt.ctx.s[SessionAnswers].mutate() as state:
        state.lines.update({a["id"]: answer_line(a) for a in answers})
        state.owners.update(dict.fromkeys((a["id"] for a in answers), agent_key(evt)))


def remember_answer_lines(evt: BaseHookEvent, lines: dict[str, str]) -> list[str]:
    fresh = {aid: lines[aid] for aid in evt.ctx.s.unseen(list(lines), scope=ANSWERS_SCOPE)}
    with evt.ctx.s[SessionAnswers].mutate() as state:
        state.lines.update(fresh)
        state.owners.update(dict.fromkeys(fresh, agent_key(evt)))
    return list(fresh.values())


def filter_drifted(entries: list[dict[str, Any]]) -> list[dict[str, Any]]:
    return [e for e in entries if entry_payload(e).get("drift")]


def render_task_line(task: dict[str, Any]) -> str:
    line = f"{short_id(task.get('id', ''))} {task.get('status', '')} {task.get('title', '')}"
    if assignee := task.get("assignee"):
        line += f" @{assignee}"
    return line


def dedup_tasks(tasks: list[dict[str, Any]]) -> list[dict[str, Any]]:
    seen: set[str] = set()
    out: list[dict[str, Any]] = []
    for task in tasks:
        tid = task.get("id")
        if tid:
            if tid in seen:
                continue
            seen.add(tid)
        out.append(task)
    return out


def cap_lines(lines: list[str], cap: int, more_tail: str) -> list[str]:
    if not lines:
        return []
    capped = lines[:cap]
    if (extra := len(lines) - cap) > 0:
        capped.append(f"+{extra} more — {more_tail}")
    return capped


def repo_root(path: str) -> str | None:
    resolved = Path(path).expanduser().resolve()
    return next((str(d) for d in (resolved, *resolved.parents) if (d / ".git").exists()), None)


def git_relative(target: str, root: str) -> str | None:
    parent = os.path.realpath(os.path.dirname(target))
    if not os.path.isdir(parent):
        return None
    parts: list[str] = []
    here = parent
    while not os.path.samefile(here, root):
        up = os.path.dirname(here)
        if up == here:
            return None
        parts.append(_entry_name(up, os.path.basename(here)))
        here = up
    return "/".join([*reversed(parts), _entry_name(parent, os.path.basename(target))])


def _entry_name(directory: str, name: str) -> str:
    try:
        want = os.lstat(os.path.join(directory, name))
        entries = os.listdir(directory)
    except OSError:
        return name
    if name in entries:
        return name
    for entry in entries:
        found = os.lstat(os.path.join(directory, entry))
        if (found.st_dev, found.st_ino) == (want.st_dev, want.st_ino):
            return entry
    return name


def in_cc_pool_memory(path: Path) -> bool:
    return ".cc-pool" in path.parts and path.parent.name == "memory"


def record_command(kind: str) -> str:
    return "cc-notes papercut" if kind == "papercut" else f"cc-notes {kind} add"


def render_steal_line(task: dict[str, Any]) -> str:
    reclaim = f"cc-notes task claim {short_id(task.get('id', ''))} --steal"
    return f"{render_task_line(task)} — lease expired, {reclaim}"


class AnswerFileSurfacing(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        try:
            value = evt.ctx.git("config", "--type=bool", "--get", "cc-notes.answers.fileSurfacing")
        except (OSError, subprocess.SubprocessError):
            return False
        return (value or "").strip() == "true"


class CcNotesAvailable(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        return cc_notes_installed()


class CcNotesMissing(CustomCondition):

    def check(self, evt: BaseHookEvent) -> bool:
        return not cc_notes_installed()
