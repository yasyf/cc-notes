from __future__ import annotations

from captain_hook import (
    Allow,
    BaseHookEvent,
    Event,
    HookResult,
    Input,
    UserPromptSubmitEvent,
    Warn,
    on,
)
from pydantic import BaseModel

from .common import agent_key, owner_prompt_for_event


class DeferredNotices(BaseModel):
    """Advisories background hooks staged, oldest first, keyed by the agent whose call staged them."""

    by_agent: dict[str, list[str]] = {}


def defer(evt: BaseHookEvent, result: HookResult | None) -> None:
    if result is None or not result.message:
        return
    with evt.ctx.s[DeferredNotices].mutate() as state:
        state.by_agent.setdefault(agent_key(evt), []).append(result.message)


@on(
    Event.PostToolUse | Event.PostToolUseFailure | Event.UserPromptSubmit,
    max_fires=None,
    tests={
        Input(command="git status"): Allow(),
        Input(prompt="keep going"): Allow(),
        Input(command="git status", state=[DeferredNotices(by_agent={"main": ["Recorded cc-notes answer `ace5b82`."]})]): Warn(
            pattern="ace5b82"
        ),
        Input(
            command="git status",
            agent_id="lane-1",
            state=[DeferredNotices(by_agent={"main": ["Recorded cc-notes answer `ace5b82`."]})],
        ): Allow(),
        Input(
            command="git status",
            agent_id="lane-1",
            state=[DeferredNotices(by_agent={"lane-1": ["Durable cc-notes records anchored to `m.py`."]})],
        ): Warn(pattern="m.py"),
    },
)
def float_deferred_notices(evt: BaseHookEvent) -> HookResult | None:
    agent = agent_key(evt)
    if not evt.ctx.s.load(DeferredNotices).by_agent.get(agent):
        return None
    if isinstance(evt, UserPromptSubmitEvent) and not owner_prompt_for_event(evt, capture=False):
        return None
    with evt.ctx.s[DeferredNotices].mutate() as state:
        staged = state.by_agent.pop(agent, [])
    return evt.warn(*staged) if staged else None
