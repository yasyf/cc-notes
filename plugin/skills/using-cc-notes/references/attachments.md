# Artifacts & evidence attachments

When a session produces machine-generated evidence — VM or CI run logs, panic or crash dumps, repro archives — store it as git-lfs attachments on a cc-notes log or investigation, not in the repository tree. Copying run output under `docs/` or `assets/` bakes megabytes of one-shot artifacts into git history for every future clone. Attachments store bytes content-addressed in git-lfs outside the commit graph and hang them off the entity by name; only the human-facing, publishable report belongs in the tree.

## Attaching files

Create a log with `log_add` (or open an investigation with `investigation_open`), then append one entry per run with the verdict in `text` and the evidence in `attach`:

```json
{
  "id": "4a81c9e",
  "text": "phase 2: forced unmount wedges the mount runtime; panic captured",
  "attach": ["results/scenario.log", "results/panics/boot.panic"]
}
```

CLI:

```console
$ cc-notes log add "<title>" --dir <dir> --label evidence
$ cc-notes log append <id> --entry "<verdict>" --attach results/scenario.log
```

The `attach` array (CLI `--attach`, repeatable) also works on `note_add`, `answer_add`, `doc_add`, `log_add`, `investigation_open`, and `investigation_append`. On `note_edit`, `answer_edit`, `doc_edit`, and `log_edit`, `attach` adds files to an existing entity. In CLI `--checkout` mode, pass `--attach <file>` at apply time (`cc-notes doc add --apply <path> --attach <file>`) to ingest artifacts in the same create transaction.

Attachments are hashed into the local LFS store offline at write time (no network). Names are unique per entity: reusing a live attachment name fails unless you pass `replace: true` (CLI `--replace`), and `rm_attachments` (CLI `--rm-attachment <name>`) drops names from the live set on `*_edit`.

## Reading attachments back

- **`attachment_get`** (`id`, `name`, `output`) — writes the attachment bytes to `output` (required over MCP; never returned inline). CLI: `cc-notes attachment get <id> <name> -o <path>`, or stdout when `-o` is omitted.
- **`attachment_path`** (`id`, `name`) — prints the absolute path in the local LFS object store for a zero-copy read.

Both fetch missing content from the sync remote automatically. `show` on the owning entity lists its attachments and flags whether each object is present on the current clone.

## Sharp edges

- **Only `sync` uploads attachment bytes.** `sync` uploads attachment objects over git-lfs before pushing refs and never bulk-downloads; reads fetch only the requested object. A plain `git push` publishes refs without LFS objects, leaving other clones unable to read the files until someone who has them runs `sync`.
- **Remote LFS quota is finite.** On GitHub, attachments consume the repository's LFS storage and bandwidth quota (separate from normal git storage). Attach evidence that earns its bytes, and drop obsolete files with `rm_attachments` so future syncs stop carrying them.
- **Local-only policies.** `cc-notes.localLabel` (default `lane-brief`, `raw-capture`), `cc-notes.localAttachBytes`, and `cc-notes.localAttachGlob` keep matching entities and their attachments off sync. See [CLI reference](cli-reference.md#cc-notes-attachment-get-id-name) for details.
