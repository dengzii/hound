package smart

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
)

func extractMarkdown(content string) ([]domain.PreprocessedSection, error) {
	if !utf8.ValidString(content) {
		return nil, fmt.Errorf("content must be valid UTF-8")
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	content = stripMarkdownCollectorEnvelope(content)
	lines := strings.Split(content, "\n")

	sections := make([]domain.PreprocessedSection, 0, 8)
	current := make([]string, 0, 16)
	currentHeading := ""
	currentLevel := 0
	currentPath := []string(nil)
	inFence := false
	flush := func() {
		if currentHeading != "" && !markdownSectionHasBody(current) {
			current = nil
			return
		}
		text := strings.TrimSpace(strings.Join(current, "\n"))
		if text == "" {
			current = current[:0]
			return
		}
		metadata := map[string]any{"document_type": "markdown"}
		if currentHeading != "" {
			metadata["section"] = currentHeading
			metadata["heading_level"] = currentLevel
			metadata["section_path"] = append([]string(nil), currentPath...)
		}
		sections = append(sections, domain.PreprocessedSection{Content: text, Metadata: metadata})
		current = nil
	}

	for index := 0; index < len(lines); index++ {
		line := lines[index]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			current = append(current, line)
			continue
		}
		if !inFence {
			if heading, level, ok := markdownHeading(line); ok {
				flush()
				currentHeading = heading
				currentLevel = level
				currentPath = updateHeadingPath(currentPath, heading, level)
				current = append(current, line)
				continue
			}
			if index+1 < len(lines) && strings.TrimSpace(line) != "" {
				if level, ok := setextHeadingLevel(lines[index+1]); ok {
					flush()
					currentHeading = strings.TrimSpace(line)
					currentLevel = level
					currentPath = updateHeadingPath(currentPath, currentHeading, level)
					current = append(current, line, lines[index+1])
					index++
					continue
				}
			}
		}
		current = append(current, line)
	}
	flush()
	if len(sections) == 0 {
		if text := strings.TrimSpace(content); text != "" {
			sections = append(sections, domain.PreprocessedSection{
				Content:  text,
				Metadata: map[string]any{"document_type": "markdown"},
			})
		}
	}
	return sections, nil
}

func markdownSectionHasBody(lines []string) bool {
	nonempty := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			nonempty = append(nonempty, line)
		}
	}
	if len(nonempty) == 1 {
		_, _, heading := markdownHeading(nonempty[0])
		return !heading
	}
	if len(nonempty) == 2 {
		_, setext := setextHeadingLevel(nonempty[1])
		return !setext
	}
	return len(nonempty) > 0
}

func stripMarkdownCollectorEnvelope(content string) string {
	lines := strings.Split(content, "\n")
	if len(lines) < 4 {
		return content
	}
	metadataSeen := false
	delimiter := -1
	for index := 1; index < min(len(lines), 16); index++ {
		line := strings.TrimSpace(lines[index])
		if strings.HasPrefix(line, "- 来源：") || strings.HasPrefix(strings.ToLower(line), "- source:") || strings.HasPrefix(line, "- 抓取时间：") {
			metadataSeen = true
		}
		if metadataSeen && (line == "---" || line == "***") {
			delimiter = index
			break
		}
	}
	if delimiter < 0 {
		return content
	}
	bodyStart := delimiter + 1
	firstHeadingLevel := 0
	for index := bodyStart; index < len(lines); index++ {
		if _, level, ok := markdownHeading(lines[index]); ok {
			bodyStart = index
			firstHeadingLevel = level
			break
		}
	}
	bodyEnd := collectorFooterStart(lines, bodyStart)
	cleaned := make([]string, 0, bodyEnd-bodyStart+1)
	if firstHeadingLevel > 1 {
		cleaned = append(cleaned, lines[0], "")
	}
	cleaned = append(cleaned, lines[bodyStart:bodyEnd]...)
	return strings.Join(cleaned, "\n")
}

func collectorFooterStart(lines []string, bodyStart int) int {
	for index := bodyStart; index < len(lines); index++ {
		line := strings.TrimSpace(lines[index])
		lower := strings.ToLower(line)
		if line == "这份文档对您有帮助吗？" || lower == "was this page helpful?" {
			return index
		}
		if heading, _, ok := markdownHeading(line); ok && strings.EqualFold(heading, "On this page") && index >= bodyStart+(len(lines)-bodyStart)/2 {
			return index
		}
	}
	return len(lines)
}

func updateHeadingPath(path []string, heading string, level int) []string {
	if level < 1 {
		return path
	}
	if len(path) >= level {
		path = path[:level-1]
	} else {
		path = append([]string(nil), path...)
	}
	return append(path, heading)
}

func markdownHeading(line string) (string, int, bool) {
	trimmed := strings.TrimLeft(line, " \t")
	level := 0
	for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || (trimmed[level] != ' ' && trimmed[level] != '\t') {
		return "", 0, false
	}
	heading := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(trimmed[level:]), "#"))
	if heading == "" {
		return "", 0, false
	}
	return heading, level, true
}

func setextHeadingLevel(line string) (int, bool) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 3 {
		return 0, false
	}
	marker := trimmed[0]
	if marker != '=' && marker != '-' {
		return 0, false
	}
	for index := 1; index < len(trimmed); index++ {
		if trimmed[index] != marker {
			return 0, false
		}
	}
	if marker == '=' {
		return 1, true
	}
	return 2, true
}
