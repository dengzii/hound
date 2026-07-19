package application

import (
	"testing"
	"time"

	"github.com/dengzii/hound/internal/domain"
)

func TestSoftWeightingUsesBoundedMultipliersAndResorts(t *testing.T) {
	now := time.Date(2026, time.July, 17, 0, 0, 0, 0, time.UTC)
	hits := []domain.SearchHit{
		{ID: "plain", Score: 1, Metadata: map[string]any{}},
		{ID: "trusted", Score: 0.8, Metadata: map[string]any{
			"quality_score": 1.0,
			"authority":     "official",
			"updated_at":    now.Format(time.RFC3339Nano),
		}},
	}
	options := SoftWeightingOptions{
		Enabled:           true,
		QualityWeight:     0.2,
		FreshnessWeight:   0.2,
		FreshnessHalfLife: 24 * time.Hour,
		AuthorityWeights:  map[string]float64{"official": 0.2},
		MinimumMultiplier: 0.8,
		MaximumMultiplier: 1.3,
	}

	applySoftWeighting(hits, options, now)
	if hits[0].ID != "trusted" || hits[0].Score != 1.04 {
		t.Fatalf("expected bounded trusted hit first, got %#v", hits)
	}
	if hits[1].ID != "plain" || hits[1].Score != 1 {
		t.Fatalf("unexpected unweighted hit: %#v", hits[1])
	}
}

func TestSoftWeightingClampsQualityAndHandlesMissingMetadata(t *testing.T) {
	options := SoftWeightingOptions{
		Enabled:           true,
		QualityWeight:     5,
		FreshnessHalfLife: time.Hour,
		MinimumMultiplier: 0.8,
		MaximumMultiplier: 1.2,
	}
	if got := metadataMultiplier(map[string]any{"quality_score": 100.0}, options, time.Now()); got != 1.2 {
		t.Fatalf("unexpected maximum multiplier: %v", got)
	}
	if got := metadataMultiplier(nil, options, time.Now()); got != 1 {
		t.Fatalf("missing metadata should be neutral, got %v", got)
	}
}
