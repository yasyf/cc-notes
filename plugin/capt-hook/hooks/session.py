
from __future__ import annotations

from captain_hook import Allow, Event, HookResult, Input, UserPromptSubmitEvent, on
from spawnllm import LabelAnswer

from .answers import (
    INLINE_REPO_ENV,
    _CROSS_SESSION_DELIVERY_NOTICE,
    _PROMPT_MATCH_ROW,
    _SLACK_FROM_CLAUDE,
    _SLACK_OTHER_THREAD,
    _SLACK_OWNER_DM,
    _SLACK_THREAD_OWNER_ACTIVE,
    pick_prompt_answer,
)
from .common import (
    NO_ANSWER,
    SESSION_ANSWER_CAP,
    SESSION_TASK_CAP,
    CcNotesAvailable,
    CcNotesMissing,
    branch_answers,
    cap_lines,
    current_branch,
    dedup_tasks,
    drop_prompt_capture,
    matched_answers,
    owner_prompt_for_event,
    parse_status,
    remember_answers,
    remember_first_prompt,
    render_steal_line,
    render_task_line,
    run_cc_notes,
    stale_leases,
    status_tasks,
    unseen_answers,
)


@on(
    Event.UserPromptSubmit,
    only_if=[CcNotesAvailable()],
    max_fires=1,
)
def float_session_tasks(evt: UserPromptSubmitEvent) -> HookResult | None:
    report = parse_status(run_cc_notes(evt, "status", "--json", "--tasks"))
    stale_ids = {t["id"] for t in stale_leases(report) if t.get("id")}
    backlog = sorted((t for t in status_tasks(report, "backlog") if t.get("id") not in stale_ids), key=lambda t: not t.get("ready"))
    tasks = dedup_tasks(status_tasks(report, "your_branch") + backlog)
    if not tasks:
        return None
    lines = [render_steal_line(t) if t.get("id") in stale_ids else render_task_line(t) for t in tasks]
    lede = "Durable cc-notes tasks are in play. Run `cc-notes status` to orient, then `cc-notes task claim <id>` to take one:"
    return evt.warn(lede, *cap_lines(lines, SESSION_TASK_CAP, "run `cc-notes status`"))


@on(
    Event.UserPromptSubmit,
    only_if=[CcNotesAvailable()],
    tests={
        Input(
            prompt="check auth store",
            session_id="session-float-typed",
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"answer": LabelAnswer(choice=NO_ANSWER, probabilities={NO_ANSWER: 0.95}, confidence=0.95)},
        ): Allow(),
        Input(
            prompt=_SLACK_OWNER_DM.replace("move build jobs onto smaller linux runners", "use cheaper runners"),
            session_id="session-float-slack",
            env=INLINE_REPO_ENV,
            transcript=[
                {
                    "type": "user",
                    "uuid": "u-slack-dm-session",
                    "isMeta": True,
                    "promptSource": "system",
                    "message": {
                        "role": "user",
                        "content": _SLACK_OWNER_DM.replace(
                            "move build jobs onto smaller linux runners",
                            "use cheaper runners",
                        ),
                    },
                }
            ],
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"answer": LabelAnswer(choice=NO_ANSWER, probabilities={NO_ANSWER: 0.95}, confidence=0.95)},
        ): Allow(),
        Input(
            prompt="Fallback: check the cci-drive-binds Cursor agent and post an interim report.",
            env=INLINE_REPO_ENV,
            transcript=[
                {
                    "type": "user",
                    "uuid": "u-wakeup-session",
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
                }
            ],
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("ScheduleWakeup row reached decide")},
        ): Allow(),
        Input(
            prompt="Wake chat-open-fix (SendMessage) and check staging status.",
            env=INLINE_REPO_ENV,
            transcript=[
                {
                    "type": "user",
                    "uuid": "u-cron-session",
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
                }
            ],
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("CronCreate row reached decide")},
        ): Allow(),
        Input(
            prompt="<task-notification>\n<task-id>task-0001</task-id>\n<status>completed</status>\n<summary>Background command finished</summary>\n</task-notification>",
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("task-notification reached decide")},
        ): Allow(),
        Input(
            prompt='<channel source="plugin:cc-inbox:channel" kind="note" lane="worker-a" seq="1001">\n@12:00 PM\n1001 note worker-a>peer:00000001 Placeholder status note.\n</channel>',
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("channel delivery reached decide")},
        ): Allow(),
        Input(
            prompt='Another Claude session sent a message:\n<teammate-message teammate_id="worker-2" color="green">\nPlaceholder peer message.\n</teammate-message>',
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("peer message reached decide")},
        ): Allow(),
        Input(
            prompt=_CROSS_SESSION_DELIVERY_NOTICE,
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("cross-session delivery notice reached decide")},
        ): Allow(),
        Input(
            prompt="Stop hook feedback:\nFinish the remaining check before stopping.",
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("stop hook feedback reached decide")},
        ): Allow(),
        Input(
            prompt=_SLACK_OTHER_THREAD,
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("non-owner Slack message reached decide")},
        ): Allow(),
        Input(
            prompt=_SLACK_FROM_CLAUDE,
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("from_claude Slack message reached decide")},
        ): Allow(),
        Input(
            prompt=_SLACK_THREAD_OWNER_ACTIVE,
            env=INLINE_REPO_ENV,
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("live thread_owner message reached decide")},
        ): Allow(),
        Input(
            prompt="Read the brief file and implement the change.",
            env=INLINE_REPO_ENV | {"CLAUDE_JOB_DIR": "/tmp/job-1"},
            commands={"cc-notes answer match": _PROMPT_MATCH_ROW, "git rev-parse": ""},
            decide={"error": AssertionError("bg lane opening brief reached decide")},
        ): Allow(),
    },
)
def float_session_answers(evt: UserPromptSubmitEvent) -> HookResult | None:
    if not (owner := owner_prompt_for_event(evt, capture=False)):
        return None
    if not evt.ctx.s.once("first", scope="session-answers"):
        return None
    named = [] if remember_first_prompt(evt, owner.query) else drop_prompt_capture(owner.text, unseen_answers(evt, matched_answers(evt, owner.query)))
    picked = [answer] if named and (answer := pick_prompt_answer(evt, owner.query, named)) else []
    fresh = drop_prompt_capture(owner.text, unseen_answers(evt, list({a["id"]: a for a in [*picked, *branch_answers(evt)]}.values())))
    if not fresh:
        return None
    lines = remember_answers(evt, fresh[:SESSION_ANSWER_CAP])
    lede = "Durable answers already given on this branch or on what this prompt names; honor them instead of asking again. `cc-notes answer show <id>` has the full record:"
    if (extra := len(fresh) - SESSION_ANSWER_CAP) > 0:
        lines.append(f"+{extra} more — run `cc-notes answer list --label scope:durable --branch {current_branch(evt)}`")
    return evt.warn(lede, *lines)


@on(
    Event.UserPromptSubmit,
    only_if=[CcNotesMissing()],
    max_fires=1,
)
def nudge_cc_notes_missing(evt: UserPromptSubmitEvent) -> HookResult:
    return evt.warn("The `cc-notes` binary is not on PATH, so every cc-notes nudge stays silent. Run `brew install yasyf/tap/cc-notes`.")
