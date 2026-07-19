package ports

import (
	"context"

	"github.com/dengzii/hound/internal/domain"
)

type EmbedOptions struct {
	Purpose     domain.EmbeddingPurpose
	Model       string
	Instruction string
}

type Embedder interface {
	Embed(context.Context, []string, EmbedOptions) ([]domain.Embedding, error)
	Model() string
	Dimensions() int
}
