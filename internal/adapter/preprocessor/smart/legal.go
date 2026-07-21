package smart

import (
	"maps"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
)

var (
	legalMarkerPattern          = regexp.MustCompile(`第[〇零一二三四五六七八九十百千万两0-9０-９]+分编|第[〇零一二三四五六七八九十百千万两0-9０-９]+[编章节条]|附\s*则`)
	legalSupplementPattern      = regexp.MustCompile(`关于《[^》\r\n]{2,160}》的说明`)
	legalCompoundHeadingPattern = regexp.MustCompile(`(?m)^[ \t]*(?:(?:附件|附录)(?:[〇零一二三四五六七八九十百千万两0-9０-９]+)?(?:[：:]|$)|中华人民共和国主席令(?:[ \t]*[（(]?第[〇零一二三四五六七八九十百千万两0-9０-９]+号[）)]?)?|中华人民共和国[^。；！？\r\n]{0,80}修正案(?:[（(][^）)\r\n]{1,24}[）)])?|中华人民共和国[^。；！？\r\n]{1,80}[（(][0-9０-９]{4}年修正文本[）)]|(?:全国人民代表大会常务委员会)?关于修改《[^》\r\n]{2,120}》的决定)[ \t]*$`)
	legalStandaloneTitlePattern = regexp.MustCompile(`(?m)^[ \t]*中华人民共和国[^。；！？：:\r\n]{1,60}(?:法|条例|规定|办法|决定)[ \t]*$`)
)

type legalMarker struct {
	start int
	end   int
	text  string
	kind  rune
}

type legalCompoundMarker struct {
	start    int
	end      int
	title    string
	unitType string
}

type legalHierarchy struct {
	book     string
	division string
	chapter  string
	section  string
	appendix string
}

type legalSectionBuilder struct {
	parts    []string
	metadata map[string]any
	pageMin  int
	pageMax  int
}

func extractLegalSections(source []domain.PreprocessedSection) []domain.PreprocessedSection {
	sections := make([]domain.PreprocessedSection, 0, len(source))
	hierarchy := legalHierarchy{}
	preamble := &legalSectionBuilder{metadata: legalMetadata("preamble", nil)}
	var article *legalSectionBuilder
	var auxiliary *legalSectionBuilder

	flush := func(builder **legalSectionBuilder) {
		if *builder == nil {
			return
		}
		if section, ok := (*builder).section(); ok {
			sections = append(sections, section)
		}
		*builder = nil
	}

	processContent := func(content string, sourceMetadata map[string]any) {
		markers := structuralLegalMarkers(content)
		if len(markers) == 0 {
			if article != nil {
				article.add(content, sourceMetadata)
			} else {
				preamble.add(content, sourceMetadata)
			}
			return
		}

		if prefix := strings.TrimSpace(content[:markers[0].start]); prefix != "" {
			if article != nil {
				article.add(prefix, sourceMetadata)
			} else {
				preamble.add(prefix, sourceMetadata)
			}
		}
		for index, marker := range markers {
			end := len(content)
			if index+1 < len(markers) {
				end = markers[index+1].start
			}
			segment := strings.TrimSpace(content[marker.start:end])
			if marker.kind != '条' {
				flush(&article)
				label := legalHeadingLabel(segment, marker.text)
				hierarchy.set(marker.kind, label)
				continue
			}

			flush(&article)
			path := append(hierarchy.path(), marker.text)
			metadata := legalMetadata("article", path)
			metadata["article_number"] = marker.text
			metadata["section"] = marker.text
			article = &legalSectionBuilder{metadata: metadata}
			article.add(segment, sourceMetadata)
		}
	}
	processAuxiliaryContent := func(content string, sourceMetadata map[string]any) {
		markers := legalCompoundMarkers(content)
		if len(markers) == 0 {
			if auxiliary != nil {
				auxiliary.add(content, sourceMetadata)
			}
			return
		}
		if prefix := strings.TrimSpace(content[:markers[0].start]); prefix != "" && auxiliary != nil {
			auxiliary.add(prefix, sourceMetadata)
		}
		for index, marker := range markers {
			flush(&auxiliary)
			metadata := legalMetadata(marker.unitType, nil)
			metadata["chunk_role"] = "context"
			metadata["retrieval_intents"] = []string{"explanation", "reference"}
			metadata["section"] = marker.title
			auxiliary = &legalSectionBuilder{metadata: metadata}
			end := len(content)
			if index+1 < len(markers) {
				end = markers[index+1].start
			}
			auxiliary.add(content[marker.start:end], sourceMetadata)
		}
	}

	for _, input := range source {
		content := strings.TrimSpace(input.Content)
		if content == "" {
			continue
		}
		if auxiliary != nil {
			processAuxiliaryContent(content, input.Metadata)
			continue
		}
		if marker, found := legalCompoundStart(content, article != nil); found {
			processContent(strings.TrimSpace(content[:marker.start]), input.Metadata)
			flush(&article)
			processAuxiliaryContent(content[marker.start:], input.Metadata)
			continue
		}
		processContent(content, input.Metadata)
	}
	flush(&article)
	if section, ok := preamble.section(); ok {
		if containsLegalTableOfContents(section.Content) {
			section.Metadata["legal_unit_type"] = "table_of_contents"
			section.Metadata["chunk_role"] = "summary"
			section.Metadata["retrieval_intents"] = []string{"navigational", "reference"}
		}
		sections = append([]domain.PreprocessedSection{section}, sections...)
	}
	flush(&auxiliary)
	return sections
}

func legalCompoundStart(content string, articleOpen bool) (legalCompoundMarker, bool) {
	markers := legalCompoundMarkers(content)
	if len(markers) == 0 {
		return legalCompoundMarker{}, false
	}
	match := markers[0]
	if articleOpen {
		return match, true
	}
	for _, marker := range structuralLegalMarkers(content[:match.start]) {
		if marker.kind == '条' {
			return match, true
		}
	}
	return legalCompoundMarker{}, false
}

func legalCompoundMarkers(content string) []legalCompoundMarker {
	markers := make([]legalCompoundMarker, 0, 4)
	for _, match := range legalCompoundHeadingPattern.FindAllStringIndex(content, -1) {
		title := strings.TrimSpace(content[match[0]:match[1]])
		markers = append(markers, legalCompoundMarker{
			start: match[0], end: match[1], title: title, unitType: legalCompoundUnitType(title),
		})
	}
	for _, match := range legalSupplementPattern.FindAllStringIndex(content, -1) {
		markers = append(markers, legalCompoundMarker{
			start: match[0], end: match[1], title: content[match[0]:match[1]], unitType: "supplementary",
		})
	}
	for _, match := range legalStandaloneTitlePattern.FindAllStringIndex(content, -1) {
		if !legalTitleStartsConsolidatedVersion(content, match[1]) {
			continue
		}
		markers = append(markers, legalCompoundMarker{
			start: match[0], end: match[1], title: strings.TrimSpace(content[match[0]:match[1]]), unitType: "consolidated_version",
		})
	}
	sort.SliceStable(markers, func(left, right int) bool {
		if markers[left].start == markers[right].start {
			return markers[left].end > markers[right].end
		}
		return markers[left].start < markers[right].start
	})
	result := markers[:0]
	for _, marker := range markers {
		if len(result) > 0 && marker.start < result[len(result)-1].end {
			continue
		}
		result = append(result, marker)
	}
	return result
}

func legalTitleStartsConsolidatedVersion(content string, titleEnd int) bool {
	suffix := []rune(content[titleEnd:])
	index := 0
	for index < len(suffix) && unicode.IsSpace(suffix[index]) {
		index++
	}
	if index >= len(suffix) || !strings.ContainsRune("（(", suffix[index]) {
		return false
	}
	limit := min(len(suffix), index+800)
	history := string(suffix[index:limit])
	closeIndex := strings.IndexAny(history, "）)")
	if closeIndex < 0 {
		return false
	}
	history = history[:closeIndex]
	return strings.Contains(history, "通过") || strings.Contains(history, "修正") || strings.Contains(history, "公布")
}

func legalCompoundUnitType(title string) string {
	compact := strings.Map(func(current rune) rune {
		if unicode.IsSpace(current) {
			return -1
		}
		return current
	}, title)
	switch {
	case strings.HasPrefix(compact, "附件"), strings.HasPrefix(compact, "附录"):
		return "attachment"
	case strings.Contains(compact, "主席令"):
		return "presidential_order"
	case strings.Contains(compact, "修正案"):
		return "amendment"
	case strings.Contains(compact, "修正文本"):
		return "consolidated_version"
	case strings.Contains(compact, "关于修改《") && strings.HasSuffix(compact, "的决定"):
		return "amendment_decision"
	default:
		return "supplementary"
	}
}

func structuralLegalMarkers(content string) []legalMarker {
	candidates := legalMarkerPattern.FindAllStringIndex(content, -1)
	result := make([]legalMarker, 0, len(candidates))
	for _, candidate := range candidates {
		text := content[candidate[0]:candidate[1]]
		kind := legalMarkerKind(text)
		if legalMarkerAtBoundary(content, candidate[0], candidate[1], kind, result) {
			result = append(result, legalMarker{start: candidate[0], end: candidate[1], text: text, kind: kind})
		}
	}
	return result
}

func legalMarkerKind(text string) rune {
	if strings.HasSuffix(text, "分编") {
		return '分'
	}
	if strings.HasPrefix(strings.Map(func(current rune) rune {
		if unicode.IsSpace(current) {
			return -1
		}
		return current
	}, text), "附则") {
		return '附'
	}
	kind, _ := utf8.DecodeLastRuneInString(text)
	return kind
}

func legalMarkerAtBoundary(content string, start, end int, kind rune, accepted []legalMarker) bool {
	atBoundary := false
	if start == 0 {
		atBoundary = true
	}
	prefix := []rune(content[:start])
	if len(prefix) == 0 {
		atBoundary = true
	} else {
		previous := prefix[len(prefix)-1]
		if previous == '\n' || previous == '\r' || strings.ContainsRune("。；！？.!?;", previous) {
			atBoundary = true
		}
		if !atBoundary && kind != '条' && legalMarkerFollowsTOCLabel(content, start) {
			atBoundary = true
		}
		if !atBoundary && len(accepted) > 0 && accepted[len(accepted)-1].kind != '条' {
			between := []rune(strings.TrimSpace(content[accepted[len(accepted)-1].end:start]))
			if len(between) <= 64 && !strings.ContainsAny(string(between), "。；！？.!?;") {
				atBoundary = true
			}
		}
		if !atBoundary && unicode.IsSpace(previous) {
			index := len(prefix) - 1
			for index >= 0 && unicode.IsSpace(prefix[index]) {
				index--
			}
			if index < 0 || strings.ContainsRune("。；！？.!?;：:", prefix[index]) {
				atBoundary = true
			}
		}
	}
	if !atBoundary {
		return false
	}
	if kind == '条' && !legalArticleLabelEndsAtBoundary(content, end) {
		return legalCompactArticleBodyStarts(content, end)
	}
	return true
}

func legalMarkerFollowsTOCLabel(content string, start int) bool {
	prefix := []rune(content[:start])
	if len(prefix) > 16 {
		prefix = prefix[len(prefix)-16:]
	}
	compact := strings.Map(func(current rune) rune {
		if unicode.IsSpace(current) {
			return -1
		}
		return current
	}, string(prefix))
	return strings.HasSuffix(compact, "目录")
}

func containsLegalTableOfContents(content string) bool {
	compact := strings.Map(func(current rune) rune {
		if unicode.IsSpace(current) {
			return -1
		}
		return current
	}, content)
	return strings.Contains(compact, "目录")
}

func legalArticleLabelEndsAtBoundary(content string, end int) bool {
	if end >= len(content) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(content[end:])
	return unicode.IsSpace(next) || strings.ContainsRune("：:", next)
}

func legalCompactArticleBodyStarts(content string, end int) bool {
	if end >= len(content) {
		return true
	}
	suffix := []rune(content[end:])
	if len(suffix) == 0 || unicode.IsSpace(suffix[0]) || strings.ContainsRune("：:", suffix[0]) {
		return true
	}
	limit := min(8, len(suffix))
	prefix := string(suffix[:limit])
	for _, rejected := range []string{"之一", "之二", "之三", "后增加", "后删去", "中增加", "中删去", "规定", "修改为", "改为", "增加", "删去"} {
		if strings.HasPrefix(prefix, rejected) {
			return false
		}
	}
	return unicode.IsLetter(suffix[0]) || unicode.IsDigit(suffix[0]) || strings.ContainsRune("“‘（([【", suffix[0])
}

func legalHeadingLabel(segment, fallback string) string {
	segment = strings.TrimSpace(segment)
	if segment == "" {
		return fallback
	}
	if line, _, found := strings.Cut(segment, "\n"); found {
		segment = strings.TrimSpace(line)
	}
	runes := []rune(segment)
	if len(runes) > 64 {
		runes = runes[:64]
	}
	return strings.TrimSpace(string(runes))
}

func (hierarchy *legalHierarchy) set(kind rune, label string) {
	switch kind {
	case '编':
		hierarchy.book = label
		hierarchy.division = ""
		hierarchy.chapter = ""
		hierarchy.section = ""
		hierarchy.appendix = ""
	case '分':
		hierarchy.division = label
		hierarchy.chapter = ""
		hierarchy.section = ""
		hierarchy.appendix = ""
	case '章':
		hierarchy.chapter = label
		hierarchy.section = ""
		hierarchy.appendix = ""
	case '节':
		hierarchy.section = label
		hierarchy.appendix = ""
	case '附':
		hierarchy.book = ""
		hierarchy.division = ""
		hierarchy.chapter = ""
		hierarchy.section = ""
		hierarchy.appendix = label
	}
}

func (hierarchy legalHierarchy) path() []string {
	if hierarchy.appendix != "" {
		return []string{hierarchy.appendix}
	}
	path := make([]string, 0, 4)
	for _, value := range []string{hierarchy.book, hierarchy.division, hierarchy.chapter, hierarchy.section} {
		if value != "" {
			path = append(path, value)
		}
	}
	return path
}

func legalMetadata(unitType string, path []string) map[string]any {
	metadata := map[string]any{
		"document_type":     "legal",
		"legal_unit_type":   unitType,
		"chunk_role":        "body",
		"retrieval_intents": []string{"factoid", "reference"},
	}
	if len(path) > 0 {
		metadata["section_path"] = append([]string(nil), path...)
	}
	return metadata
}

func (builder *legalSectionBuilder) add(content string, sourceMetadata map[string]any) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	builder.parts = append(builder.parts, content)
	if sourceType, ok := sourceMetadata["document_type"].(string); ok && sourceType != "" {
		builder.metadata["source_document_type"] = sourceType
	}
	if page, ok := metadataInt(sourceMetadata, "page"); ok {
		if builder.pageMin == 0 || page < builder.pageMin {
			builder.pageMin = page
		}
		if page > builder.pageMax {
			builder.pageMax = page
		}
	}
}

func (builder *legalSectionBuilder) section() (domain.PreprocessedSection, bool) {
	content := strings.TrimSpace(strings.Join(builder.parts, "\n\n"))
	if content == "" {
		return domain.PreprocessedSection{}, false
	}
	metadata := maps.Clone(builder.metadata)
	if builder.pageMin > 0 {
		metadata["page"] = builder.pageMin
		metadata["page_start"] = builder.pageMin
		metadata["page_end"] = builder.pageMax
	}
	return domain.PreprocessedSection{Content: content, Metadata: metadata}, true
}

func metadataInt(metadata map[string]any, key string) (int, bool) {
	value, exists := metadata[key]
	if !exists {
		return 0, false
	}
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
