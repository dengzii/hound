package ports

import (
	"context"
	"io"

	"github.com/dengzii/hound/internal/domain"
)

type LexicalRecord struct {
	ID         string
	DocumentID string
	ChunkID    string
	ParentID   string
	Content    string
	Metadata   map[string]any
}

type LexicalQuery struct {
	Collection string
	Query      string
	TopK       int
	Filter     domain.Filter
}

type LexicalIndex interface {
	io.Closer
	Upsert(context.Context, string, []LexicalRecord) error
	Replace(context.Context, string, []string, []LexicalRecord) error
	Search(context.Context, LexicalQuery) ([]domain.SearchHit, error)
	Delete(context.Context, DeleteSelector) error
	Ping(context.Context) error
}
