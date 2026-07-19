package httpfetch

import (
	"context"
	"fmt"
	"time"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type Config struct {
	UserAgent    string
	MaxBodyBytes int64
	Timeout      time.Duration
}

type Client struct {
	config Config
}

var _ ports.WebFetcher = (*Client)(nil)

func New(config Config) *Client {
	return &Client{config: config}
}

func (client *Client) Fetch(context.Context, string, ports.WebFetchOptions) (domain.FetchedResource, error) {
	return domain.FetchedResource{}, fmt.Errorf("%w: HTTP web fetch adapter", domain.ErrNotImplemented)
}
