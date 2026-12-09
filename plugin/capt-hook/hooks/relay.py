from __future__ import annotations

import json
from collections.abc import Iterator
from pathlib import Path

from captain_hook import (
    Allow,
    BaseHookEvent,
    Event,
    FromSubagent,
    HookResult,
    Input,
    Or,
    Runs,
    Tool,
    Warn,
    on,
)
from spawnllm import Binary, BinaryAnswer

from .common import (
    LLM_INPUT_CAP,
    cc_notes_search_path,
    parse_answers,
    ruling_line,
)

RELAY_POOL = 10
RELAY_SHOWN = 3
RELAY_MATCH_TIMEOUT = 2
RELAY_HEADER = (
    "Before relaying what the owner wants, check his recorded answers that bear on this message and pass on his words, "
    "never your framing. `cc-notes answer show <id>` reads one:"
)
RELAY_CLOSE_QUESTION = (
    "The owner recorded this answer earlier: {answer}\n"
    "Does it bear directly on what the message says, asks or decides, so the sender should reread it before sending?"
)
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
SLOWER_FIRES = r"(?s)```\n02550b0 2026-12-08 21:55 PST if ite slower[^\n]*\n```$"
SLOWER_CLOSE = {
    "02550b0f0d8e7c39149df307059edb3a5a601985": BinaryAnswer(p_yes=0.9, confidence=0.9),
    "1882534af63ebc238761e76d7308ad31def2042c": BinaryAnswer(p_yes=0.1, confidence=0.9),
}
NONE_CLOSE = {id: BinaryAnswer(p_yes=0.1, confidence=0.9) for id in SLOWER_CLOSE}
MATCH_ARGV = "cc-notes answer match --nearest --json --label from:owner --label scope:durable --limit 10 --"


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


def relayed_text(evt: BaseHookEvent) -> str:
    match evt.tool_name:
        case "SendMessage":
            message = evt.input.raw.get("message")
            return message if isinstance(message, str) else ""
        case "AskUserQuestion":
            return "\n".join(
                " ".join([q.get("question", ""), *(o.get("label", "") for o in q.get("options", []))])
                for q in evt.input.raw.get("questions", [])
            )
    if call := evt.command.call("ccu"):
        if any(arg.startswith("$(") for arg in call.args[2:]):
            return ""
        said = max((arg for arg in call.args[2:] if not arg.startswith("-")), key=len, default="")
        return " ".join(doc_strings(json.loads(said))) if said.startswith("{") else said
    call = evt.command.call("cc-present")
    if call.args[1] == "-":
        return evt.command.raw
    path = (call.cwd or Path(evt.cwd)) / call.args[1]
    return path.read_text(errors="replace") if path.is_file() else evt.command.raw


@on(
    Event.PreToolUse,
    only_if=[
        Or(
            Tool("SendMessage"),
            Tool("AskUserQuestion"),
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
        Input(command='ccu steer drive-a "S3 Express is out because it is slower"', commands={"cc-notes answer match": SLOWER_RULING}, decide=SLOWER_CLOSE): Warn(
            pattern=SLOWER_FIRES
        ),
        Input(
            tool="SendMessage",
            tool_input={"to": "replica-premise", "message": "He ruled the slower option out."},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="AskUserQuestion",
            tool_input={"questions": [{"question": "Keep the slower option?", "options": [{"label": "Keep it"}, {"label": "Drop it"}]}]},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            command="cc-present ask - <<'EOF'\nKeep the slower option with its cost?\nEOF",
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            tool="SendMessage",
            tool_input={"to": "team-lead", "message": "He ruled the slower option out."},
            agent_id="lane-1",
            commands={"cc-notes answer match": SLOWER_RULING},
        ): Allow(),
        Input(
            command="ccu task ask-7 Drop-the-slower-S3-Express --role builder",
            commands={f"{MATCH_ARGV} Drop-the-slower-S3-Express": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(
            command='ccu decide ask-7 \'{"title": "Slower?", "blocks": []}\' --apart',
            commands={f"{MATCH_ARGV} Slower?": SLOWER_RULING},
            decide=SLOWER_CLOSE,
        ): Warn(pattern=SLOWER_FIRES),
        Input(command='ccu task ask-7 "$(cat brief.md)" --role research', commands={"cc-notes answer match": SLOWER_RULING}): Allow(),
        Input(command='ccu steer drive-a "keep going"', commands={"cc-notes answer match": "[]"}): Allow(),
        Input(
            tool="SendMessage",
            tool_input={"to": "fix-lane", "message": "Your PR is up; hand it to fix-landing now and report."},
            commands={"cc-notes answer match": SLOWER_RULING},
            decide=NONE_CLOSE,
        ): Allow(),
        Input(command="ccu status drive-a", commands={"cc-notes answer match": SLOWER_RULING}): Allow(),
    },
)
def surface_owner_rulings_before_relay(evt: BaseHookEvent) -> HookResult | None:
    if not (text := relayed_text(evt).strip()):
        return None
    out = evt.ctx.call_cli(
        [
            "cc-notes", "answer", "match", "--nearest", "--json",
            "--label", "from:owner", "--label", "scope:durable",
            "--limit", str(RELAY_POOL), "--", text[:LLM_INPUT_CAP],
        ],
        timeout=RELAY_MATCH_TIMEOUT,
        env={"PATH": cc_notes_search_path()},
        throw=False,
    )
    if not (answers := parse_answers(out)):
        return None
    asked = {a["id"]: Binary(RELAY_CLOSE_QUESTION.format(answer=ruling_line(a))) for a in answers}
    if (decision := evt.decide(f"The message about to be sent:\n{text[:LLM_INPUT_CAP]}", asked, timeout=RELAY_MATCH_TIMEOUT)) is None:
        return None
    close = {a["id"]: p for a in answers if isinstance(answer := decision.answers[a["id"]], BinaryAnswer) and (p := answer.p_yes) >= 0.5}
    if not close:
        return None
    shown = sorted((a for a in answers if a["id"] in close), key=lambda a: -close[a["id"]])[:RELAY_SHOWN]
    return evt.warn(RELAY_HEADER, "```", *map(ruling_line, shown), "```")
