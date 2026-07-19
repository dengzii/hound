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
	lines := strings.Split(content, "\n")

	sections := make([]domain.PreprocessedSection, 0, 8)
	current := make([]string, 0, 16)
	currentHeading := ""
	currentLevel := 0
	inFence := false
	flush := func() {
		text := strings.TrimSpace(strings.Join(current, "\n"))
		if text == "" {
			current = current[:0]
			return
		}
		metadata := map[string]any{"document_type": "markdown"}
		if currentHeading != "" {
			metadata["section"] = currentHeading
			metadata["heading_level"] = currentLevel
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
				current = append(current, line)
				continue
			}
			if index+1 < len(lines) && strings.TrimSpace(line) != "" {
				if level, ok := setextHeadingLevel(lines[index+1]); ok {
					flush()
					currentHeading = strings.TrimSpace(line)
					currentLevel = level
					current = append(current, line, lines[index+1])
					index++
					continue
				}
			}
		}
		current = append(current, line)
	}
	flush()
	return sections, nil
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
