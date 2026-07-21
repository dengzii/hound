package chunkquality

import (
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/domain"
)

func TestFilterRemovesNormalizedExactDuplicatesAndRepositionsChunks(t *testing.T) {
	parentOne := &domain.ParentChunk{Content: "first parent", Position: 4, Start: 0, End: 400}
	parentTwo := &domain.ParentChunk{Content: "second parent", Position: 9, Start: 500, End: 900}
	content := "  " + strings.Repeat("duplicate content ", 8) + "\n"
	result := Filter([]domain.Chunk{
		{Content: content, Position: 7, Parent: parentOne, Metadata: map[string]any{"chunking_strategy": "markdown", "section": "same"}},
		{Content: strings.Join(strings.Fields(content), "   "), Position: 8, Parent: parentOne, Metadata: map[string]any{"chunking_strategy": "markdown", "section": "same"}},
		{Content: strings.Repeat("retained content ", 8), Position: 12, Parent: parentTwo, Metadata: map[string]any{"chunking_strategy": "markdown", "section": "other"}},
	}, true)
	if result.Statistics.ExactRemoved != 1 || result.Statistics.NearRemoved != 0 || len(result.Chunks) != 2 {
		t.Fatalf("unexpected deduplication result: %#v", result)
	}
	if result.Chunks[0].Position != 0 || result.Chunks[1].Position != 1 || result.Chunks[0].Parent.Position != 0 || result.Chunks[1].Parent.Position != 1 {
		t.Fatalf("positions were not rebuilt: %#v", result.Chunks)
	}
	if result.Chunks[0].Metadata["chunk_content_sha256"] != contentDigest(content) || result.Chunks[0].Metadata["chunk_content_sha256"] == contentDigest(strings.TrimSpace(content)) || result.Chunks[0].Parent == parentOne {
		t.Fatalf("hash or parent clone is missing: %#v", result.Chunks[0])
	}
}

func TestFilterKeepsShortAndStructurallyDistinctLegalClauses(t *testing.T) {
	content := strings.Repeat("同一法律条款。", 20)
	result := Filter([]domain.Chunk{
		{Content: content, Metadata: map[string]any{"chunking_strategy": "legal", "article_number": "第一条"}},
		{Content: content, Metadata: map[string]any{"chunking_strategy": "legal", "article_number": "第二条"}},
		{Content: "短条款。", Metadata: map[string]any{"chunking_strategy": "legal", "article_number": "第三条"}},
		{Content: "短条款。", Metadata: map[string]any{"chunking_strategy": "legal", "article_number": "第四条"}},
	}, true)
	if len(result.Chunks) != 4 || result.Statistics.TotalRemoved() != 0 {
		t.Fatalf("legal clauses were over-deduplicated: %#v", result)
	}
}

func TestFilterNormalizesNumericRunsOnlyForRepetitiveText(t *testing.T) {
	lineOne := strings.Repeat("step: 100 loss: 0.123 throughput: 45 ", 10)
	lineTwo := strings.Repeat("step: 200 loss: 0.456 throughput: 67 ", 10)
	textResult := Filter([]domain.Chunk{
		{Content: lineOne, Metadata: map[string]any{"chunking_strategy": "text"}},
		{Content: lineTwo, Metadata: map[string]any{"chunking_strategy": "text"}},
	}, true)
	if len(textResult.Chunks) != 1 || textResult.Statistics.NearRemoved != 1 {
		t.Fatalf("numeric log near-duplicate was not removed: %#v", textResult)
	}

	csvResult := Filter([]domain.Chunk{
		{Content: lineOne, Metadata: map[string]any{"chunking_strategy": "csv", "csv_row": 1}},
		{Content: lineTwo, Metadata: map[string]any{"chunking_strategy": "csv", "csv_row": 2}},
	}, true)
	if len(csvResult.Chunks) != 2 || csvResult.Statistics.TotalRemoved() != 0 {
		t.Fatalf("structured records were near-deduplicated: %#v", csvResult)
	}
}
