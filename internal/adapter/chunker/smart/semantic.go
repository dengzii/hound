package smart

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"unicode"

	"github.com/dengzii/hound/internal/domain"
)

type textRange struct {
	Start int
	End   int
}

type semanticChild struct {
	rangeValue textRange
	metadata   map[string]any
	groupKey   string
}

func chunkSemanticSections(ctx context.Context, preprocessed domain.PreprocessedDocument, size, overlap, parentSize, maxTokens int) []domain.Chunk {
	children := make([]semanticChild, 0, len(preprocessed.Sections))
	fullText := make([]rune, 0)
	baseOffset := 0
	for sectionIndex, section := range preprocessed.Sections {
		if ctx.Err() != nil {
			return nil
		}
		text := strings.TrimSpace(section.Content)
		if text == "" {
			continue
		}
		if len(fullText) > 0 {
			fullText = append(fullText, '\n', '\n')
			baseOffset += 2
		}
		runes := []rune(text)
		fullText = append(fullText, runes...)
		metadata := semanticMetadata(preprocessed.Document.Metadata, section.Metadata, preprocessed.Strategy)
		groupKey := semanticParentGroup(preprocessed.Strategy, metadata, sectionIndex)
		for _, span := range semanticRanges(text, size, overlap, maxTokens) {
			children = append(children, semanticChild{
				rangeValue: textRange{Start: baseOffset + span.Start, End: baseOffset + span.End},
				metadata:   maps.Clone(metadata),
				groupKey:   groupKey,
			})
		}
		baseOffset += len(runes)
	}
	if len(children) == 0 {
		return nil
	}

	chunks := make([]domain.Chunk, 0, len(children))
	parentPosition := 0
	for first := 0; first < len(children); parentPosition++ {
		last := first + 1
		parentStart := children[first].rangeValue.Start
		parentEnd := children[first].rangeValue.End
		for last < len(children) && children[last].groupKey == children[first].groupKey && children[last].rangeValue.End-parentStart <= parentSize {
			parentEnd = children[last].rangeValue.End
			last++
		}
		parentMetadata := parentMetadata(children[first:last], preprocessed.Strategy)
		parent := &domain.ParentChunk{
			DocumentID: preprocessed.Document.ID,
			Content:    string(fullText[parentStart:parentEnd]),
			Position:   parentPosition,
			Start:      parentStart,
			End:        parentEnd,
			Metadata:   parentMetadata,
		}
		for _, child := range children[first:last] {
			chunks = append(chunks, domain.Chunk{
				DocumentID: preprocessed.Document.ID,
				Content:    string(fullText[child.rangeValue.Start:child.rangeValue.End]),
				Position:   len(chunks),
				Start:      child.rangeValue.Start,
				End:        child.rangeValue.End,
				Parent:     parent,
				Metadata:   maps.Clone(child.metadata),
			})
		}
		first = last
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

func semanticParentGroup(strategy string, metadata map[string]any, sectionIndex int) string {
	path := metadataStringPath(metadata["section_path"])
	if strategy == "legal" {
		unitType, _ := metadata["legal_unit_type"].(string)
		if unitType != "" && unitType != "article" {
			return strategy + ":unit:" + unitType + ":" + strconv.Itoa(sectionIndex)
		}
		if len(path) == 1 {
			if article, _ := metadata["article_number"].(string); article != "" {
				return strategy + ":root_articles"
			}
		}
	}
	if len(path) > 1 {
		return strategy + ":path:" + strings.Join(path[:len(path)-1], "\x00")
	}
	if len(path) == 1 {
		return strategy + ":path:" + path[0]
	}
	if strategy == "xml" {
		if parent, _ := metadata["xml_parent"].(string); parent != "" {
			return strategy + ":" + parent
		}
	}
	if strategy == "markdown" || strategy == "word" || strategy == "wikipedia" || strategy == "html" {
		if section, _ := metadata["section"].(string); section != "" {
			return strategy + ":section:" + section
		}
	}
	if strategy == "code" {
		if container, _ := metadata["symbol_container"].(string); container != "" {
			return strategy + ":container:" + container
		}
	}
	if strategy == "pdf" || strategy == "legal" || strategy == "text" || strategy == "json" || strategy == "jsonl" || strategy == "csv" || strategy == "code" {
		return strategy + ":document"
	}
	return strategy + ":section:" + strconv.Itoa(sectionIndex)
}

func parentMetadata(children []semanticChild, strategy string) map[string]any {
	metadata := maps.Clone(children[0].metadata)
	articleNumbers := make(map[string]struct{})
	for _, key := range []string{"article_number", "clause_number", "record_index", "record_line", "csv_row", "symbol"} {
		delete(metadata, key)
	}
	paths := make([][]string, 0, len(children))
	pageStart, pageEnd := 0, 0
	for _, child := range children {
		if article, _ := child.metadata["article_number"].(string); article != "" {
			articleNumbers[article] = struct{}{}
		}
		if path := metadataStringPath(child.metadata["section_path"]); len(path) > 0 {
			paths = append(paths, path)
		}
		for _, key := range []string{"page_start", "page", "page_end"} {
			if page, ok := metadataIntegerValue(child.metadata[key]); ok {
				if pageStart == 0 || page < pageStart {
					pageStart = page
				}
				if page > pageEnd {
					pageEnd = page
				}
			}
		}
	}
	if strategy == "legal" && len(articleNumbers) > 1 {
		metadata["legal_unit_type"] = "article_group"
	}
	if len(paths) > 0 {
		if common := commonPathPrefix(paths); len(common) > 0 {
			metadata["section_path"] = common
			metadata["section"] = common[len(common)-1]
		} else {
			delete(metadata, "section_path")
			delete(metadata, "section")
		}
	}
	if pageStart > 0 {
		metadata["page"] = pageStart
		metadata["page_start"] = pageStart
		metadata["page_end"] = pageEnd
	}
	metadata["chunking_strategy"] = strategy
	return metadata
}

func metadataStringPath(value any) []string {
	switch typed := value.(type) {
	case []string:
		return append([]string(nil), typed...)
	case []any:
		result := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				result = append(result, strings.TrimSpace(text))
			}
		}
		return result
	default:
		return nil
	}
}

func metadataIntegerValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	default:
		return 0, false
	}
}

func commonPathPrefix(paths [][]string) []string {
	result := append([]string(nil), paths[0]...)
	for _, path := range paths[1:] {
		limit := min(len(result), len(path))
		index := 0
		for index < limit && result[index] == path[index] {
			index++
		}
		result = result[:index]
		if len(result) == 0 {
			break
		}
	}
	return result
}

func semanticRanges(text string, size, overlap, maxTokens int) []textRange {
	runes := []rune(text)
	start := skipWhitespace(runes, 0)
	ranges := make([]textRange, 0, 1+len(runes)/size)
	for start < len(runes) {
		limit := min(start+size, len(runes))
		if maxTokens > 0 {
			limit = min(limit, tokenLimitedEnd(runes, start, limit, maxTokens))
		}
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

func tokenLimitedEnd(runes []rune, start, limit, maximum int) int {
	tokens := 0
	latinRun := 0
	for index := start; index < limit; index++ {
		value := runes[index]
		if unicode.IsSpace(value) {
			latinRun = 0
			continue
		}
		if unicode.IsLetter(value) || unicode.IsDigit(value) {
			if value <= unicode.MaxASCII {
				if latinRun%4 == 0 {
					tokens++
				}
				latinRun++
			} else {
				latinRun = 0
				tokens++
			}
		} else {
			latinRun = 0
			tokens++
		}
		if tokens > maximum {
			return max(start+1, index)
		}
	}
	return limit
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
	case '.', '!', '?', ';', ':', '\u3002', '\uff01', '\uff1f', '\uff1b', '\uff1a':
		return true
	default:
		return false
	}
}
