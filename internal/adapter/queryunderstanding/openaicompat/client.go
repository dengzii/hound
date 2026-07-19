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

const maxResponseBytes int64 = 2 << 20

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

var _ ports.QueryUnderstander = (*Client)(nil)

func New(configValue Config) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(configValue.BaseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("query understanding base URL must be an absolute HTTP URL")
	}
	if strings.TrimSpace(configValue.Model) == "" || configValue.Timeout <= 0 {
		return nil, fmt.Errorf("query understanding model and positive timeout are required")
	}
	return &Client{
		baseURL: strings.TrimRight(parsed.String(), "/"), apiKey: strings.TrimSpace(configValue.APIKey),
		model: strings.TrimSpace(configValue.Model), httpClient: &http.Client{Timeout: configValue.Timeout},
	}, nil
}

func (client *Client) Understand(ctx context.Context, query string, options ports.QueryUnderstandingOptions) (domain.QueryUnderstanding, error) {
	maxSubQueries := options.MaxSubQueries
	if maxSubQueries <= 0 {
		maxSubQueries = 3
	}
	systemPrompt := fmt.Sprintf(`Analyze a retrieval query and return one JSON object only.
Schema: {"primary_intent":"memory|knowledge|mixed","confidence":0.0,"retrieval_intent":"factoid|definition|how_to|troubleshooting|comparison|conceptual|reference|navigational|summarization","metadata_filters":{},"sub_queries":[{"query":"atomic query","target_track":"memory|knowledge"}],"expanded_terms":["term"]}.
Keep the original meaning, preserve names/error codes/versions exactly, return at most %d sub_queries and 3 expanded_terms. Never invent tenant, user, role, or permission filters.`, maxSubQueries)
	requestBody := map[string]any{
		"model":           client.model,
		"temperature":     0,
		"response_format": map[string]any{"type": "json_object"},
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": strings.TrimSpace(query)},
		},
	}
	encoded, err := json.Marshal(requestBody)
	if err != nil {
		return domain.QueryUnderstanding{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL+"/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return domain.QueryUnderstanding{}, fmt.Errorf("create query understanding request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	if client.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+client.apiKey)
	}
	response, err := client.httpClient.Do(request)
	if err != nil {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: send query understanding request: %v", domain.ErrUpstream, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: read query understanding response: %v", domain.ErrUpstream, err)
	}
	if int64(len(body)) > maxResponseBytes {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: query understanding response is too large", domain.ErrUpstream)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: query understanding API returned status %d: %s", domain.ErrUpstream, response.StatusCode, truncate(string(body), 1024))
	}
	var envelope struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || len(envelope.Choices) == 0 {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: decode query understanding response", domain.ErrUpstream)
	}
	content := stripJSONFence(envelope.Choices[0].Message.Content)
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	var result domain.QueryUnderstanding
	if err := decoder.Decode(&result); err != nil {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: decode query understanding JSON: %v", domain.ErrUpstream, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return domain.QueryUnderstanding{}, fmt.Errorf("%w: query understanding JSON contains trailing content", domain.ErrUpstream)
	}
	result.Source = "model"
	return result, nil
}

func stripJSONFence(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "```") {
		if newline := strings.IndexByte(value, '\n'); newline >= 0 {
			value = value[newline+1:]
		} else {
			value = strings.TrimPrefix(value, "```")
		}
		value = strings.TrimSuffix(strings.TrimSpace(value), "```")
	}
	return strings.TrimSpace(value)
}

func truncate(value string, maximum int) string {
	value = strings.TrimSpace(value)
	if len(value) <= maximum {
		return value
	}
	return value[:maximum] + "..."
}
