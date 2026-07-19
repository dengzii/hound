package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeDocumentMetadataDefaultsAndPreservesCustomFields(t *testing.T) {
	nested := map[string]any{"team": "search"}
	metadata, err := NormalizeDocumentMetadata(map[string]any{
		"custom": nested,
	})
	if err != nil {
		t.Fatalf("normalize metadata: %v", err)
	}
	if metadata[MetadataContentType] != string(ContentTypeDocument) ||
		metadata[MetadataChunkRole] != string(ChunkRoleBody) ||
		metadata[MetadataStatus] != DocumentStatusActive {
		t.Fatalf("unexpected metadata defaults: %#v", metadata)
	}
	if !reflect.DeepEqual(metadata["custom"], nested) {
		t.Fatalf("custom metadata was not preserved: %#v", metadata)
	}
}

func TestNormalizeDocumentMetadataNormalizesRetrievalFields(t *testing.T) {
	metadata, err := NormalizeDocumentMetadata(map[string]any{
		MetadataContentType:      " QA ",
		MetadataContentSubtype:   " FAQ ",
		MetadataRetrievalIntents: []RetrievalIntent{" Definition ", RetrievalIntentFactoid, RetrievalIntentDefinition},
		MetadataTopics:           []string{"Vector Search", "Retrieval", "Vector Search"},
		MetadataQualityScore:     1,
		MetadataUpdatedAt:        "2026-07-15T10:30:00+08:00",
		MetadataValidFrom:        "2026-01-01T00:00:00Z",
		MetadataValidTo:          "2026-12-31T23:59:59Z",
		"section_path":           []any{"Chapter 1", "Overview"},
		"question":               " What is hybrid retrieval? ",
		"verified":               true,
	})
	if err != nil {
		t.Fatalf("normalize metadata: %v", err)
	}
	if metadata[MetadataContentType] != string(ContentTypeQA) ||
		metadata[MetadataChunkRole] != string(ChunkRoleQAPair) ||
		metadata[MetadataContentSubtype] != "FAQ" ||
		metadata[MetadataUpdatedAt] != "2026-07-15T02:30:00Z" ||
		metadata["question"] != "What is hybrid retrieval?" {
		t.Fatalf("unexpected normalized metadata: %#v", metadata)
	}
	if !reflect.DeepEqual(metadata[MetadataRetrievalIntents], []string{"definition", "factoid"}) {
		t.Fatalf("unexpected retrieval intents: %#v", metadata[MetadataRetrievalIntents])
	}
	if !reflect.DeepEqual(metadata[MetadataTopics], []string{"Vector Search", "Retrieval"}) {
		t.Fatalf("unexpected topics: %#v", metadata[MetadataTopics])
	}
	if !reflect.DeepEqual(metadata["section_path"], []string{"Chapter 1", "Overview"}) {
		t.Fatalf("unexpected section path: %#v", metadata["section_path"])
	}
	if metadata[MetadataQualityScore] != float64(1) {
		t.Fatalf("unexpected quality score: %#v", metadata[MetadataQualityScore])
	}
}

func TestNormalizeDocumentMetadataRemovesNullOptionalFields(t *testing.T) {
	metadata, err := NormalizeDocumentMetadata(map[string]any{
		"verified":           nil,
		MetadataTopics:       nil,
		MetadataQualityScore: nil,
	})
	if err != nil {
		t.Fatalf("normalize metadata: %v", err)
	}
	for _, field := range []string{"verified", MetadataTopics, MetadataQualityScore} {
		if _, exists := metadata[field]; exists {
			t.Fatalf("optional field %q was not removed: %#v", field, metadata)
		}
	}
}

func TestNormalizeDocumentMetadataRejectsInvalidStandardFields(t *testing.T) {
	tests := []struct {
		name     string
		metadata map[string]any
		field    string
	}{
		{name: "content type", metadata: map[string]any{MetadataContentType: "video"}, field: MetadataContentType},
		{name: "chunk role", metadata: map[string]any{MetadataChunkRole: "paragraph"}, field: MetadataChunkRole},
		{name: "status", metadata: map[string]any{MetadataStatus: "deleted"}, field: MetadataStatus},
		{name: "retrieval intent", metadata: map[string]any{MetadataRetrievalIntents: []any{"opinion"}}, field: MetadataRetrievalIntents},
		{name: "retrieval intent type", metadata: map[string]any{MetadataRetrievalIntents: "factoid"}, field: MetadataRetrievalIntents},
		{name: "quality score", metadata: map[string]any{MetadataQualityScore: 1.1}, field: MetadataQualityScore},
		{name: "timestamp", metadata: map[string]any{MetadataUpdatedAt: "today"}, field: MetadataUpdatedAt},
		{name: "validity window", metadata: map[string]any{
			MetadataValidFrom: "2026-12-01T00:00:00Z",
			MetadataValidTo:   "2026-01-01T00:00:00Z",
		}, field: MetadataValidFrom},
		{name: "verified", metadata: map[string]any{"verified": "yes"}, field: "verified"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NormalizeDocumentMetadata(test.metadata)
			if err == nil || !strings.Contains(err.Error(), "metadata."+test.field) {
				t.Fatalf("expected %s validation error, got %v", test.field, err)
			}
		})
	}
}
