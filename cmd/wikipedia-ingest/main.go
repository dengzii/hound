package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runCLI(ctx context.Context, arguments []string, stdout, stderr io.Writer) error {
	config := importConfig{ValidatePipeline: true}
	flags := flag.NewFlagSet("wikipedia-ingest", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&config.DatasetURL, "dataset-url", environmentOr("WIKIPEDIA_DATASET_URL", ""), "base URL containing train_part_NNN.parquet files (or WIKIPEDIA_DATASET_URL)")
	flags.StringVar(&config.DatasetDir, "dataset-dir", "", "local directory containing train_part_NNN.parquet files; overrides dataset-url")
	flags.StringVar(&config.ServiceURL, "service-url", environmentOr("HOUND_SERVICE_URL", "http://127.0.0.1:17890"), "running Hound HTTP base URL")
	flags.StringVar(&config.QdrantURL, "qdrant-url", environmentOr("WIKIPEDIA_QDRANT_URL", "http://127.0.0.1:6333"), "Qdrant HTTP base URL used only by defer-indexing")
	flags.StringVar(&config.QdrantAPIKey, "qdrant-api-key", environmentOr("QDRANT_API_KEY", ""), "Qdrant API key used only by defer-indexing")
	flags.StringVar(&config.QdrantCollection, "qdrant-collection", "wikipedia", "Qdrant collection managed by defer-indexing")
	flags.IntVar(&config.StartPart, "start-part", 0, "first dataset part number")
	flags.IntVar(&config.PartCount, "part-count", 1, "number of sequential parquet parts to inspect")
	flags.Int64Var(&config.SkipRows, "skip-rows", 0, "rows to skip across selected parts")
	flags.IntVar(&config.MaxDocuments, "max-documents", 50, "maximum non-empty articles to import")
	flags.IntVar(&config.BatchSize, "batch-size", 10, "maximum documents submitted per ingestion task")
	flags.IntVar(&config.Concurrency, "concurrency", 8, "maximum ingestion tasks submitted and monitored concurrently")
	flags.IntVar(&config.MaxAttempts, "max-attempts", 3, "maximum attempts for each ingestion batch")
	flags.DurationVar(&config.RetryBackoff, "retry-backoff", 15*time.Second, "base delay before retrying a failed ingestion batch")
	flags.Int64Var(&config.MaxBatchBytes, "max-batch-bytes", 6<<20, "approximate maximum JSON bytes per submitted batch")
	flags.Int64Var(&config.MaxDownloadBytes, "max-download-bytes", 128<<20, "maximum bytes allowed for one parquet part")
	flags.StringVar(&config.DownloadDir, "download-dir", "", "temporary download directory; defaults to the system temp directory")
	flags.BoolVar(&config.KeepDownloads, "keep-downloads", false, "retain downloaded parquet parts")
	flags.BoolVar(&config.DryRun, "dry-run", false, "run preprocessing and chunking without calling the service")
	flags.BoolVar(&config.ValidatePipeline, "validate-pipeline", true, "validate every article with the production Wikipedia preprocessing and chunking pipeline")
	flags.BoolVar(&config.DeferIndexing, "defer-indexing", false, "disable Qdrant HNSW indexing during staged imports and restore it after the full dataset completes")
	flags.IntVar(&config.RestoreIndexingThreshold, "restore-indexing-threshold", 10000, "Qdrant indexing threshold restored after a deferred full import")
	flags.StringVar(&config.CheckpointFile, "checkpoint-file", environmentOr("WIKIPEDIA_CHECKPOINT_FILE", "wikipedia-ingest.checkpoint.json"), "durable progress file used to resume completed batches")
	flags.StringVar(&config.QuarantineFile, "quarantine-file", environmentOr("WIKIPEDIA_QUARANTINE_FILE", "wikipedia-ingest.quarantine.jsonl"), "append-only JSONL file for rejected articles")
	flags.BoolVar(&config.WaitForTasks, "wait", true, "wait for each ingestion task to complete before its worker accepts another batch")
	flags.DurationVar(&config.PollInterval, "poll-interval", 2*time.Second, "ingestion task polling interval")
	flags.DurationVar(&config.TaskTimeout, "task-timeout", 30*time.Minute, "maximum wait time for one ingestion task")
	flags.DurationVar(&config.RequestTimeout, "request-timeout", 2*time.Minute, "HTTP timeout for downloads and API requests")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Import a bounded sample of wikipedia-monthly-zh parquet rows into a running Hound service.")
		_, _ = fmt.Fprintln(stderr, "The command validates articles, quarantines failures, and checkpoints completed batches for safe resume.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}
	if err := config.Validate(); err != nil {
		return err
	}
	return newImporter(config, stdout).Run(ctx)
}

func environmentOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
