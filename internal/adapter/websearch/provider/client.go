package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type Config struct {
	Name    string
	BaseURL string
	APIKey  string
	Timeout time.Duration
}

type Client struct {
	config Config
}

var _ ports.WebSearcher = (*Client)(nil)

func New(config Config) *Client {
	return &Client{config: config}
}

func (client *Client) Search(context.Context, string, ports.WebSearchOptions) ([]domain.WebSearchResult, error) {
	return nil, fmt.Errorf("%w: %s web search adapter", domain.ErrNotImplemented, client.config.Name)
}
