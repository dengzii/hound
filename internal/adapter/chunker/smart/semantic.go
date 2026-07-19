package smart

import (
	"context"
	"maps"
	"unicode"

	"github.com/dengzii/hound/internal/domain"
)

type textRange struct {
	Start int
	End   int
}

func chunkSemanticSections(ctx context.Context, preprocessed domain.PreprocessedDocument, size, overlap, parentSize int) []domain.Chunk {
	chunks := make([]domain.Chunk, 0, len(preprocessed.Sections))
	baseOffset := 0
	parentPosition := 0
	for _, section := range preprocessed.Sections {
		if ctx.Err() != nil {
			return nil
		}
		text := section.Content
		if text == "" {
			continue
		}
		runes := []rune(text)
		ranges := semanticRanges(text, size, overlap)
		for first := 0; first < len(ranges); parentPosition++ {
			last := first + 1
			parentStart := ranges[first].Start
			parentEnd := ranges[first].End
			for last < len(ranges) && ranges[last].End-parentStart <= parentSize {
				parentEnd = ranges[last].End
				last++
			}
			parentMetadata := semanticMetadata(preprocessed.Document.Metadata, section.Metadata, preprocessed.Strategy)
			parent := &domain.ParentChunk{
				DocumentID: preprocessed.Document.ID,
				Content:    string(runes[parentStart:parentEnd]),
				Position:   parentPosition,
				Start:      baseOffset + parentStart,
				End:        baseOffset + parentEnd,
				Metadata:   parentMetadata,
			}
			for _, span := range ranges[first:last] {
				chunks = append(chunks, domain.Chunk{
					DocumentID: preprocessed.Document.ID,
					Content:    string(runes[span.Start:span.End]),
					Position:   len(chunks),
					Start:      baseOffset + span.Start,
					End:        baseOffset + span.End,
					Parent:     parent,
					Metadata:   maps.Clone(parentMetadata),
				})
			}
			first = last
		}
		baseOffset += len([]rune(text)) + 2
	}
	return chunks
}

func semanticMetadata(documentMetadata, sectionMetadata map[string]any, strategy string) map[string]any {
	metadata := maps.Clone(documentMetadata)
	if metadata == nil {
		metadata = make(map[string]any, len(sectionMetadata)+3)
	}
	for key, value := range sectionMetadata {
		metadata[key] = value
	}
	metadata["chunking_strategy"] = strategy
	if _, exists := metadata["offset_basis"]; !exists {
		metadata["offset_basis"] = "preprocessed_text"
	}
	return metadata
}

func semanticRanges(text string, size, overlap int) []textRange {
	runes := []rune(text)
	start := skipWhitespace(runes, 0)
	ranges := make([]textRange, 0, 1+len(runes)/size)
	for start < len(runes) {
		limit := min(start+size, len(runes))
		end := limit
		if limit < len(runes) {
			end = findSemanticEnd(runes, start, limit)
		}
		trimmedStart, trimmedEnd := trimRuneRange(runes, start, end)
		if trimmedEnd > trimmedStart {
			ranges = append(ranges, textRange{Start: trimmedStart, End: trimmedEnd})
		}
		if end >= len(runes) {
			break
		}

		next := end
		if overlap > 0 {
			next = alignSemanticStart(runes, max(end-overlap, start+1), end)
		}
		if next <= start {
			next = end
		}
		start = skipWhitespace(runes, next)
	}
	return ranges
}

func findSemanticEnd(runes []rune, start, limit int) int {
	lower := start + (limit-start)/2
	for index := limit - 1; index > lower; index-- {
		if runes[index] == '\n' && index > start && runes[index-1] == '\n' {
			return index - 1
		}
	}
	for index := limit - 1; index >= lower; index-- {
		if runes[index] == '\n' {
			return index
		}
	}
	for index := limit - 1; index >= lower; index-- {
		if isSentenceEnd(runes[index]) {
			return index + 1
		}
	}
	for index := limit - 1; index >= lower; index-- {
		if unicode.IsSpace(runes[index]) {
			return index
		}
	}
	return limit
}

func alignSemanticStart(runes []rune, desired, end int) int {
	if desired >= end {
		return end
	}
	if desired == 0 || unicode.IsSpace(runes[desired-1]) || isSentenceEnd(runes[desired-1]) {
		return desired
	}
	for index := desired; index < end; index++ {
		if unicode.IsSpace(runes[index]) || isSentenceEnd(runes[index]) {
			return index + 1
		}
	}
	return desired
}

func trimRuneRange(runes []rune, start, end int) (int, int) {
	for start < end && unicode.IsSpace(runes[start]) {
		start++
	}
	for end > start && unicode.IsSpace(runes[end-1]) {
		end--
	}
	return start, end
}

func skipWhitespace(runes []rune, start int) int {
	for start < len(runes) && unicode.IsSpace(runes[start]) {
		start++
	}
	return start
}

func isSentenceEnd(value rune) bool {
	switch value {
	case '.', '!', '?', ';', '\u3002', '\uff01', '\uff1f', '\uff1b':
		return true
	default:
		return false
	}
}
