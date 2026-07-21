package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type cliOptions struct {
	serviceURL     string
	datasetPath    string
	modes          string
	concurrencies  string
	cutoffs        string
	repeat         int
	warmup         int
	timeout        time.Duration
	collection     string
	topK           int
	hnswEF         int
	evidenceLimit  int
	understand     bool
	rerank         bool
	vectorWeight   float64
	keywordWeight  float64
	seed           int64
	jsonOutputPath string
}

func run(args []string, stdout, stderr io.Writer) error {
	options := cliOptions{}
	flags := flag.NewFlagSet("retrieval-benchmark", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&options.serviceURL, "service-url", "http://127.0.0.1:17890", "Hound service base URL")
	flags.StringVar(&options.datasetPath, "dataset", "", "JSONL benchmark dataset with query relevance labels")
	flags.StringVar(&options.modes, "modes", "vector,hybrid", "comma-separated retrieval modes: vector, hybrid")
	flags.StringVar(&options.concurrencies, "concurrency", "1,4,8", "comma-separated worker counts")
	flags.StringVar(&options.cutoffs, "cutoffs", "1,3,10", "comma-separated metric cutoffs")
	flags.IntVar(&options.repeat, "repeat", 1, "measured repetitions of every query per scenario")
	flags.IntVar(&options.warmup, "warmup", 1, "unmeasured warmup repetitions of every query per mode")
	flags.DurationVar(&options.timeout, "timeout", 30*time.Second, "timeout for each search request")
	flags.StringVar(&options.collection, "collection", "wikipedia", "default collection when a dataset case does not override it")
	flags.IntVar(&options.topK, "top-k", 0, "requested result count; zero uses the largest cutoff")
	flags.IntVar(&options.hnswEF, "hnsw-ef", 0, "per-request HNSW ef; zero uses the Hound default")
	flags.IntVar(&options.evidenceLimit, "evidence-limit", 1, "matched child evidence returned per parent")
	flags.BoolVar(&options.understand, "understand", false, "enable query understanding")
	flags.BoolVar(&options.rerank, "rerank", false, "enable reranking for hybrid mode")
	flags.Float64Var(&options.vectorWeight, "vector-weight", 0.7, "hybrid vector weight")
	flags.Float64Var(&options.keywordWeight, "keyword-weight", 0.3, "hybrid keyword weight")
	flags.Int64Var(&options.seed, "seed", 1, "deterministic request-order shuffle seed")
	flags.StringVar(&options.jsonOutputPath, "json-output", "", "write the full JSON report to this path; '-' writes JSON to stdout")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Benchmark a running Hound service with labeled retrieval queries.")
		_, _ = fmt.Fprintln(stderr, "The dataset must contain one JSON object per line with query and relevant labels.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	config, err := options.config()
	if err != nil {
		return err
	}
	datasetFile, err := os.Open(options.datasetPath)
	if err != nil {
		return fmt.Errorf("open benchmark dataset: %w", err)
	}
	cases, err := loadBenchmarkCases(datasetFile, options.datasetPath)
	closeErr := datasetFile.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return fmt.Errorf("close benchmark dataset: %w", closeErr)
	}

	ctx := context.Background()
	report, err := runBenchmark(ctx, config, options.datasetPath, cases)
	if err != nil {
		return err
	}
	if options.jsonOutputPath != "-" {
		writeHumanReport(stdout, report)
	}
	if options.jsonOutputPath != "" {
		if err := writeJSONReport(stdout, options.jsonOutputPath, report); err != nil {
			return err
		}
	}
	return nil
}

func (options cliOptions) config() (benchmarkConfig, error) {
	if options.datasetPath == "" {
		return benchmarkConfig{}, errors.New("-dataset is required")
	}
	modes, err := parseModes(options.modes)
	if err != nil {
		return benchmarkConfig{}, err
	}
	concurrencies, err := parsePositiveInts(options.concurrencies, "concurrency")
	if err != nil {
		return benchmarkConfig{}, err
	}
	cutoffs, err := parsePositiveInts(options.cutoffs, "cutoffs")
	if err != nil {
		return benchmarkConfig{}, err
	}
	return newBenchmarkConfig(benchmarkConfig{
		ServiceURL:    options.serviceURL,
		Modes:         modes,
		Concurrencies: concurrencies,
		Cutoffs:       cutoffs,
		Repeat:        options.repeat,
		Warmup:        options.warmup,
		Timeout:       options.timeout,
		Collection:    options.collection,
		TopK:          options.topK,
		HNSWEF:        options.hnswEF,
		EvidenceLimit: options.evidenceLimit,
		Understand:    options.understand,
		Rerank:        options.rerank,
		VectorWeight:  options.vectorWeight,
		KeywordWeight: options.keywordWeight,
		Seed:          options.seed,
	})
}

func writeJSONReport(stdout io.Writer, path string, report benchmarkReport) error {
	var (
		writer io.Writer = stdout
		file   *os.File
		err    error
	)
	if path != "-" {
		file, err = os.Create(path)
		if err != nil {
			return fmt.Errorf("create JSON report: %w", err)
		}
		writer = file
	}
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		if file != nil {
			_ = file.Close()
		}
		return fmt.Errorf("encode JSON report: %w", err)
	}
	if file != nil {
		if err := file.Close(); err != nil {
			return fmt.Errorf("close JSON report: %w", err)
		}
	}
	return nil
}
