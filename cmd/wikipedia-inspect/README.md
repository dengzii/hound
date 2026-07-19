# Wikipedia preprocessing and chunk inspection

`wikipedia-inspect` reads real Wikipedia rows from one Parquet part and runs the
same Wikipedia preprocessor and smart chunker used by the ingestion pipeline.
It does not call the retrieval HTTP API, an embedding provider, or Qdrant.

The default profile uses 600-character child chunks, 80-character overlap, and
1800-character parent chunks. The report includes detected sections, section
types, parent/child ranges, character counts, relevant metadata, and content
previews. The production preprocessor also handles cleaned headings without a
trailing blank line, traditional/simplified reference and navigation labels,
multiline language-converter residue, categories, inline media layout options,
Wiki table attributes, and common HTML tags. Media captions and table cell text
remain available for chunking after their markup is removed.

Run it against a local Parquet part:

```bash
go run ./cmd/wikipedia-inspect \
  -source /srv/datasets/wikipedia/zh/train/train_part_050.parquet \
  -articles 3
```

Or inspect an HTTP-served part:

```powershell
go run ./cmd/wikipedia-inspect `
  -source https://datasets.example.org/wikipedia/zh/train_part_050.parquet `
  -articles 3
```

An SSH-accessible file can be copied locally before inspection:

```powershell
scp user@example.org:/srv/datasets/wikipedia/zh/train_part_050.parquet $env:TEMP/train_part_050.parquet
go run ./cmd/wikipedia-inspect -source $env:TEMP/train_part_050.parquet -articles 3
```

Use `-json` for a structured report or override `-size`, `-overlap`, and
`-parent-size` to compare alternative chunk profiles. `-skip-rows` selects a
later region in the Parquet part, and `-preview 0` suppresses content previews.
The default `-min-chars 1000` skips stubs that cannot exercise chunk boundaries;
set it to zero when inspecting short articles is intentional.
