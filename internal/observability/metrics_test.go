package observability

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegistryExposesBoundedPrometheusMetrics(t *testing.T) {
	registry := NewRegistry()
	registry.RecordHTTP("GET", "/healthz", 200, 10*time.Millisecond)
	registry.RecordEmbedding("success", 20*time.Millisecond, 2, 1)
	registry.RecordRetrieval("hybrid", "error", 30*time.Millisecond)
	registry.RecordRetrievalStage("summary_vector", "success", 25*time.Millisecond)
	registry.RecordQueryUnderstanding("rules", "fallback", 5*time.Millisecond)
	registry.RecordIngestion("completed", time.Second)
	registry.AddRecoveredTasks(3)

	response := httptest.NewRecorder()
	registry.ServeHTTP(response, httptest.NewRequest("GET", "/metrics", nil))
	body := response.Body.String()
	for _, expected := range []string{
		`hound_http_requests_total{method="GET",path="/healthz",status="200"} 1`,
		`hound_embedding_cache_hits_total 2`,
		`hound_embedding_cache_misses_total 1`,
		`hound_query_understanding_requests_total{source="rules",outcome="fallback"} 1`,
		`hound_search_stage_requests_total{stage="summary_vector",outcome="success"} 1`,
		`hound_search_stage_requests_duration_seconds_sum{stage="summary_vector",outcome="success"} 0.025000000`,
		`hound_ingestion_recovered_total 3`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("metrics output does not contain %q:\n%s", expected, body)
		}
	}
}

func TestNilRegistryRecordersAreNoOps(t *testing.T) {
	var registry *Registry
	registry.RecordHTTP("GET", "/", 200, 0)
	registry.RecordEmbedding("success", 0, 0, 0)
	registry.RecordRetrieval("vector", "success", 0)
	registry.RecordRetrievalStage("global_child_vector", "success", 0)
	registry.RecordQueryUnderstanding("rules", "success", 0)
	registry.RecordIngestion("completed", 0)
	registry.AddRecoveredTasks(1)
}
