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
