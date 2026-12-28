# Worked example: an entry that was already fixed

The shape recurs often enough to check for first. To illustrate: a papercut says
some skill's reference file documents a subsystem the repo has since migrated
away from. The doc was rewritten days after the complaint was filed, and a later
papercut records the re-read that proves it — grepping the skill's directory for
the old subsystem's names returns nothing.

So the first entry needed no action from the day after it was filed, and the
second exists only because there was nowhere to say so. In the ledger that is one
row, not a cluster:

```sh
cc-notes ledger row set <ledger-id> --key entry:<n> \
  --field state=stale \
  --field disposition="none - superseded by papercut idx <m>, which verified the fix"
```

Check for this before routing any cluster. An entry naming a file settles in one
read.
