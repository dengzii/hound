package mongodb

import (
	"encoding/json"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

func TestPhysicalCollectionNameIsStableAndSafe(t *testing.T) {
	first := physicalCollectionName("idx_", "知识 库/main")
	second := physicalCollectionName("idx_", "知识 库/main")
	other := physicalCollectionName("idx_", "知识 库/other")
	if first != second || first == other {
		t.Fatalf("physical collection mapping is not stable and unique: %q %q %q", first, second, other)
	}
	if strings.ContainsAny(first, " /\\.$") || len(first) > 80 {
		t.Fatalf("physical collection name is unsafe: %q", first)
	}
}

func TestLogicalCollectionNamePrefersStoredLogicalName(t *testing.T) {
	definition := collectionDefinition{Logical: "知识库", Physical: "idx_legacy"}
	if value := logicalCollectionName("idx_", definition); value != "知识库" {
		t.Fatalf("unexpected stored logical collection %q", value)
	}
	definition.Logical = ""
	if value := logicalCollectionName("idx_", definition); value != "legacy" {
		t.Fatalf("unexpected legacy logical collection %q", value)
	}
}

func TestMongoRecordConversionsPreserveParentCarrier(t *testing.T) {
	stored := storedRecord{
		ID:             "child-1",
		DocumentID:     "doc-1",
		ChunkID:        "child-1",
		ParentID:       "child-1",
		RecordKind:     string(ports.VectorRecordChild),
		Content:        "child content",
		Metadata:       map[string]any{"section": "article"},
		ParentContent:  "parent content",
		ParentMetadata: map[string]any{"chapter": "one"},
	}
	hits := searchHits([]storedRecord{stored})
	if len(hits) != 1 || hits[0].ParentContent != "parent content" || hits[0].ParentMetadata["chapter"] != "one" {
		t.Fatalf("parent carrier was not preserved in search hit: %#v", hits)
	}
	record := vectorRecord(stored)
	if record.ParentContent != "parent content" || record.ParentMetadata["chapter"] != "one" {
		t.Fatalf("parent carrier was not preserved in vector record: %#v", record)
	}
}

func TestMongoVectorFilterMapsMetadataAndInternalFields(t *testing.T) {
	filter, err := mongoVectorFilter(domain.Filter{
		"status": "active",
		"topics": []string{"search", "retrieval"},
		"score":  json.Number("0.9"),
	}, ports.VectorRecordChild, []string{"doc-1"})
	if err != nil {
		t.Fatalf("map mongodb filter: %v", err)
	}
	values := make(map[string]any, len(filter))
	for _, item := range filter {
		values[item.Key] = item.Value
	}
	if values["metadata.status"] != "active" || values["record_kind"] != string(ports.VectorRecordChild) {
		t.Fatalf("unexpected scalar/internal filter: %#v", filter)
	}
	if _, ok := values["metadata.topics"].(bson.D); !ok {
		t.Fatalf("list filter was not mapped to a mongodb condition: %#v", values["metadata.topics"])
	}
	if _, ok := values["document_id"].(bson.D); !ok {
		t.Fatalf("document IDs were not mapped to an in condition: %#v", values["document_id"])
	}
}

func TestMongoMetadataFilterRejectsOperatorAndDottedKeys(t *testing.T) {
	for _, filter := range []domain.Filter{{"$where": "bad"}, {"nested.key": "bad"}} {
		if _, err := mongoMetadataFilter(filter); err == nil {
			t.Fatalf("expected unsafe filter key to be rejected: %#v", filter)
		}
	}
}

func TestMongoMetricAndFilterFields(t *testing.T) {
	metric, similarity, err := mongoMetric("dot")
	if err != nil || metric != "dot" || similarity != "dotProduct" {
		t.Fatalf("unexpected dot metric mapping: metric=%q similarity=%q err=%v", metric, similarity, err)
	}
	if _, _, err := mongoMetric("manhattan"); err == nil {
		t.Fatal("expected unsupported metric error")
	}
	fields := normalizeFilterFields([]string{"tenant_id", "metadata.status", "tenant_id"})
	seenTenant := 0
	for _, field := range fields {
		if field == "metadata.tenant_id" {
			seenTenant++
		}
	}
	if seenTenant != 1 {
		t.Fatalf("custom filter fields were not normalized and deduplicated: %#v", fields)
	}
}

func TestValidateRecordRequiresCollectionDimensions(t *testing.T) {
	if err := validateRecord("record", ports.VectorRecordChild, []float32{1, 2}, 2); err != nil {
		t.Fatalf("validate matching vector: %v", err)
	}
	if err := validateRecord("record", ports.VectorRecordChild, []float32{1}, 2); err == nil {
		t.Fatal("expected vector dimension mismatch")
	}
}
