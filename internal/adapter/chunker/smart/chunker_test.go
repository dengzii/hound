package smart

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/dengzii/hound/internal/domain"
)

func TestChunkUsesSemanticBoundaries(t *testing.T) {
	prepared := preparedDocument("text", []domain.PreprocessedSection{{
		Content: "First sentence. Second sentence is longer.",
		Metadata: map[string]any{
			"document_type":          "text",
			"preprocessing_strategy": "text",
			"offset_basis":           "preprocessed_text",
		},
	}})
	chunks, err := New(Config{DefaultSize: 18}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk text: %v", err)
	}
	if len(chunks) < 2 || chunks[0].Content != "First sentence." {
		t.Fatalf("sentence boundary was not preserved: %#v", chunkContents(chunks))
	}
	if chunks[0].Metadata["preprocessing_strategy"] != "text" || chunks[0].Metadata["chunking_strategy"] != "text" {
		t.Fatalf("unexpected stage metadata: %#v", chunks[0].Metadata)
	}
}

func TestChunkKeepsPreprocessedSectionsSeparate(t *testing.T) {
	prepared := preparedDocument("markdown", []domain.PreprocessedSection{
		{Content: "# One\n\nFirst sentence. Second sentence.", Metadata: map[string]any{"section": "One"}},
		{Content: "# Two\n\nThird sentence. Fourth sentence.", Metadata: map[string]any{"section": "Two"}},
	})
	chunks, err := New(Config{DefaultSize: 24, DefaultParentSize: 48}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk sections: %v", err)
	}
	sections := make(map[any]map[*domain.ParentChunk]struct{})
	for _, chunk := range chunks {
		if chunk.Parent == nil || chunk.Parent.Metadata["section"] != chunk.Metadata["section"] {
			t.Fatalf("parent crossed a preprocessed section: %#v", chunk)
		}
		if sections[chunk.Metadata["section"]] == nil {
			sections[chunk.Metadata["section"]] = make(map[*domain.ParentChunk]struct{})
		}
		sections[chunk.Metadata["section"]][chunk.Parent] = struct{}{}
	}
	if len(sections) != 2 {
		t.Fatalf("unexpected sections: %#v", sections)
	}
}

func TestChunkRoutesExplicitPlainDocuments(t *testing.T) {
	prepared := preparedDocument("plain", []domain.PreprocessedSection{{Content: "abcdefghij"}})
	chunks, err := New(Config{DefaultSize: 4, DefaultOverlap: 1}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk plain document: %v", err)
	}
	if got, want := chunkContents(chunks), []string{"abcd", "defg", "ghij"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected fixed windows: got %#v, want %#v", got, want)
	}
}

func TestChunkRejectsUnknownPreprocessedStrategy(t *testing.T) {
	prepared := preparedDocument("unknown", []domain.PreprocessedSection{{Content: "text"}})
	_, err := New(Config{DefaultSize: 100}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid argument, got %v", err)
	}
}

func TestChunkReturnsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(Config{DefaultSize: 100}).Chunk(ctx, preparedDocument("text", []domain.PreprocessedSection{{Content: "text"}}), domain.ChunkingOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func preparedDocument(strategy string, sections []domain.PreprocessedSection) domain.PreprocessedDocument {
	return domain.PreprocessedDocument{
		Document: domain.Document{ID: "doc-1", Metadata: map[string]any{"source": "test"}},
		Strategy: strategy,
		Sections: sections,
	}
}

func chunkContents(chunks []domain.Chunk) []string {
	result := make([]string, len(chunks))
	for index, chunk := range chunks {
		result[index] = chunk.Content
	}
	return result
}
