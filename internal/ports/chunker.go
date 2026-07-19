package ports

import (
	"context"

	"github.com/dengzii/hound/internal/domain"
)

type Chunker interface {
	Chunk(context.Context, domain.PreprocessedDocument, domain.ChunkingOptions) ([]domain.Chunk, error)
}
