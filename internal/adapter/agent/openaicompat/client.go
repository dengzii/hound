package openaicompat

import (
	"context"
	"fmt"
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
	config Config
}

var _ ports.AgentModel = (*Client)(nil)

func New(config Config) *Client {
	return &Client{config: config}
}

func (client *Client) Complete(context.Context, ports.AgentCompletionRequest) (ports.AgentCompletion, error) {
	return ports.AgentCompletion{}, fmt.Errorf("%w: OpenAI-compatible agent model adapter", domain.ErrNotImplemented)
}
