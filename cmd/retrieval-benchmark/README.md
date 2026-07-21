# Retrieval benchmark

`retrieval-benchmark` measures a running Hound service rather than an in-process
mock. It supports vector and hybrid retrieval, multiple concurrency levels, and
labeled JSONL queries. The report includes:

- request throughput and error rate;
- latency min/mean/p50/p95/p99/max;
- Recall@K, Precision@K, HitRate@K, MRR@K, and binary nDCG@K;
- status-code counts and bounded error examples;
- quality and latency grouped by dataset `difficulty` and `tags`;
- optional machine-readable JSON output.

From the repository root:

```shell
go run ./cmd/retrieval-benchmark \
  -service-url http://192.168.0.18:8080 \
  -modes vector,hybrid \
  -concurrency 8,16,32,64 \
  -cutoffs 1,3,10 \
  -repeat 3 \
  -warmup 1 \
  -timeout 30s \
  -json-output ./retrieval-benchmark-report.json \
  -dataset ./cmd/retrieval-benchmark/testdata/wikipedia-zh-smoke.jsonl
```

`-warmup 1` runs every query once per mode before measurements. This opens the
lazy Bleve collection and warms common Qdrant pages. Use `-warmup 0` when cold
startup latency is intentionally under test. Requests are shuffled with a
deterministic seed inside each measured scenario.

The largest cutoff is used as `top_k` unless `-top-k` is set. A positive
`-hnsw-ef` overrides the deployed Hound default. Hybrid requests default to
`vector_weight=0.7`, `keyword_weight=0.3`, with query understanding and rerank
disabled.

## Dataset format

Each non-empty JSONL line is one query:

```json
{"id":"mirage","query":"海市蜃楼形成的物理原因","intent":"factoid","difficulty":"medium","tags":["science","factoid"],"relevant":[{"document_id":"optional-stable-id","titles":["海市蜃楼"]}]}
```

`relevant` is a list of relevance judgments. A returned hit matches a judgment
when its `document_id` matches or its `metadata.title`,
`metadata.wikipedia_title`, or `metadata.entity_name` equals one of the title
aliases after whitespace/case normalization. Each judgment can match at most
once, so multiple parent hits from the same document do not inflate quality.

Recall and Precision are only as complete as the labels. The bundled Wikipedia
file is a smoke set with a small number of obvious relevant articles; it is
useful for regression and concurrency checks, but its Precision@K is not a
substitute for exhaustive human qrels. Production model comparisons should add
stable document IDs and all judged relevant documents for each query.

The bundled datasets serve different purposes:

- `wikipedia-zh-smoke.jsonl` is the small, stable concurrency and regression
  baseline;
- `wikipedia-zh-challenging.jsonl` covers aliases, omitted entity names,
  ambiguous terms, negative context, misspellings, Traditional Chinese,
  mixed-language input, long multi-clue questions, and terse boundary queries.

Challenge cases carry `difficulty` (`medium`, `hard`, or `extreme`) and one or
more `tags`. The JSON report writes these aggregates to `scenarios[].slices`,
and the text report prints them at the largest requested cutoff. Run the smoke
and challenge files separately so a changed challenge mix does not hide a
regression in the stable smoke baseline.

Failed requests are included as zero-quality results. This prevents timeouts or
HTTP errors under load from making Recall@K appear artificially high.
