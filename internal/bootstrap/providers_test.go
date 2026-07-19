package bootstrap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/config"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestPreprocessingExtractionLimitPrefersLegacyOverride(t *testing.T) {
	configValue := config.Default()
	configValue.Preprocessing.MaxExtractedBytes = 8192
	if got := preprocessingExtractionLimit(configValue); got != 8192 {
		t.Fatalf("unexpected preprocessing limit: %d", got)
	}
	configValue.Chunking.MaxExtractedBytes = 4096
	if got := preprocessingExtractionLimit(configValue); got != 4096 {
		t.Fatalf("legacy override was not preserved: %d", got)
	}
}

func TestBuildQueryUnderstander(t *testing.T) {
	configValue := config.Default().QueryUnderstanding
	provider, err := buildQueryUnderstander(configValue)
	if err != nil || provider != nil {
		t.Fatalf("disabled query understanding should not build a provider: provider=%#v err=%v", provider, err)
	}
	configValue.Enabled = true
	configValue.BaseURL = "http://127.0.0.1:11434/v1"
	configValue.Model = "query-model"
	provider, err = buildQueryUnderstander(configValue)
	if err != nil || provider == nil {
		t.Fatalf("build query understanding provider: provider=%#v err=%v", provider, err)
	}
}

func TestBuildSummarizer(t *testing.T) {
	configValue := config.Default().Summary
	provider, err := buildSummarizer(configValue)
	if err != nil || provider != nil {
		t.Fatalf("extractive summary should not build a model provider: provider=%#v err=%v", provider, err)
	}
	configValue.Mode = "llm"
	configValue.Provider = "openai-compatible"
	configValue.BaseURL = "http://127.0.0.1:11434/v1"
	configValue.Model = "summary-model"
	provider, err = buildSummarizer(configValue)
	if err != nil || provider == nil {
		t.Fatalf("build summary provider: provider=%#v err=%v", provider, err)
	}
}

func TestPrepareVectorStoreConfiguresExistingScalarQuantization(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/collections/documents":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"result": map[string]any{
					"config": map[string]any{
						"params": map[string]any{"vectors": map[string]any{"size": 3, "distance": "Cosine"}},
						"quantization_config": map[string]any{"scalar": map[string]any{
							"type": "int8", "quantile": 0.99, "always_ram": false,
						}},
					},
					"payload_schema": map[string]any{"_system.document_id": map[string]any{"data_type": "keyword"}},
				},
				"status": "ok",
			})
		case request.Method == http.MethodGet && request.URL.Path == "/collections/wikipedia":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"result": map[string]any{"config": map[string]any{}},
				"status": "ok",
			})
		case request.Method == http.MethodPatch && request.URL.Path == "/collections/wikipedia":
			var body struct {
				QuantizationConfig struct {
					Scalar struct {
						Type     string  `json:"type"`
						Quantile float64 `json:"quantile"`
					} `json:"scalar"`
				} `json:"quantization_config"`
			}
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				t.Fatalf("decode quantization update: %v", err)
			}
			if body.QuantizationConfig.Scalar.Type != "int8" || body.QuantizationConfig.Scalar.Quantile != 0.99 {
				t.Errorf("unexpected quantization update: %#v", body)
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"result": true, "status": "ok"})
		default:
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	configValue := config.Default()
	configValue.Vector.Driver = "qdrant"
	configValue.Vector.Qdrant.URL = server.URL
	configValue.Vector.Qdrant.Timeout.Duration = time.Second
	configValue.Vector.Qdrant.ScalarQuantization.Enabled = true
	configValue.Vector.Qdrant.ScalarQuantization.AlwaysRAM = false
	configValue.Vector.Qdrant.ScalarQuantization.ExistingCollections = []string{"wikipedia"}
	store, err := buildVectorStore(configValue.Vector)
	if err != nil {
		t.Fatalf("build vector store: %v", err)
	}
	defer store.Close()
	if err := prepareVectorStore(configValue, store, providerEmbedderStub{}); err != nil {
		t.Fatalf("prepare vector store: %v", err)
	}
	if requests != 3 {
		t.Fatalf("unexpected request count: %d", requests)
	}
}

type providerEmbedderStub struct{}

func (providerEmbedderStub) Embed(context.Context, []string, ports.EmbedOptions) ([]domain.Embedding, error) {
	return []domain.Embedding{}, nil
}

func (providerEmbedderStub) Model() string { return "test" }

func (providerEmbedderStub) Dimensions() int { return 3 }
