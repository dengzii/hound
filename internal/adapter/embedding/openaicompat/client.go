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
	BaseURL    string
	APIKey     string
	Model      string
	Dimensions int
	BatchSize  int
	Timeout    time.Duration
}

type Client struct {
	baseURL    string
	apiKey     string
	model      string
	dimensions int
	batchSize  int
	httpClient *http.Client
}

var _ ports.Embedder = (*Client)(nil)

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
	return fmt.Sprintf("embedding API returned status %d: %s", err.StatusCode, body)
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
		return nil, fmt.Errorf("embedding model is required")
	}
	if config.Dimensions <= 0 {
		return nil, fmt.Errorf("embedding dimensions must be greater than zero")
	}
	if config.BatchSize <= 0 {
		return nil, fmt.Errorf("embedding batch size must be greater than zero")
	}
	if config.Timeout <= 0 {
		return nil, fmt.Errorf("embedding timeout must be greater than zero")
	}
	return &Client{
		baseURL:    baseURL,
		apiKey:     strings.TrimSpace(config.APIKey),
		model:      strings.TrimSpace(config.Model),
		dimensions: config.Dimensions,
		batchSize:  config.BatchSize,
		httpClient: &http.Client{Timeout: config.Timeout},
	}, nil
}

func (client *Client) Embed(ctx context.Context, inputs []string, options ports.EmbedOptions) ([]domain.Embedding, error) {
	if len(inputs) == 0 {
		return nil, fmt.Errorf("%w: embedding inputs must not be empty", domain.ErrInvalidArgument)
	}
	model := strings.TrimSpace(options.Model)
	useConfiguredDimensions := model == "" || model == client.model
	if model == "" {
		model = client.model
	}
	preparedInputs := instructionInputs(inputs, options.Instruction)

	embeddings := make([]domain.Embedding, len(inputs))
	for start := 0; start < len(preparedInputs); start += client.batchSize {
		end := min(start+client.batchSize, len(preparedInputs))
		batch, err := client.embedBatch(ctx, preparedInputs[start:end], model)
		if err != nil {
			return nil, fmt.Errorf("embed input batch %d-%d: %w", start, end-1, err)
		}
		if len(batch) != end-start {
			return nil, fmt.Errorf(
				"%w: embedding API returned %d vectors for a batch of %d inputs",
				domain.ErrUpstream,
				len(batch),
				end-start,
			)
		}
		seen := make(map[int]struct{}, len(batch))
		for _, item := range batch {
			if item.Index < 0 || item.Index >= end-start {
				return nil, fmt.Errorf("%w: embedding API returned invalid batch index %d", domain.ErrUpstream, item.Index)
			}
			if _, exists := seen[item.Index]; exists {
				return nil, fmt.Errorf("%w: embedding API returned duplicate batch index %d", domain.ErrUpstream, item.Index)
			}
			if len(item.Vector) == 0 {
				return nil, fmt.Errorf("%w: embedding API returned an empty vector", domain.ErrUpstream)
			}
			if useConfiguredDimensions && len(item.Vector) != client.dimensions {
				return nil, fmt.Errorf(
					"%w: embedding API returned %d dimensions, configured for %d",
					domain.ErrUpstream,
					len(item.Vector),
					client.dimensions,
				)
			}
			seen[item.Index] = struct{}{}
			globalIndex := start + item.Index
			embeddings[globalIndex] = domain.Embedding{Index: globalIndex, Vector: item.Vector}
		}
	}
	return embeddings, nil
}

func instructionInputs(inputs []string, instruction string) []string {
	instruction = strings.TrimSpace(instruction)
	if instruction == "" {
		return inputs
	}
	prepared := make([]string, len(inputs))
	for index, input := range inputs {
		prepared[index] = "Instruct: " + instruction + "\nQuery:" + input
	}
	return prepared
}

func (client *Client) Model() string {
	return client.model
}

func (client *Client) Dimensions() int {
	return client.dimensions
}

func (client *Client) embedBatch(ctx context.Context, inputs []string, model string) ([]domain.Embedding, error) {
	requestBody := struct {
		Input          []string `json:"input"`
		Model          string   `json:"model"`
		EncodingFormat string   `json:"encoding_format"`
	}{
		Input:          inputs,
		Model:          model,
		EncodingFormat: "float",
	}
	var responseBody struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := client.do(ctx, requestBody, &responseBody); err != nil {
		return nil, err
	}
	result := make([]domain.Embedding, len(responseBody.Data))
	for index, item := range responseBody.Data {
		result[index] = domain.Embedding{Index: item.Index, Vector: item.Embedding}
	}
	return result, nil
}

func (client *Client) do(ctx context.Context, requestBody, responseBody any) error {
	encoded, err := json.Marshal(requestBody)
	if err != nil {
		return fmt.Errorf("encode embedding request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL+"/embeddings", bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("create embedding request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	if client.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+client.apiKey)
	}

	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("%w: send embedding request: %w", domain.ErrUpstream, err)
	}
	defer response.Body.Close()
	responseBytes, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%w: read embedding response: %w", domain.ErrUpstream, err)
	}
	if int64(len(responseBytes)) > maxResponseBytes {
		return fmt.Errorf("%w: embedding response exceeds %d bytes", domain.ErrUpstream, maxResponseBytes)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &APIError{StatusCode: response.StatusCode, Body: strings.TrimSpace(string(responseBytes))}
	}
	if len(responseBytes) == 0 {
		return fmt.Errorf("%w: embedding API returned an empty response", domain.ErrUpstream)
	}
	if err := json.Unmarshal(responseBytes, responseBody); err != nil {
		return fmt.Errorf("%w: decode embedding response: %w", domain.ErrUpstream, err)
	}
	return nil
}

func normalizeBaseURL(rawURL string) (string, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("parse embedding base URL: %w", err)
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return "", fmt.Errorf("embedding base URL must use http or https")
	}
	if parsedURL.Host == "" || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return "", fmt.Errorf("embedding base URL must contain a host and no query or fragment")
	}
	return strings.TrimRight(parsedURL.String(), "/"), nil
}
