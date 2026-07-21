package application

import (
	"errors"
	"testing"

	"github.com/dengzii/hound/internal/domain"
)

func TestWikipediaProfileDefaultsAndExplicitOverrides(t *testing.T) {
	profile, exists, err := resolveIngestionDocumentProfile(IngestionDocumentTypeWikipedia)
	if err != nil || !exists {
		t.Fatalf("resolve Wikipedia profile: profile=%#v exists=%t err=%v", profile, exists, err)
	}
	preprocessing, chunking, err := applyIngestionProfileOptions(
		domain.PreprocessingOptions{Strategy: "auto"},
		domain.ChunkingOptions{},
		profile,
		true,
	)
	if err != nil {
		t.Fatalf("apply Wikipedia defaults: %v", err)
	}
	if preprocessing.Strategy != "wikipedia" || chunking.Size != 600 || chunking.Overlap != 80 || chunking.ParentSize != 1800 {
		t.Fatalf("unexpected Wikipedia defaults: preprocessing=%#v chunking=%#v", preprocessing, chunking)
	}

	_, chunking, err = applyIngestionProfileOptions(
		domain.PreprocessingOptions{},
		domain.ChunkingOptions{Size: 2000, Overlap: 200},
		profile,
		true,
	)
	if err != nil {
		t.Fatalf("apply Wikipedia overrides: %v", err)
	}
	if chunking.Size != 2000 || chunking.Overlap != 200 || chunking.ParentSize != 6000 {
		t.Fatalf("unexpected Wikipedia overrides: %#v", chunking)
	}
}

func TestDocumentProfileRejectsUnknownTypeAndStrategyConflict(t *testing.T) {
	_, _, err := resolveIngestionDocumentProfile("manual")
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid document type, got %v", err)
	}
	profile := ingestionDocumentProfiles[IngestionDocumentTypeWikipedia]
	_, _, err = applyIngestionProfileOptions(
		domain.PreprocessingOptions{Strategy: "text"},
		domain.ChunkingOptions{},
		profile,
		true,
	)
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected strategy conflict, got %v", err)
	}
}

func TestLegalProfileRoutesAndAppliesDefaults(t *testing.T) {
	profile, exists, err := resolveIngestionDocumentProfile(IngestionDocumentTypeLegal)
	if err != nil || !exists {
		t.Fatalf("resolve legal profile: profile=%#v exists=%t err=%v", profile, exists, err)
	}
	preprocessing, chunking, err := applyIngestionProfileOptions(
		domain.PreprocessingOptions{Strategy: "auto"},
		domain.ChunkingOptions{},
		profile,
		true,
	)
	if err != nil {
		t.Fatalf("apply legal defaults: %v", err)
	}
	if preprocessing.Strategy != "legal" || chunking.Size != 800 || chunking.Overlap != 80 || chunking.ParentSize != 2400 {
		t.Fatalf("unexpected legal defaults: preprocessing=%#v chunking=%#v", preprocessing, chunking)
	}
	document := domain.Document{Title: "中华人民共和国测试法"}
	if err := applyIngestionDocumentProfile(&document, profile, true); err != nil {
		t.Fatalf("apply legal metadata: %v", err)
	}
	if document.Metadata["ingestion_document_type"] != "legal" || document.Metadata["content_subtype"] != "legal_document" || document.Metadata["domain"] != "law" {
		t.Fatalf("unexpected legal metadata: %#v", document.Metadata)
	}
}
