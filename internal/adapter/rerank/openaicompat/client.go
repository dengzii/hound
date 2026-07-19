package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type Config struct {
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration
}

type Client struct {
	baseURL    string
	apiKey     string
	model      string
	httpClient *http.Client
}

var _ ports.Reranker = (*Client)(nil)

const maxResponseBytes int64 = 16 << 20

type APIError struct {
	StatusCode int
	Body       string
}

func (err *APIError) Error() string {
	body := err.Body
	if len(body) > 1024 {
		body = body[:1024] + "..."
	}
	return fmt.Sprintf("rerank API returned status %d: %s", err.StatusCode, body)
}

func (err *APIError) Unwrap() error {
	return domain.ErrUpstream
}

func New(config Config) (*Client, error) {
	baseURL, err := normalizeBaseURL(config.BaseURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(config.Model) == "" {
		return nil, fmt.Errorf("rerank model is required")
	}
	if config.Timeout <= 0 {
		return nil, fmt.Errorf("rerank timeout must be greater than zero")
	}
	return &Client{
		baseURL:    baseURL,
		apiKey:     strings.TrimSpace(config.APIKey),
		model:      strings.TrimSpace(config.Model),
		httpClient: &http.Client{Timeout: config.Timeout},
	}, nil
}

func (client *Client) Rerank(ctx context.Context, query string, documents []domain.RerankDocument, options ports.RerankOptions) ([]domain.RankedDocument, error) {
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("%w: rerank query must not be empty", domain.ErrInvalidArgument)
	}
	if len(documents) == 0 {
		return nil, fmt.Errorf("%w: rerank documents must not be empty", domain.ErrInvalidArgument)
	}
	model := strings.TrimSpace(options.Model)
	if model == "" {
		model = client.model
	}
	topK := options.TopK
	if topK <= 0 || topK > len(documents) {
		topK = len(documents)
	}
	contents := make([]string, len(documents))
	for index, document := range documents {
		contents[index] = document.Content
	}
	requestBody := struct {
		Model     string   `json:"model"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopN      int      `json:"top_n"`
	}{
		Model:     model,
		Query:     query,
		Documents: contents,
		TopN:      topK,
	}
	var responseBody struct {
		Results []rerankResult `json:"results"`
		Data    []rerankResult `json:"data"`
	}
	if err := client.do(ctx, requestBody, &responseBody); err != nil {
		return nil, err
	}
	items := responseBody.Results
	if items == nil {
		items = responseBody.Data
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: rerank API returned no results", domain.ErrUpstream)
	}
	if len(items) > topK {
		items = items[:topK]
	}
	results := make([]domain.RankedDocument, len(items))
	seen := make(map[int]struct{}, len(items))
	for rank, item := range items {
		if item.Index < 0 || item.Index >= len(documents) {
			return nil, fmt.Errorf("%w: rerank API returned invalid index %d", domain.ErrUpstream, item.Index)
		}
		if _, exists := seen[item.Index]; exists {
			return nil, fmt.Errorf("%w: rerank API returned duplicate index %d", domain.ErrUpstream, item.Index)
		}
		score := item.RelevanceScore
		if score == nil {
			score = item.Score
		}
		if score == nil {
			return nil, fmt.Errorf("%w: rerank API result %d has no score", domain.ErrUpstream, rank)
		}
		seen[item.Index] = struct{}{}
		results[rank] = domain.RankedDocument{
			Index:    item.Index,
			Score:    *score,
			Document: documents[item.Index],
		}
	}
	return results, nil
}

func (client *Client) Model() string {
	return client.model
}

type rerankResult struct {
	Index          int      `json:"index"`
	RelevanceScore *float64 `json:"relevance_score"`
	Score          *float64 `json:"score"`
}

func (client *Client) do(ctx context.Context, requestBody, responseBody any) error {
	encoded, err := json.Marshal(requestBody)
	if err != nil {
		return fmt.Errorf("encode rerank request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL+"/rerank", bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("create rerank request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	if client.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+client.apiKey)
	}

	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("%w: send rerank request: %w", domain.ErrUpstream, err)
	}
	defer response.Body.Close()
	responseBytes, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%w: read rerank response: %w", domain.ErrUpstream, err)
	}
	if int64(len(responseBytes)) > maxResponseBytes {
		return fmt.Errorf("%w: rerank response exceeds %d bytes", domain.ErrUpstream, maxResponseBytes)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &APIError{StatusCode: response.StatusCode, Body: strings.TrimSpace(string(responseBytes))}
	}
	if len(responseBytes) == 0 {
		return fmt.Errorf("%w: rerank API returned an empty response", domain.ErrUpstream)
	}
	if err := json.Unmarshal(responseBytes, responseBody); err != nil {
		return fmt.Errorf("%w: decode rerank response: %w", domain.ErrUpstream, err)
	}
	return nil
}

func normalizeBaseURL(rawURL string) (string, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("parse rerank base URL: %w", err)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return "", fmt.Errorf("rerank base URL must use http or https")
	}
	if parsedURL.Host == "" || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return "", fmt.Errorf("rerank base URL must contain a host and no query or fragment")
	}
	return strings.TrimRight(parsedURL.String(), "/"), nil
}
