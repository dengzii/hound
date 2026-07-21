package chunkquality

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
)

const (
	minimumExactDuplicateRunes = 80
	minimumNearDuplicateRunes  = 240
)

type Statistics struct {
	ExactRemoved int `json:"exact_removed"`
	NearRemoved  int `json:"near_removed"`
}

func (statistics Statistics) TotalRemoved() int {
	return statistics.ExactRemoved + statistics.NearRemoved
}

type Result struct {
	Chunks     []domain.Chunk
	Statistics Statistics
}

func Filter(chunks []domain.Chunk, removeDuplicates bool) Result {
	result := Result{Chunks: make([]domain.Chunk, 0, len(chunks))}
	exactSeen := make(map[string]struct{}, len(chunks))
	nearSeen := make(map[string]struct{}, len(chunks))
	parents := make(map[*domain.ParentChunk]*domain.ParentChunk)
	for _, original := range chunks {
		content := strings.TrimSpace(original.Content)
		if content == "" {
			continue
		}
		strategy := metadataString(original.Metadata, "chunking_strategy")
		runeCount := utf8.RuneCountInString(content)
		exact := normalizeExact(content)
		exactKey := duplicateScope(strategy, original.Metadata) + "\x00" + contentDigest(exact)
		if removeDuplicates && runeCount >= minimumExactDuplicateRunes {
			if _, exists := exactSeen[exactKey]; exists {
				result.Statistics.ExactRemoved++
				continue
			}
			exactSeen[exactKey] = struct{}{}
		}

		if removeDuplicates && runeCount >= minimumNearDuplicateRunes && allowsNearDuplicates(strategy) {
			near := normalizeNear(content, normalizesNumericRuns(strategy))
			nearKey := structuralScope(strategy, original.Metadata) + "\x00" + contentDigest(near)
			if _, exists := nearSeen[nearKey]; exists {
				result.Statistics.NearRemoved++
				continue
			}
			nearSeen[nearKey] = struct{}{}
		}

		chunk := original
		chunk.Position = len(result.Chunks)
		chunk.Metadata = maps.Clone(original.Metadata)
		if chunk.Metadata == nil {
			chunk.Metadata = make(map[string]any, 1)
		}
		chunk.Metadata["chunk_content_sha256"] = contentDigest(original.Content)
		if original.Parent != nil {
			parent, exists := parents[original.Parent]
			if !exists {
				cloned := *original.Parent
				cloned.Position = len(parents)
				cloned.Metadata = maps.Clone(original.Parent.Metadata)
				parent = &cloned
				parents[original.Parent] = parent
			}
			chunk.Parent = parent
		}
		result.Chunks = append(result.Chunks, chunk)
	}
	return result
}

func normalizeExact(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func normalizeNear(value string, normalizeNumbers bool) string {
	var result strings.Builder
	space := false
	number := false
	for _, current := range value {
		switch {
		case unicode.IsLetter(current):
			if space && result.Len() > 0 {
				result.WriteByte(' ')
			}
			result.WriteRune(unicode.ToLower(current))
			space = false
			number = false
		case unicode.IsDigit(current):
			if space && result.Len() > 0 {
				result.WriteByte(' ')
			}
			if normalizeNumbers {
				if !number {
					result.WriteByte('#')
				}
			} else {
				result.WriteRune(current)
			}
			space = false
			number = true
		default:
			space = true
			number = false
		}
	}
	return strings.TrimSpace(result.String())
}

func duplicateScope(strategy string, metadata map[string]any) string {
	switch strategy {
	case "legal", "json", "jsonl", "csv", "xml":
		return structuralScope(strategy, metadata)
	default:
		return strategy + ":document"
	}
}

func structuralScope(strategy string, metadata map[string]any) string {
	keys := []string{"section_path", "article_number", "section", "symbol_container", "symbol"}
	switch strategy {
	case "json":
		keys = []string{"record_index"}
	case "jsonl":
		keys = []string{"record_line"}
	case "csv":
		keys = []string{"csv_row"}
	case "xml":
		keys = []string{"xml_path", "xml_parent"}
	}
	for _, key := range keys {
		value, exists := metadata[key]
		if !exists {
			continue
		}
		encoded, err := json.Marshal(value)
		if err == nil && string(encoded) != "null" && string(encoded) != `""` && string(encoded) != "[]" {
			return strategy + ":" + key + ":" + string(encoded)
		}
	}
	if unitType := metadataString(metadata, "legal_unit_type"); unitType != "" {
		return strategy + ":unit:" + unitType
	}
	return strategy + ":document"
}

func allowsNearDuplicates(strategy string) bool {
	switch strategy {
	case "text", "markdown", "pdf", "word", "html", "code", "wikipedia":
		return true
	default:
		return false
	}
}

func normalizesNumericRuns(strategy string) bool {
	return strategy == "text" || strategy == "code"
}

func metadataString(metadata map[string]any, key string) string {
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}

func contentDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}
