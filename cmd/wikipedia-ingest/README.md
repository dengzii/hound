# Wikipedia Parquet importer

This command imports a bounded or complete `wikipedia-monthly-zh` Parquet
dataset into a running Hound service. Each Parquet row becomes one document
with stable Wikipedia page IDs and encyclopedia retrieval metadata. Requests use
`document_type=wikipedia`, so the service routes them to the dedicated `wikipedia`
collection and applies its Wikipedia section and chunking profile.

The source server does not support HTTP Range requests, so the command downloads
one part at a time to a temporary file, reads only the requested rows, then
deletes the file. When the Parquet parts are already on the service host, use
`-dataset-dir` to read them directly without an HTTP server or temporary copy.
Defaults are deliberately bounded: one part, 50 documents, and 10 documents per
ingestion task, with up to eight tasks processed concurrently.

Every selected article is run through the same Wikipedia preprocessor and smart
chunker used by Hound before it is submitted. Articles that cannot produce
searchable chunks are skipped and appended to `wikipedia-ingest.quarantine.jsonl`.
The importer never clears a collection or deletes database contents.

```powershell
# Run preprocessing and chunking for 10 rows without writing to the service.
go run ./cmd/wikipedia-ingest `
  -dataset-url https://datasets.example.org/wikipedia/zh/ `
  -dry-run `
  -max-documents 10

# Import 20 articles into the locally configured service.
go run ./cmd/wikipedia-ingest `
  -service-url http://127.0.0.1:9092 `
  -max-documents 20 `
  -batch-size 5 `
  -concurrency 4

# Continue from another dataset part and skip its first 100 rows.
go run ./cmd/wikipedia-ingest -start-part 12 -part-count 1 -skip-rows 100

# Read a local dataset directory directly.
go run ./cmd/wikipedia-ingest `
  -dataset-dir D:\datasets\wikipedia-monthly-zh\train `
  -service-url http://127.0.0.1:17890 `
  -part-count 10 `
  -max-documents 50000
```

Set `WIKIPEDIA_DATASET_URL` instead of passing `-dataset-url` on every run.
Either `-dataset-url` or `-dataset-dir` is required.

By default each worker waits for its asynchronous ingestion task to finish
before accepting another batch. `-concurrency` bounds the number of in-flight
tasks; keep it aligned with `ingestion.workers` on the service. Use `-wait=false`
only when the ingestion queue and embedding provider have enough capacity.
Failed batches are retried up to three times with a linearly increasing delay;
use `-max-attempts` and `-retry-backoff` to tune that behavior. Completion logs
include aggregate throughput and an ETA for long-running imports.

If a submitted task is still `queued` or `running` when `-task-timeout` expires,
the importer stops without submitting that batch again. Resume only after
checking the original task; terminal `failed` tasks remain eligible for retry.

## Indexing TODO

- Route Bleve bulk replacements through a bounded single writer that coalesces
  records across ingestion tasks.
- [P0] After the Wikipedia importer and ingestion queue drain, create a keyword
  payload index for `_system.record_kind` before restoring Qdrant HNSW indexing;
  add indexes for other metadata fields only when production filters require
  them.
- [P0] Restore `indexing_threshold=10000` only after the final import stage and
  ingestion queue have drained. Treat the build as complete only when
  `indexed_vectors_count` has converged, `optimizer_status=ok`, and the Qdrant
  update and optimization queues are empty.
- [P0] Check disk headroom immediately before the final HNSW build. The
  2026-07-19 planning snapshot at 969,340 committed documents contained
  12,080,846 points and used about 147.4 GB before HNSW; the current ratios
  project roughly 24.9 million points and 304 GB at the two-million-document
  target, excluding HNSW and temporary segment-build space. This is a frozen
  capacity baseline, not a live progress value.
- [P1] Replace per-document Qdrant delete/upsert calls with task-level
  operations: delete all replaced document IDs once, issue size-bounded point
  batches, and wait at the task durability boundary instead of after every
  document. Preserve the current rule that committed progress is reported only
  after both vector and lexical replacement succeed.
- [P1] Before the final HNSW build, confirm the collection-level `m=16` and
  `ef_construct=100` baseline. Changing these later is possible but requires a
  large HNSW/segment rebuild.
- [P1] After HNSW reports healthy, benchmark recall and latency with a fixed
  query set while sweeping request-level `hnsw_ef`, `top_k`, child candidate
  expansion, hybrid weights, and reranking. These are query-time changes and
  do not require re-embedding.
- [P1] Reduce query payload and round trips: summary routing needs only document
  identity, so request selected payload fields instead of the complete content
  and metadata; batch independent summary and child searches where the Qdrant
  API boundary permits it.
- [P2] After an unquantized baseline is recorded, evaluate scalar quantization
  on the existing collection for recall, latency, disk, and RAM, including an
  `always_ram=true` trial with an explicit shared-host memory budget. It can be
  enabled later, but it adds a large background optimization workload and does
  not replace the original vectors on disk.
- [P2] Rework parent storage in the next full-ingestion design. Parent records
  are loaded by deterministic ID and are not vector-searched, but each currently
  stores a duplicate 2560-dimensional child vector. In the latest 100-task
  sample, parents were about 29.7% of all vector records; removing those vectors
  would save a projected 76.9 GB of raw vector storage at two million documents.
- [P2] Benchmark summary cardinality before the next full ingestion. The same
  sample placed summaries at about 31.2% of vector records; reducing section
  summaries to one document summary would save a projected 60.2 GB of raw
  vectors, but must first preserve summary-routing recall.
- [P2] Treat changes to the embedding model/dimensions, embedding input
  template, Wikipedia preprocessing/chunking, or parent/summary topology as a
  deliberate full re-ingestion project; do not change them during this import
  without accepting that cost. For that project, benchmark 1024-dimensional or
  float16 vector storage against the current 2560-dimensional float32 baseline;
  the dimension change alone could reduce projected raw vectors from about
  258.8 GB to 103.5 GB if retrieval quality remains acceptable.

## Stop and resume

Actual imports default to `wikipedia-ingest.checkpoint.json`. The checkpoint is
updated only after an ingestion task reports `completed`. Press `Ctrl+C` or send
`SIGTERM` to stop the importer, then run the same command again to resume from
the last contiguous completed batch. A small number of documents may be replayed
after an abrupt interruption; stable document and point IDs make that replay
idempotent.

`-max-documents` is the cumulative target when a checkpoint is enabled. This
allows a staged run: start with `-max-documents 50000`, inspect the checkpoint and
database growth, then continue with a larger target using the same command and
checkpoint file. Do not change the dataset source, part range, or initial
`-skip-rows` value for an existing checkpoint.

Use explicit durable paths for long-running server imports:

```bash
./wikipedia-ingest \
  -dataset-dir /srv/datasets/wikipedia/zh/train \
  -part-count 305 \
  -max-documents 2000000 \
  -concurrency 8 \
  -checkpoint-file /var/lib/hound/wikipedia-ingest.checkpoint.json \
  -quarantine-file /var/lib/hound/wikipedia-ingest.quarantine.jsonl \
  -defer-indexing \
  -qdrant-url http://127.0.0.1:6333 \
  -qdrant-collection wikipedia \
  -restore-indexing-threshold 10000
```

## Deferred Qdrant indexing

`-defer-indexing` prepares Qdrant for a bulk import before any document is
submitted. It creates a keyword payload index for `_system.document_id` and
sets the collection optimizer `indexing_threshold` to `0`, preventing new
segments from building HNSW during the import. Existing indexed segments are
preserved.

The deferred mode is checkpoint-bound. A staged target, retry, or interrupted
run leaves indexing disabled so the next invocation can continue without
rebuilding HNSW between stages. Once the importer reaches the actual end of all
selected Parquet parts, it marks the checkpoint complete and restores
`-restore-indexing-threshold`. If the process exits after checkpoint completion
but before restoration, rerunning the same command restores indexing before it
exits.

Use a cumulative `-max-documents` larger than the accepted article count for
the final stage so the importer can observe the end of the dataset. While
indexing is deferred, large-collection vector searches may fall back to slower
scans. Treat the import as complete only after Qdrant reports
`optimizer_status=ok` and its update queue is empty.

After a staged import has stopped and the Hound ingestion queue is empty, use
the project scripts to restore HNSW indexing and monitor the background build:

```bash
QDRANT_URL=http://127.0.0.1:6333 \
  bash deploy/restore-wikipedia-indexing.sh

QDRANT_URL=http://127.0.0.1:6333 \
  WATCH_INTERVAL=10 \
  bash deploy/watch-wikipedia-indexing.sh
```

Use `bash deploy/watch-wikipedia-indexing.sh --once` for a single status
snapshot. The scripts also accept `QDRANT_COLLECTION`, `QDRANT_API_KEY`, and
`QDRANT_INDEXING_THRESHOLD` environment variables. Leave indexing deferred if
another staged import will start immediately; the next `-defer-indexing` run
would disable HNSW construction again.

`-dry-run` ignores the checkpoint and never calls Hound, but still performs full
preprocessing and chunking and appends failures to the quarantine file. Disable
`-validate-pipeline` only for low-level Parquet mapping diagnostics; doing so for
an actual import can allow one malformed article to fail an entire service task.
