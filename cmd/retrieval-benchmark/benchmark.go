package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

const maxSearchResponseBytes = 32 << 20

type benchmarkMode string

const (
	modeVector benchmarkMode = "vector"
	modeHybrid benchmarkMode = "hybrid"
)

type benchmarkConfig struct {
	ServiceURL    string
	Modes         []benchmarkMode
	Concurrencies []int
	Cutoffs       []int
	Repeat        int
	Warmup        int
	Timeout       time.Duration
	Collection    string
	TopK          int
	HNSWEF        int
	EvidenceLimit int
	Understand    bool
	Rerank        bool
	VectorWeight  float64
	KeywordWeight float64
	Seed          int64
}

type relevanceLabel struct {
	DocumentID string   `json:"document_id,omitempty"`
	Titles     []string `json:"titles,omitempty"`
}

type benchmarkCase struct {
	ID          string           `json:"id"`
	Query       string           `json:"query"`
	Collection  string           `json:"collection,omitempty"`
	Intent      string           `json:"intent,omitempty"`
	Difficulty  string           `json:"difficulty,omitempty"`
	Tags        []string         `json:"tags,omitempty"`
	Instruction string           `json:"instruction,omitempty"`
	Filter      map[string]any   `json:"filter,omitempty"`
	Relevant    []relevanceLabel `json:"relevant"`
}

type searchHit struct {
	ID         string         `json:"id"`
	DocumentID string         `json:"document_id"`
	Metadata   map[string]any `json:"metadata"`
}

type searchResponse struct {
	Hits []searchHit `json:"hits"`
}

type requestResult struct {
	Case       benchmarkCase
	Latency    time.Duration
	StatusCode int
	Hits       []searchHit
	Err        error
}

type latencyStatistics struct {
	MinMS  float64 `json:"min_ms"`
	MeanMS float64 `json:"mean_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	P99MS  float64 `json:"p99_ms"`
	MaxMS  float64 `json:"max_ms"`
}

type qualityStatistics struct {
	K         int     `json:"k"`
	Recall    float64 `json:"recall"`
	Precision float64 `json:"precision"`
	HitRate   float64 `json:"hit_rate"`
	MRR       float64 `json:"mrr"`
	NDCG      float64 `json:"ndcg"`
}

type sliceStatistics struct {
	Dimension  string              `json:"dimension"`
	Value      string              `json:"value"`
	Queries    int                 `json:"queries"`
	Requests   int                 `json:"requests"`
	Successful int                 `json:"successful"`
	Errors     int                 `json:"errors"`
	ErrorRate  float64             `json:"error_rate"`
	Latency    latencyStatistics   `json:"latency"`
	Quality    []qualityStatistics `json:"quality"`
}

type scenarioReport struct {
	Mode          benchmarkMode       `json:"mode"`
	Concurrency   int                 `json:"concurrency"`
	Requests      int                 `json:"requests"`
	Successful    int                 `json:"successful"`
	Errors        int                 `json:"errors"`
	ErrorRate     float64             `json:"error_rate"`
	ElapsedMS     float64             `json:"elapsed_ms"`
	ThroughputRPS float64             `json:"throughput_rps"`
	Latency       latencyStatistics   `json:"latency"`
	Quality       []qualityStatistics `json:"quality"`
	Slices        []sliceStatistics   `json:"slices,omitempty"`
	StatusCodes   map[string]int      `json:"status_codes"`
	ErrorExamples []string            `json:"error_examples,omitempty"`
}

type benchmarkReport struct {
	StartedAt  time.Time        `json:"started_at"`
	FinishedAt time.Time        `json:"finished_at"`
	ServiceURL string           `json:"service_url"`
	Dataset    string           `json:"dataset"`
	Queries    int              `json:"queries"`
	Repeat     int              `json:"repeat"`
	Warmup     int              `json:"warmup"`
	TopK       int              `json:"top_k"`
	Cutoffs    []int            `json:"cutoffs"`
	HNSWEF     int              `json:"hnsw_ef,omitempty"`
	Scenarios  []scenarioReport `json:"scenarios"`
}

type queryQuality struct {
	Recall    float64
	Precision float64
	HitRate   float64
	MRR       float64
	NDCG      float64
}

func newBenchmarkConfig(config benchmarkConfig) (benchmarkConfig, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(config.ServiceURL))
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return benchmarkConfig{}, errors.New("-service-url must be an absolute HTTP(S) URL")
	}
	config.ServiceURL = strings.TrimRight(parsedURL.String(), "/")
	config.Collection = strings.TrimSpace(config.Collection)
	if len(config.Modes) == 0 {
		return benchmarkConfig{}, errors.New("at least one retrieval mode is required")
	}
	if len(config.Concurrencies) == 0 || len(config.Cutoffs) == 0 {
		return benchmarkConfig{}, errors.New("concurrency and cutoffs must not be empty")
	}
	if config.Repeat <= 0 {
		return benchmarkConfig{}, errors.New("-repeat must be greater than zero")
	}
	if config.Warmup < 0 {
		return benchmarkConfig{}, errors.New("-warmup must not be negative")
	}
	if config.Timeout <= 0 {
		return benchmarkConfig{}, errors.New("-timeout must be greater than zero")
	}
	if config.HNSWEF < 0 {
		return benchmarkConfig{}, errors.New("-hnsw-ef must not be negative")
	}
	if config.EvidenceLimit < 1 || config.EvidenceLimit > 20 {
		return benchmarkConfig{}, errors.New("-evidence-limit must be between 1 and 20")
	}
	if !finiteNonNegative(config.VectorWeight) || !finiteNonNegative(config.KeywordWeight) || config.VectorWeight+config.KeywordWeight == 0 {
		return benchmarkConfig{}, errors.New("hybrid weights must be finite, non-negative, and not both zero")
	}
	maxCutoff := config.Cutoffs[len(config.Cutoffs)-1]
	if maxCutoff > 100 {
		return benchmarkConfig{}, errors.New("cutoffs must not exceed 100")
	}
	if config.TopK == 0 {
		config.TopK = maxCutoff
	}
	if config.TopK < maxCutoff || config.TopK > 100 {
		return benchmarkConfig{}, errors.New("-top-k must be at least the largest cutoff and at most 100")
	}
	return config, nil
}

func finiteNonNegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func parseModes(value string) ([]benchmarkMode, error) {
	parts := strings.Split(value, ",")
	result := make([]benchmarkMode, 0, len(parts))
	seen := make(map[benchmarkMode]struct{}, len(parts))
	for _, part := range parts {
		mode := benchmarkMode(strings.ToLower(strings.TrimSpace(part)))
		switch mode {
		case modeVector, modeHybrid:
		default:
			return nil, fmt.Errorf("unsupported retrieval mode %q", part)
		}
		if _, exists := seen[mode]; exists {
			continue
		}
		seen[mode] = struct{}{}
		result = append(result, mode)
	}
	if len(result) == 0 {
		return nil, errors.New("retrieval modes must not be empty")
	}
	return result, nil
}

func parsePositiveInts(value, name string) ([]int, error) {
	parts := strings.Split(value, ",")
	seen := make(map[int]struct{}, len(parts))
	result := make([]int, 0, len(parts))
	for _, part := range parts {
		parsed, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("-%s must contain positive integers", name)
		}
		if _, exists := seen[parsed]; exists {
			continue
		}
		seen[parsed] = struct{}{}
		result = append(result, parsed)
	}
	sort.Ints(result)
	if len(result) == 0 {
		return nil, fmt.Errorf("-%s must not be empty", name)
	}
	return result, nil
}

func loadBenchmarkCases(reader io.Reader, source string) ([]benchmarkCase, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	result := make([]benchmarkCase, 0)
	seen := make(map[string]struct{})
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var item benchmarkCase
		if err := json.Unmarshal(line, &item); err != nil {
			return nil, fmt.Errorf("decode %s line %d: %w", source, lineNumber, err)
		}
		item.ID = strings.TrimSpace(item.ID)
		item.Query = strings.TrimSpace(item.Query)
		item.Collection = strings.TrimSpace(item.Collection)
		item.Intent = strings.TrimSpace(item.Intent)
		item.Difficulty = strings.ToLower(strings.TrimSpace(item.Difficulty))
		item.Tags = normalizedValues(item.Tags)
		item.Instruction = strings.TrimSpace(item.Instruction)
		if item.ID == "" || item.Query == "" {
			return nil, fmt.Errorf("%s line %d requires non-empty id and query", source, lineNumber)
		}
		if _, exists := seen[item.ID]; exists {
			return nil, fmt.Errorf("%s line %d contains duplicate id %q", source, lineNumber, item.ID)
		}
		if len(item.Relevant) == 0 {
			return nil, fmt.Errorf("%s line %d requires at least one relevant label", source, lineNumber)
		}
		for index := range item.Relevant {
			label := &item.Relevant[index]
			label.DocumentID = strings.TrimSpace(label.DocumentID)
			cleanTitles := make([]string, 0, len(label.Titles))
			for _, title := range label.Titles {
				if title = strings.TrimSpace(title); title != "" {
					cleanTitles = append(cleanTitles, title)
				}
			}
			label.Titles = cleanTitles
			if label.DocumentID == "" && len(label.Titles) == 0 {
				return nil, fmt.Errorf("%s line %d relevant label %d requires document_id or titles", source, lineNumber, index+1)
			}
		}
		seen[item.ID] = struct{}{}
		result = append(result, item)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", source, err)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("%s contains no benchmark cases", source)
	}
	return result, nil
}

func normalizedValues(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func runBenchmark(ctx context.Context, config benchmarkConfig, dataset string, cases []benchmarkCase) (benchmarkReport, error) {
	startedAt := time.Now().UTC()
	maxConcurrency := config.Concurrencies[len(config.Concurrencies)-1]
	client := &http.Client{
		Timeout: config.Timeout,
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			MaxIdleConns:        maxConcurrency * 4,
			MaxIdleConnsPerHost: maxConcurrency * 4,
			IdleConnTimeout:     90 * time.Second,
		},
	}
	report := benchmarkReport{
		StartedAt:  startedAt,
		ServiceURL: config.ServiceURL,
		Dataset:    dataset,
		Queries:    len(cases),
		Repeat:     config.Repeat,
		Warmup:     config.Warmup,
		TopK:       config.TopK,
		Cutoffs:    append([]int(nil), config.Cutoffs...),
		HNSWEF:     config.HNSWEF,
		Scenarios:  make([]scenarioReport, 0, len(config.Modes)*len(config.Concurrencies)),
	}
	for _, mode := range config.Modes {
		if err := warmBenchmark(ctx, client, config, mode, cases); err != nil {
			return benchmarkReport{}, err
		}
		for _, concurrency := range config.Concurrencies {
			scenario := executeScenario(ctx, client, config, mode, concurrency, cases)
			report.Scenarios = append(report.Scenarios, scenario)
		}
	}
	report.FinishedAt = time.Now().UTC()
	return report, nil
}

func warmBenchmark(ctx context.Context, client *http.Client, config benchmarkConfig, mode benchmarkMode, cases []benchmarkCase) error {
	for repetition := 0; repetition < config.Warmup; repetition++ {
		for _, item := range cases {
			result := executeRequest(ctx, client, config, mode, item)
			if result.Err != nil {
				return fmt.Errorf("warmup %s case %q: %w", mode, item.ID, result.Err)
			}
		}
	}
	return nil
}

func executeScenario(ctx context.Context, client *http.Client, config benchmarkConfig, mode benchmarkMode, concurrency int, cases []benchmarkCase) scenarioReport {
	jobs := make([]benchmarkCase, 0, len(cases)*config.Repeat)
	for repetition := 0; repetition < config.Repeat; repetition++ {
		jobs = append(jobs, cases...)
	}
	random := rand.New(rand.NewSource(config.Seed + int64(concurrency)*1009 + int64(len(mode))*9176))
	random.Shuffle(len(jobs), func(left, right int) { jobs[left], jobs[right] = jobs[right], jobs[left] })

	jobChannel := make(chan benchmarkCase)
	resultChannel := make(chan requestResult, len(jobs))
	var workers sync.WaitGroup
	workers.Add(concurrency)
	startedAt := time.Now()
	for range concurrency {
		go func() {
			defer workers.Done()
			for item := range jobChannel {
				resultChannel <- executeRequest(ctx, client, config, mode, item)
			}
		}()
	}
	go func() {
		for _, item := range jobs {
			jobChannel <- item
		}
		close(jobChannel)
		workers.Wait()
		close(resultChannel)
	}()

	results := make([]requestResult, 0, len(jobs))
	for result := range resultChannel {
		results = append(results, result)
	}
	elapsed := time.Since(startedAt)
	return summarizeScenario(mode, concurrency, elapsed, config.Cutoffs, results)
}

func executeRequest(ctx context.Context, client *http.Client, config benchmarkConfig, mode benchmarkMode, item benchmarkCase) requestResult {
	collection := item.Collection
	if collection == "" {
		collection = config.Collection
	}
	payload := struct {
		Collection    string         `json:"collection,omitempty"`
		Query         string         `json:"query"`
		Intent        string         `json:"intent,omitempty"`
		Instruction   string         `json:"instruction,omitempty"`
		TopK          int            `json:"top_k"`
		HNSWEF        *int           `json:"hnsw_ef,omitempty"`
		EvidenceLimit int            `json:"evidence_limit"`
		Filter        map[string]any `json:"filter,omitempty"`
		Understand    bool           `json:"understand"`
		VectorWeight  float64        `json:"vector_weight,omitempty"`
		KeywordWeight float64        `json:"keyword_weight,omitempty"`
		Rerank        bool           `json:"rerank,omitempty"`
	}{
		Collection:    collection,
		Query:         item.Query,
		Intent:        item.Intent,
		Instruction:   item.Instruction,
		TopK:          config.TopK,
		EvidenceLimit: config.EvidenceLimit,
		Filter:        item.Filter,
		Understand:    config.Understand,
	}
	if config.HNSWEF > 0 {
		value := config.HNSWEF
		payload.HNSWEF = &value
	}
	path := "/api/v1/search"
	if mode == modeHybrid {
		path = "/api/v1/search/hybrid"
		payload.VectorWeight = config.VectorWeight
		payload.KeywordWeight = config.KeywordWeight
		payload.Rerank = config.Rerank
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return requestResult{Case: item, Err: fmt.Errorf("encode request: %w", err)}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.ServiceURL+path, bytes.NewReader(encoded))
	if err != nil {
		return requestResult{Case: item, Err: fmt.Errorf("create request: %w", err)}
	}
	request.Header.Set("Content-Type", "application/json")
	startedAt := time.Now()
	response, err := client.Do(request)
	latency := time.Since(startedAt)
	if err != nil {
		return requestResult{Case: item, Latency: latency, Err: fmt.Errorf("send request: %w", err)}
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return requestResult{
			Case: item, Latency: latency, StatusCode: response.StatusCode,
			Err: fmt.Errorf("HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body))),
		}
	}
	var decoded searchResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, maxSearchResponseBytes)).Decode(&decoded); err != nil {
		return requestResult{Case: item, Latency: latency, StatusCode: response.StatusCode, Err: fmt.Errorf("decode response: %w", err)}
	}
	return requestResult{Case: item, Latency: latency, StatusCode: response.StatusCode, Hits: decoded.Hits}
}

func summarizeScenario(mode benchmarkMode, concurrency int, elapsed time.Duration, cutoffs []int, results []requestResult) scenarioReport {
	report := scenarioReport{
		Mode: mode, Concurrency: concurrency, Requests: len(results), ElapsedMS: durationMS(elapsed),
		StatusCodes: make(map[string]int), Quality: make([]qualityStatistics, len(cutoffs)),
	}
	latencies := make([]time.Duration, 0, len(results))
	qualityTotals := make([]queryQuality, len(cutoffs))
	for _, result := range results {
		latencies = append(latencies, result.Latency)
		if result.StatusCode != 0 {
			report.StatusCodes[strconv.Itoa(result.StatusCode)]++
		}
		if result.Err != nil {
			report.Errors++
			if len(report.ErrorExamples) < 5 {
				report.ErrorExamples = append(report.ErrorExamples, fmt.Sprintf("%s: %v", result.Case.ID, result.Err))
			}
		} else {
			report.Successful++
		}
		qualities := evaluateQuality(result.Hits, result.Case.Relevant, cutoffs)
		for index := range qualities {
			qualityTotals[index].Recall += qualities[index].Recall
			qualityTotals[index].Precision += qualities[index].Precision
			qualityTotals[index].HitRate += qualities[index].HitRate
			qualityTotals[index].MRR += qualities[index].MRR
			qualityTotals[index].NDCG += qualities[index].NDCG
		}
	}
	if len(results) > 0 {
		report.ErrorRate = float64(report.Errors) / float64(len(results))
		for index, cutoff := range cutoffs {
			count := float64(len(results))
			report.Quality[index] = qualityStatistics{
				K:         cutoff,
				Recall:    qualityTotals[index].Recall / count,
				Precision: qualityTotals[index].Precision / count,
				HitRate:   qualityTotals[index].HitRate / count,
				MRR:       qualityTotals[index].MRR / count,
				NDCG:      qualityTotals[index].NDCG / count,
			}
		}
	}
	if elapsed > 0 {
		report.ThroughputRPS = float64(len(results)) / elapsed.Seconds()
	}
	report.Latency = latencyStats(latencies)
	report.Slices = summarizeSlices(results, cutoffs)
	return report
}

func summarizeSlices(results []requestResult, cutoffs []int) []sliceStatistics {
	type sliceKey struct {
		dimension string
		value     string
	}
	groups := make(map[sliceKey][]requestResult)
	for _, result := range results {
		if result.Case.Difficulty != "" {
			key := sliceKey{dimension: "difficulty", value: result.Case.Difficulty}
			groups[key] = append(groups[key], result)
		}
		for _, tag := range result.Case.Tags {
			key := sliceKey{dimension: "tag", value: tag}
			groups[key] = append(groups[key], result)
		}
	}
	keys := make([]sliceKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(left, right int) bool {
		if keys[left].dimension != keys[right].dimension {
			return keys[left].dimension < keys[right].dimension
		}
		return keys[left].value < keys[right].value
	})
	slices := make([]sliceStatistics, 0, len(keys))
	for _, key := range keys {
		group := groups[key]
		queries := make(map[string]struct{})
		latencies := make([]time.Duration, 0, len(group))
		qualityTotals := make([]queryQuality, len(cutoffs))
		slice := sliceStatistics{
			Dimension: key.dimension, Value: key.value, Requests: len(group),
			Quality: make([]qualityStatistics, len(cutoffs)),
		}
		for _, result := range group {
			queries[result.Case.ID] = struct{}{}
			latencies = append(latencies, result.Latency)
			if result.Err != nil {
				slice.Errors++
			} else {
				slice.Successful++
			}
			qualities := evaluateQuality(result.Hits, result.Case.Relevant, cutoffs)
			for index := range qualities {
				qualityTotals[index].Recall += qualities[index].Recall
				qualityTotals[index].Precision += qualities[index].Precision
				qualityTotals[index].HitRate += qualities[index].HitRate
				qualityTotals[index].MRR += qualities[index].MRR
				qualityTotals[index].NDCG += qualities[index].NDCG
			}
		}
		slice.Queries = len(queries)
		if len(group) > 0 {
			slice.ErrorRate = float64(slice.Errors) / float64(len(group))
			count := float64(len(group))
			for index, cutoff := range cutoffs {
				slice.Quality[index] = qualityStatistics{
					K: cutoff, Recall: qualityTotals[index].Recall / count,
					Precision: qualityTotals[index].Precision / count,
					HitRate:   qualityTotals[index].HitRate / count,
					MRR:       qualityTotals[index].MRR / count,
					NDCG:      qualityTotals[index].NDCG / count,
				}
			}
		}
		slice.Latency = latencyStats(latencies)
		slices = append(slices, slice)
	}
	return slices
}

func evaluateQuality(hits []searchHit, labels []relevanceLabel, cutoffs []int) []queryQuality {
	maxCutoff := cutoffs[len(cutoffs)-1]
	if maxCutoff > len(hits) {
		maxCutoff = len(hits)
	}
	matchedLabels := make(map[int]struct{}, len(labels))
	relevanceByRank := make([]bool, maxCutoff)
	for rank := 0; rank < maxCutoff; rank++ {
		for labelIndex, label := range labels {
			if _, matched := matchedLabels[labelIndex]; matched {
				continue
			}
			if hitMatchesLabel(hits[rank], label) {
				matchedLabels[labelIndex] = struct{}{}
				relevanceByRank[rank] = true
				break
			}
		}
	}
	result := make([]queryQuality, len(cutoffs))
	for index, cutoff := range cutoffs {
		matched := 0
		firstRank := 0
		dcg := 0.0
		for rank := 0; rank < cutoff && rank < len(relevanceByRank); rank++ {
			if !relevanceByRank[rank] {
				continue
			}
			matched++
			if firstRank == 0 {
				firstRank = rank + 1
			}
			dcg += 1 / math.Log2(float64(rank+2))
		}
		idealCount := min(cutoff, len(labels))
		idealDCG := 0.0
		for rank := 0; rank < idealCount; rank++ {
			idealDCG += 1 / math.Log2(float64(rank+2))
		}
		quality := queryQuality{Precision: float64(matched) / float64(cutoff)}
		if len(labels) > 0 {
			quality.Recall = float64(matched) / float64(len(labels))
		}
		if matched > 0 {
			quality.HitRate = 1
		}
		if firstRank > 0 {
			quality.MRR = 1 / float64(firstRank)
		}
		if idealDCG > 0 {
			quality.NDCG = dcg / idealDCG
		}
		result[index] = quality
	}
	return result
}

func hitMatchesLabel(hit searchHit, label relevanceLabel) bool {
	if label.DocumentID != "" && strings.TrimSpace(hit.DocumentID) == label.DocumentID {
		return true
	}
	title := normalizedTitle(hitTitle(hit))
	if title == "" {
		return false
	}
	for _, candidate := range label.Titles {
		if title == normalizedTitle(candidate) {
			return true
		}
	}
	return false
}

func hitTitle(hit searchHit) string {
	for _, key := range []string{"title", "wikipedia_title", "entity_name"} {
		if value, ok := hit.Metadata[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func normalizedTitle(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

func latencyStats(values []time.Duration) latencyStatistics {
	if len(values) == 0 {
		return latencyStatistics{}
	}
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(left, right int) bool { return sorted[left] < sorted[right] })
	var total time.Duration
	for _, value := range sorted {
		total += value
	}
	return latencyStatistics{
		MinMS: durationMS(sorted[0]), MeanMS: durationMS(total / time.Duration(len(sorted))),
		P50MS: durationMS(nearestRank(sorted, 0.50)), P95MS: durationMS(nearestRank(sorted, 0.95)),
		P99MS: durationMS(nearestRank(sorted, 0.99)), MaxMS: durationMS(sorted[len(sorted)-1]),
	}
}

func nearestRank(sorted []time.Duration, percentile float64) time.Duration {
	index := int(math.Ceil(percentile*float64(len(sorted)))) - 1
	index = max(0, min(index, len(sorted)-1))
	return sorted[index]
}

func durationMS(value time.Duration) float64 {
	return float64(value) / float64(time.Millisecond)
}

func writeHumanReport(writer io.Writer, report benchmarkReport) {
	_, _ = fmt.Fprintf(writer, "service=%s dataset=%s queries=%d repeat=%d warmup=%d top_k=%d cutoffs=%v\n\n",
		report.ServiceURL, report.Dataset, report.Queries, report.Repeat, report.Warmup, report.TopK, report.Cutoffs)
	maxCutoff := report.Cutoffs[len(report.Cutoffs)-1]
	table := tabwriter.NewWriter(writer, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintf(table, "MODE\tCONC\tREQ\tOK\tERR\tRPS\tP50\tP95\tP99\tMAX\tR@%d\tP@%d\tHIT@%d\tMRR@%d\tNDCG@%d\n",
		maxCutoff, maxCutoff, maxCutoff, maxCutoff, maxCutoff)
	for _, scenario := range report.Scenarios {
		quality := scenario.Quality[len(scenario.Quality)-1]
		_, _ = fmt.Fprintf(table, "%s\t%d\t%d\t%d\t%d\t%.2f\t%.1fms\t%.1fms\t%.1fms\t%.1fms\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\n",
			scenario.Mode, scenario.Concurrency, scenario.Requests, scenario.Successful, scenario.Errors,
			scenario.ThroughputRPS, scenario.Latency.P50MS, scenario.Latency.P95MS, scenario.Latency.P99MS,
			scenario.Latency.MaxMS, quality.Recall, quality.Precision, quality.HitRate, quality.MRR, quality.NDCG)
	}
	_ = table.Flush()
	_, _ = fmt.Fprintln(writer, "\nquality by cutoff:")
	qualityTable := tabwriter.NewWriter(writer, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(qualityTable, "MODE\tCONC\tK\tRECALL\tPRECISION\tHIT_RATE\tMRR\tNDCG")
	for _, scenario := range report.Scenarios {
		for _, quality := range scenario.Quality {
			_, _ = fmt.Fprintf(qualityTable, "%s\t%d\t%d\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\n",
				scenario.Mode, scenario.Concurrency, quality.K, quality.Recall, quality.Precision,
				quality.HitRate, quality.MRR, quality.NDCG)
		}
	}
	_ = qualityTable.Flush()
	if len(report.Scenarios) > 0 && len(report.Scenarios[0].Slices) > 0 {
		_, _ = fmt.Fprintln(writer, "\nquality by dataset slice at largest cutoff:")
		sliceTable := tabwriter.NewWriter(writer, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(sliceTable, "MODE\tCONC\tDIMENSION\tVALUE\tQUERIES\tREQ\tERR\tP95\tRECALL\tPRECISION\tHIT_RATE\tMRR\tNDCG")
		for _, scenario := range report.Scenarios {
			for _, slice := range scenario.Slices {
				quality := slice.Quality[len(slice.Quality)-1]
				_, _ = fmt.Fprintf(sliceTable, "%s\t%d\t%s\t%s\t%d\t%d\t%d\t%.1fms\t%.3f\t%.3f\t%.3f\t%.3f\t%.3f\n",
					scenario.Mode, scenario.Concurrency, slice.Dimension, slice.Value, slice.Queries,
					slice.Requests, slice.Errors, slice.Latency.P95MS, quality.Recall, quality.Precision,
					quality.HitRate, quality.MRR, quality.NDCG)
			}
		}
		_ = sliceTable.Flush()
	}
	for _, scenario := range report.Scenarios {
		for _, example := range scenario.ErrorExamples {
			_, _ = fmt.Fprintf(writer, "error mode=%s concurrency=%d: %s\n", scenario.Mode, scenario.Concurrency, example)
		}
	}
}
