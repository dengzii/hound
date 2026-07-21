package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoadBenchmarkCases(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"id":"one","query":"first","difficulty":" Hard ","tags":[" Alias ","alias","  "],"relevant":[{"document_id":"doc-1","titles":[" First "]}]}`,
		``,
		`{"id":"two","query":"second","collection":"documents","relevant":[{"titles":["Second"]}]}`,
	}, "\n"))
	cases, err := loadBenchmarkCases(input, "test.jsonl")
	if err != nil {
		t.Fatalf("load benchmark cases: %v", err)
	}
	if len(cases) != 2 || cases[0].Relevant[0].Titles[0] != "First" || cases[1].Collection != "documents" {
		t.Fatalf("unexpected cases: %#v", cases)
	}
	if cases[0].Difficulty != "hard" || len(cases[0].Tags) != 1 || cases[0].Tags[0] != "alias" {
		t.Fatalf("unexpected normalized dimensions: %#v", cases[0])
	}
}

func TestBundledChallengeDataset(t *testing.T) {
	file, err := os.Open("testdata/wikipedia-zh-challenging.jsonl")
	if err != nil {
		t.Fatalf("open challenge dataset: %v", err)
	}
	defer file.Close()
	cases, err := loadBenchmarkCases(file, file.Name())
	if err != nil {
		t.Fatalf("load challenge dataset: %v", err)
	}
	if len(cases) < 50 {
		t.Fatalf("challenge dataset is unexpectedly small: %d", len(cases))
	}
	difficulties := make(map[string]int)
	tags := make(map[string]int)
	for _, item := range cases {
		if item.Difficulty == "" || len(item.Tags) == 0 {
			t.Fatalf("case %q requires difficulty and tags", item.ID)
		}
		difficulties[item.Difficulty]++
		for _, tag := range item.Tags {
			tags[tag]++
		}
	}
	for _, difficulty := range []string{"medium", "hard", "extreme"} {
		if difficulties[difficulty] == 0 {
			t.Fatalf("challenge dataset has no %s cases", difficulty)
		}
	}
	for _, tag := range []string{"ambiguous", "boundary", "fuzzy", "long_query", "typo"} {
		if tags[tag] == 0 {
			t.Fatalf("challenge dataset has no %s cases", tag)
		}
	}
}

func TestEvaluateQualityDeduplicatesRelevantLabels(t *testing.T) {
	hits := []searchHit{
		{DocumentID: "noise", Metadata: map[string]any{"title": "Noise"}},
		{DocumentID: "doc-a", Metadata: map[string]any{"title": "Alpha"}},
		{DocumentID: "doc-a", Metadata: map[string]any{"title": "Alpha"}},
		{DocumentID: "doc-b", Metadata: map[string]any{"title": "Beta"}},
	}
	labels := []relevanceLabel{
		{DocumentID: "doc-a", Titles: []string{"Alpha"}},
		{Titles: []string{"Beta"}},
	}
	quality := evaluateQuality(hits, labels, []int{1, 3, 4})
	if quality[0].Recall != 0 || quality[0].Precision != 0 || quality[0].HitRate != 0 {
		t.Fatalf("unexpected quality@1: %#v", quality[0])
	}
	if quality[1].Recall != 0.5 || quality[1].Precision != 1.0/3.0 || quality[1].MRR != 0.5 {
		t.Fatalf("unexpected quality@3: %#v", quality[1])
	}
	if quality[2].Recall != 1 || quality[2].Precision != 0.5 || quality[2].MRR != 0.5 || quality[2].NDCG <= 0 {
		t.Fatalf("unexpected quality@4: %#v", quality[2])
	}
}

func TestExecuteScenarioUsesRequestedConcurrency(t *testing.T) {
	var inFlight atomic.Int32
	var maximum atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		current := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(writer, `{"mode":"vector","hits":[{"id":"hit","document_id":"doc","metadata":{"title":"Target"}}]}`)
	}))
	defer server.Close()

	config, err := newBenchmarkConfig(benchmarkConfig{
		ServiceURL: server.URL, Modes: []benchmarkMode{modeVector}, Concurrencies: []int{4}, Cutoffs: []int{1},
		Repeat: 2, Timeout: time.Second, Collection: "documents", TopK: 1, EvidenceLimit: 1,
		VectorWeight: 0.7, KeywordWeight: 0.3, Seed: 1,
	})
	if err != nil {
		t.Fatalf("prepare config: %v", err)
	}
	cases := []benchmarkCase{
		{ID: "one", Query: "one", Relevant: []relevanceLabel{{DocumentID: "doc"}}},
		{ID: "two", Query: "two", Relevant: []relevanceLabel{{DocumentID: "doc"}}},
		{ID: "three", Query: "three", Relevant: []relevanceLabel{{DocumentID: "doc"}}},
		{ID: "four", Query: "four", Relevant: []relevanceLabel{{DocumentID: "doc"}}},
	}
	report := executeScenario(context.Background(), server.Client(), config, modeVector, 4, cases)
	if report.Requests != 8 || report.Successful != 8 || report.Errors != 0 || report.Quality[0].Recall != 1 {
		t.Fatalf("unexpected report: %#v", report)
	}
	if maximum.Load() < 2 {
		t.Fatalf("requests were not concurrent: maximum=%d", maximum.Load())
	}
}

func TestLatencyStatsUsesNearestRank(t *testing.T) {
	stats := latencyStats([]time.Duration{time.Millisecond, 5 * time.Millisecond, 3 * time.Millisecond, 2 * time.Millisecond})
	if stats.MinMS != 1 || stats.P50MS != 2 || stats.P95MS != 5 || stats.MaxMS != 5 {
		t.Fatalf("unexpected latency stats: %#v", stats)
	}
}

func TestSummarizeScenarioIncludesDifficultyAndTagSlices(t *testing.T) {
	results := []requestResult{
		{
			Case:    benchmarkCase{ID: "one", Difficulty: "hard", Tags: []string{"ambiguous"}, Relevant: []relevanceLabel{{DocumentID: "doc"}}},
			Latency: 10 * time.Millisecond, StatusCode: http.StatusOK, Hits: []searchHit{{DocumentID: "doc"}},
		},
		{
			Case:    benchmarkCase{ID: "two", Difficulty: "hard", Tags: []string{"typo"}, Relevant: []relevanceLabel{{DocumentID: "doc"}}},
			Latency: 20 * time.Millisecond, Err: context.DeadlineExceeded,
		},
	}
	report := summarizeScenario(modeVector, 1, time.Second, []int{1}, results)
	if len(report.Slices) != 3 {
		t.Fatalf("expected difficulty plus two tag slices, got %#v", report.Slices)
	}
	hard := report.Slices[0]
	if hard.Dimension != "difficulty" || hard.Value != "hard" || hard.Queries != 2 || hard.Errors != 1 {
		t.Fatalf("unexpected hard slice: %#v", hard)
	}
	if hard.Quality[0].Recall != 0.5 || hard.Latency.P95MS != 20 {
		t.Fatalf("unexpected hard slice metrics: %#v", hard)
	}
}
