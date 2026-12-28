# Self-check

A clustering run has no answer key, so it has to falsify itself. Two tests do
that, and both run before the ledger is reported.

**The clusters partition the journal.** Sum the member counts, subtract one for
each entry deliberately placed in two clusters under step 2's overlap rule, and
the result equals the journal's entry count. A shortfall means entries were
dropped — usually the unclusterable singletons, which are rows too, one member
each. An excess the overlap list does not account for means an entry was filed
twice on a hunch, not because its text reports two independent failures. Report
both numbers, not the verdict alone.

**Every row the previous ledger held is still accounted for.** Read the prior
rows before writing any. For each one, name where it went this run: the same key,
a key it merged into under § Re-running's index-set rule, or a state that retired
it. A row that stopped appearing is a clustering bug — the entries behind it did
not go anywhere.

A cluster this run found that the previous one missed is expected; the journal
grows. Report the new ones.
