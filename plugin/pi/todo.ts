import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { StringEnum } from "@earendil-works/pi-ai";
import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import { apply, restore, EMPTY, type Params, type State } from "./todo-core.ts";

const execFileAsync = promisify(execFile);

export default function (pi: ExtensionAPI) {
  const bin = process.env.CCN_PI_TODO_BIN ?? "ccn";
  const addArgs = (process.env.CCN_PI_TODO_ADD_ARGS ?? "").split(/\s+/).filter(Boolean);
  let state: State = EMPTY;

  const reconstruct = (_: unknown, ctx: ExtensionContext) => {
    state = restore(
      ctx.sessionManager.getBranch().map((e) => {
        const m = e.type === "message" ? e.message : undefined;
        return m?.role === "toolResult" && m.toolName === "todo" ? (m.details as State) : undefined;
      }),
    );
  };
  pi.on("session_start", reconstruct);
  pi.on("session_tree", reconstruct);

  pi.registerTool({
    name: "todo",
    label: "Todo",
    executionMode: "sequential",
    description:
      "Manage a todo list that follows the session tree. Actions: list, add (text, durable), toggle (id), clear. durable=true also files it as a ccn task that outlives the session.",
    parameters: Type.Object({
      action: StringEnum(["list", "add", "toggle", "clear"] as const),
      text: Type.Optional(Type.String({ description: "Todo text (for add)" })),
      id: Type.Optional(Type.Number({ description: "Todo id (for toggle)" })),
      durable: Type.Optional(Type.Boolean({ description: "Write through to a ccn task (for add)" })),
    }),
    async execute(_id, params: Params, _signal, _onUpdate, ctx) {
      const run = async (args: string[]) => {
        try {
          return (await execFileAsync(bin, args, { cwd: ctx.cwd })).stdout;
        } catch (e) {
          if ((e as NodeJS.ErrnoException).code === "ENOENT") throw new Error(`durable todos need the ccn CLI: "${bin}" not found on PATH (set CCN_PI_TODO_BIN)`);
          throw e;
        }
      };
      const result = await apply(state, params, run, addArgs);
      state = result.state;
      return { content: [{ type: "text", text: result.text }], details: state };
    },
  });
}
