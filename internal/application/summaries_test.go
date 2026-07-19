package application

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

type summaryStub struct {
	content string
	err     error
	model   string
	inputs  []ports.SummaryRequest
}

func (stub *summaryStub) Summarize(_ context.Context, request ports.SummaryRequest) (string, error) {
	stub.inputs = append(stub.inputs, request)
	return stub.content, stub.err
}

func (stub *summaryStub) Model() string { return stub.model }

func TestBuildSummariesUsesLLMAndBoundsCalls(t *testing.T) {
	document := preparedIngestionDocument{
		ID:       "doc-1",
		Document: domain.Document{ID: "doc-1", Title: "Title"},
		Parents: []domain.ParentChunk{
			{ID: "parent-1", Position: 0, Start: 0, End: 10, Content: "first source"},
			{ID: "parent-2", Position: 1, Start: 10, End: 24, Content: "second source"},
		},
	}
	stub := &summaryStub{content: "model summary", model: "summary-v1"}
	summaries := buildSummaries(context.Background(), document, SummaryOptions{
		Mode:                "llm",
		Enabled:             true,
		MinDocumentChars:    1,
		MinParentCount:      100,
		MaxDocumentChars:    80,
		MaxSectionChars:     40,
		MaxSectionSummaries: 10,
		MaxLLMSummaries:     1,
		MaxInputChars:       20,
	}, stub)
	if len(summaries) != 3 || len(stub.inputs) != 1 {
		t.Fatalf("unexpected summaries or provider calls: summaries=%d calls=%d", len(summaries), len(stub.inputs))
	}
	if summaries[0].Metadata["summary_strategy"] != llmSummaryStrategy || summaries[0].Metadata["summary_model"] != "summary-v1" {
		t.Fatalf("unexpected llm metadata: %#v", summaries[0].Metadata)
	}
	if !strings.Contains(summaries[0].Content, "model summary") || len([]rune(stub.inputs[0].Content)) > 20 {
		t.Fatalf("unexpected llm summary content or input bound: summary=%q input=%q", summaries[0].Content, stub.inputs[0].Content)
	}
}

func TestBuildSummariesFallsBackToExtractiveOnLLMError(t *testing.T) {
	document := preparedIngestionDocument{
		ID:       "doc-1",
		Document: domain.Document{ID: "doc-1", Title: "Title"},
		Parents:  []domain.ParentChunk{{ID: "parent-1", Position: 0, Content: "source"}},
	}
	stub := &summaryStub{err: errors.New("provider unavailable"), model: "summary-v1"}
	summaries := buildSummaries(context.Background(), document, SummaryOptions{
		Mode:             "hybrid",
		Enabled:          true,
		MinDocumentChars: 1,
		MinParentCount:   100,
		MaxDocumentChars: 80,
		MaxSectionChars:  40,
	}, stub)
	if len(summaries) != 2 {
		t.Fatalf("expected document and section summaries, got %d", len(summaries))
	}
	for _, summary := range summaries {
		if summary.Metadata["summary_strategy"] != extractiveSummaryStrategy {
			t.Fatalf("llm error should preserve extractive strategy: %#v", summary.Metadata)
		}
	}
}
