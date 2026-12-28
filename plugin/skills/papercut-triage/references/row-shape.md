# Row shape

| field | holds |
|---|---|
| `cluster` | the cluster's title in ordinary words |
| `count` | member count |
| `indices` | member indices, comma-separated, ascending |
| `newest` | `ts` of the newest member, as `YYYY-MM-DD` |
| `state` | `open`, `triaged`, `fixed` or `stale` |
| `root_cause` | one sentence: the thing that would close every member |
| `disposition` | `task <id>`, `doc <file>:<line>`, or empty |
| `evidence` | the `papercut show` call reading the clearest member |

Two kinds of row live in one ledger, distinguished by key prefix.
`cluster:<slug>` is a cluster. `entry:<index>` is a single papercut whose
disposition is its own, which is how one entry gets marked without a cluster
around it.
