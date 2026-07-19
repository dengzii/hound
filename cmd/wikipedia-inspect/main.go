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

	"github.com/dengzii/hound/internal/application"
)

type options struct {
	source           string
	skipRows         int64
	articles         int
	minimumChars     int
	chunkSize        int
	chunkOverlap     int
	parentSize       int
	preview          int
	json             bool
	maxDownloadBytes int64
	requestTimeout   time.Duration
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runCLI(ctx context.Context, arguments []string, stdout, stderr io.Writer) error {
	_, chunkingDefaults := application.WikipediaProfileDefaults()
	config := options{}
	flags := flag.NewFlagSet("wikipedia-inspect", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&config.source, "source", "", "local path or HTTP(S) URL of one Wikipedia parquet part")
	flags.Int64Var(&config.skipRows, "skip-rows", 0, "rows to skip before selecting non-empty articles")
	flags.IntVar(&config.articles, "articles", 3, "maximum non-empty articles to inspect")
	flags.IntVar(&config.minimumChars, "min-chars", 1000, "minimum Unicode characters required for a selected article; zero disables the filter")
	flags.IntVar(&config.chunkSize, "size", chunkingDefaults.Size, "child chunk size in Unicode characters")
	flags.IntVar(&config.chunkOverlap, "overlap", chunkingDefaults.Overlap, "child chunk overlap in Unicode characters")
	flags.IntVar(&config.parentSize, "parent-size", chunkingDefaults.ParentSize, "parent chunk size in Unicode characters")
	flags.IntVar(&config.preview, "preview", 180, "maximum content preview characters; zero disables previews")
	flags.BoolVar(&config.json, "json", false, "emit a machine-readable JSON report")
	flags.Int64Var(&config.maxDownloadBytes, "max-download-bytes", 128<<20, "maximum bytes accepted from an HTTP source")
	flags.DurationVar(&config.requestTimeout, "request-timeout", 2*time.Minute, "HTTP source request timeout")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Inspect Wikipedia preprocessing and chunking against real parquet rows without writing to Hound or Qdrant.")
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
	if err := config.validate(); err != nil {
		return err
	}
	return inspect(ctx, config, stdout)
}

func (config options) validate() error {
	if strings.TrimSpace(config.source) == "" {
		return errors.New("-source is required")
	}
	if config.skipRows < 0 {
		return errors.New("-skip-rows must not be negative")
	}
	if config.articles <= 0 {
		return errors.New("-articles must be positive")
	}
	if config.minimumChars < 0 {
		return errors.New("-min-chars must not be negative")
	}
	if config.chunkSize <= 0 {
		return errors.New("-size must be positive")
	}
	if config.chunkOverlap < 0 || config.chunkOverlap >= config.chunkSize {
		return errors.New("-overlap must be non-negative and smaller than -size")
	}
	if config.parentSize < config.chunkSize {
		return errors.New("-parent-size must be greater than or equal to -size")
	}
	if config.preview < 0 {
		return errors.New("-preview must not be negative")
	}
	if config.maxDownloadBytes <= 0 {
		return errors.New("-max-download-bytes must be positive")
	}
	if config.requestTimeout <= 0 {
		return errors.New("-request-timeout must be positive")
	}
	return nil
}
