package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const qdrantDocumentIDPayloadField = "_system.document_id"

type qdrantBulkManager struct {
	baseURL          string
	apiKey           string
	collection       string
	restoreThreshold int
	client           *http.Client
}

type qdrantBulkCollectionState struct {
	IndexingThreshold int
	PayloadSchema     map[string]json.RawMessage
}

func newQdrantBulkManager(config importConfig, client *http.Client) (*qdrantBulkManager, error) {
	if !config.DeferIndexing {
		return nil, nil
	}
	parsed, err := parseBaseURL(config.QdrantURL, "Qdrant URL")
	if err != nil {
		return nil, err
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("Qdrant URL must not contain a query or fragment")
	}
	return &qdrantBulkManager{
		baseURL:          strings.TrimRight(parsed.String(), "/"),
		apiKey:           strings.TrimSpace(config.QdrantAPIKey),
		collection:       strings.TrimSpace(config.QdrantCollection),
		restoreThreshold: config.RestoreIndexingThreshold,
		client:           client,
	}, nil
}

func (manager *qdrantBulkManager) Prepare(ctx context.Context) error {
	state, err := manager.collectionState(ctx)
	if err != nil {
		return err
	}
	if _, exists := state.PayloadSchema[qdrantDocumentIDPayloadField]; !exists {
		if err := manager.createDocumentIDPayloadIndex(ctx); err != nil {
			return err
		}
	}
	if state.IndexingThreshold != 0 {
		if err := manager.setIndexingThreshold(ctx, 0); err != nil {
			return err
		}
	}
	return nil
}

func (manager *qdrantBulkManager) Restore(ctx context.Context) error {
	return manager.setIndexingThreshold(ctx, manager.restoreThreshold)
}

func (manager *qdrantBulkManager) collectionState(ctx context.Context) (qdrantBulkCollectionState, error) {
	var response struct {
		Result struct {
			PayloadSchema map[string]json.RawMessage `json:"payload_schema"`
			Config        struct {
				OptimizerConfig struct {
					IndexingThreshold int `json:"indexing_threshold"`
				} `json:"optimizer_config"`
			} `json:"config"`
		} `json:"result"`
	}
	path := "/collections/" + url.PathEscape(manager.collection)
	if err := manager.do(ctx, http.MethodGet, path, nil, nil, &response); err != nil {
		return qdrantBulkCollectionState{}, fmt.Errorf("inspect Qdrant collection %q: %w", manager.collection, err)
	}
	return qdrantBulkCollectionState{
		IndexingThreshold: response.Result.Config.OptimizerConfig.IndexingThreshold,
		PayloadSchema:     response.Result.PayloadSchema,
	}, nil
}

func (manager *qdrantBulkManager) createDocumentIDPayloadIndex(ctx context.Context) error {
	body := struct {
		FieldName   string `json:"field_name"`
		FieldSchema string `json:"field_schema"`
	}{
		FieldName:   qdrantDocumentIDPayloadField,
		FieldSchema: "keyword",
	}
	query := url.Values{"wait": []string{"true"}}
	path := "/collections/" + url.PathEscape(manager.collection) + "/index"
	if err := manager.do(ctx, http.MethodPut, path, query, body, nil); err != nil {
		return fmt.Errorf("create Qdrant payload index %q: %w", qdrantDocumentIDPayloadField, err)
	}
	return nil
}

func (manager *qdrantBulkManager) setIndexingThreshold(ctx context.Context, threshold int) error {
	body := struct {
		OptimizersConfig struct {
			IndexingThreshold int `json:"indexing_threshold"`
		} `json:"optimizers_config"`
	}{}
	body.OptimizersConfig.IndexingThreshold = threshold
	path := "/collections/" + url.PathEscape(manager.collection)
	if err := manager.do(ctx, http.MethodPatch, path, nil, body, nil); err != nil {
		return fmt.Errorf("set Qdrant indexing threshold to %d for collection %q: %w", threshold, manager.collection, err)
	}
	return nil
}

func (manager *qdrantBulkManager) do(ctx context.Context, method, path string, query url.Values, requestBody, responseBody any) error {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return fmt.Errorf("encode Qdrant request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	endpoint := manager.baseURL + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("create Qdrant request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if manager.apiKey != "" {
		request.Header.Set("api-key", manager.apiKey)
	}
	response, err := manager.client.Do(request)
	if err != nil {
		return fmt.Errorf("send Qdrant request: %w", err)
	}
	defer response.Body.Close()
	responseBytes, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read Qdrant response: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("Qdrant API returned HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(responseBytes)))
	}
	if responseBody != nil && len(responseBytes) > 0 {
		if err := json.Unmarshal(responseBytes, responseBody); err != nil {
			return fmt.Errorf("decode Qdrant response: %w", err)
		}
	}
	return nil
}
