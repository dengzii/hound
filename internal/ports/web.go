package ports

import (
	"context"

	"github.com/dengzii/hound/internal/domain"
)

type WebSearchOptions struct {
	TopK     int
	Language string
	Region   string
	SafeMode string
}

type WebFetchOptions struct {
	RenderJavaScript bool
	ExtractMainText  bool
	MaxBytes         int64
}

type WebSearcher interface {
	Search(context.Context, string, WebSearchOptions) ([]domain.WebSearchResult, error)
}

type WebFetcher interface {
	Fetch(context.Context, string, WebFetchOptions) (domain.FetchedResource, error)
}
