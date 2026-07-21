package qdrant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxResponseBytes int64 = 16 << 20

const maxUpsertRequestBytes = 30 << 20

type Config struct {
	URL                string
	APIKey             string
	Timeout            time.Duration
	HNSWEf             int
	OnDisk             bool
	HNSWOnDisk         bool
	OnDiskPayload      bool
	ScalarQuantization ScalarQuantizationConfig
}

type ScalarQuantizationConfig struct {
	Enabled   bool
	Quantile  float64
	AlwaysRAM bool
	Rescore   bool
}

type Store struct {
	baseURL            string
	apiKey             string
	client             *http.Client
	hnswEf             int
	onDisk             bool
	hnswOnDisk         bool
	onDiskPayload      bool
	scalarQuantization ScalarQuantizationConfig
	maxUpsertBytes     int
}

type APIError struct {
	StatusCode int
	Body       string
}

func (err *APIError) Error() string {
	body := err.Body
	if len(body) > 1024 {
		body = body[:1024] + "..."
	}
	return fmt.Sprintf("qdrant API returned status %d: %s", err.StatusCode, body)
}

func New(config Config) (*Store, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(config.URL))
	if err != nil {
		return nil, fmt.Errorf("parse qdrant URL: %w", err)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return nil, fmt.Errorf("qdrant URL must use http or https")
	}
	if parsedURL.Host == "" || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return nil, fmt.Errorf("qdrant URL must contain a host and no query or fragment")
	}
	if config.Timeout <= 0 {
		return nil, fmt.Errorf("qdrant timeout must be greater than zero")
	}
	if config.HNSWEf < 0 {
		return nil, fmt.Errorf("qdrant hnsw_ef must not be negative")
	}
	quantile := config.ScalarQuantization.Quantile
	if config.ScalarQuantization.Enabled && (math.IsNaN(quantile) || math.IsInf(quantile, 0) || quantile < 0.5 || quantile > 1) {
		return nil, fmt.Errorf("qdrant scalar quantization quantile must be between 0.5 and 1")
	}

	return &Store{
		baseURL:            strings.TrimRight(parsedURL.String(), "/"),
		apiKey:             strings.TrimSpace(config.APIKey),
		client:             &http.Client{Timeout: config.Timeout},
		hnswEf:             config.HNSWEf,
		onDisk:             config.OnDisk,
		hnswOnDisk:         config.HNSWOnDisk,
		onDiskPayload:      config.OnDiskPayload,
		scalarQuantization: config.ScalarQuantization,
		maxUpsertBytes:     maxUpsertRequestBytes,
	}, nil
}

func (store *Store) Ping(ctx context.Context) error {
	if err := store.do(ctx, http.MethodGet, "/collections", nil, nil, nil); err != nil {
		return fmt.Errorf("ping qdrant: %w", err)
	}
	return nil
}

func (store *Store) Close() error {
	store.client.CloseIdleConnections()
	return nil
}

func (store *Store) do(ctx context.Context, method, path string, query url.Values, requestBody, responseBody any) error {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return fmt.Errorf("encode qdrant request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}

	endpoint := store.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("create qdrant request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if store.apiKey != "" {
		request.Header.Set("api-key", store.apiKey)
	}

	response, err := store.client.Do(request)
	if err != nil {
		return fmt.Errorf("send qdrant request: %w", err)
	}
	defer response.Body.Close()
	responseBytes, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read qdrant response: %w", err)
	}
	if int64(len(responseBytes)) > maxResponseBytes {
		return fmt.Errorf("qdrant response exceeds %d bytes", maxResponseBytes)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &APIError{StatusCode: response.StatusCode, Body: strings.TrimSpace(string(responseBytes))}
	}
	if responseBody != nil && len(responseBytes) > 0 {
		if err := json.Unmarshal(responseBytes, responseBody); err != nil {
			return fmt.Errorf("decode qdrant response: %w", err)
		}
	}
	return nil
}
