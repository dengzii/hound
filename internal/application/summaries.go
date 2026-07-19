package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const extractiveSummaryStrategy = "extractive-v1"
const llmSummaryStrategy = "llm-v1"
const hybridSummaryStrategy = "hybrid-v1"

type preparedSummary struct {
	ID         string
	DocumentID string
	ParentID   string
	Content    string
	Metadata   map[string]any
}

type summarySectionGroup struct {
	Key     string
	Label   string
	Parents []domain.ParentChunk
}

// buildSummaries keeps extraction deterministic and treats an LLM as an
// optional enrichment step. A provider outage therefore cannot make an
// otherwise valid ingestion task fail or remove its route summaries.
func buildSummaries(ctx context.Context, document preparedIngestionDocument, options SummaryOptions, summarizer ports.Summarizer) []preparedSummary {
	summaries := buildExtractiveSummaries(document, options)
	mode := strings.ToLower(strings.TrimSpace(options.Mode))
	if len(summaries) == 0 || summarizer == nil || (mode != "llm" && mode != "hybrid") {
		return summaries
	}
	limit := min(len(summaries), options.MaxLLMSummaries)
	for index := 0; index < limit; index++ {
		summary := &summaries[index]
		section := metadataText(summary.Metadata, "summary_section")
		content := summarySourceContent(document, *summary)
		content = truncateSummaryText(content, options.MaxInputChars)
		if content == "" {
			continue
		}
		generated, err := summarizer.Summarize(ctx, ports.SummaryRequest{
			Title:    documentTitle(document),
			Section:  section,
			Content:  content,
			MaxChars: summaryMaximum(*summary, options),
			Scope:    metadataText(summary.Metadata, "summary_scope"),
		})
		if err != nil {
			continue
		}
		generated = truncateSummaryText(generated, summaryMaximum(*summary, options))
		if generated == "" {
			continue
		}
		summary.Content = formatSummaryContent(documentTitle(document), section, generated, nil, summaryMaximum(*summary, options))
		summary.Metadata = maps.Clone(summary.Metadata)
		contentHash := sha256.Sum256([]byte(summary.Content))
		summary.Metadata["summary_sha256"] = hex.EncodeToString(contentHash[:])
		summary.Metadata["summary_source"] = "llm"
		if mode == "hybrid" {
			summary.Metadata["summary_strategy"] = hybridSummaryStrategy
		} else {
			summary.Metadata["summary_strategy"] = llmSummaryStrategy
		}
		summary.Metadata["summary_model"] = summarizer.Model()
	}
	return summaries
}

func summaryMaximum(summary preparedSummary, options SummaryOptions) int {
	if metadataText(summary.Metadata, "summary_scope") == "section" {
		return options.MaxSectionChars
	}
	return options.MaxDocumentChars
}

func summarySourceContent(document preparedIngestionDocument, summary preparedSummary) string {
	if metadataText(summary.Metadata, "summary_scope") != "section" {
		if body, _ := metadataSummary(document.Document.Metadata); body != "" {
			return body
		}
		return joinParentContents(document.Parents)
	}
	parentIDs := metadataStrings(summary.Metadata, "summary_parent_ids")
	if len(parentIDs) == 0 {
		return summary.Content
	}
	parents := make([]domain.ParentChunk, 0, len(parentIDs))
	byID := make(map[string]domain.ParentChunk, len(document.Parents))
	for _, parent := range document.Parents {
		byID[parent.ID] = parent
	}
	for _, parentID := range parentIDs {
		if parent, ok := byID[parentID]; ok {
			parents = append(parents, parent)
		}
	}
	return joinParentContents(parents)
}

func buildExtractiveSummaries(document preparedIngestionDocument, options SummaryOptions) []preparedSummary {
	if !options.Enabled || !shouldSummarizeDocument(document, options) {
		return nil
	}

	groups := groupSummarySections(document.Parents)
	documentContent, documentSource := extractiveDocumentSummary(document, groups, options.MaxDocumentChars)
	summaries := make([]preparedSummary, 0, 1+min(len(groups), options.MaxSectionSummaries))
	if documentContent != "" {
		metadata := maps.Clone(document.Document.Metadata)
		if metadata == nil && len(document.Parents) > 0 {
			metadata = maps.Clone(document.Parents[0].Metadata)
		}
		metadata = summaryMetadata(metadata, "document", documentSource, documentContent)
		summaries = append(summaries, preparedSummary{
			ID:         deterministicSummaryID(document.ID, "document", "document"),
			DocumentID: document.ID,
			Content:    documentContent,
			Metadata:   metadata,
		})
	}

	for index, group := range selectSummaryGroups(groups, options.MaxSectionSummaries) {
		body := joinParentContents(group.Parents)
		content := formatSummaryContent(documentTitle(document), group.Label, body, nil, options.MaxSectionChars)
		if content == "" {
			continue
		}
		metadata := map[string]any(nil)
		if len(group.Parents) > 0 {
			metadata = maps.Clone(group.Parents[0].Metadata)
		}
		metadata = summaryMetadata(metadata, "section", "extractive", content)
		metadata["summary_index"] = index
		metadata["summary_section"] = group.Label
		parentIDs := make([]string, 0, len(group.Parents))
		for _, parent := range group.Parents {
			parentIDs = append(parentIDs, parent.ID)
		}
		metadata["summary_parent_ids"] = parentIDs
		for _, key := range []string{"parent_id", "parent_index", "parent_start_char", "parent_end_char"} {
			delete(metadata, key)
		}
		parentID := ""
		if len(parentIDs) == 1 {
			parentID = parentIDs[0]
		}
		summaries = append(summaries, preparedSummary{
			ID:         deterministicSummaryID(document.ID, "section", group.Key),
			DocumentID: document.ID,
			ParentID:   parentID,
			Content:    content,
			Metadata:   metadata,
		})
	}
	return summaries
}

func shouldSummarizeDocument(document preparedIngestionDocument, options SummaryOptions) bool {
	if value, _ := metadataSummary(document.Document.Metadata); value != "" {
		return true
	}
	if metadataText(document.Document.Metadata, "ingestion_document_type") == string(IngestionDocumentTypeWikipedia) {
		return true
	}
	if len(document.Parents) >= options.MinParentCount {
		return true
	}
	maximumEnd := 0
	totalChars := 0
	for _, parent := range document.Parents {
		maximumEnd = max(maximumEnd, parent.End)
		totalChars += len([]rune(parent.Content))
	}
	if maximumEnd > 0 {
		totalChars = maximumEnd
	}
	return totalChars >= options.MinDocumentChars
}

func extractiveDocumentSummary(document preparedIngestionDocument, groups []summarySectionGroup, maximum int) (string, string) {
	body, source := metadataSummary(document.Document.Metadata)
	if body == "" && len(document.Parents) > 0 {
		body = document.Parents[0].Content
		source = "extractive"
	}
	sectionLabels := make([]string, 0, min(len(groups), 24))
	for _, group := range groups {
		if group.Label == "" || strings.HasPrefix(group.Key, "parent:") {
			continue
		}
		sectionLabels = append(sectionLabels, group.Label)
		if len(sectionLabels) == 24 {
			break
		}
	}
	return formatSummaryContent(documentTitle(document), "", body, sectionLabels, maximum), source
}

func metadataSummary(metadata map[string]any) (string, string) {
	for _, key := range []string{"summary", "abstract", "description", "lead"} {
		if value, ok := metadata[key].(string); ok {
			value = strings.TrimSpace(value)
			if value != "" {
				return value, "metadata:" + key
			}
		}
	}
	return "", "extractive"
}

func groupSummarySections(parents []domain.ParentChunk) []summarySectionGroup {
	groups := make([]summarySectionGroup, 0, len(parents))
	indexes := make(map[string]int, len(parents))
	for _, parent := range parents {
		key, label := summarySectionIdentity(parent)
		index, exists := indexes[key]
		if !exists {
			index = len(groups)
			indexes[key] = index
			groups = append(groups, summarySectionGroup{Key: key, Label: label})
		}
		groups[index].Parents = append(groups[index].Parents, parent)
	}
	return groups
}

func summarySectionIdentity(parent domain.ParentChunk) (string, string) {
	if path := metadataStrings(parent.Metadata, "section_path"); len(path) > 0 {
		label := strings.Join(path, " > ")
		return "section_path:" + label, label
	}
	for _, key := range []string{"section", "xml_path"} {
		if value := metadataText(parent.Metadata, key); value != "" {
			return key + ":" + value, value
		}
	}
	if page, exists := metadataIntegerText(parent.Metadata, "page"); exists {
		return "page:" + page, "Page " + page
	}
	key := "parent:" + strconv.Itoa(parent.Position)
	return key, "Part " + strconv.Itoa(parent.Position+1)
}

func selectSummaryGroups(groups []summarySectionGroup, maximum int) []summarySectionGroup {
	if maximum <= 0 || len(groups) <= maximum {
		return groups
	}
	if maximum == 1 {
		return groups[:1]
	}
	selected := make([]summarySectionGroup, 0, maximum)
	previous := -1
	for index := 0; index < maximum; index++ {
		position := index * (len(groups) - 1) / (maximum - 1)
		if position == previous {
			continue
		}
		selected = append(selected, groups[position])
		previous = position
	}
	return selected
}

func joinParentContents(parents []domain.ParentChunk) string {
	var result []rune
	previousEnd := 0
	for index, parent := range parents {
		content := []rune(strings.TrimSpace(parent.Content))
		if len(content) == 0 {
			continue
		}
		if index > 0 && parent.Start < previousEnd {
			overlap := min(previousEnd-parent.Start, len(content))
			content = content[overlap:]
		}
		if len(content) == 0 {
			continue
		}
		if len(result) > 0 {
			result = append(result, '\n', '\n')
		}
		result = append(result, content...)
		previousEnd = max(previousEnd, parent.End)
	}
	return string(result)
}

func formatSummaryContent(title, section, body string, sections []string, maximum int) string {
	parts := make([]string, 0, 4)
	if title = strings.TrimSpace(title); title != "" {
		parts = append(parts, "Title: "+title)
	}
	if section = strings.TrimSpace(section); section != "" {
		parts = append(parts, "Section: "+section)
	}
	if len(sections) > 0 {
		parts = append(parts, "Sections: "+strings.Join(sections, "; "))
	}
	if body = strings.TrimSpace(body); body != "" {
		parts = append(parts, "Summary:\n"+body)
	}
	return truncateSummaryText(strings.Join(parts, "\n"), maximum)
}

func truncateSummaryText(value string, maximum int) string {
	value = strings.TrimSpace(value)
	if value == "" || maximum <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= maximum {
		return value
	}
	lower := maximum * 3 / 5
	end := maximum
	for index := maximum - 1; index >= lower; index-- {
		if unicode.IsSpace(runes[index]) || strings.ContainsRune(".!?;。！？；", runes[index]) {
			end = index + 1
			break
		}
	}
	return strings.TrimSpace(string(runes[:end]))
}

func summaryMetadata(metadata map[string]any, scope, source, content string) map[string]any {
	metadata = maps.Clone(metadata)
	if metadata == nil {
		metadata = make(map[string]any, 5)
	}
	metadata["summary_scope"] = scope
	metadata["summary_source"] = source
	metadata["summary_strategy"] = extractiveSummaryStrategy
	hash := sha256.Sum256([]byte(content))
	metadata["summary_sha256"] = hex.EncodeToString(hash[:])
	return metadata
}

func contextualizedChunkContent(document preparedIngestionDocument, chunk domain.Chunk) string {
	contextLines := make([]string, 0, 5)
	if title := documentTitle(document); title != "" {
		contextLines = append(contextLines, "Title: "+title)
	}
	if entity := metadataText(chunk.Metadata, "entity_name"); entity != "" && entity != documentTitle(document) {
		contextLines = append(contextLines, "Entity: "+entity)
	}
	if path := metadataStrings(chunk.Metadata, "section_path"); len(path) > 0 {
		contextLines = append(contextLines, "Section: "+strings.Join(path, " > "))
	} else if section := metadataText(chunk.Metadata, "section"); section != "" {
		contextLines = append(contextLines, "Section: "+section)
	}
	if page, exists := metadataIntegerText(chunk.Metadata, "page"); exists {
		contextLines = append(contextLines, "Page: "+page)
	}
	if len(contextLines) == 0 {
		return chunk.Content
	}
	return strings.Join(contextLines, "\n") + "\nContent:\n" + chunk.Content
}

func documentTitle(document preparedIngestionDocument) string {
	if title := strings.TrimSpace(document.Document.Title); title != "" {
		return title
	}
	return metadataText(document.Document.Metadata, "title")
}

func metadataText(metadata map[string]any, key string) string {
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}

func metadataStrings(metadata map[string]any, key string) []string {
	value, exists := metadata[key]
	if !exists || value == nil {
		return nil
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil
	}
	result := make([]string, 0, reflected.Len())
	for index := 0; index < reflected.Len(); index++ {
		item := reflected.Index(index)
		if item.Kind() == reflect.Interface && !item.IsNil() {
			item = item.Elem()
		}
		if item.Kind() == reflect.String {
			if text := strings.TrimSpace(item.String()); text != "" {
				result = append(result, text)
			}
		}
	}
	return result
}

func metadataIntegerText(metadata map[string]any, key string) (string, bool) {
	value, exists := metadata[key]
	if !exists || value == nil {
		return "", false
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(reflected.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(reflected.Uint(), 10), true
	case reflect.Float32, reflect.Float64:
		value := reflected.Float()
		if value == float64(int64(value)) {
			return strconv.FormatInt(int64(value), 10), true
		}
	}
	return "", false
}

func deterministicSummaryID(documentID, scope, key string) string {
	hash := sha256.New()
	for _, value := range []string{"summary-v1", documentID, scope, key} {
		_, _ = hash.Write([]byte(strconv.Itoa(len(value))))
		_, _ = hash.Write([]byte{':'})
		_, _ = hash.Write([]byte(value))
	}
	return "sum-" + hex.EncodeToString(hash.Sum(nil)[:16])
}

func summarySourceHash(document preparedIngestionDocument) string {
	if value := metadataText(document.Document.Metadata, "content_sha256"); value != "" {
		return value
	}
	hash := sha256.New()
	for _, parent := range document.Parents {
		_, _ = hash.Write([]byte(parent.Content))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func addSummarySourceHash(summaries []preparedSummary, document preparedIngestionDocument) {
	sourceHash := summarySourceHash(document)
	for index := range summaries {
		summaries[index].Metadata["summary_input_sha256"] = sourceHash
	}
}
