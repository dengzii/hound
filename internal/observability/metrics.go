package observability

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type series struct {
	labels string
	count  uint64
	sum    float64
}

type Registry struct {
	mu sync.Mutex

	httpRequests       map[string]*series
	embeddings         map[string]*series
	retrievals         map[string]*series
	retrievalStages    map[string]*series
	queryUnderstanding map[string]*series
	ingestions         map[string]*series
	cacheHits          uint64
	cacheMisses        uint64
	recovered          uint64
}

func NewRegistry() *Registry {
	return &Registry{
		httpRequests:       make(map[string]*series),
		embeddings:         make(map[string]*series),
		retrievals:         make(map[string]*series),
		retrievalStages:    make(map[string]*series),
		queryUnderstanding: make(map[string]*series),
		ingestions:         make(map[string]*series),
	}
}

func (registry *Registry) RecordHTTP(method, path string, status int, duration time.Duration) {
	if registry == nil {
		return
	}
	labels := labels("method", method, "path", path, "status", strconv.Itoa(status))
	registry.observe(registry.httpRequests, labels, duration)
}

func (registry *Registry) RecordEmbedding(outcome string, duration time.Duration, cacheHits, cacheMisses int) {
	if registry == nil {
		return
	}
	registry.mu.Lock()
	registry.cacheHits += uint64(max(cacheHits, 0))
	registry.cacheMisses += uint64(max(cacheMisses, 0))
	observeLocked(registry.embeddings, labels("outcome", outcome), duration)
	registry.mu.Unlock()
}

func (registry *Registry) RecordRetrieval(mode, outcome string, duration time.Duration) {
	if registry == nil {
		return
	}
	registry.observe(registry.retrievals, labels("mode", mode, "outcome", outcome), duration)
}

func (registry *Registry) RecordRetrievalStage(stage, outcome string, duration time.Duration) {
	if registry == nil {
		return
	}
	registry.observe(registry.retrievalStages, labels("stage", stage, "outcome", outcome), duration)
}

func (registry *Registry) RecordQueryUnderstanding(source, outcome string, duration time.Duration) {
	if registry == nil {
		return
	}
	registry.observe(registry.queryUnderstanding, labels("source", source, "outcome", outcome), duration)
}

func (registry *Registry) RecordIngestion(outcome string, duration time.Duration) {
	if registry == nil {
		return
	}
	registry.observe(registry.ingestions, labels("outcome", outcome), duration)
}

func (registry *Registry) AddRecoveredTasks(count int) {
	if registry == nil || count <= 0 {
		return
	}
	registry.mu.Lock()
	registry.recovered += uint64(count)
	registry.mu.Unlock()
}

func (registry *Registry) observe(values map[string]*series, labelsValue string, duration time.Duration) {
	registry.mu.Lock()
	observeLocked(values, labelsValue, duration)
	registry.mu.Unlock()
}

func observeLocked(values map[string]*series, labelsValue string, duration time.Duration) {
	value := values[labelsValue]
	if value == nil {
		value = &series{labels: labelsValue}
		values[labelsValue] = value
	}
	value.count++
	value.sum += duration.Seconds()
}

func (registry *Registry) ServeHTTP(writer http.ResponseWriter, _ *http.Request) {
	writer.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	registry.mu.Lock()
	defer registry.mu.Unlock()
	writeObserved(writer, "hound_http_requests", "HTTP requests handled by Hound", registry.httpRequests)
	writeObserved(writer, "hound_embedding_requests", "Embedding requests handled by Hound", registry.embeddings)
	writeObserved(writer, "hound_search_requests", "Retrieval requests handled by Hound", registry.retrievals)
	writeObserved(writer, "hound_search_stage_requests", "Retrieval stages handled by Hound", registry.retrievalStages)
	writeObserved(writer, "hound_query_understanding_requests", "Query understanding requests handled by Hound", registry.queryUnderstanding)
	writeObserved(writer, "hound_ingestion_tasks", "Ingestion task terminal outcomes", registry.ingestions)
	writeCounter(writer, "hound_embedding_cache_hits_total", "Embedding cache hits", registry.cacheHits)
	writeCounter(writer, "hound_embedding_cache_misses_total", "Embedding cache misses", registry.cacheMisses)
	writeCounter(writer, "hound_ingestion_recovered_total", "Ingestion tasks restored after restart", registry.recovered)
}

func writeObserved(writer http.ResponseWriter, name, help string, values map[string]*series) {
	_, _ = fmt.Fprintf(writer, "# HELP %s_total %s.\n# TYPE %s_total counter\n", name, help, name)
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := values[key]
		_, _ = fmt.Fprintf(writer, "%s_total%s %d\n", name, value.labels, value.count)
	}
	_, _ = fmt.Fprintf(writer, "# HELP %s_duration_seconds Request duration.\n# TYPE %s_duration_seconds summary\n", name, name)
	for _, key := range keys {
		value := values[key]
		_, _ = fmt.Fprintf(writer, "%s_duration_seconds_sum%s %.9f\n", name, value.labels, value.sum)
		_, _ = fmt.Fprintf(writer, "%s_duration_seconds_count%s %d\n", name, value.labels, value.count)
	}
}

func writeCounter(writer http.ResponseWriter, name, help string, value uint64) {
	_, _ = fmt.Fprintf(writer, "# HELP %s %s.\n# TYPE %s counter\n%s %d\n", name, help, name, name, value)
}

func labels(values ...string) string {
	parts := make([]string, 0, len(values)/2)
	for index := 0; index+1 < len(values); index += 2 {
		parts = append(parts, values[index]+"=\""+escapeLabel(values[index+1])+"\"")
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func escapeLabel(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\n", "\\n")
	return strings.ReplaceAll(value, "\"", "\\\"")
}
