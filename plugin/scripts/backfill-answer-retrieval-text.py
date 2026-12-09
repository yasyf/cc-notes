#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.13"
# dependencies = ["capt-hook>=12.89.1", "pydantic>=2"]
# ///

from __future__ import annotations

import argparse
import json
import subprocess
import sys
import threading
from concurrent.futures import ThreadPoolExecutor, as_completed
from datetime import datetime
from pathlib import Path
from typing import Any

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "capt-hook"))

from cc_transcript.discovery import resolve as resolve_transcript
from cc_transcript.models import SessionId
from cc_transcript.parser import parse as parse_transcript
from hooks.answers import answer_body_options, assistant_before_owner_message, extract_retrieval_text
from hooks.common import answer_body_text, answer_notes, answer_question

MAX_WORKERS = 8


def _cc_notes_cmd(binary: str, repo: str | None, *args: str) -> list[str]:
    cmd = [binary]
    if repo:
        cmd.extend(["-R", repo])
    cmd.extend(args)
    return cmd


def _run_json(binary: str, repo: str | None, *args: str) -> Any:
    proc = subprocess.run(
        _cc_notes_cmd(binary, repo, *args),
        check=True,
        capture_output=True,
        text=True,
    )
    return json.loads(proc.stdout)


def _origin_session(binary: str, repo: str | None, answer_id: str) -> str:
    entries = _run_json(binary, repo, "answer", "history", answer_id, "--reverse", "--json")
    for entry in entries:
        if entry.get("kind") == "create" and entry.get("session"):
            return str(entry["session"])
    for entry in entries:
        if entry.get("session"):
            return str(entry["session"])
    return ""


class _TranscriptCache:
    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._events: dict[str, tuple[Any, ...]] = {}

    def events_for(self, session_id: str) -> tuple[Any, ...]:
        if not session_id:
            return ()
        with self._lock:
            if session_id in self._events:
                return self._events[session_id]
        path = resolve_transcript(SessionId(session_id))
        events: tuple[Any, ...] = ()
        if path is not None and path.exists():
            try:
                events = tuple(parse_transcript(path).events)
            except OSError:
                events = ()
        with self._lock:
            self._events[session_id] = events
        return events


def _backfill_one(
    row: dict[str, Any],
    *,
    binary: str,
    repo: str | None,
    cache: _TranscriptCache,
    write_lock: threading.Lock,
    dry_run: bool,
) -> tuple[str, str, str]:
    answer_id = str(row["id"])
    title = str(row.get("title") or "")
    body = str(row.get("body") or "")
    tags = set(row.get("tags") or ())
    owner_text = answer_body_text(row) or body
    created_at = datetime.fromisoformat(row["created_at"]) if row.get("created_at") else None

    replied_to = ""
    session_id = _origin_session(binary, repo, answer_id)
    if session_id:
        events = cache.events_for(session_id)
        if events:
            replied_to = assistant_before_owner_message(events, owner_text, at=created_at, fallback_to_latest=False)

    is_chat = "source:chat" in tags or ", chat: " in title
    question = "" if (is_chat and replied_to) else answer_question(row)
    retrieval = extract_retrieval_text(
        answer=owner_text,
        question=question,
        replied_to=replied_to,
        options=answer_body_options(row),
        notes=answer_notes(row),
    )
    if not retrieval:
        return answer_id, "failed", ""
    if not dry_run:
        with write_lock:
            subprocess.run(
                _cc_notes_cmd(binary, repo, "answer", "edit", answer_id, "--retrieval-text", retrieval, "--json"),
                check=True,
                capture_output=True,
                text=True,
            )
    return answer_id, "done", retrieval


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Backfill retrieval_text on live cc-notes answers.")
    parser.add_argument("--repo", "-R", default=None, help="Repository path passed to cc-notes -R")
    parser.add_argument("--cc-notes", default="cc-notes", help="Path to the cc-notes binary")
    parser.add_argument("--workers", type=int, default=MAX_WORKERS, help=f"Concurrent model calls (1..{MAX_WORKERS})")
    parser.add_argument("--dry-run", action="store_true", help="Generate retrieval texts without editing answers")
    args = parser.parse_args(argv)
    if args.workers < 1 or args.workers > MAX_WORKERS:
        parser.error(f"--workers must be between 1 and {MAX_WORKERS}")

    rows = _run_json(args.cc_notes, args.repo, "answer", "list", "--json", "--full")
    pending = [row for row in rows if not (row.get("retrieval_text") or "").strip()]
    skipped = len(rows) - len(pending)
    if not pending:
        print(f"done=0 skipped={skipped} failed=0")
        return 0

    cache = _TranscriptCache()
    write_lock = threading.Lock()
    done = 0
    failed = 0

    with ThreadPoolExecutor(max_workers=args.workers) as pool:
        futures = [
            pool.submit(
                _backfill_one,
                row,
                binary=args.cc_notes,
                repo=args.repo,
                cache=cache,
                write_lock=write_lock,
                dry_run=args.dry_run,
            )
            for row in pending
        ]
        for fut in as_completed(futures):
            try:
                answer_id, status, retrieval = fut.result()
            except (RuntimeError, OSError, subprocess.SubprocessError, ValueError) as exc:
                failed += 1
                print(f"failed: {exc}", file=sys.stderr)
                continue
            if status == "done":
                done += 1
                prefix = "dry-run" if args.dry_run else "updated"
                print(f"{prefix} {answer_id[:7]}: {retrieval}")
            else:
                failed += 1
                print(f"failed {answer_id[:7]}: empty retrieval text", file=sys.stderr)

    print(f"done={done} skipped={skipped} failed={failed}")
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
