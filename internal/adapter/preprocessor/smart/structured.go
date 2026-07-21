package smart

import (
	"bufio"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/dengzii/hound/internal/domain"
	"golang.org/x/net/html"
)

var codeDeclarationPattern = regexp.MustCompile(`^(?:func\s+|type\s+|class\s+|def\s+|async\s+def\s+|function\s+|export\s+(?:default\s+)?(?:class|function|const|let|var)\s+|(?:pub\s+)?(?:fn|struct|enum|trait|impl)\s+|(?:public|private|protected|static|final|abstract|synchronized|native|\s)+\s*[A-Za-z_$][\w$<>, ?\[\]]*\s+[A-Za-z_$][\w$]*\s*\()`)

func extractJSON(content string) ([]domain.PreprocessedSection, error) {
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode JSON: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, err
	}
	sections := make([]domain.PreprocessedSection, 0, 8)
	appendValue := func(value any, metadata map[string]any) error {
		encoded, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		metadata["document_type"] = "json"
		sections = append(sections, domain.PreprocessedSection{Content: string(encoded), Metadata: metadata})
		return nil
	}
	switch typed := value.(type) {
	case []any:
		for index, item := range typed {
			if err := appendValue(item, map[string]any{"record_index": index}); err != nil {
				return nil, err
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if err := appendValue(map[string]any{key: typed[key]}, map[string]any{"json_key": key}); err != nil {
				return nil, err
			}
		}
	default:
		if err := appendValue(value, map[string]any{}); err != nil {
			return nil, err
		}
	}
	return sections, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("JSON contains multiple root values")
		}
		return fmt.Errorf("decode JSON: %w", err)
	}
	return nil
}

func extractJSONL(content string) ([]domain.PreprocessedSection, error) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 64<<10), int(defaultMaxExtractedBytes))
	sections := make([]domain.PreprocessedSection, 0, 32)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" {
			continue
		}
		var value any
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("decode JSONL line %d: %w", line, err)
		}
		if err := ensureJSONEOF(decoder); err != nil {
			return nil, fmt.Errorf("decode JSONL line %d: %w", line, err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		sections = append(sections, domain.PreprocessedSection{Content: string(encoded), Metadata: map[string]any{
			"document_type": "jsonl",
			"record_line":   line,
		}})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return sections, nil
}

func extractCSV(content string) ([]domain.PreprocessedSection, error) {
	reader := csv.NewReader(strings.NewReader(content))
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("decode CSV: %w", err)
	}
	if len(records) == 0 {
		return nil, nil
	}
	header := records[0]
	sections := make([]domain.PreprocessedSection, 0, max(0, len(records)-1))
	for rowIndex, record := range records[1:] {
		fields := make([]string, 0, len(record))
		for index, value := range record {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			name := fmt.Sprintf("column_%d", index+1)
			if index < len(header) && strings.TrimSpace(header[index]) != "" {
				name = strings.TrimSpace(header[index])
			}
			fields = append(fields, name+": "+value)
		}
		if len(fields) > 0 {
			sections = append(sections, domain.PreprocessedSection{Content: strings.Join(fields, "\n"), Metadata: map[string]any{
				"document_type": "csv",
				"csv_row":       rowIndex + 2,
			}})
		}
	}
	return sections, nil
}

func extractCode(content, filename string) ([]domain.PreprocessedSection, error) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	sections := make([]domain.PreprocessedSection, 0, 16)
	current := make([]string, 0, 32)
	symbol := "preamble"
	flush := func() {
		text := strings.TrimSpace(strings.Join(current, "\n"))
		if text != "" {
			sections = append(sections, domain.PreprocessedSection{Content: text, Metadata: map[string]any{
				"document_type": "code",
				"chunk_role":    "code",
				"symbol":        symbol,
				"language":      strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), "."),
			}})
		}
		current = nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if codeDeclarationPattern.MatchString(trimmed) && len(current) > 0 {
			flush()
			symbol = codeSymbol(trimmed)
		}
		current = append(current, line)
	}
	flush()
	return sections, nil
}

func codeSymbol(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "code"
	}
	for index, field := range fields {
		if field == "func" || field == "type" || field == "class" || field == "def" || field == "function" || field == "fn" || field == "struct" || field == "enum" || field == "trait" || field == "impl" {
			if index+1 < len(fields) {
				return strings.Trim(fields[index+1], "({[:")
			}
		}
	}
	return strings.Trim(fields[0], "({[:")
}

func extractHTML(content string) ([]domain.PreprocessedSection, error) {
	root, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("parse HTML: %w", err)
	}
	sections := make([]domain.PreprocessedSection, 0, 8)
	current := make([]string, 0, 16)
	heading := ""
	headingLevel := 0
	headingPath := []string(nil)
	flush := func() {
		text := strings.TrimSpace(strings.Join(current, "\n\n"))
		if text != "" {
			metadata := map[string]any{"document_type": "html"}
			if heading != "" {
				metadata["section"] = heading
				metadata["heading_level"] = headingLevel
				metadata["section_path"] = append([]string(nil), headingPath...)
			}
			sections = append(sections, domain.PreprocessedSection{Content: text, Metadata: metadata})
		}
		current = nil
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.ElementNode {
			name := strings.ToLower(node.Data)
			if htmlIgnoredElement(name) {
				return
			}
			if len(name) == 2 && name[0] == 'h' && name[1] >= '1' && name[1] <= '6' {
				text := htmlNodeText(node)
				if text != "" {
					flush()
					heading = text
					headingLevel = int(name[1] - '0')
					headingPath = updateHeadingPath(headingPath, heading, headingLevel)
					current = append(current, text)
				}
				return
			}
			if htmlContentElement(name) {
				if text := htmlNodeText(node); text != "" {
					current = append(current, text)
				}
				return
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	flush()
	return sections, nil
}

func htmlIgnoredElement(name string) bool {
	switch name {
	case "script", "style", "nav", "header", "footer", "aside", "form", "noscript", "svg":
		return true
	default:
		return false
	}
}

func htmlContentElement(name string) bool {
	switch name {
	case "p", "li", "pre", "blockquote", "dt", "dd", "figcaption", "tr":
		return true
	default:
		return false
	}
}

func htmlNodeText(node *html.Node) string {
	parts := make([]string, 0, 4)
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		if current.Type == html.ElementNode && htmlIgnoredElement(strings.ToLower(current.Data)) {
			return
		}
		if current.Type == html.TextNode {
			if text := strings.Join(strings.Fields(current.Data), " "); text != "" {
				parts = append(parts, text)
			}
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return strings.TrimSpace(strings.Join(parts, " "))
}

func isCodeExtension(extension string) bool {
	switch strings.ToLower(extension) {
	case ".go", ".py", ".js", ".jsx", ".ts", ".tsx", ".rs", ".java", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".rb", ".php", ".swift", ".kt", ".kts", ".scala", ".sh", ".ps1":
		return true
	default:
		return false
	}
}

func looksLikeSourceCode(prefix string) bool {
	lines := strings.Split(prefix, "\n")
	score := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "import ") || strings.HasPrefix(trimmed, "from ") || strings.HasPrefix(trimmed, "package ") || codeDeclarationPattern.MatchString(trimmed) {
			score++
		}
	}
	return score >= 3
}
