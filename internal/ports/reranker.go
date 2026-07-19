package ports

import (
	"context"

	"github.com/dengzii/hound/internal/domain"
)

type RerankOptions struct {
	Model string
	TopK  int
}

type Reranker interface {
	Rerank(context.Context, string, []domain.RerankDocument, RerankOptions) ([]domain.RankedDocument, error)
	Model() string
}
