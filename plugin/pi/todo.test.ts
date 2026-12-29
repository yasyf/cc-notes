import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { devNull, tmpdir } from "node:os";
import path from "node:path";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { apply, EMPTY, restore, type BranchEntry, type Run, type State } from "./todo-core.ts";

const execFileAsync = promisify(execFile);
const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
const scrubbedKeys = new Set([
  "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
  "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE", "GIT_CEILING_DIRECTORIES",
  "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_AUTHOR_DATE",
  "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_COMMITTER_DATE",
  "GIT_EDITOR", "EMAIL", "GIT_ASKPASS", "SSH_ASKPASS", "CC_NOTES_ACTOR",
  "CC_NOTES_SESSION_ID", "GROK_SESSION_ID", "CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "PI_SESSION_ID",
  "CURSOR_AGENT_SOCKET", "CCN_REPO", "CC_NOTES_PROJECT_DIR",
  "CURSOR_PROJECT_DIR", "CLAUDE_PROJECT_DIR", "PI_PROJECT_DIR",
]);

let tmpRoot = "";
let ccnBin = "";

before(() => {
  tmpRoot = mkdtempSync(path.join(tmpdir(), "pi-todo-"));
  ccnBin = path.join(tmpRoot, "ccn");
  execFileSync("go", ["build", "-o", ccnBin, "./cmd/cc-notes"], { cwd: repoRoot });
});

after(() => {
  if (tmpRoot) rmSync(tmpRoot, { recursive: true, force: true });
});

const testEnv = (homeDir: string): Record<string, string | undefined> => {
  const env: Record<string, string | undefined> = {};
  for (const [k, v] of Object.entries(process.env)) {
    if (!scrubbedKeys.has(k)) env[k] = v;
  }
  return {
    ...env,
    CURSOR_AGENT_SOCKET: "",
    GIT_CONFIG_GLOBAL: devNull,
    GIT_CONFIG_SYSTEM: devNull,
    GIT_CONFIG_NOSYSTEM: "1",
    GIT_CONFIG_COUNT: "1",
    GIT_CONFIG_KEY_0: "maintenance.auto",
    GIT_CONFIG_VALUE_0: "false",
    CC_NOTES_HOME: homeDir,
    CC_NOTES_ACTOR: "Test User <test@example.com>",
  };
};

const initRepo = () => {
  const dir = mkdtempSync(path.join(tmpRoot, "repo-"));
  const env = testEnv(path.resolve(tmpRoot, "home"));
  const git = (...args: string[]) => execFileSync("git", args, { cwd: dir, env, encoding: "utf8" });
  git("init", "-q", "-b", "main");
  git("config", "user.name", "Test User");
  git("config", "user.email", "test@example.com");
  git("commit", "--allow-empty", "-q", "-m", "init");
  const calls: string[][] = [];
  const run: Run = async (args) => {
    calls.push(args);
    return (await execFileAsync(ccnBin, args, { cwd: dir, env })).stdout;
  };
  return { dir, env, git, run, calls };
};

const toolResult = (details: unknown, toolName = "todo"): BranchEntry => ({
  type: "message",
  message: { role: "toolResult", toolName, details },
});

const unusedRun: Run = async () => {
  assert.fail("unexpected ccn call");
};

test("branch, fork, getBranch reconstruct, and {} error details", async () => {
  const s1 = (await apply(EMPTY, { action: "add", text: "a" }, unusedRun)).state;
  const s2 = (await apply(s1, { action: "add", text: "b" }, unusedRun)).state;
  const branch: BranchEntry[] = [
    { type: "branch_summary", summary: "prior" },
    { type: "message", message: { role: "user", content: "track todos" } },
    toolResult(s1),
    toolResult({ items: [], nextId: 99 }, "bash"),
    toolResult({}),
    toolResult(undefined),
  ];
  const fork = restore(branch);
  assert.equal(fork.items.length, 1);
  const s3 = (await apply(fork, { action: "add", text: "c" }, unusedRun)).state;
  assert.deepEqual(s3.items.map((i) => [i.id, i.text]), [[1, "a"], [2, "c"]]);
  assert.equal(s2.items.length, 2);
  assert.deepEqual(restore([toolResult({})]), EMPTY);
  assert.deepEqual(restore([]), EMPTY);
});

test("short-lived todos never call ccn", async () => {
  let s: State = EMPTY;
  s = (await apply(s, { action: "add", text: "a" }, unusedRun)).state;
  s = (await apply(s, { action: "toggle", id: 1 }, unusedRun)).state;
  s = (await apply(s, { action: "list" }, unusedRun)).state;
  assert.equal(s.items[0].done, true);
});

test("durable write-through, toggle, and read-back against real ccn", async () => {
  const { run, calls } = initRepo();
  const added = await apply(EMPTY, { action: "add", text: "- ship", durable: true }, run);
  assert.deepEqual(calls[0], ["task", "add", "--json", "--no-validation-criteria", "--", "- ship"]);
  const task = added.state.items[0].task!;
  const shown = JSON.parse(await run(["task", "show", task, "--json"]));
  assert.equal(shown.title, "- ship");
  assert.equal(shown.status, "open");
  const done = await apply(added.state, { action: "toggle", id: 1 }, run);
  assert.equal(done.state.items[0].done, true);
  assert.equal(JSON.parse(await run(["task", "show", task, "--json"])).status, "done");
  const reopened = await apply(done.state, { action: "toggle", id: 1 }, run);
  assert.equal(reopened.state.items[0].done, false);
  assert.equal(JSON.parse(await run(["task", "show", task, "--json"])).status, "open");
  await run(["task", "edit", task, "--title", "shipped", "--json"]);
  await run(["task", "done", task, "--no-commit", "--json"]);
  const listed = await apply(reopened.state, { action: "list" }, run);
  assert.equal(listed.state.items[0].text, "shipped");
  assert.equal(listed.state.items[0].done, true);
  assert.deepEqual(calls.at(-1), ["task", "show", "--json", task]);
  assert.ok(!calls.some((c) => c[0] === "task" && c[1] === "list"));
});

test("durable read-back across branches, backlog, and archived tasks", async () => {
  const { dir, env, git, run, calls } = initRepo();
  const s1 = (await apply(EMPTY, { action: "add", text: "backlog item", durable: true }, run, ["--backlog"])).state;
  const s2 = (await apply(s1, { action: "add", text: "main item", durable: true }, run)).state;
  const s3 = (await apply(s2, { action: "add", text: "archived item", durable: true }, run)).state;
  await run(["task", "add", "--json", "--no-validation-criteria", "--", "unrelated repo task"]);
  const backlogId = s3.items[0].task!;
  const mainId = s3.items[1].task!;
  const archivedId = s3.items[2].task!;
  git("checkout", "-q", "-b", "other");
  await run(["task", "done", backlogId, "--no-commit", "--json"]);
  await run(["task", "done", mainId, "--no-commit", "--json"]);
  await run(["task", "done", archivedId, "--no-commit", "--json"]);
  const ref = `refs/cc-notes/tasks/${archivedId}`;
  const tree = git("rev-parse", `${ref}^{tree}`).trim();
  const parent = git("rev-parse", `${ref}^`).trim();
  const oldCommit = execFileSync("git", ["commit-tree", tree, "-p", parent, "-m", "cc-notes: done"], {
    cwd: dir,
    env: { ...env, GIT_AUTHOR_DATE: "2020-01-01T00:00:00Z", GIT_COMMITTER_DATE: "2020-01-01T00:00:00Z" },
    encoding: "utf8",
  }).trim();
  git("update-ref", ref, oldCommit);
  const archived: Array<{ id: string }> = JSON.parse(await run(["task", "archived", "--json"]));
  assert.ok(archived.some((t) => t.id === archivedId));
  const listed = await apply(s3, { action: "list" }, run);
  assert.equal(listed.state.items[0].done, true);
  assert.equal(listed.state.items[1].done, true);
  assert.equal(listed.state.items[2].done, true);
  assert.deepEqual(calls.at(-1), ["task", "show", "--json", backlogId, mainId, archivedId]);
  assert.ok(!calls.some((c) => c[0] === "task" && c[1] === "list"));
  const reopened = await apply(listed.state, { action: "toggle", id: 1 }, run);
  assert.equal(reopened.state.items[0].done, false);
  assert.equal(JSON.parse(await run(["task", "show", backlogId, "--json"])).status, "open");
});

test("missing ccn refuses", async () => {
  const run: Run = async (args) => (await execFileAsync(path.join(tmpRoot, "no-such-ccn"), args)).stdout;
  await assert.rejects(apply(EMPTY, { action: "add", text: "x", durable: true }, run), { code: "ENOENT" });
});
