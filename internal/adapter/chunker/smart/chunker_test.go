package smart

import (
	"context"
	"errors"
	"reflect"
	"strings"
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

func TestChunkGroupsLegalArticlesWithinChapter(t *testing.T) {
	prepared := preparedDocument("legal", []domain.PreprocessedSection{
		{Content: "第一条 第一条正文。", Metadata: map[string]any{"section_path": []string{"第一章 总则", "第一条"}, "article_number": "第一条"}},
		{Content: "第二条 第二条正文。", Metadata: map[string]any{"section_path": []string{"第一章 总则", "第二条"}, "article_number": "第二条"}},
		{Content: "第三条 第三条正文。", Metadata: map[string]any{"section_path": []string{"第二章 监督", "第三条"}, "article_number": "第三条"}},
	})
	chunks, err := New(Config{DefaultSize: 100, DefaultParentSize: 200}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk legal document: %v", err)
	}
	if len(chunks) != 3 || chunks[0].Parent != chunks[1].Parent || chunks[1].Parent == chunks[2].Parent {
		t.Fatalf("unexpected legal parent grouping: %#v", chunks)
	}
	if got := chunks[0].Parent.Metadata["section_path"]; !reflect.DeepEqual(got, []string{"第一章 总则"}) {
		t.Fatalf("unexpected legal parent path: %#v", got)
	}
	if !strings.Contains(chunks[0].Parent.Content, "第一条") || !strings.Contains(chunks[0].Parent.Content, "第二条") {
		t.Fatalf("parent did not include adjacent articles: %q", chunks[0].Parent.Content)
	}
}

func TestChunkGroupsRootLegalArticlesWithoutMergingPreamble(t *testing.T) {
	prepared := preparedDocument("legal", []domain.PreprocessedSection{
		{Content: "测试办法", Metadata: map[string]any{"legal_unit_type": "preamble"}},
		{Content: "第一条 第一条正文。", Metadata: map[string]any{"legal_unit_type": "article", "section_path": []string{"第一条"}, "article_number": "第一条"}},
		{Content: "第二条 第二条正文。", Metadata: map[string]any{"legal_unit_type": "article", "section_path": []string{"第二条"}, "article_number": "第二条"}},
	})
	chunks, err := New(Config{DefaultSize: 100, DefaultParentSize: 200}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk root legal document: %v", err)
	}
	if len(chunks) != 3 || chunks[0].Parent == chunks[1].Parent || chunks[1].Parent != chunks[2].Parent {
		t.Fatalf("unexpected root article grouping: %#v", chunks)
	}
	if chunks[1].Parent.Metadata["legal_unit_type"] != "article_group" {
		t.Fatalf("unexpected root article parent metadata: %#v", chunks[1].Parent.Metadata)
	}
	if _, exists := chunks[1].Parent.Metadata["section_path"]; exists {
		t.Fatalf("root article parent retained a misleading section path: %#v", chunks[1].Parent.Metadata)
	}
}

func TestChunkKeepsCompoundLegalUnitsInIndependentParents(t *testing.T) {
	prepared := preparedDocument("legal", []domain.PreprocessedSection{
		{Content: "中华人民共和国主席令（第一号）\n公布第一项决定。", Metadata: map[string]any{"legal_unit_type": "presidential_order", "section": "中华人民共和国主席令（第一号）"}},
		{Content: "中华人民共和国刑法修正案（一）\n修改第一项条款。", Metadata: map[string]any{"legal_unit_type": "amendment", "section": "中华人民共和国刑法修正案（一）"}},
	})
	chunks, err := New(Config{DefaultSize: 200, DefaultParentSize: 600}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk compound legal units: %v", err)
	}
	if len(chunks) != 2 || chunks[0].Parent == chunks[1].Parent {
		t.Fatalf("compound legal units shared a parent: %#v", chunks)
	}
}

func TestChunkGroupsPDFPagesAndPreservesChildPages(t *testing.T) {
	prepared := preparedDocument("pdf", []domain.PreprocessedSection{
		{Content: "first page", Metadata: map[string]any{"page": 1}},
		{Content: "second page", Metadata: map[string]any{"page": 2}},
	})
	chunks, err := New(Config{DefaultSize: 100, DefaultParentSize: 100}).Chunk(context.Background(), prepared, domain.ChunkingOptions{})
	if err != nil {
		t.Fatalf("chunk PDF document: %v", err)
	}
	if len(chunks) != 2 || chunks[0].Parent != chunks[1].Parent || chunks[0].Metadata["page"] != 1 || chunks[1].Metadata["page"] != 2 {
		t.Fatalf("unexpected PDF grouping: %#v", chunks)
	}
	if chunks[0].Parent.Metadata["page_start"] != 1 || chunks[0].Parent.Metadata["page_end"] != 2 {
		t.Fatalf("unexpected PDF parent page range: %#v", chunks[0].Parent.Metadata)
	}
}

func TestChunkHonorsEstimatedTokenLimit(t *testing.T) {
	prepared := preparedDocument("text", []domain.PreprocessedSection{{Content: strings.Repeat("中文", 20)}})
	chunks, err := New(Config{DefaultSize: 100}).Chunk(context.Background(), prepared, domain.ChunkingOptions{MaxTokens: 10})
	if err != nil {
		t.Fatalf("chunk token-limited document: %v", err)
	}
	if len(chunks) < 4 {
		t.Fatalf("token limit did not split CJK text: %#v", chunkContents(chunks))
	}
	for _, chunk := range chunks {
		if len([]rune(chunk.Content)) > 10 {
			t.Fatalf("chunk exceeded estimated token limit: %q", chunk.Content)
		}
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
