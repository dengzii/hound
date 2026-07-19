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

`-input` can be repeated. `-dir` recursively scans the common text, XML,
PDF, and Word extensions and reports skipped files. Use `-extensions ""` to
scan every file. Explicit `-input` paths are never filtered, which is useful
for checking a real PDF or DOCX:

```powershell
go run ./cmd/chunker-inspect -input .\documents\guide.pdf -strategy pdf -size 500 -parent-size 1500
go run ./cmd/chunker-inspect -input .\documents\guide.docx -strategy word -json > .\chunker-report.json
```

The process exits non-zero if any selected input fails. Text output shows the
resolved strategy, chunk ranges, parent grouping, metadata, and a bounded
content preview. `-json` emits one report containing full chunk and parent
content for machine checks.
