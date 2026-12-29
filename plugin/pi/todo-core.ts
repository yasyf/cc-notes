export type Item = { id: number; text: string; done: boolean; task?: string };
export type State = { items: Item[]; nextId: number };
export type Run = (args: string[]) => Promise<string>;
export type Params = { action: "list" | "add" | "toggle" | "clear"; text?: string; id?: number; durable?: boolean };
export type BranchEntry = { type: string; message?: unknown };

export const EMPTY: State = { items: [], nextId: 1 };

export function restore(entries: readonly BranchEntry[]): State {
  return entries.reduce<State>((state, e) => {
    const m = e.type === "message" ? (e.message as { role?: unknown; toolName?: unknown; details?: unknown } | undefined) : undefined;
    const d = m?.role === "toolResult" && m.toolName === "todo" ? (m.details as Partial<State> | undefined) : undefined;
    return Array.isArray(d?.items) ? (d as State) : state;
  }, EMPTY);
}

async function readBack(items: Item[], run: Run): Promise<Item[]> {
  const ids = [...new Set(items.flatMap((i) => (i.task ? [i.task] : [])))];
  if (!ids.length) return items;
  const raw: { id: string; title: string; status: string } | Array<{ id: string; title: string; status: string }> = JSON.parse(await run(["task", "show", "--json", ...ids]));
  const byId = new Map((Array.isArray(raw) ? raw : [raw]).map((t) => [t.id, t]));
  return items.map((i) => {
    const t = i.task && byId.get(i.task);
    return t ? { ...i, text: t.title, done: t.status === "done" } : i;
  });
}

const line = (i: Item) => `[${i.done ? "x" : " "}] #${i.id}${i.task ? ` (ccn ${i.task.slice(0, 8)})` : ""}: ${i.text}`;

export async function apply(state: State, p: Params, run: Run, addArgs: string[] = []): Promise<{ state: State; text: string }> {
  switch (p.action) {
    case "list": {
      const items = await readBack(state.items, run);
      return { state: { ...state, items }, text: items.length ? items.map(line).join("\n") : "No todos" };
    }
    case "add": {
      if (!p.text) throw new Error("text required for add");
      const item: Item = { id: state.nextId, text: p.text, done: false };
      if (p.durable) item.task = JSON.parse(await run(["task", "add", "--json", "--no-validation-criteria", ...addArgs, "--", p.text])).id;
      return { state: { items: [...state.items, item], nextId: state.nextId + 1 }, text: `Added ${line(item)}` };
    }
    case "toggle": {
      const items = await readBack(state.items, run);
      const item = items.find((i) => i.id === p.id);
      if (!item) throw new Error(`todo #${p.id} not found`);
      const next = { ...item, done: !item.done };
      if (item.task) await run(next.done ? ["task", "done", item.task, "--no-commit", "--json"] : ["task", "edit", item.task, "--status", "open", "--json"]);
      return { state: { ...state, items: items.map((i) => (i === item ? next : i)) }, text: `Todo #${next.id} ${next.done ? "completed" : "reopened"}` };
    }
    case "clear":
      return { state: { items: [], nextId: 1 }, text: `Cleared ${state.items.length} todos (durable ccn tasks are kept)` };
  }
}
