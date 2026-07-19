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

const maxResponseBytes int64 = 1 << 20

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

var _ ports.Summarizer = (*Client)(nil)

func New(config Config) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(config.BaseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("summary base URL must be an absolute HTTP URL")
	}
	if strings.TrimSpace(config.Model) == "" || config.Timeout <= 0 {
		return nil, fmt.Errorf("summary model and positive timeout are required")
	}
	return &Client{
		baseURL:    strings.TrimRight(parsed.String(), "/"),
		apiKey:     strings.TrimSpace(config.APIKey),
		model:      strings.TrimSpace(config.Model),
		httpClient: &http.Client{Timeout: config.Timeout},
	}, nil
}

func (client *Client) Model() string { return client.model }

func (client *Client) Summarize(ctx context.Context, request ports.SummaryRequest) (string, error) {
	content := strings.TrimSpace(request.Content)
	if content == "" {
		return "", fmt.Errorf("%w: summary content is empty", domain.ErrInvalidArgument)
	}
	scope := strings.TrimSpace(request.Scope)
	if scope == "" {
		scope = "document"
	}
	systemPrompt := "Summarize the supplied source for semantic search. Return only the summary text, with no heading, JSON, markdown fence, or commentary. Preserve names, versions, numbers, error codes, and technical terms exactly. Do not add facts that are absent from the source. Prefer dense, factual wording."
	userPrompt := "Scope: " + scope + "\n"
	if title := strings.TrimSpace(request.Title); title != "" {
		userPrompt += "Title: " + title + "\n"
	}
	if section := strings.TrimSpace(request.Section); section != "" {
		userPrompt += "Section: " + section + "\n"
	}
	userPrompt += "Source:\n" + content
	requestBody := map[string]any{
		"model":       client.model,
		"temperature": 0,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		},
	}
	encoded, err := json.Marshal(requestBody)
	if err != nil {
		return "", fmt.Errorf("encode summary request: %w", err)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, http.MethodPost, client.baseURL+"/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return "", fmt.Errorf("create summary request: %w", err)
	}
	httpRequest.Header.Set("Accept", "application/json")
	httpRequest.Header.Set("Content-Type", "application/json")
	if client.apiKey != "" {
		httpRequest.Header.Set("Authorization", "Bearer "+client.apiKey)
	}
	response, err := client.httpClient.Do(httpRequest)
	if err != nil {
		return "", fmt.Errorf("%w: send summary request: %v", domain.ErrUpstream, err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: read summary response: %v", domain.ErrUpstream, err)
	}
	if int64(len(body)) > maxResponseBytes {
		return "", fmt.Errorf("%w: summary response is too large", domain.ErrUpstream)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("%w: summary API returned status %d: %s", domain.ErrUpstream, response.StatusCode, truncate(string(body), 1024))
	}
	var envelope struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || len(envelope.Choices) == 0 {
		return "", fmt.Errorf("%w: decode summary response", domain.ErrUpstream)
	}
	content = strings.TrimSpace(envelope.Choices[0].Message.Content)
	content = stripMarkdownFence(content)
	if content == "" {
		return "", fmt.Errorf("%w: summary response is empty", domain.ErrUpstream)
	}
	return content, nil
}

func stripMarkdownFence(value string) string {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "```") {
		return value
	}
	if newline := strings.IndexByte(value, '\n'); newline >= 0 {
		value = value[newline+1:]
	}
	return strings.TrimSpace(strings.TrimSuffix(value, "```"))
}

func truncate(value string, maximum int) string {
	value = strings.TrimSpace(value)
	if len(value) <= maximum {
		return value
	}
	return value[:maximum] + "..."
}
