package qdrant

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestEnsureCollectionCreatesMissingCollection(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/collections/documents":
			writeQdrantJSON(t, writer, http.StatusNotFound, map[string]any{"status": "not found"})
		case request.Method == http.MethodPut && request.URL.Path == "/collections/documents":
			var body createCollectionRequest
			decodeQdrantRequest(t, request, &body)
			if body.Vectors.Size != 3 || body.Vectors.Distance != "Cosine" || !body.Vectors.OnDisk {
				t.Errorf("unexpected vector configuration %+v", body.Vectors)
			}
			if body.HNSWConfig == nil || !body.HNSWConfig.OnDisk {
				t.Errorf("unexpected HNSW configuration %+v", body.HNSWConfig)
			}
			if body.OnDiskPayload == nil || !*body.OnDiskPayload {
				t.Errorf("unexpected payload configuration %+v", body.OnDiskPayload)
			}
			if body.QuantizationConfig != nil {
				t.Errorf("disabled quantization was sent: %+v", body.QuantizationConfig)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": true, "status": "ok"})
		case request.Method == http.MethodPut && request.URL.Path == "/collections/documents/index":
			if request.URL.Query().Get("wait") != "true" {
				t.Error("payload index creation must wait for completion")
			}
			var body createPayloadIndexRequest
			decodeQdrantRequest(t, request, &body)
			if body.FieldName != "_system.document_id" || body.FieldSchema != "keyword" {
				t.Errorf("unexpected payload index configuration %+v", body)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": map[string]any{"status": "completed"}, "status": "ok"})
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	store, err := New(Config{
		URL:           server.URL,
		Timeout:       time.Second,
		OnDisk:        true,
		HNSWOnDisk:    true,
		OnDiskPayload: true,
	})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	defer store.Close()
	err = store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "documents",
		Dimensions: 3,
		Metric:     "cosine",
	})
	if err != nil {
		t.Fatalf("ensure collection: %v", err)
	}
	if requests != 3 {
		t.Fatalf("unexpected request count %d", requests)
	}
}

func TestCollectionsReturnsSortedNames(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/collections" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{"collections": []map[string]any{
				{"name": "wikipedia"}, {"name": "documents"},
			}},
			"status": "ok",
		})
	}))
	defer server.Close()
	store := newTestStore(t, server.URL, "")
	defer store.Close()
	collections, err := store.Collections(context.Background())
	if err != nil {
		t.Fatalf("list collections: %v", err)
	}
	if strings.Join(collections, ",") != "documents,wikipedia" {
		t.Fatalf("unexpected collections %#v", collections)
	}
}

func TestEnsureCollectionCreatesScalarQuantizedCollection(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/collections/wikipedia":
			writeQdrantJSON(t, writer, http.StatusNotFound, map[string]any{"status": "not found"})
		case request.Method == http.MethodPut && request.URL.Path == "/collections/wikipedia":
			var body createCollectionRequest
			decodeQdrantRequest(t, request, &body)
			if body.QuantizationConfig == nil || body.QuantizationConfig.Scalar == nil {
				t.Fatalf("scalar quantization config was not sent: %#v", body)
			}
			scalar := body.QuantizationConfig.Scalar
			if scalar.Type != "int8" || scalar.Quantile != 0.99 || scalar.AlwaysRAM {
				t.Errorf("unexpected scalar quantization config: %#v", scalar)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": true, "status": "ok"})
		case request.Method == http.MethodPut && request.URL.Path == "/collections/wikipedia/index":
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": map[string]any{"status": "completed"}, "status": "ok"})
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	store, err := New(Config{
		URL:     server.URL,
		Timeout: time.Second,
		ScalarQuantization: ScalarQuantizationConfig{
			Enabled: true, Quantile: 0.99, AlwaysRAM: false,
		},
	})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	defer store.Close()
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name: "wikipedia", Dimensions: 2560, Metric: "cosine",
	}); err != nil {
		t.Fatalf("ensure scalar quantized collection: %v", err)
	}
	if requests != 3 {
		t.Fatalf("unexpected request count %d", requests)
	}
}

func TestEnsureCollectionAddsScalarQuantizationToExistingCollection(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/collections/wikipedia":
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
				"result": map[string]any{
					"config": map[string]any{"params": map[string]any{
						"vectors": map[string]any{"size": 2560, "distance": "Cosine"},
					}},
					"payload_schema": map[string]any{
						"_system.document_id": map[string]any{"data_type": "keyword"},
					},
				},
				"status": "ok",
			})
		case request.Method == http.MethodPatch && request.URL.Path == "/collections/wikipedia":
			var body updateCollectionRequest
			decodeQdrantRequest(t, request, &body)
			if body.QuantizationConfig == nil || body.QuantizationConfig.Scalar == nil {
				t.Fatalf("scalar quantization update was not sent: %#v", body)
			}
			scalar := body.QuantizationConfig.Scalar
			if scalar.Type != "int8" || scalar.Quantile != 0.99 || !scalar.AlwaysRAM {
				t.Errorf("unexpected scalar quantization update: %#v", scalar)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": true, "status": "ok"})
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	store, err := New(Config{
		URL:     server.URL,
		Timeout: time.Second,
		ScalarQuantization: ScalarQuantizationConfig{
			Enabled: true, Quantile: 0.99, AlwaysRAM: true,
		},
	})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	defer store.Close()
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name: "wikipedia", Dimensions: 2560, Metric: "cosine",
	}); err != nil {
		t.Fatalf("enable scalar quantization: %v", err)
	}
	if requests != 2 {
		t.Fatalf("unexpected request count %d", requests)
	}
}

func TestEnsureCollectionKeepsMatchingScalarQuantization(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodGet || request.URL.Path != "/collections/wikipedia" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{
				"config": map[string]any{
					"params": map[string]any{
						"vectors": map[string]any{"size": 2560, "distance": "Cosine"},
					},
					"quantization_config": map[string]any{"scalar": map[string]any{
						"type": "int8", "quantile": 0.99, "always_ram": false,
					}},
				},
				"payload_schema": map[string]any{
					"_system.document_id": map[string]any{"data_type": "keyword"},
				},
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store, err := New(Config{
		URL:     server.URL,
		Timeout: time.Second,
		ScalarQuantization: ScalarQuantizationConfig{
			Enabled: true, Quantile: 0.99, AlwaysRAM: false,
		},
	})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	defer store.Close()
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name: "wikipedia", Dimensions: 2560, Metric: "cosine",
	}); err != nil {
		t.Fatalf("ensure matching scalar quantization: %v", err)
	}
	if requests != 1 {
		t.Fatalf("matching quantization triggered an update: %d requests", requests)
	}
}

func TestEnsureCollectionRejectsExistingNonScalarQuantization(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodGet || request.URL.Path != "/collections/wikipedia" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{
				"config": map[string]any{
					"params": map[string]any{
						"vectors": map[string]any{"size": 2560, "distance": "Cosine"},
					},
					"quantization_config": map[string]any{"binary": map[string]any{
						"always_ram": false,
					}},
				},
				"payload_schema": map[string]any{
					"_system.document_id": map[string]any{"data_type": "keyword"},
				},
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store, err := New(Config{
		URL:     server.URL,
		Timeout: time.Second,
		ScalarQuantization: ScalarQuantizationConfig{
			Enabled: true, Quantile: 0.99,
		},
	})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	defer store.Close()
	err = store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name: "wikipedia", Dimensions: 2560, Metric: "cosine",
	})
	if err == nil || !strings.Contains(err.Error(), "non-scalar") {
		t.Fatalf("unexpected existing quantization validation error: %v", err)
	}
	if requests != 1 {
		t.Fatalf("non-scalar quantization triggered an update: %d requests", requests)
	}
}

func TestEnsureCollectionKeepsExistingDocumentIDPayloadIndex(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.Method != http.MethodGet || request.URL.Path != "/collections/documents" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{
				"config": map[string]any{"params": map[string]any{
					"vectors": map[string]any{"size": 3, "distance": "Cosine"},
				}},
				"payload_schema": map[string]any{
					"_system.document_id": map[string]any{"data_type": "keyword"},
				},
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	if err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name: "documents", Dimensions: 3, Metric: "cosine",
	}); err != nil {
		t.Fatalf("ensure collection: %v", err)
	}
	if requests != 1 {
		t.Fatalf("unexpected request count %d", requests)
	}
}

func TestEnsureCollectionRejectsDimensionMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{
				"config": map[string]any{
					"params": map[string]any{
						"vectors": map[string]any{"size": 4, "distance": "Cosine"},
					},
				},
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	err := store.EnsureCollection(context.Background(), ports.CollectionSpec{
		Name:       "documents",
		Dimensions: 3,
		Metric:     "cosine",
	})
	if err == nil {
		t.Fatal("expected dimension mismatch")
	}
}

func TestStatsReturnsCollectionCounters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{
				"status":                "green",
				"points_count":          120,
				"indexed_vectors_count": 118,
				"segments_count":        4,
				"config": map[string]any{
					"params": map[string]any{
						"vectors": map[string]any{"size": 3, "distance": "Cosine"},
					},
				},
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	stats, err := store.Stats(context.Background(), "documents")
	if err != nil {
		t.Fatalf("get stats: %v", err)
	}
	if stats.Status != "green" || stats.PointsCount != 120 || stats.IndexedVectorsCount != 118 || stats.SegmentsCount != 4 {
		t.Fatalf("unexpected stats %#v", stats)
	}
}

func TestVectorPayloadSelector(t *testing.T) {
	tests := []struct {
		name string
		mode ports.VectorPayloadMode
		want string
	}{
		{name: "default full", want: `true`},
		{name: "explicit full", mode: ports.VectorPayloadFull, want: `true`},
		{name: "identity", mode: ports.VectorPayloadIdentity, want: `{"include":["_system.id","_system.document_id"]}`},
		{name: "candidate", mode: ports.VectorPayloadCandidate, want: `{"include":["_system.id","_system.document_id","_system.chunk_id","_system.parent_id","_system.record_kind","metadata.quality_score","metadata.authority","metadata.updated_at"]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			selector, err := vectorPayloadSelector(test.mode)
			if err != nil {
				t.Fatalf("select payload: %v", err)
			}
			encoded, err := json.Marshal(selector)
			if err != nil {
				t.Fatalf("encode payload selector: %v", err)
			}
			if string(encoded) != test.want {
				t.Fatalf("unexpected payload selector %s", encoded)
			}
		})
	}
	if _, err := vectorPayloadSelector("unsupported"); err == nil || !strings.Contains(err.Error(), "payload mode") {
		t.Fatalf("unexpected invalid payload mode error: %v", err)
	}
}
func TestSearchHNSWEfUsesConfiguredDefaultAndRequestOverride(t *testing.T) {
	override := 512
	tests := []struct {
		name       string
		configured int
		request    *int
		want       int
	}{
		{name: "qdrant default", configured: 0, want: 0},
		{name: "configured default", configured: 256, want: 256},
		{name: "request override", configured: 256, request: &override, want: 512},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodPost || request.URL.Path != "/collections/documents/points/search" {
					t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
					writer.WriteHeader(http.StatusNotFound)
					return
				}
				var body struct {
					Params      *searchParams `json:"params"`
					WithPayload bool          `json:"with_payload"`
					WithVector  bool          `json:"with_vector"`
				}
				decodeQdrantRequest(t, request, &body)
				if !body.WithPayload || body.WithVector {
					t.Errorf("search should return payloads without vectors: %#v", body)
				}
				if test.want == 0 && body.Params != nil {
					t.Errorf("expected Qdrant default search params, got %#v", body.Params)
				}
				if test.want > 0 && (body.Params == nil || body.Params.HNSWEf != test.want) {
					t.Errorf("unexpected hnsw_ef params: %#v", body.Params)
				}
				writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": []any{}, "status": "ok"})
			}))
			defer server.Close()

			store, err := New(Config{URL: server.URL, Timeout: time.Second, HNSWEf: test.configured})
			if err != nil {
				t.Fatalf("create store: %v", err)
			}
			defer store.Close()
			if _, err := store.Search(context.Background(), ports.VectorQuery{
				Collection: "documents",
				Vector:     []float32{0.1, 0.2},
				TopK:       5,
				HNSWEf:     test.request,
			}); err != nil {
				t.Fatalf("search: %v", err)
			}
		})
	}
}

func TestSearchUsesConfiguredQuantizationRescore(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/collections/documents/points/search" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			Params *searchParams `json:"params"`
		}
		decodeQdrantRequest(t, request, &body)
		if body.Params == nil || body.Params.Quantization == nil {
			t.Fatalf("quantization search params were not sent: %#v", body.Params)
		}
		if body.Params.Quantization.Ignore || body.Params.Quantization.Rescore {
			t.Errorf("unexpected quantization search params %#v", body.Params.Quantization)
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": []any{}, "status": "ok"})
	}))
	defer server.Close()

	store, err := New(Config{
		URL:     server.URL,
		Timeout: time.Second,
		ScalarQuantization: ScalarQuantizationConfig{
			Enabled:  true,
			Quantile: 0.99,
			Rescore:  false,
		},
	})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	defer store.Close()
	if _, err := store.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{0.1, 0.2},
		TopK:       5,
	}); err != nil {
		t.Fatalf("search: %v", err)
	}
}

func TestSearchReturnsPayloadsWithoutSecondRequest(t *testing.T) {
	firstPointID := deterministicPointID("first")
	secondPointID := deterministicPointID("second")
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.URL.Path != "/collections/documents/points/search" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		var body struct {
			WithPayload bool `json:"with_payload"`
			WithVector  bool `json:"with_vector"`
		}
		decodeQdrantRequest(t, request, &body)
		if !body.WithPayload || body.WithVector {
			t.Errorf("search should return payloads without vectors: %#v", body)
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": []any{
				map[string]any{
					"id":    secondPointID,
					"score": 0.93,
					"payload": map[string]any{internalPayloadKey: map[string]any{
						"id": "second", "record_kind": "child", "content": "second content",
					}},
				},
				map[string]any{
					"id":    firstPointID,
					"score": 0.81,
					"payload": map[string]any{internalPayloadKey: map[string]any{
						"id": "first", "record_kind": "child", "content": "first content",
					}},
				},
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	hits, err := store.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{0.1, 0.2},
		TopK:       2,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if requests != 1 {
		t.Fatalf("unexpected request count %d", requests)
	}
	if len(hits) != 2 || hits[0].ID != "second" || hits[0].Score != 0.93 || hits[0].Content != "second content" {
		t.Fatalf("unexpected first hit %#v", hits)
	}
	if hits[1].ID != "first" || hits[1].Score != 0.81 || hits[1].Content != "first content" {
		t.Fatalf("unexpected second hit %#v", hits)
	}
}

func TestSearchReportsSearchFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/collections/documents/points/search" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		writeQdrantJSON(t, writer, http.StatusInternalServerError, map[string]any{"status": "search unavailable"})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	_, err := store.Search(context.Background(), ports.VectorQuery{
		Collection: "documents",
		Vector:     []float32{0.1, 0.2},
		TopK:       1,
	})
	if err == nil || !strings.Contains(err.Error(), "search qdrant points") {
		t.Fatalf("unexpected search error %v", err)
	}
}

func TestQdrantRejectsNegativeConfiguredHNSWEf(t *testing.T) {
	_, err := New(Config{URL: "http://127.0.0.1:6333", Timeout: time.Second, HNSWEf: -1})
	if err == nil || !strings.Contains(err.Error(), "hnsw_ef") {
		t.Fatalf("unexpected configured hnsw_ef validation error: %v", err)
	}
}

func TestQdrantRejectsInvalidScalarQuantization(t *testing.T) {
	for _, quantile := range []float64{0.49, 1.01, math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := New(Config{
			URL:     "http://127.0.0.1:6333",
			Timeout: time.Second,
			ScalarQuantization: ScalarQuantizationConfig{
				Enabled: true, Quantile: quantile,
			},
		})
		if err == nil || !strings.Contains(err.Error(), "quantile") {
			t.Fatalf("unexpected scalar quantization validation error for %v: %v", quantile, err)
		}
	}
}

func TestUpsertSearchAndDelete(t *testing.T) {
	var pointID string
	pointReads := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodPut && request.URL.Path == "/collections/documents/points":
			if request.URL.Query().Get("wait") != "true" {
				t.Error("upsert must wait for completion")
			}
			var body struct {
				Points []qdrantPoint `json:"points"`
			}
			decodeQdrantRequest(t, request, &body)
			if len(body.Points) != 1 {
				t.Fatalf("unexpected point count %d", len(body.Points))
			}
			pointID = body.Points[0].ID
			internalPayload := body.Points[0].Payload[internalPayloadKey].(map[string]any)
			if internalPayload["parent_id"] != "chunk-1" || internalPayload["record_kind"] != "child" || internalPayload["parent_content"] != "large parent content" {
				t.Errorf("unexpected internal payload %#v", internalPayload)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": map[string]any{"status": "completed"}, "status": "ok"})
		case request.Method == http.MethodPost && request.URL.Path == "/collections/documents/points/search":
			var body map[string]any
			decodeQdrantRequest(t, request, &body)
			if body["with_payload"] != true || body["with_vector"] != false {
				t.Errorf("search should return payloads without vectors: %#v", body)
			}
			if body["limit"] != float64(5) {
				t.Errorf("unexpected limit %#v", body["limit"])
			}
			filter, ok := body["filter"].(map[string]any)
			if !ok || len(filter) == 0 {
				t.Errorf("metadata filter was not sent: %#v", body["filter"])
			}
			must, _ := filter["must"].([]any)
			foundRecordKind := false
			foundDocumentCandidates := false
			for _, item := range must {
				condition, _ := item.(map[string]any)
				if condition["key"] == internalPayloadKey+".record_kind" {
					foundRecordKind = true
				}
				if condition["key"] == internalPayloadKey+".document_id" {
					foundDocumentCandidates = true
				}
			}
			if !foundRecordKind {
				t.Errorf("child record filter was not sent: %#v", filter)
			}
			if !foundDocumentCandidates {
				t.Errorf("candidate document filter was not sent: %#v", filter)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
				"result": []any{map[string]any{
					"id":    pointID,
					"score": 0.91,
					"payload": map[string]any{
						internalPayloadKey: map[string]any{
							"id":          "chunk-1",
							"document_id": "doc-1",
							"chunk_id":    "chunk-1",
							"parent_id":   "parent-1",
							"record_kind": "child",
							"content":     "example content",
						},
						"metadata": map[string]any{"category": "guide", "uri": "https://example.com/doc"},
					},
				}},
				"status": "ok",
			})
		case request.Method == http.MethodPost && request.URL.Path == "/collections/documents/points":
			pointReads++
			var body struct {
				IDs         []string `json:"ids"`
				WithPayload bool     `json:"with_payload"`
				WithVector  bool     `json:"with_vector"`
			}
			decodeQdrantRequest(t, request, &body)
			if len(body.IDs) != 1 || body.IDs[0] != deterministicPointID("chunk-1") {
				t.Errorf("unexpected get IDs %#v", body.IDs)
			}
			if !body.WithPayload || body.WithVector {
				t.Errorf("unexpected payload hydration request %#v", body)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
				"result": []any{map[string]any{
					"id": deterministicPointID("chunk-1"),
					"payload": map[string]any{
						internalPayloadKey: map[string]any{
							"id":              "chunk-1",
							"document_id":     "doc-1",
							"chunk_id":        "chunk-1",
							"parent_id":       "chunk-1",
							"record_kind":     "child",
							"content":         "example content",
							"parent_content":  "large parent content",
							"parent_metadata": map[string]any{"section": "intro"},
						},
					},
				}},
				"status": "ok",
			})
		case request.Method == http.MethodPost && request.URL.Path == "/collections/documents/points/delete":
			var body map[string]any
			decodeQdrantRequest(t, request, &body)
			points, ok := body["points"].([]any)
			if !ok || len(points) != 1 || points[0] != pointID {
				t.Errorf("unexpected delete selector %#v", body)
			}
			writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": map[string]any{"status": "completed"}, "status": "ok"})
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	record := ports.VectorRecord{
		ID:             "chunk-1",
		DocumentID:     "doc-1",
		ChunkID:        "chunk-1",
		ParentID:       "chunk-1",
		Kind:           ports.VectorRecordChild,
		Vector:         []float32{0.1, 0.2, 0.3},
		Content:        "example content",
		Metadata:       map[string]any{"category": "guide", "uri": "https://example.com/doc"},
		ParentContent:  "large parent content",
		ParentMetadata: map[string]any{"section": "intro"},
	}
	if err := store.Upsert(context.Background(), "documents", []ports.VectorRecord{record}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	hits, err := store.Search(context.Background(), ports.VectorQuery{
		Collection:  "documents",
		Vector:      []float32{0.1, 0.2, 0.3},
		TopK:        5,
		Filter:      domain.Filter{"category": "guide"},
		RecordKind:  ports.VectorRecordChild,
		DocumentIDs: []string{"doc-1", "doc-1"},
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 1 || hits[0].ID != "chunk-1" || hits[0].DocumentID != "doc-1" || hits[0].URI != "https://example.com/doc" {
		t.Fatalf("unexpected hits %#v", hits)
	}
	if hits[0].Score != 0.91 {
		t.Fatalf("search score was not preserved: %#v", hits[0])
	}
	if hits[0].ParentID != "parent-1" || hits[0].RecordKind != "child" {
		t.Fatalf("unexpected child identity %#v", hits[0])
	}
	parents, err := store.Get(context.Background(), "documents", []string{"chunk-1"})
	if err != nil {
		t.Fatalf("get parent: %v", err)
	}
	if len(parents) != 1 || parents[0].ID != "chunk-1" || parents[0].ParentContent != "large parent content" || parents[0].ParentMetadata["section"] != "intro" || parents[0].RecordKind != "child" {
		t.Fatalf("unexpected parents %#v", parents)
	}
	if err := store.Delete(context.Background(), ports.DeleteSelector{Collection: "documents", IDs: []string{"chunk-1"}}); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestUpsertSplitsRequestsByEncodedSize(t *testing.T) {
	const requestLimit = 1400
	requests := 0
	receivedIDs := make([]string, 0, 3)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPut || request.URL.Path != "/collections/documents/points" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		encoded, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		if len(encoded) > requestLimit {
			t.Errorf("request body has %d bytes, limit is %d", len(encoded), requestLimit)
		}
		var body upsertPointsRequest
		if err := json.Unmarshal(encoded, &body); err != nil {
			t.Errorf("decode request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		requests++
		for _, point := range body.Points {
			internalPayload := point.Payload[internalPayloadKey].(map[string]any)
			receivedIDs = append(receivedIDs, internalPayload["id"].(string))
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": map[string]any{"status": "completed"}, "status": "ok"})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	store.maxUpsertBytes = requestLimit
	defer store.Close()
	records := []ports.VectorRecord{
		{ID: "chunk-1", DocumentID: "doc-1", Kind: ports.VectorRecordChild, Vector: []float32{0.1, 0.2, 0.3}, Content: strings.Repeat("a", 800)},
		{ID: "chunk-2", DocumentID: "doc-1", Kind: ports.VectorRecordChild, Vector: []float32{0.1, 0.2, 0.3}, Content: strings.Repeat("b", 800)},
		{ID: "chunk-3", DocumentID: "doc-1", Kind: ports.VectorRecordChild, Vector: []float32{0.1, 0.2, 0.3}, Content: strings.Repeat("c", 800)},
	}
	if err := store.Upsert(context.Background(), "documents", records); err != nil {
		t.Fatalf("upsert split requests: %v", err)
	}
	if requests != 3 {
		t.Fatalf("unexpected request count %d", requests)
	}
	if strings.Join(receivedIDs, ",") != "chunk-1,chunk-2,chunk-3" {
		t.Fatalf("unexpected record order %#v", receivedIDs)
	}
}

func TestSummaryRecordKindAndCandidateValidation(t *testing.T) {
	if err := validateRecordKind(ports.VectorRecordSummary); err != nil {
		t.Fatalf("summary record kind should be supported: %v", err)
	}
	if _, err := normalizeQueryDocumentIDs([]string{"doc-1", " "}); err == nil {
		t.Fatal("expected empty candidate document ID error")
	}
}

func TestListRecordsUsesQdrantScrollCursorAndFilters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/collections/documents/points/scroll" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		var body map[string]any
		decodeQdrantRequest(t, request, &body)
		if body["limit"] != float64(2) || body["offset"] != "cursor-1" || body["with_payload"] != true || body["with_vector"] != false {
			t.Errorf("unexpected scroll request %#v", body)
		}
		filter, _ := body["filter"].(map[string]any)
		must, _ := filter["must"].([]any)
		if len(must) != 2 {
			t.Errorf("unexpected scroll filter %#v", filter)
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{
			"result": map[string]any{
				"points": []any{map[string]any{
					"id": deterministicPointID("parent-1"),
					"payload": map[string]any{
						internalPayloadKey: map[string]any{
							"id":          "parent-1",
							"document_id": "doc-1",
							"parent_id":   "parent-1",
							"record_kind": "parent",
							"content":     "parent content",
						},
						"metadata": map[string]any{"filename": "guide.md"},
					},
				}},
				"next_page_offset": "cursor-2",
			},
			"status": "ok",
		})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "")
	defer store.Close()
	page, err := store.List(context.Background(), ports.VectorListQuery{
		Collection: "documents",
		Limit:      2,
		Cursor:     "cursor-1",
		RecordKind: ports.VectorRecordParent,
		DocumentID: "doc-1",
	})
	if err != nil {
		t.Fatalf("list records: %v", err)
	}
	if len(page.Records) != 1 || page.Records[0].ID != "parent-1" || page.Records[0].Content != "parent content" || page.NextCursor != "cursor-2" {
		t.Fatalf("unexpected page %#v", page)
	}
}

func TestPingSendsAPIKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("api-key") != "secret" {
			t.Errorf("unexpected API key header %q", request.Header.Get("api-key"))
		}
		writeQdrantJSON(t, writer, http.StatusOK, map[string]any{"result": map[string]any{"collections": []any{}}, "status": "ok"})
	}))
	defer server.Close()

	store := newTestStore(t, server.URL, "secret")
	defer store.Close()
	if err := store.Ping(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}
}

func newTestStore(t *testing.T, baseURL, apiKey string) *Store {
	t.Helper()
	store, err := New(Config{URL: baseURL, APIKey: apiKey, Timeout: time.Second})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	return store
}

func decodeQdrantRequest(t *testing.T, request *http.Request, destination any) {
	t.Helper()
	if err := json.NewDecoder(request.Body).Decode(destination); err != nil {
		t.Fatalf("decode request: %v", err)
	}
}

func writeQdrantJSON(t *testing.T, writer http.ResponseWriter, status int, value any) {
	t.Helper()
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		t.Errorf("encode response: %v", err)
	}
}
