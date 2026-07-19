package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/observability"
)

func TestHealthRoute(t *testing.T) {
	server := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", response.Code)
	}
}

func TestReservedRouteReturnsNotImplemented(t *testing.T) {
	server := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/web/search", strings.NewReader(`{"query":"example"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusNotImplemented {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"code":"not_implemented"`) {
		t.Fatalf("unexpected response body %s", response.Body.String())
	}
}

func TestReadinessFailure(t *testing.T) {
	server, err := New(Options{
		Listen:       "127.0.0.1:0",
		MaxBodyBytes: 1024,
		API:          application.NewService(application.Dependencies{}),
		Readiness: func(context.Context) error {
			return errors.New("qdrant unavailable")
		},
	})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status %d", response.Code)
	}
}

func TestUnknownJSONFieldIsRejected(t *testing.T) {
	server := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/search", strings.NewReader(`{"query":"example","unknown":true}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
}

func TestQueryUnderstandingRouteUsesRuleFallback(t *testing.T) {
	server := newTestServer(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/query/understand", strings.NewReader(`{"query":"what is vector search"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"retrieval_intent":"definition"`) || !strings.Contains(response.Body.String(), `"source":"rules"`) {
		t.Fatalf("unexpected understanding response: %s", response.Body.String())
	}
}

func TestMetricsRouteReportsHTTPRequests(t *testing.T) {
	metrics := observability.NewRegistry()
	server, err := New(Options{
		Listen: "127.0.0.1:0", MaxBodyBytes: 1024,
		API:     application.NewService(application.Dependencies{}),
		Metrics: metrics, MetricsPath: "/metrics",
	})
	if err != nil {
		t.Fatalf("create metrics server: %v", err)
	}
	server.server.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	response := httptest.NewRecorder()
	server.server.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `hound_http_requests_total{method="GET",path="/healthz",status="200"} 1`) {
		t.Fatalf("unexpected metrics response %d: %s", response.Code, response.Body.String())
	}
}

func TestMetricsRouteRejectsReservedPath(t *testing.T) {
	_, err := New(Options{
		Listen: "127.0.0.1:0", MaxBodyBytes: 1024,
		API:     application.NewService(application.Dependencies{}),
		Metrics: observability.NewRegistry(), MetricsPath: "/healthz",
	})
	if err == nil {
		t.Fatal("expected reserved metrics path error")
	}
}

func TestDatabaseStatusRoute(t *testing.T) {
	server := newTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/database", nil)
	response := httptest.NewRecorder()

	server.server.Handler.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"status":"unavailable"`) {
		t.Fatalf("unexpected response body %s", response.Body.String())
	}
}

func newTestServer(t *testing.T) *Server {
	t.Helper()
	server, err := New(Options{
		Listen:       "127.0.0.1:0",
		MaxBodyBytes: 1024,
		API:          application.NewService(application.Dependencies{}),
	})
	if err != nil {
		t.Fatalf("create HTTP server: %v", err)
	}
	return server
}
