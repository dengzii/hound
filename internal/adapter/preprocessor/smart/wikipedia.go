package smart

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
)

func extractWikipedia(content, title string) ([]domain.PreprocessedSection, error) {
	if !utf8.ValidString(content) {
		return nil, fmt.Errorf("content must be valid UTF-8")
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	content = cleanWikipediaLanguageConverters(content)
	content = unescapeWikipediaHTML(content)
	content = wikipediaHTMLTagPattern.ReplaceAllString(content, "")
	lines := cleanWikipediaLines(strings.Split(content, "\n"))
	sections := make([]domain.PreprocessedSection, 0, 12)
	current := make([]string, 0, 24)
	heading := ""
	headingLevel := 0
	path := make([]string, 0, 4)
	flush := func() {
		body := strings.TrimSpace(strings.Join(current, "\n"))
		current = current[:0]
		if body == "" {
			return
		}
		sectionContent := body
		metadata := map[string]any{
			"document_type":           "wikipedia",
			"wikipedia_section_index": len(sections),
		}
		if heading == "" {
			metadata["section"] = "Lead"
			metadata["wikipedia_section_kind"] = "lead"
			metadata["wikipedia_lead"] = true
			metadata["chunk_role"] = "definition"
			metadata["retrieval_intents"] = []string{"factoid", "definition", "reference"}
		} else {
			sectionContent = heading + "\n\n" + body
			metadata["section"] = heading
			metadata["section_path"] = append([]string(nil), path...)
			metadata["heading_level"] = headingLevel
			kind := wikipediaSectionKind(heading)
			metadata["wikipedia_section_kind"] = kind
			switch kind {
			case "references":
				metadata["retrieval_intents"] = []string{"reference"}
			case "navigation":
				metadata["retrieval_intents"] = []string{"navigational", "reference"}
			default:
				metadata["retrieval_intents"] = []string{"factoid", "conceptual", "reference"}
			}
		}
		if strings.TrimSpace(title) != "" {
			metadata["wikipedia_title"] = strings.TrimSpace(title)
		}
		sections = append(sections, domain.PreprocessedSection{Content: sectionContent, Metadata: metadata})
	}

	seenContent := false
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !seenContent && trimmed != "" && strings.EqualFold(trimmed, strings.TrimSpace(title)) {
			seenContent = true
			continue
		}
		if nextHeading, level, ok := wikipediaHeading(line); ok {
			flush()
			heading = nextHeading
			headingLevel = level
			if level > len(path)+1 {
				level = len(path) + 1
			}
			path = path[:min(level-1, len(path))]
			path = append(path, nextHeading)
			seenContent = true
			continue
		}
		if nextHeading, ok := wikipediaSemanticHeading(line); ok && seenContent {
			flush()
			heading = nextHeading
			headingLevel = 1
			path = []string{nextHeading}
			continue
		}
		if nextHeading, ok := wikipediaPlainHeading(lines, index); ok && seenContent {
			if heading == "" || wikipediaLinesHaveContent(current) || wikipediaSectionKind(nextHeading) != "body" {
				flush()
				heading = nextHeading
				headingLevel = 1
				path = []string{nextHeading}
				continue
			}
		}
		current = append(current, line)
		seenContent = seenContent || trimmed != ""
	}
	flush()
	return sections, nil
}

func wikipediaSemanticHeading(line string) (string, bool) {
	heading := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(line), ":："))
	return heading, heading != "" && wikipediaSectionKind(heading) != "body"
}

func wikipediaPlainHeading(lines []string, index int) (string, bool) {
	if index <= 0 || index+1 >= len(lines) || strings.TrimSpace(lines[index-1]) != "" {
		return "", false
	}
	heading := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(lines[index]), ":："))
	if !wikipediaPlainHeadingText(heading) {
		return "", false
	}
	if lines[index] != strings.TrimSpace(lines[index]) && wikipediaSectionKind(heading) == "body" {
		return "", false
	}
	next := nextWikipediaContentLine(lines, index+1)
	if next < 0 {
		return "", false
	}
	if strings.TrimSpace(lines[index+1]) == "" {
		return heading, true
	}
	if utf8.RuneCountInString(heading) > 32 {
		return "", false
	}
	return heading, true
}

func wikipediaLinesHaveContent(lines []string) bool {
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			return true
		}
	}
	return false
}

func wikipediaPlainHeadingText(heading string) bool {
	if heading == "" || utf8.RuneCountInString(heading) > 80 || strings.ContainsAny(heading, "。！？.!?;；") {
		return false
	}
	lower := strings.ToLower(heading)
	for _, prefix := range []string{"-", "*", "|", "category:", "分类:", "分類:", "file:", "image:", "文件:", "檔案:", "缩略图|", "縮略圖|"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	if wikipediaSectionKind(heading) == "body" {
		letters := 0
		for _, value := range heading {
			if unicode.IsLetter(value) {
				letters++
			}
		}
		if letters == 0 || utf8.RuneCountInString(heading) == 1 {
			return false
		}
	}
	return true
}

func nextWikipediaContentLine(lines []string, start int) int {
	for index := start; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) != "" {
			return index
		}
	}
	return -1
}

func wikipediaHeading(line string) (string, int, bool) {
	if heading, level, ok := markdownHeading(line); ok {
		return heading, level, true
	}
	trimmed := strings.TrimSpace(line)
	leading := 0
	for leading < len(trimmed) && trimmed[leading] == '=' {
		leading++
	}
	trailing := 0
	for trailing < len(trimmed) && trimmed[len(trimmed)-1-trailing] == '=' {
		trailing++
	}
	if leading < 2 || leading != trailing || leading*2 >= len(trimmed) {
		return "", 0, false
	}
	heading := strings.TrimSpace(trimmed[leading : len(trimmed)-trailing])
	if heading == "" {
		return "", 0, false
	}
	return heading, min(leading-1, 6), true
}

func wikipediaSectionKind(heading string) string {
	switch normalizedWikipediaHeading(heading) {
	case "参考文献", "參考文獻", "参考资料", "參考資料", "参考来源", "參考來源", "资料来源", "資料來源",
		"来源", "來源", "注释", "註釋", "注釋", "脚注", "腳註", "研究书目", "研究書目",
		"引用", "references", "notes", "footnotes", "bibliography", "sources":
		return "references"
	case "外部链接", "外部連結", "外部连结", "外部鏈接", "延伸阅读", "延伸閱讀", "相关条目", "相關條目", "相關条目",
		"参见", "參見", "参阅", "參閱", "參閲", "另见", "另見", "官网", "官網",
		"站外链接", "站外連結", "画廊", "畫廊", "图集", "圖集", "external links", "further reading", "see also", "gallery":
		return "navigation"
	default:
		return "body"
	}
}

func normalizedWikipediaHeading(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimSpace(strings.TrimRight(value, ":："))
	return strings.Join(strings.Fields(value), " ")
}

var wikipediaLanguageVariantPattern = regexp.MustCompile(`(?i)(?:^|;)\s*(zh(?:-[a-z0-9]+)?)\s*:`)
var wikipediaHTMLTagPattern = regexp.MustCompile(`(?i)</?[a-z][a-z0-9]*(?:\s+[^<>]*)?/?>`)
var wikipediaInlineMediaPattern = regexp.MustCompile(`(?i)(?:(?:\d{1,4}(?:x\d{1,4})?(?:px|像素)|left|right|center|none|左|右|居中|置中|alt=[^|\n]*|upright(?:=\d+(?:\.\d+)?)?|frameless|frame|border)\s*\|)*(?:thumb(?:nail)?|缩略图|縮略圖)\s*\|(?:(?:\d{1,4}(?:x\d{1,4})?(?:px|像素)|left|right|center|none|左|右|居中|置中|alt=[^|\n]*|upright(?:=\d+(?:\.\d+)?)?|frameless|frame|border)\s*\|)*`)
var wikipediaTrailingMediaOptionPattern = regexp.MustCompile(`(?i)\|\s*(?:left|right|center|none|左|右|居中|置中|frameless|frame|border)\s*$`)
var wikipediaTableOpenPattern = regexp.MustCompile(`\{\|[^|\n]*`)
var wikipediaTableRowPattern = regexp.MustCompile(`(?i)(^|[ \t])\|-[ \t]*(?:(?:style|class|align|valign|bgcolor)\s*=\s*(?:"[^"]*"|'[^']*'|[^\s|]+)\s*)*\|?`)
var wikipediaTableCellAttributePattern = regexp.MustCompile(`(?i)(?:(?:rowspan|colspan|style|class|align|valign|bgcolor|scope|width|height)\s*=\s*(?:"[^"]*"|'[^']*'|[^\s|]+)\s*)+\|`)
var wikipediaImplicitTablePattern = regexp.MustCompile(`(?:^|\s)\d{2,4}(?:[-－–]\d{1,4}|px)?\s*\|\|`)

func cleanWikipediaLines(lines []string) []string {
	cleaned := make([]string, len(lines))
	inCategoryBlock := false
	inTable := false
	for index, line := range lines {
		line = unescapeWikipediaHTML(line)
		line = wikipediaHTMLTagPattern.ReplaceAllString(line, "")
		tableLine := inTable || strings.Contains(line, "{|")
		if strings.Contains(line, "{|") {
			inTable = true
		}
		closesTable := strings.Contains(line, "|}")
		trimmed := strings.TrimSpace(line)
		if wikipediaCategoryLine(trimmed) {
			inCategoryBlock = true
			if closesTable {
				inTable = false
			}
			continue
		}
		if inCategoryBlock {
			if trimmed == "" {
				inCategoryBlock = false
				continue
			}
			if utf8.RuneCountInString(trimmed) <= 8 {
				continue
			}
			inCategoryBlock = false
		}
		if wikipediaMediaPlaceholder(trimmed) || wikipediaMarkupOnlyLine(trimmed) {
			if closesTable {
				inTable = false
			}
			continue
		}
		hadInlineMedia := wikipediaInlineMediaPattern.MatchString(line)
		line = cleanWikipediaInlineMarkupMode(line, tableLine || wikipediaTableLike(line))
		if hadInlineMedia && line != "" && line == strings.TrimLeft(line, " \t") {
			line = " " + line
		}
		cleaned[index] = line
		if closesTable {
			inTable = false
		}
	}
	return cleaned
}

func cleanWikipediaInlineMarkup(value string) string {
	return cleanWikipediaInlineMarkupMode(value, wikipediaTableLike(value))
}

func cleanWikipediaInlineMarkupMode(value string, tableLine bool) string {
	indentLength := len(value) - len(strings.TrimLeft(value, " \t"))
	indent := value[:indentLength]
	hadInlineMedia := wikipediaInlineMediaPattern.MatchString(value)
	value = wikipediaInlineMediaPattern.ReplaceAllString(value, "")
	if hadInlineMedia {
		value = wikipediaTrailingMediaOptionPattern.ReplaceAllString(value, "")
	}
	if tableLine {
		value = wikipediaTableOpenPattern.ReplaceAllString(value, "")
		value = wikipediaTableRowPattern.ReplaceAllString(value, "$1\n")
		value = wikipediaTableCellAttributePattern.ReplaceAllString(value, "")
		value = strings.ReplaceAll(value, "|}", "")
		value = strings.ReplaceAll(value, "!!", " | ")
		value = strings.ReplaceAll(value, "||", " | ")
		value = strings.ReplaceAll(value, "|", " | ")
	}
	value = strings.Trim(value, " \t|")
	if value == "" {
		return ""
	}
	return indent + value
}

func unescapeWikipediaHTML(value string) string {
	for range 3 {
		unescaped := html.UnescapeString(value)
		if unescaped == value {
			break
		}
		value = unescaped
	}
	return value
}

func wikipediaTableLike(value string) bool {
	lower := strings.ToLower(value)
	return strings.Contains(value, "{|") || strings.Contains(value, "|}") || strings.Contains(value, "|-") ||
		strings.Contains(lower, "rowspan=") || strings.Contains(lower, "colspan=") ||
		strings.Count(value, "||") >= 3 || wikipediaImplicitTablePattern.MatchString(value)
}

func wikipediaMarkupOnlyLine(value string) bool {
	switch value {
	case "*", "#", ";", ":", "|", "|-", "|}", "{|", "!", "!!":
		return true
	}
	return strings.HasPrefix(value, "{| ") || strings.HasPrefix(value, "{|class=") || strings.HasPrefix(value, "{| class=")
}

func wikipediaCategoryLine(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "category:") || strings.HasPrefix(lower, "分类:") || strings.HasPrefix(lower, "分類:")
}

func wikipediaMediaPlaceholder(value string) bool {
	lower := strings.ToLower(value)
	for _, prefix := range []string{"file:", "image:", "文件:", "檔案:", "缩略图|", "縮略圖|", "thumb|", "__toc__", "__notoc__"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func cleanWikipediaLanguageConverters(value string) string {
	var cleaned strings.Builder
	for {
		start := strings.Index(value, "-{")
		if start < 0 {
			cleaned.WriteString(value)
			return cleaned.String()
		}
		end := wikipediaLanguageConverterEnd(value, start)
		if end < 0 {
			cleaned.WriteString(value)
			return cleaned.String()
		}
		cleaned.WriteString(value[:start])
		body := cleanWikipediaLanguageConverters(value[start+2 : end])
		cleaned.WriteString(preferredWikipediaLanguageVariant(body))
		value = value[end+2:]
	}
}

func wikipediaLanguageConverterEnd(value string, start int) int {
	depth := 1
	for cursor := start + 2; cursor < len(value)-1; {
		nextOpen := strings.Index(value[cursor:], "-{")
		if nextOpen >= 0 {
			nextOpen += cursor
		}
		nextClose := strings.Index(value[cursor:], "}-")
		if nextClose < 0 {
			return -1
		}
		nextClose += cursor
		if nextOpen >= 0 && nextOpen < nextClose {
			depth++
			cursor = nextOpen + 2
			continue
		}
		depth--
		if depth == 0 {
			return nextClose
		}
		cursor = nextClose + 2
	}
	return -1
}

func preferredWikipediaLanguageVariant(value string) string {
	variants := make(map[string]string)
	matches := wikipediaLanguageVariantPattern.FindAllStringSubmatchIndex(value, -1)
	for index, match := range matches {
		textEnd := len(value)
		if index+1 < len(matches) {
			textEnd = matches[index+1][0]
		}
		key := strings.ToLower(value[match[2]:match[3]])
		variants[key] = strings.TrimSpace(value[match[1]:textEnd])
	}
	for _, key := range []string{"zh", "zh-cn", "zh-hans", "zh-sg", "zh-my", "zh-tw", "zh-hant", "zh-hk", "zh-mo"} {
		if text := variants[key]; text != "" {
			return text
		}
	}
	return strings.TrimSpace(value)
}
