from __future__ import annotations

import json
import re

from captain_hook import Allow, BaseHookEvent, CustomCondition, Event, HookResult, Input, Warn, on

from .common import parse_answers, read_answers, ruling_line

PR_CLOSE_HEADER = (
    "Before closing this pull request, reread the owner's newest answers that name it; "
    "a close that overrides one of his decisions needs his word first:"
)
PR_NUMBER_RE = re.compile(r"(?:^|/pull/)(\d+)$")
PR_RULINGS = json.dumps(
    [
        {
            "id": "a220aaaa0000000000000000000000000000aaaa",
            "title": "2026-12-08 22:00 PST, chat: land #220",
            "body": "land #220 once it is green\nTime: 2026-12-08 22:00 PST",
            "tags": ["from:owner", "scope:durable", "source:chat"],
            "updated_at": "2026-12-09T06:00:00Z",
        },
        {
            "id": "b2200000000000000000000000000000000bbbbb",
            "title": "2026-12-08 21:00 PST, chat: #2200",
            "body": "close #2200\nTime: 2026-12-08 21:00 PST",
            "tags": ["from:owner", "scope:durable", "source:chat"],
            "updated_at": "2026-12-09T05:00:00Z",
        },
    ]
)


def closed_pull_requests(evt: BaseHookEvent) -> list[str]:
    numbers: list[str] = []
    for call in evt.cmd.calls():
        if call.name != "gh" or list(call.args[:2]) != ["pr", "close"]:
            continue
        target = next((arg for arg in call.args[2:] if not arg.startswith("-")), "")
        if match := PR_NUMBER_RE.search(target.rstrip("/")):
            numbers.append(match.group(1))
    return numbers


class ClosesPullRequest(CustomCondition):
    def check(self, evt: BaseHookEvent) -> bool:
        return bool(closed_pull_requests(evt))


@on(
    Event.PreToolUse,
    only_if=[ClosesPullRequest()],
    tests={
        Input(command="gh pr close 220", commands={"cc-notes answer list": PR_RULINGS}): Warn(
            pattern=r"(?s)```\na220aaa 2026-12-08 22:00 PST land #220 once it is green\n```$"
        ),
        Input(command="gh pr close https://github.com/o/r/pull/220 --comment done", commands={"cc-notes answer list": PR_RULINGS}): Warn(
            pattern=r"a220aaa"
        ),
        Input(command="gh pr close 221", commands={"cc-notes answer list": PR_RULINGS}): Allow(),
        Input(command="gh pr view 220"): Allow(),
    },
)
def surface_owner_rulings_before_pr_close(evt: BaseHookEvent) -> HookResult | None:
    mentions = re.compile(rf"(?:#|/pull/|\bPR\s*#?)(?:{'|'.join(closed_pull_requests(evt))})\b", re.IGNORECASE)
    answers = [
        a
        for a in parse_answers(read_answers(evt, "answer", "list", "--json"))
        if "from:owner" in a.get("tags", [])
        and not a.get("stale_at")
        and mentions.search(f"{a.get('title', '')}\n{a.get('body', '')}")
    ]
    if not answers:
        return None
    answers.sort(key=lambda a: a.get("updated_at", ""), reverse=True)
    return evt.warn(PR_CLOSE_HEADER, "```", *(ruling_line(a) for a in answers), "```")
