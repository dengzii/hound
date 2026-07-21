package smart

import (
	"context"
	"fmt"
	"strings"

	"github.com/dengzii/hound/internal/adapter/chunker/plain"
	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type Config struct {
	DefaultSize       int
	DefaultOverlap    int
	DefaultParentSize int
}

type Chunker struct {
	config Config
	plain  *plain.Chunker
}

var _ ports.Chunker = (*Chunker)(nil)

func New(config Config) *Chunker {
	return &Chunker{
		config: config,
		plain: plain.New(plain.Config{
			DefaultSize:       config.DefaultSize,
			DefaultOverlap:    config.DefaultOverlap,
			DefaultParentSize: config.DefaultParentSize,
		}),
	}
}

func (chunker *Chunker) Chunk(ctx context.Context, document domain.PreprocessedDocument, options domain.ChunkingOptions) ([]domain.Chunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(document.Sections) == 0 {
		return nil, fmt.Errorf("%w: preprocessed document must contain at least one section", domain.ErrInvalidArgument)
	}
	strategy := strings.ToLower(strings.TrimSpace(document.Strategy))
	if strategy == "plain" {
		return chunker.plain.Chunk(ctx, document, options)
	}
	switch strategy {
	case "text", "markdown", "pdf", "word", "xml", "wikipedia", "legal", "json", "jsonl", "csv", "code", "html":
	default:
		return nil, fmt.Errorf("%w: unsupported preprocessed document strategy %q", domain.ErrInvalidArgument, document.Strategy)
	}

	chunkSize, overlap, parentSize, maxTokens, err := chunker.resolveOptions(options)
	if err != nil {
		return nil, err
	}
	chunks := chunkSemanticSections(ctx, document, chunkSize, overlap, parentSize, maxTokens)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("%w: preprocessed document contains no chunkable text", domain.ErrInvalidArgument)
	}
	return chunks, nil
}

func (chunker *Chunker) resolveOptions(options domain.ChunkingOptions) (int, int, int, int, error) {
	size := chunker.config.DefaultSize
	overlap := chunker.config.DefaultOverlap
	if options.Size != 0 {
		size = options.Size
		overlap = options.Overlap
	} else if options.Overlap != 0 {
		overlap = options.Overlap
	}
	if size <= 0 {
		return 0, 0, 0, 0, fmt.Errorf("%w: chunk size must be greater than zero", domain.ErrInvalidArgument)
	}
	if overlap < 0 {
		return 0, 0, 0, 0, fmt.Errorf("%w: chunk overlap must not be negative", domain.ErrInvalidArgument)
	}
	if overlap >= size {
		return 0, 0, 0, 0, fmt.Errorf("%w: chunk overlap must be smaller than chunk size", domain.ErrInvalidArgument)
	}
	parentSize := options.ParentSize
	if parentSize == 0 {
		parentSize = chunker.config.DefaultParentSize
	}
	if parentSize == 0 {
		parentSize = size
		if size <= int(^uint(0)>>1)/3 {
			parentSize = size * 3
		}
	}
	if parentSize < size {
		return 0, 0, 0, 0, fmt.Errorf("%w: parent chunk size must be greater than or equal to child chunk size", domain.ErrInvalidArgument)
	}
	maxTokens := options.MaxTokens
	if maxTokens < 0 {
		return 0, 0, 0, 0, fmt.Errorf("%w: maximum tokens must not be negative", domain.ErrInvalidArgument)
	}
	if maxTokens == 0 {
		maxTokens = size
	}
	return size, overlap, parentSize, maxTokens, nil
}
