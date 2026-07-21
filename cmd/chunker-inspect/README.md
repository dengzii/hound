# Preprocessing and chunking inspection tool

These commands exercise the production `smart.Preprocessor.PreprocessReader`
and `smart.Chunker.Chunk` stages with real files. They do not start the HTTP
service, a vector database, or a test server.

From the repository root:

```powershell
# One file
go run ./cmd/chunker-inspect -input .\cmd\chunker-inspect\testdata\guide.md

# Every supported file under a directory
go run ./cmd/chunker-inspect -dir .\cmd\chunker-inspect\testdata

# A curated corpus listed one path per line
go run ./cmd/chunker-inspect -manifest .\cmd\chunker-inspect\testdata\manifest.txt -json
```

`-input` can be repeated. `-dir` recursively scans supported text, structured
data, HTML, source code, XML, PDF, and Word extensions. Use `-extensions ""`
to scan every file. The extension filter only applies to directory scans;
exclude and size filters apply to all inputs.

```powershell
go run ./cmd/chunker-inspect -input .\documents\guide.pdf -strategy pdf -size 500 -parent-size 1500
go run ./cmd/chunker-inspect -input .\documents\guide.docx -strategy word -json > .\chunker-report.json
```

For a large corpus, emit aggregate statistics without retaining chunk text:

```powershell
go run ./cmd/chunker-inspect -dir .\data\laws -corpus-profile laws -strategy legal -size 800 -overlap 80 -parent-size 2400 -max-tokens 512 -summary-only -json
go run ./cmd/chunker-inspect -dir .\data\rwkv -corpus-profile rwkv -min-file-size 32 -max-file-size 33554432 -summary-only
```

`-exclude` is repeatable and supports `*`, `**`, and `?`. Exact SHA-256
content duplicates are skipped by default; use `-deduplicate=false` when each
copy must be measured independently. Within each document, normalized exact
duplicates and conservative long near-duplicates are removed by default; use
`-deduplicate-chunks=false` to inspect the unfiltered chunk stream.
`-min-file-size` and `-max-file-size` are byte limits, with zero meaning no
upper limit. `-max-tokens` adds a
deterministic estimated-token ceiling while the character size remains a hard
limit. `-corpus-profile rwkv` excludes generated caches, training records,
tokenizer vocabulary dumps, search captures, and root collector manifests.
`-corpus-profile laws` limits a full `data/laws` scan to the downloaded
documents by excluding the catalog and root collector support files. Explicit
`-exclude` patterns are applied in addition to the selected profile.

The process exits non-zero if any selected input fails. Text output shows the
aggregate file/chunk/parent counts, Unicode-length statistics, strategy counts,
exact/near duplicate removals, and categorized failures. Without
`-summary-only`, it also shows resolved strategies, chunk ranges, parent
grouping, metadata, and bounded previews.
`-json` emits the same summary plus full per-file chunk and parent data unless
summary-only mode is enabled. Low-quality PDF text is reported separately from
PDFs with no text layer. Scanned PDFs still require OCR before inspection, and
legacy `.doc` files must be converted to DOCX when no service-side converter is
configured.

The `legal` strategy restores adjacent article boundaries when PDF extraction
removes line breaks, tracks book/division/chapter/section/article hierarchy,
separates trailing legislative explanations, and removes repeated PDF margins.
Use representative source documents to verify article counts because scanned or
unusually encoded PDFs still depend on OCR or upstream text extraction quality.
