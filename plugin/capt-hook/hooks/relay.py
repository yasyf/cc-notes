from __future__ import annotations

import contextvars
import json
import os
import shlex
from collections.abc import Iterator, Mapping
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

from captain_hook import (
    Allow,
    BaseHookEvent,
    CustomCondition,
    Event,
    FileFixture,
    FromSubagent,
    HookResult,
    Input,
    Or,
    Runs,
    Tool,
    Warn,
    on,
)
from captain_hook.bindings import Literal, Token, dequote, segments, skip_double, skip_group, tokens
from captain_hook.cmd import Call, Cmd
from captain_hook.util import reqenv
from spawnllm import Label, LabelAnswer

from .answers import NO_ANSWER_OPTION, PROMPT_ANSWER_INSTRUCTIONS
from .common import (
    NO_ANSWER,
    answer_options,
    cc_notes_search_path,
    match_answer_pool,
    pick_message,
    remember_answer_lines,
    ruling_line,
    seen_answer_ids,
    utf8_len,
)

RELAY_POOL = 10
RELAY_MATCH_TIMEOUT = 2
RELAY_HEADER_SCOPE = "relay-header"
RELAY_NOTICE_BUDGET = 600
RELAY_FOLLOWUP_BUDGET = 420
RELAY_HEADER_LEAD = (
    "Before relaying what the owner wants, check his recorded answers that bear on this message and pass on his words, "
    "never your framing."
)
RELAY_HEADER = f"{RELAY_HEADER_LEAD} `cc-notes answer show <id>` reads one:"
RELAY_PICK_QUESTION = PROMPT_ANSWER_INSTRUCTIONS
CCU_RELAY_VERBS = frozenset({"steer", "ask", "decide", "task"})
CCU_MCP_SERVERS = frozenset({"ccu", "plugin_ccu_ccu", "user-ccu"})
REDIRECT_OPS = frozenset({"<", ">", ">>", "<<<", "&>"})
HEREDOC_OPS = frozenset({"<<", "<<-"})
STOP_OPS = frozenset({";", "&&", "||", "|", "|&", "&", "\n"})
SLOWER_RULING = json.dumps(
    [
        {
            "id": "02550b0f0d8e7c39149df307059edb3a5a601985",
            "title": "2026-12-08 21:55 PST, chat: if ite slower we still want it as an option",
            "body": "if ite slower we still want it as an option kist witj its cost\nTime: 2026-12-08 21:55 PST",
            "tags": ["from:owner", "scope:durable", "source:chat"],
            "updated_at": "2026-12-09T05:55:33Z",
        },
        {
            "id": "1882534af63ebc238761e76d7308ad31def2042c",
            "title": "Fleet replica restart loop (replay slower than the writer): how to fix?",
            "body": "re-seed from the bucket snapshot plus the log since",
            "tags": ["from:owner", "scope:durable", "source:askuserquestion"],
            "updated_at": "2026-11-20T03:02:28Z",
        },
    ]
)
OTHER_RULING = json.dumps(
    [
        {
            "id": "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",
            "title": "2026-12-08 18:00 PST, chat: keep the retry loop bounded",
            "body": "keep the retry loop bounded to three tries\nTime: 2026-12-08 18:00 PST",
            "tags": ["from:owner", "scope:durable", "source:chat"],
            "updated_at": "2026-12-09T02:00:00Z",
        }
    ]
)
SLOWER_FIRES = r"(?s)`cc-notes answer show <id>`[^\n]*\n```\n02550b0 2026-12-08 21:55 PST if ite slower[^\n]*\n```$"
SLOWER_CLOSE = {"answer": LabelAnswer(choice="02550b0f0d8e7c39149df307059edb3a5a601985", probabilities={"02550b0f0d8e7c39149df307059edb3a5a601985": 0.9}, confidence=0.9)}
NONE_CLOSE = {"answer": LabelAnswer(choice=NO_ANSWER, probabilities={NO_ANSWER: 0.9}, confidence=0.9)}
MATCH_ARGV_BASE = f"cc-notes answer match --json --label scope:durable --limit {RELAY_POOL}"
MATCH_ARGV = f"{MATCH_ARGV_BASE} --"
INLINE_REPO_ENV = {"CCN_REPO": "/nonexistent"}


def doc_strings(node: object) -> Iterator[str]:
    match node:
        case str():
            yield node
        case dict():
            for value in node.values():
                yield from doc_strings(value)
        case list():
            for item in node:
                yield from doc_strings(item)


def relay_header(repo: str | None) -> str:
    if not repo:
        return RELAY_HEADER
    return f"{RELAY_HEADER_LEAD} `cc-notes --repo {shlex.quote(repo)} answer show <id>` reads one:"


def _clip_utf8(text: str, max_bytes: int) -> str:
    if max_bytes <= 0:
        return ""
    if utf8_len(text) <= max_bytes:
        return text
    ellipsis = "…"
    ell_bytes = utf8_len(ellipsis)
    if max_bytes <= ell_bytes:
        return text.encode()[:max_bytes].decode(errors="ignore")
    return text.encode()[: max_bytes - ell_bytes].decode(errors="ignore").rstrip() + ellipsis


def relay_notice_header(evt: BaseHookEvent, repo: str | None) -> tuple[str | None, int]:
    first = evt.ctx.s.once("header", scope=RELAY_HEADER_SCOPE)
    repo_first = bool(repo) and evt.ctx.s.once(f"repo:{repo}", scope=RELAY_HEADER_SCOPE)
    if first:
        return relay_header(repo), RELAY_NOTICE_BUDGET
    if repo_first and repo:
        return f"`cc-notes --repo {shlex.quote(repo)} answer show <id>`:", RELAY_FOLLOWUP_BUDGET
    return None, RELAY_FOLLOWUP_BUDGET


def format_relay_notice(header: str | None, line: str, budget: int) -> tuple[str, ...]:
    fence_overhead = 8
    if header is not None:
        header_cap = max(0, budget - fence_overhead - 1 - 64)
        if utf8_len(header) > header_cap:
            header = _clip_utf8(header, header_cap)
        line_budget = budget - utf8_len(header) - 1 - fence_overhead
        return (header, "```", _clip_utf8(line, line_budget), "```")
    return ("```", _clip_utf8(line, budget - fence_overhead), "```")


def configured_repos() -> tuple[str, ...]:
    raw = reqenv.getenv("HOOKS_CCN_REPOS")
    if not raw:
        return ()
    return tuple(dict.fromkeys(part for part in raw.split(os.pathsep) if part))


def resolve_path(raw: str, cwd: Path | None, evt_cwd: Path | None) -> Path:
    path = Path.home() / raw[2:] if raw.startswith("~/") else Path(raw)
    if path.is_absolute():
        return path.resolve()
    base = cwd or evt_cwd or reqenv.cwd()
    return (base / path).resolve()


def literal_word(raw: str) -> str | None:
    parts = segments(raw)
    if parts is None or not all(isinstance(part, Literal) for part in parts):
        return None
    return "".join(part.text for part in parts)


def has_command_sub(tok: str) -> bool:
    i, quoted = 0, False
    while i < len(tok):
        ch = tok[i]
        if ch == "\\" and i + 1 < len(tok) and (not quoted or tok[i + 1] in '\\"$`'):
            i += 2
        elif ch == "'" and not quoted:
            end = tok.find("'", i + 1)
            i = len(tok) if end < 0 else end + 1
        elif ch == '"':
            quoted = not quoted
            i += 1
        elif tok.startswith("$(", i):
            return True
        else:
            i += 1
    return False


def substitution_inner(tok: str) -> str | None:
    if tok.startswith('"'):
        if skip_double(tok, 0) != len(tok):
            return None
        inner = tok[1:-1]
    else:
        inner = tok
    if not inner.startswith("$(") or not inner.endswith(")"):
        return None
    if skip_group(inner, 1, "(", ")") != len(inner):
        return None
    return inner[2:-1]


def cat_substitution_path(tok: str) -> str | None:
    inner = substitution_inner(tok)
    if inner is None or (parsed := Cmd.parse(inner)) is None:
        return None
    calls = parsed.calls()
    if len(calls) != 1:
        return None
    sub = calls[0]
    if sub.name != "cat" or sub.wrappers or sub.source.env or sub.redirects or len(sub.command.words) != 2:
        return None
    target = sub.command.words[1].value
    return target if target and not target.startswith("-") else None


def heredoc_bodies(script: str) -> dict[int, str]:
    bodies: dict[int, str] = {}
    pending: list[tuple[int, str, bool]] = []
    for tok in tokens(script):
        if tok.operator and tok.raw in HEREDOC_OPS:
            delim = script[tok.start + len(tok.raw) : tok.end].lstrip(" \t")
            pending.append((tok.start, dequote(delim), tok.raw == "<<-"))
        elif tok.operator and tok.raw == "\n" and pending:
            pos = tok.end
            for op_start, terminator, strip_tabs in pending:
                lines: list[str] = []
                while pos < len(script):
                    nl = script.find("\n", pos)
                    line = script[pos:] if nl < 0 else script[pos:nl]
                    pos = len(script) if nl < 0 else nl + 1
                    text = line.lstrip("\t") if strip_tabs else line
                    if text == terminator:
                        break
                    lines.append(text)
                bodies[op_start] = "\n".join(lines)
            pending.clear()
    return bodies


def local_char_offset(text: str, base_byte: int, byte_offset: int) -> int:
    rel = byte_offset - base_byte
    return rel if text.isascii() else len(text.encode()[:rel].decode(errors="ignore"))


def heredoc_writes(cmd: Cmd, target_call: Call, evt_cwd: Path | None) -> dict[Path, str]:
    if target_call.occurrence.host is not None:
        return {}
    bodies = heredoc_bodies(cmd.raw)
    if not bodies:
        return {}
    writes: dict[Path, str] = {}
    for call in cmd.calls():
        if call.occurrence.host is not None or call.occurrence.index >= target_call.occurrence.index:
            continue
        if call.source.span is None:
            continue
        start = cmd.char_offset(call.source.span[0])
        end = start + len(call.command.raw)
        call_bodies = [body for offset, body in bodies.items() if start <= offset < end]
        if not call_bodies:
            continue
        body = call_bodies[-1]
        targets: list[str] = []
        if call.name == "cat" and (not call.args or call.args == ("-",)):
            outs = [
                path
                for redir in call.redirects
                if redir.op in (">", ">|")
                and redir.fd in (None, 1)
                and (path := literal_word(redir.target))
            ]
            if outs:
                targets = [outs[-1]]
        elif call.name == "tee" and "-a" not in call.args and "--append" not in call.args:
            targets = [
                word.value
                for word in call.command.words[1:]
                if word.value and not word.value.startswith("-")
            ]
        for raw_target in targets:
            writes[resolve_path(raw_target, call.cwd, evt_cwd)] = body
    return writes


def ccu_arg_tokens(call: Call) -> list[Token]:
    if not call.command.words:
        return []
    raw = call.command.raw
    word0 = call.command.words[0]
    start = (
        local_char_offset(raw, call.source.span[0], word0.span[0])
        if call.source.span is not None and word0.span is not None
        else 0
    )
    raw_tokens = [tok for tok in tokens(raw) if tok.start >= start]
    words: list[Token] = []
    i = 0
    while i < len(raw_tokens):
        tok = raw_tokens[i]
        if tok.operator:
            if tok.raw in STOP_OPS:
                break
            if tok.raw in HEREDOC_OPS:
                i += 1
                continue
            if tok.raw in REDIRECT_OPS:
                i += 1
                if i < len(raw_tokens) and raw_tokens[i].operator and raw_tokens[i].raw in ("&", "|", ">") and raw_tokens[i].start == tok.end:
                    i += 1
                if i < len(raw_tokens) and not raw_tokens[i].operator:
                    i += 1
                continue
            i += 1
            continue
        if (
            tok.raw.isdigit()
            and i + 1 < len(raw_tokens)
            and raw_tokens[i + 1].operator
            and raw_tokens[i + 1].raw in (REDIRECT_OPS | HEREDOC_OPS)
            and tok.end == raw_tokens[i + 1].start
        ):
            i += 1
            continue
        words.append(tok)
        i += 1
    return words


def ccu_relayed_text(evt: BaseHookEvent, call: Call) -> str:
    raw = call.command.raw
    base = call.source.span[0] if call.source.span is not None else None
    by_span = (
        {
            (local_char_offset(raw, base, word.span[0]), local_char_offset(raw, base, word.span[1])): word.value
            for word in call.command.words
            if word.span is not None
        }
        if base is not None
        else {}
    )
    evt_cwd = Path(evt.cwd) if evt.cwd else None
    writes: dict[Path, str] | None = None
    candidates: list[tuple[str, str]] = []
    for tok in ccu_arg_tokens(call)[3:]:
        if has_command_sub(tok.raw):
            raw_path = cat_substitution_path(tok.raw)
            if raw_path is None:
                return ""
            if writes is None:
                writes = heredoc_writes(evt.command, call, evt_cwd)
            target = resolve_path(raw_path, call.cwd, evt_cwd)
            if target in writes:
                content = writes[target]
            else:
                try:
                    content = target.read_text(errors="replace")
                except OSError:
                    return ""
            if not content.strip():
                return ""
            candidates.append(content)
            continue
        value = by_span.get((tok.start, tok.end))
        if value is None:
            value = dequote(tok.raw)
        if not value.startswith("-"):
            candidates.append(value)
    if not candidates:
        return ""
    said = max(candidates, key=len)
    if not (stripped := said.strip()).startswith("{"):
        return said
    try:
        return " ".join(doc_strings(json.loads(stripped)))
    except json.JSONDecodeError:
        return said


def ccu_mcp_verb(tool_name: str | None) -> str | None:
    if not tool_name:
        return None
    if tool_name.startswith("mcp__"):
        match tool_name.split("__", 2):
            case ["mcp", server, tool] if server in CCU_MCP_SERVERS and tool in CCU_RELAY_VERBS:
                return tool
            case _:
                return None
    if tool_name.startswith("MCP:"):
        rest = tool_name[4:]
        for sep in (":", "/"):
            if sep in rest:
                server, tool = rest.split(sep, 1)
                return tool if server in CCU_MCP_SERVERS and tool in CCU_RELAY_VERBS else None
        return None
    if tool_name.startswith("user-ccu-"):
        tool = tool_name[len("user-ccu-") :]
        return tool if tool in CCU_RELAY_VERBS else None
    return None


class CcuMcpRelay(CustomCondition):
    def check(self, evt: BaseHookEvent) -> bool:
        return reqenv.provider() == "pi" and ccu_mcp_verb(evt.tool_name) is not None


def ccu_mcp_relayed_text(verb: str, raw: Mapping[str, Any]) -> str:
    match verb:
        case "steer":
            keys: tuple[str, ...] = ("text", "brief")
        case "ask":
            keys = ("words", "deliverable")
        case "task":
            keys = ("brief", "advances", "pick")
        case "decide":
            return " ".join(doc_strings(raw))
        case _:
            return ""
    return "\n".join(value for key in keys if isinstance(value := raw.get(key), str) and value.strip())


def relayed_text(evt: BaseHookEvent) -> str:
    match evt.tool_name:
        case "SendMessage":
            message = evt.input.raw.get("message")
            return message if isinstance(message, str) else ""
        case "AskUserQuestion" | "AskQuestion":
            return "\n".join(
                " ".join([q.get("question") or q.get("prompt") or "", *(o.get("label", "") for o in q.get("options", []))])
                for q in evt.input.raw.get("questions", [])
            )
    if (verb := ccu_mcp_verb(evt.tool_name)) is not None:
        return ccu_mcp_relayed_text(verb, evt.input.raw)
    if call := next((c for c in evt.command.calls("ccu") if c.args and c.args[0] in CCU_RELAY_VERBS), None):
        return ccu_relayed_text(evt, call)
    call = evt.command.call("cc-present")
    if call.args[1] == "-":
        return evt.command.raw
    path = (call.cwd or Path(evt.cwd)) / call.args[1]
    return path.read_text(errors="replace") if path.is_file() else evt.command.raw


def match_answers_in_repo(evt: BaseHookEvent, text: str, repo: str | None, env: dict[str, str]) -> list[dict[str, Any]]:
    return match_answer_pool(evt, text, repo=repo, limit=RELAY_POOL, timeout=RELAY_MATCH_TIMEOUT, env=env)


def match_answers(evt: BaseHookEvent, text: str, repos: tuple[str, ...]) -> list[tuple[dict[str, Any], str | None]]:
    env = {"PATH": cc_notes_search_path()}
    if not repos:
        batches: list[tuple[str | None, list[dict[str, Any]]]] = [(None, match_answers_in_repo(evt, text, None, env))]
    else:
        with ThreadPoolExecutor(max_workers=len(repos)) as pool:
            futures = [
                (repo, pool.submit(contextvars.copy_context().run, match_answers_in_repo, evt, text, repo, env))
                for repo in repos
            ]
            batches = [(repo, future.result()) for repo, future in futures]
    pooled: list[tuple[dict[str, Any], str | None]] = []
    seen: set[str] = set()
    for repo, answers in batches:
        for answer in answers:
            if answer["id"] in seen:
                continue
            seen.add(answer["id"])
            pooled.append((answer, repo))
    return pooled


@on(
    Event.PreToolUse,
    only_if=[
        Or(
            Tool("SendMessage"),
            Tool("AskUserQuestion", "AskQuestion"),
            CcuMcpRelay(),
            Runs("ccu", "steer"),
            Runs("ccu", "ask"),
            Runs("ccu", "decide"),
            Runs("ccu", "task"),
            Runs("cc-present", "ask"),
            Runs("cc-present", "push"),
        )
    ],
    skip_if=[FromSubagent()],
    max_fires=None,
    tests={
        Input(
            command='ccu steer drive-a "S3 Express is out because it is slower"',
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="SendMessage",
            tool_input={"to": "replica-premise", "message": "He ruled the slower option out."},
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="SendMessage",
            tool_input={"to": "replica-premise", "message": "He ruled the slower option out."},
            env={"HOOKS_CCN_REPOS": os.pathsep.join(("/repos/one", "/repos/two"))},
            commands={
                f"{MATCH_ARGV_BASE} --repo /repos/one --": OTHER_RULING,
                f"{MATCH_ARGV_BASE} --repo /repos/two --": SLOWER_RULING,
            },
            decide=SLOWER_CLOSE,
        ): Warn(pattern=r"(?s)`cc-notes --repo /repos/two answer show <id>`[^\n]*\n```\n02550b0 2026-12-08 21:55 PST if ite slower[^\n]*\n```$"),
        Input(
            tool="AskUserQuestion",
            tool_input={"questions": [{"question": "Keep the slower option?", "options": [{"label": "Keep it"}, {"label": "Drop it"}]}]},
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            command="cc-present ask - <<'EOF'\nKeep the slower option with its cost?\nEOF",
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="SendMessage",
            tool_input={"to": "team-lead", "message": "He ruled the slower option out."},
            agent_id="lane-1",
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
        ): Allow(),
        Input(
            command="ccu task ask-7 Drop-the-slower-S3-Express --role builder",
            env=INLINE_REPO_ENV,
            commands={f"{MATCH_ARGV} Drop-the-slower-S3-Express": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            command='ccu decide ask-7 \'{"title": "Slower?", "blocks": []}\' --apart',
            env=INLINE_REPO_ENV,
            commands={f"{MATCH_ARGV} Slower?": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            file=FileFixture(content='{"title": "Slower?", "blocks": []}'),
            command='ccu decide ask-1 "$(cat {file})" --replace dec-2',
            env=INLINE_REPO_ENV,
            commands={f"{MATCH_ARGV} Slower?": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            file=FileFixture(content='{"title": "Slower?", "blocks": []}'),
            command="ccu decide ask-1 $(cat {file}) --replace dec-2",
            env=INLINE_REPO_ENV,
            commands={f"{MATCH_ARGV} Slower?": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            file=FileFixture(content='{"title": "Stale?", "blocks": []}'),
            command='cat > {file} <<\'EOF\'\n{"title": "Slower?", "blocks": []}\nEOF\nccu decide ask-1 "$(cat {file})" --replace dec-2',
            env=INLINE_REPO_ENV,
            commands={f"{MATCH_ARGV} Slower?": SLOWER_RULING, f"{MATCH_ARGV} Stale?": "[]"},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(command='ccu task ask-7 "$(cat brief.md)" --role research', env=INLINE_REPO_ENV, commands={"cc-notes answer match": SLOWER_RULING}): Allow(),
        Input(command='ccu task ask-7 "$(echo Drop the slower S3 Express)" --role research', env=INLINE_REPO_ENV, commands={"cc-notes answer match": SLOWER_RULING}): Allow(),
        Input(command="ccu task ask-7 $(echo Drop the slower S3 Express) --role research", env=INLINE_REPO_ENV, commands={"cc-notes answer match": SLOWER_RULING}): Allow(),
        Input(command='ccu steer drive-a "keep going"', env=INLINE_REPO_ENV, commands={"cc-notes answer match": "[]"}): Allow(),
        Input(
            tool="SendMessage",
            tool_input={"to": "fix-lane", "message": "Your PR is up; hand it to fix-landing now and report."},
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=NONE_CLOSE,
        ): Allow(),
        Input(command="ccu status drive-a", env=INLINE_REPO_ENV, commands={"cc-notes answer match": SLOWER_RULING}): Allow(),
        Input(
            tool="mcp__ccu__steer",
            tool_input={"job": "drive-a", "text": "S3 Express is out because it is slower"},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "pi"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="mcp__ccu__ask",
            tool_input={"job": "drive-a", "words": "Keep the slower option?"},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "pi"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="mcp__ccu__task",
            tool_input={"job": "drive-a", "brief": "Drop the slower S3 Express"},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "pi"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="mcp__ccu__steer",
            tool_input={"job": "drive-a", "text": "S3 Express is out because it is slower"},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "claude"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Allow(),
        Input(
            tool="mcp__ccu__ask",
            tool_input={"job": "drive-a", "words": "Keep the slower option?"},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "claude"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Allow(),
        Input(
            tool="mcp__ccu__task",
            tool_input={"job": "drive-a", "brief": "Drop the slower S3 Express"},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "claude"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Allow(),
        Input(
            tool="AskUserQuestion",
            tool_input={"questions": [{"question": "Keep the slower option?", "options": [{"label": "Keep it"}, {"label": "Drop it"}]}]},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "pi"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="AskQuestion",
            tool_input={"questions": [{"id": "q1", "prompt": "Keep the slower option?", "options": [{"id": "a", "label": "Keep it"}]}]},
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="SendMessage",
            tool_input={"to": "replica-premise", "message": "He ruled the slower option out."},
            env=INLINE_REPO_ENV | {"CAPT_HOOK_PROVIDER": "pi"},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
    },
)
def surface_owner_rulings_before_relay(evt: BaseHookEvent) -> HookResult | None:
    if not (text := relayed_text(evt).strip()):
        return None
    if not (query := pick_message(text)):
        return None
    seen = seen_answer_ids(evt)
    matched = [(answer, repo) for answer, repo in match_answers(evt, text, configured_repos()) if answer["id"] not in seen]
    if not matched:
        return None
    answers = [answer for answer, _ in matched]
    by_id = {answer["id"]: (answer, repo) for answer, repo in matched}
    asked = {"answer": Label(RELAY_PICK_QUESTION, answer_options(answers, NO_ANSWER_OPTION))}
    match (decision := evt.decide(f"The message about to be sent:\n{query}", asked, timeout=RELAY_MATCH_TIMEOUT)) and decision.answers["answer"]:
        case LabelAnswer(choice=choice) if choice != NO_ANSWER and choice in by_id:
            answer, repo = by_id[choice]
            line = ruling_line(answer)
            if not remember_answer_lines(evt, {choice: line}):
                return None
            header, budget = relay_notice_header(evt, repo)
            return evt.warn(*format_relay_notice(header, line, budget))
    return None
