import assert from "node:assert/strict";
import { test } from "node:test";
import { apply, EMPTY, restore, type Run, type State } from "./todo-core.ts";

const fakeCcn = () => {
  const tasks = new Map<string, { id: string; title: string; status: string }>();
  const calls: string[][] = [];
  const run: Run = async (a) => {
    calls.push(a);
    if (a[1] === "add") {
      const id = `task${tasks.size}`.padEnd(40, "0");
      tasks.set(id, { id, title: a[2], status: "open" });
      return JSON.stringify({ id });
    }
    if (a[1] === "list") return JSON.stringify([...tasks.values()]);
    tasks.get(a[2])!.status = a[1] === "done" ? "done" : "open";
    return "{}";
  };
  return { run, tasks, calls };
};

test("branch and fork: state restores to the last todo result on the branch", async () => {
  const { run } = fakeCcn();
  const s1 = (await apply(EMPTY, { action: "add", text: "a" }, run)).state;
  const s2 = (await apply(s1, { action: "add", text: "b" }, run)).state;
  const fork = restore([undefined, s1]);
  assert.equal(fork.items.length, 1);
  const s3 = (await apply(fork, { action: "add", text: "c" }, run)).state;
  assert.deepEqual(s3.items.map((i) => [i.id, i.text]), [[1, "a"], [2, "c"]]);
  assert.equal(s2.items.length, 2);
  assert.equal(restore([]).nextId, 1);
});

test("short-lived todos never call ccn", async () => {
  const { run, calls } = fakeCcn();
  let s: State = EMPTY;
  s = (await apply(s, { action: "add", text: "a" }, run)).state;
  s = (await apply(s, { action: "toggle", id: 1 }, run)).state;
  s = (await apply(s, { action: "list" }, run)).state;
  assert.equal(calls.length, 0);
  assert.equal(s.items[0].done, true);
});

test("durable write-through and read-back", async () => {
  const { run, tasks, calls } = fakeCcn();
  const added = await apply(EMPTY, { action: "add", text: "ship", durable: true }, run, ["--backlog"]);
  assert.deepEqual(calls[0], ["task", "add", "ship", "--json", "--backlog"]);
  const task = added.state.items[0].task!;
  tasks.get(task)!.status = "done";
  const listed = await apply(added.state, { action: "list" }, run);
  assert.equal(listed.state.items[0].done, true);
  const reopened = await apply(listed.state, { action: "toggle", id: 1 }, run);
  assert.equal(tasks.get(task)!.status, "open");
  assert.equal(reopened.state.items[0].done, false);
});

test("missing ccn refuses", async () => {
  const run: Run = async () => {
    throw new Error("ccn not found");
  };
  await assert.rejects(apply(EMPTY, { action: "add", text: "x", durable: true }, run), /ccn not found/);
});
