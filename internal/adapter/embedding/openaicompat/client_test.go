package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestEmbedBatchesRequestsAndRestoresInputOrder(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requestCount++
		if request.Method != http.MethodPost || request.URL.Path != "/v1/embeddings" {
			t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected authorization header %q", request.Header.Get("Authorization"))
		}
		var body struct {
			Input          []string `json:"input"`
			Model          string   `json:"model"`
			EncodingFormat string   `json:"encoding_format"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.Model != "embed-model" || body.EncodingFormat != "float" {
			t.Errorf("unexpected request body %#v", body)
		}
		data := make([]map[string]any, 0, len(body.Input))
		for index := len(body.Input) - 1; index >= 0; index-- {
			data = append(data, map[string]any{
				"index":     index,
				"embedding": []float32{float32(index + 1), float32(index + 1)},
			})
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(map[string]any{"data": data, "model": body.Model})
	}))
	defer server.Close()

	client, err := New(Config{
		BaseURL:    server.URL + "/v1/",
		APIKey:     "secret",
		Model:      "embed-model",
		Dimensions: 2,
		BatchSize:  2,
		Timeout:    time.Second,
	})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	embeddings, err := client.Embed(context.Background(), []string{"one", "two", "three"}, ports.EmbedOptions{})
	if err != nil {
		t.Fatalf("embed inputs: %v", err)
	}
	if requestCount != 2 {
		t.Fatalf("unexpected request count %d", requestCount)
	}
	if len(embeddings) != 3 {
		t.Fatalf("unexpected embedding count %d", len(embeddings))
	}
	for index, embedding := range embeddings {
		if embedding.Index != index || len(embedding.Vector) != 2 {
			t.Fatalf("unexpected embedding at %d: %#v", index, embedding)
		}
	}
}

func TestEmbedReturnsTypedUpstreamError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		http.Error(writer, "model unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client, err := New(Config{
		BaseURL:    server.URL,
		Model:      "embed-model",
		Dimensions: 2,
		BatchSize:  2,
		Timeout:    time.Second,
	})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	_, err = client.Embed(context.Background(), []string{"one"}, ports.EmbedOptions{})
	if !errors.Is(err, domain.ErrUpstream) {
		t.Fatalf("expected upstream error, got %v", err)
	}
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unexpected API error %v", err)
	}
}

func TestEmbedFormatsInstructionInputs(t *testing.T) {
	var received []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		received = append(received, body.Input...)
		data := make([]map[string]any, len(body.Input))
		for index := range body.Input {
			data[index] = map[string]any{"index": index, "embedding": []float32{0.1, 0.2}}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"data": data})
	}))
	defer server.Close()

	client, err := New(Config{
		BaseURL:    server.URL,
		Model:      "embed-model",
		Dimensions: 2,
		BatchSize:  32,
		Timeout:    time.Second,
	})
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	_, err = client.Embed(context.Background(), []string{"量子纠缠是什么？", "解释引力"}, ports.EmbedOptions{
		Purpose:     domain.EmbeddingPurposeQuery,
		Instruction: " Given a Chinese query, retrieve passages that answer it. ",
	})
	if err != nil {
		t.Fatalf("embed instructed queries: %v", err)
	}
	want := []string{
		"Instruct: Given a Chinese query, retrieve passages that answer it.\nQuery:量子纠缠是什么？",
		"Instruct: Given a Chinese query, retrieve passages that answer it.\nQuery:解释引力",
	}
	if len(received) != len(want) {
		t.Fatalf("unexpected instructed inputs: %#v", received)
	}
	for index := range want {
		if received[index] != want[index] {
			t.Fatalf("unexpected instructed input %d: %q", index, received[index])
		}
	}
}

func TestNewRejectsInvalidBaseURL(t *testing.T) {
	_, err := New(Config{BaseURL: "localhost:8080", Model: "model", Dimensions: 2, BatchSize: 1, Timeout: time.Second})
	if err == nil {
		t.Fatal("expected invalid base URL")
	}
}
