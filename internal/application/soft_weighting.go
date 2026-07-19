package application

import (
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/domain"
)

type SoftWeightingOptions struct {
	Enabled           bool
	QualityWeight     float64
	FreshnessWeight   float64
	FreshnessHalfLife time.Duration
	AuthorityWeights  map[string]float64
	MinimumMultiplier float64
	MaximumMultiplier float64
}

func applySoftWeighting(hits []domain.SearchHit, options SoftWeightingOptions, now time.Time) {
	if !options.Enabled || len(hits) == 0 {
		return
	}
	for index := range hits {
		hits[index].Score *= metadataMultiplier(hits[index].Metadata, options, now)
	}
	sort.SliceStable(hits, func(left, right int) bool {
		if hits[left].Score == hits[right].Score {
			return hits[left].ID < hits[right].ID
		}
		return hits[left].Score > hits[right].Score
	})
}

func metadataMultiplier(metadata map[string]any, options SoftWeightingOptions, now time.Time) float64 {
	multiplier := 1.0
	if quality, ok := metadataFloat(metadata, "quality_score"); ok {
		multiplier += clamp(quality, 0, 1) * options.QualityWeight
	}
	if authority, ok := metadata["authority"].(string); ok {
		multiplier += options.AuthorityWeights[strings.ToLower(strings.TrimSpace(authority))]
	}
	if options.FreshnessWeight != 0 && options.FreshnessHalfLife > 0 {
		if updatedAt, ok := metadataTime(metadata, "updated_at"); ok {
			age := now.Sub(updatedAt)
			if age < 0 {
				age = 0
			}
			multiplier += options.FreshnessWeight * math.Exp(-math.Ln2*float64(age)/float64(options.FreshnessHalfLife))
		}
	}
	minimum := options.MinimumMultiplier
	if minimum <= 0 {
		minimum = 0.8
	}
	maximum := options.MaximumMultiplier
	if maximum < minimum {
		maximum = 1.3
	}
	return clamp(multiplier, minimum, maximum)
}

func metadataFloat(metadata map[string]any, key string) (float64, bool) {
	value, exists := metadata[key]
	if !exists || value == nil {
		return 0, false
	}
	if number, ok := value.(json.Number); ok {
		parsed, err := number.Float64()
		return parsed, err == nil
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(reflected.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(reflected.Uint()), true
	case reflect.Float32, reflect.Float64:
		return reflected.Float(), true
	default:
		return 0, false
	}
}

func metadataTime(metadata map[string]any, key string) (time.Time, bool) {
	value, ok := metadata[key].(string)
	if !ok {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

func clamp(value, minimum, maximum float64) float64 {
	return math.Min(math.Max(value, minimum), maximum)
}
