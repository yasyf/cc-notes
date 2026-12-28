# Re-running

The row key is the cluster slug, so a second run updates a cluster already in the
ledger instead of appending it. Slugs drift between runs, though, and a run that
renames a cluster opens a second row for it. Before minting a new slug, read the
existing rows and compare index sets: a new cluster sharing half or more of its
indices with an existing row **is** that row, and takes its key. Mint a slug only
when nothing overlaps.

A refresh writes `count`, `indices` and `newest` and nothing else.
`ledger_row_set` leaves fields the call omits standing, so `state`, `disposition`
and `root_cause` survive untouched; `replace` drops them and discards the triage.
A refresh that finds a cluster's count unchanged still rewrites the row, which is
free.
