# Benchmark

This measures how well `search` finds the right tool, and how fast. It runs offline.

```sh
go run ./cmd/bench --method tap                                   # tap's search
go run ./cmd/bench --method legacy                                # what tap used before
go run ./cmd/bench --input corpus.json --rankings rankings.json   # someone else's rankings
go test ./internal/discovery -run '^$' -bench . -benchmem         # ranking speed by catalog size
go test ./test -run '^$' -bench '^BenchmarkDiscoveryCall$'        # a search and a call, end to end
```

## The corpus

`corpus.json` has 20 tools and 26 queries, two of which no tool answers. It covers tools with the
same name in two services, filler words, words found only in schemas, misspellings and Spanish. tap's
search puts the right tool first in 23 of the 24 that have one; the old one did in 15. It misses
"notify the team", which shares no word with the tool that does it.

The corpus was written along with tap's search, so it shows when a change makes search worse. It
does not show how tap compares with anything else.

Tools have an `id`, a `server` and their MCP `definition`. Queries have the `query` and `accept`, the
ids that answer it; an empty list means nothing should be found. Rankings are a JSON object from
each query to the ids in order. The report gives recall at 1, 5 and 8, mean reciprocal rank, how
often nothing was rightly found, and the bytes of the first eight definitions.

## Speed

`BenchmarkDiscoveryCall` searches for the fixture's tool, calls it and checks the answer. `cold`
includes starting tap and the server; `warm` uses both again. It measures tap's own overhead, not
a real server's.

## Agent runs

`go run ./cmd/bench --runs runs.json` summarizes runs of an agent that something else recorded: one
line for each system and model, with success rate, cost per success, latency and calls. It refuses
runs whose tasks, settings or budgets do not match across systems.

```json
[
  {
    "system":"tap-pinned-revision",
    "model":"provider/pinned-model-id",
    "model_settings":"temperature=0;reasoning=fixed;prompt=HASH",
    "task":"task-001",
    "trial":0,
    "environment":"fixture-snapshot-HASH",
    "budget":"calls=40;seconds=120;tokens=20000",
    "verified":true,
    "success":true,
    "input_tokens":1234,
    "output_tokens":321,
    "cost_usd":0.01,
    "latency_ms":1200,
    "tool_calls":4,
    "searches":1,
    "retries":0,
    "backend_starts":1,
    "process_tree_rss_bytes":20000000
  }
]
```

The values are an example, not measurements. `verified` means that something other than the agent
checked the outcome.
