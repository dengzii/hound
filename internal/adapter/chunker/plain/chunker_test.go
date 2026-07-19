package plain

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/dengzii/hound/internal/domain"
)

func TestChunkUsesFixedUnicodeWindows(t *testing.T) {
	document := domain.Document{ID: "doc-1", Metadata: map[string]any{"source": "test"}}
	chunks, err := New(Config{DefaultSize: 4, DefaultOverlap: 1}).Chunk(
		context.Background(),
		preprocessed(document, "abcdefghij"),
		domain.ChunkingOptions{},
	)
	if err != nil {
		t.Fatalf("chunk document: %v", err)
	}
	if got, want := chunkContents(chunks), []string{"abcd", "defg", "ghij"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected chunks: got %#v, want %#v", got, want)
	}
	if chunks[0].Start != 0 || chunks[1].Start != 3 || chunks[2].End != 10 {
		t.Fatalf("unexpected chunk ranges: %#v", chunks)
	}
	if chunks[0].Metadata["source"] != "test" || chunks[0].Metadata["preprocessing_strategy"] != "plain" || chunks[0].Metadata["chunking_strategy"] != "plain" {
		t.Fatalf("unexpected metadata: %#v", chunks[0].Metadata)
	}
}

func TestChunkPreservesUnicodeAndGroupsParents(t *testing.T) {
	chunks, err := New(Config{DefaultSize: 3, DefaultOverlap: 1, DefaultParentSize: 5}).Chunk(
		context.Background(),
		preprocessed(domain.Document{ID: "doc-1"}, "你好世界和平"),
		domain.ChunkingOptions{},
	)
	if err != nil {
		t.Fatalf("chunk document: %v", err)
	}
	if got, want := chunkContents(chunks), []string{"你好世", "世界和", "和平"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected chunks: got %#v, want %#v", got, want)
	}
	if chunks[0].Parent == nil || chunks[0].Parent != chunks[1].Parent || chunks[2].Parent == chunks[1].Parent {
		t.Fatalf("unexpected parent grouping: %#v", chunks)
	}
}

func TestChunkKeepsPreprocessedSectionsSeparate(t *testing.T) {
	document := domain.Document{ID: "doc-1"}
	prepared := domain.PreprocessedDocument{
		Document: document,
		Strategy: "plain",
		Sections: []domain.PreprocessedSection{
			{Content: "first", Metadata: map[string]any{"section": "one"}},
			{Content: "second", Metadata: map[string]any{"section": "two"}},
		},
	}
	chunks, err := New(Config{DefaultSize: 100}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk sections: %v", err)
	}
	if len(chunks) != 2 || chunks[0].Parent == chunks[1].Parent || chunks[1].Start != 7 {
		t.Fatalf("section boundary was not preserved: %#v", chunks)
	}
}

func TestChunkRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name     string
		config   Config
		prepared domain.PreprocessedDocument
		options  domain.ChunkingOptions
	}{
		{name: "missing sections", config: Config{DefaultSize: 4}},
		{name: "whitespace", config: Config{DefaultSize: 4}, prepared: preprocessed(domain.Document{}, " \n\t")},
		{name: "unsupported strategy", config: Config{DefaultSize: 4}, prepared: preprocessed(domain.Document{}, "text"), options: domain.ChunkingOptions{Strategy: "markdown"}},
		{name: "invalid size", prepared: preprocessed(domain.Document{}, "text")},
		{name: "invalid overlap", config: Config{DefaultSize: 4, DefaultOverlap: 4}, prepared: preprocessed(domain.Document{}, "text")},
		{name: "invalid parent", config: Config{DefaultSize: 4, DefaultParentSize: 3}, prepared: preprocessed(domain.Document{}, "text")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := New(test.config).Chunk(context.Background(), test.prepared, test.options)
			if !errors.Is(err, domain.ErrInvalidArgument) {
				t.Fatalf("expected invalid argument, got %v", err)
			}
		})
	}
}

func TestChunkReturnsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(Config{DefaultSize: 4}).Chunk(ctx, preprocessed(domain.Document{}, "text"), domain.ChunkingOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func preprocessed(document domain.Document, content string) domain.PreprocessedDocument {
	return domain.PreprocessedDocument{
		Document: document,
		Strategy: "plain",
		Sections: []domain.PreprocessedSection{{
			Content: content,
			Metadata: map[string]any{
				"document_type":          "text",
				"preprocessing_strategy": "plain",
				"offset_basis":           "preprocessed_text",
			},
		}},
	}
}

func chunkContents(chunks []domain.Chunk) []string {
	contents := make([]string, len(chunks))
	for index, chunk := range chunks {
		contents[index] = chunk.Content
	}
	return contents
}
