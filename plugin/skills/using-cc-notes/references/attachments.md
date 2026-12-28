# Artifacts & evidence attachments

When a session produces machine-generated evidence — VM or CI run logs, panic or crash dumps, repro archives — store it as git-lfs attachments on a cc-notes log or investigation, not in the repository tree. Copying run output under `docs/` or `assets/` bakes megabytes of one-shot artifacts into git history for every future clone. Attachments store bytes content-addressed in git-lfs outside the commit graph and hang them off the entity by name; only the human-facing, publishable report belongs in the tree.

## Attaching files

Create a log with `log_add` (or open an investigation with `cc-notes investigation open`), then append one entry per run with the verdict in `text` and the evidence in `attach`:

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

The `attach` array (CLI `--attach`, repeatable) works on MCP `note_add`, `answer_add`, `log_add`, and `log_append`, and on CLI `doc add`, `investigation open`, `investigation append`, and `note`/`answer`/`doc`/`log edit`. In CLI `--checkout` mode, pass `--attach <file>` at apply time (`cc-notes doc add --apply <path> --attach <file>`) to ingest artifacts in the same create transaction.

Attachments are hashed into the local LFS store offline at write time (no network). Names are unique per entity: reusing a live attachment name fails unless you pass `--replace` on edit, and `--rm-attachment <name>` drops names from the live set on edit.

## Reading attachments back

- **`cc-notes attachment get <id> <name> [-o <path>]`** — writes the attachment bytes to `<path>`, or stdout when `-o` is omitted.
- **`cc-notes attachment path <id> <name>`** — prints the absolute path in the local LFS object store for a zero-copy read.

Both fetch missing content from the sync remote automatically. `show` on the owning entity lists its attachments and flags whether each object is present on the current clone.

## Sharp edges

- **Only `cc-notes sync` uploads attachment bytes.** `cc-notes sync` uploads attachment objects over git-lfs before pushing refs and never bulk-downloads; reads fetch only the requested object. A plain `git push` publishes refs without LFS objects, leaving other clones unable to read the files until someone who has them runs `cc-notes sync`.
- **Remote LFS quota is finite.** On GitHub, attachments consume the repository's LFS storage and bandwidth quota (separate from normal git storage). Attach evidence that earns its bytes, and drop obsolete files with `--rm-attachment` so future syncs stop carrying them.
- **Local-only policies.** `cc-notes.localLabel` (default `lane-brief`, `raw-capture`), `cc-notes.localAttachBytes`, and `cc-notes.localAttachGlob` keep matching entities and their attachments off sync. See [CLI reference](cli-reference.md#cc-notes-attachment-get-id-name) for details.
