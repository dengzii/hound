package smart

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dengzii/hound/internal/domain"
)

const (
	wordprocessingNamespace       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	strictWordprocessingNamespace = "http://purl.oclc.org/ooxml/wordprocessingml/main"
)

type wordBlock struct {
	Text         string
	Heading      string
	HeadingLevel int
	TableRow     int
	TableCell    int
}

type wordParagraph struct {
	text         strings.Builder
	style        string
	outlineLevel int
	insideTable  bool
	tableRow     int
	tableCell    int
}

func (preprocessor *Preprocessor) extractWord(ctx context.Context, source io.ReaderAt, contentSize int64, filename string) ([]domain.PreprocessedSection, error) {
	prefix := make([]byte, min(contentSize, 8))
	read, readErr := source.ReadAt(prefix, 0)
	if readErr != nil && readErr != io.EOF {
		return nil, fmt.Errorf("read Word signature: %w", readErr)
	}
	prefix = prefix[:read]
	if strings.EqualFold(filepath.Ext(filename), ".doc") || bytes.HasPrefix(prefix, []byte{0xd0, 0xcf, 0x11, 0xe0}) {
		if len(preprocessor.config.LegacyDOCCommand) > 0 {
			content, err := preprocessor.runExternalTextCommand(ctx, preprocessor.config.LegacyDOCCommand, source, contentSize, ".doc")
			if err != nil {
				return nil, fmt.Errorf("convert legacy .doc: %w", err)
			}
			sections := externalTextSections(content, "word", "external_legacy_doc")
			if len(sections) == 0 {
				return nil, fmt.Errorf("legacy .doc conversion produced no text")
			}
			return sections, nil
		}
		return nil, fmt.Errorf("legacy .doc files are not supported; convert the document to DOCX")
	}

	archive, err := zip.NewReader(source, contentSize)
	if err != nil {
		return nil, fmt.Errorf("open DOCX archive: %w", err)
	}
	styles := map[string]int(nil)
	stylesReader, found, err := openDOCXPart(archive, "word/styles.xml", preprocessor.maxExtractedBytes())
	if err != nil {
		return nil, err
	}
	if found {
		limited := &io.LimitedReader{R: stylesReader, N: preprocessor.maxExtractedBytes() + 1}
		styles, err = parseWordStyles(ctx, limited)
		closeErr := stylesReader.Close()
		if err != nil {
			return nil, fmt.Errorf("decode word/styles.xml: %w", err)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close word/styles.xml: %w", closeErr)
		}
		if limited.N <= 0 {
			return nil, fmt.Errorf("DOCX part word/styles.xml exceeds the %d-byte extraction limit", preprocessor.maxExtractedBytes())
		}
	}
	documentReader, found, err := openDOCXPart(archive, "word/document.xml", preprocessor.maxExtractedBytes())
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("DOCX archive does not contain word/document.xml")
	}
	limited := &io.LimitedReader{R: documentReader, N: preprocessor.maxExtractedBytes() + 1}
	blocks, err := parseWordDocument(ctx, limited, styles)
	closeErr := documentReader.Close()
	if err != nil {
		return nil, fmt.Errorf("decode word/document.xml: %w", err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close word/document.xml: %w", closeErr)
	}
	if limited.N <= 0 {
		return nil, fmt.Errorf("DOCX part word/document.xml exceeds the %d-byte extraction limit", preprocessor.maxExtractedBytes())
	}
	return buildWordSections(blocks), nil
}

func openDOCXPart(archive *zip.Reader, name string, limit int64) (io.ReadCloser, bool, error) {
	for _, file := range archive.File {
		if !strings.EqualFold(filepath.ToSlash(file.Name), name) {
			continue
		}
		if file.UncompressedSize64 > uint64(limit) {
			return nil, false, fmt.Errorf("DOCX part %s exceeds the %d-byte extraction limit", name, limit)
		}
		reader, err := file.Open()
		if err != nil {
			return nil, false, fmt.Errorf("open %s: %w", name, err)
		}
		return reader, true, nil
	}
	return nil, false, nil
}

func parseWordDocument(ctx context.Context, source io.Reader, styles map[string]int) ([]wordBlock, error) {
	decoder := xml.NewDecoder(source)
	decoder.Strict = true
	blocks := make([]wordBlock, 0, 32)
	var paragraph *wordParagraph
	inText := false
	tableDepth := 0
	tableRow := 0
	tableCell := 0

	for tokenIndex := 0; ; tokenIndex++ {
		if tokenIndex%128 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if !isWordprocessingElement(value.Name) {
				continue
			}
			switch value.Name.Local {
			case "tbl":
				tableDepth++
			case "tr":
				if tableDepth == 1 {
					tableRow++
					tableCell = 0
				}
			case "tc":
				if tableDepth == 1 {
					tableCell++
				}
			case "p":
				paragraph = &wordParagraph{
					outlineLevel: -1,
					insideTable:  tableDepth > 0,
					tableRow:     tableRow,
					tableCell:    tableCell,
				}
			case "pStyle":
				if paragraph != nil {
					paragraph.style = wordAttribute(value.Attr, "val")
				}
			case "outlineLvl":
				if paragraph != nil {
					if level, parseErr := strconv.Atoi(wordAttribute(value.Attr, "val")); parseErr == nil {
						paragraph.outlineLevel = level
					}
				}
			case "t":
				inText = paragraph != nil
			case "tab":
				if paragraph != nil {
					paragraph.text.WriteRune('\t')
				}
			case "br", "cr":
				if paragraph != nil {
					paragraph.text.WriteRune('\n')
				}
			}
		case xml.CharData:
			if inText && paragraph != nil {
				paragraph.text.Write([]byte(value))
			}
		case xml.EndElement:
			if !isWordprocessingElement(value.Name) {
				continue
			}
			switch value.Name.Local {
			case "t":
				inText = false
			case "p":
				if paragraph != nil {
					if block, ok := paragraph.wordBlock(styles); ok {
						blocks = append(blocks, block)
					}
				}
				paragraph = nil
				inText = false
			case "tbl":
				if tableDepth > 0 {
					tableDepth--
				}
			}
		}
	}
	return blocks, nil
}

func (paragraph *wordParagraph) wordBlock(styles map[string]int) (wordBlock, bool) {
	text := normalizeInlineText(paragraph.text.String())
	if text == "" {
		return wordBlock{}, false
	}
	headingLevel := wordHeadingLevel(paragraph.style, paragraph.outlineLevel, styles)
	block := wordBlock{Text: text}
	if headingLevel > 0 && !paragraph.insideTable {
		block.Heading = text
		block.HeadingLevel = headingLevel
	}
	if paragraph.insideTable {
		block.TableRow = paragraph.tableRow
		block.TableCell = paragraph.tableCell
	}
	return block, true
}

func wordAttribute(attributes []xml.Attr, localName string) string {
	for _, attribute := range attributes {
		if attribute.Name.Local == localName {
			return strings.TrimSpace(attribute.Value)
		}
	}
	return ""
}

func wordHeadingLevel(style string, outlineLevel int, styles map[string]int) int {
	if outlineLevel >= 0 && outlineLevel < 9 {
		return outlineLevel + 1
	}
	if level := styles[style]; level > 0 {
		return level
	}
	normalized := strings.ToLower(style)
	normalized = strings.NewReplacer(" ", "", "_", "", "-", "").Replace(normalized)
	if normalized == "title" {
		return 1
	}
	if !strings.HasPrefix(normalized, "heading") {
		return 0
	}
	level, err := strconv.Atoi(strings.TrimPrefix(normalized, "heading"))
	if err != nil || level < 1 || level > 9 {
		return 0
	}
	return level
}

func parseWordStyles(ctx context.Context, source io.Reader) (map[string]int, error) {
	decoder := xml.NewDecoder(source)
	decoder.Strict = true
	styles := make(map[string]int)
	styleID := ""
	styleName := ""
	outlineLevel := -1
	for tokenIndex := 0; ; tokenIndex++ {
		if tokenIndex%128 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if !isWordprocessingElement(value.Name) {
				continue
			}
			switch value.Name.Local {
			case "style":
				if styleType := wordAttribute(value.Attr, "type"); styleType == "" || styleType == "paragraph" {
					styleID = wordAttribute(value.Attr, "styleId")
					styleName = ""
					outlineLevel = -1
				} else {
					styleID = ""
				}
			case "name":
				if styleID != "" {
					styleName = wordAttribute(value.Attr, "val")
				}
			case "outlineLvl":
				if styleID != "" {
					if level, parseErr := strconv.Atoi(wordAttribute(value.Attr, "val")); parseErr == nil {
						outlineLevel = level
					}
				}
			}
		case xml.EndElement:
			if isWordprocessingElement(value.Name) && value.Name.Local == "style" && styleID != "" {
				if level := wordHeadingLevel(styleName, outlineLevel, nil); level > 0 {
					styles[styleID] = level
				}
				styleID = ""
			}
		}
	}
	return styles, nil
}

func isWordprocessingElement(name xml.Name) bool {
	return name.Space == "" || name.Space == wordprocessingNamespace || name.Space == strictWordprocessingNamespace
}

func buildWordSections(blocks []wordBlock) []domain.PreprocessedSection {
	lines := wordLines(blocks)
	sections := make([]domain.PreprocessedSection, 0, 8)
	current := make([]string, 0, 16)
	heading := ""
	headingLevel := 0
	headingPath := []string(nil)
	flush := func() {
		text := strings.TrimSpace(strings.Join(current, "\n\n"))
		if text == "" {
			current = current[:0]
			return
		}
		metadata := map[string]any{"document_type": "word"}
		if heading != "" {
			metadata["section"] = heading
			metadata["heading_level"] = headingLevel
			metadata["section_path"] = append([]string(nil), headingPath...)
		}
		sections = append(sections, domain.PreprocessedSection{Content: text, Metadata: metadata})
		current = nil
	}
	for _, block := range lines {
		if block.Heading != "" {
			flush()
			heading = block.Heading
			headingLevel = block.HeadingLevel
			headingPath = updateHeadingPath(headingPath, heading, headingLevel)
		}
		current = append(current, block.Text)
	}
	flush()
	return sections
}

func wordLines(blocks []wordBlock) []wordBlock {
	result := make([]wordBlock, 0, len(blocks))
	for index := 0; index < len(blocks); {
		block := blocks[index]
		if block.TableRow == 0 {
			result = append(result, block)
			index++
			continue
		}
		row := block.TableRow
		cells := make([]string, 0, 4)
		currentCell := 0
		cellParagraphs := make([]string, 0, 2)
		for index < len(blocks) && blocks[index].TableRow == row {
			item := blocks[index]
			if currentCell != 0 && item.TableCell != currentCell {
				cells = append(cells, strings.Join(cellParagraphs, " "))
				cellParagraphs = nil
			}
			currentCell = item.TableCell
			cellParagraphs = append(cellParagraphs, item.Text)
			index++
		}
		if len(cellParagraphs) > 0 {
			cells = append(cells, strings.Join(cellParagraphs, " "))
		}
		result = append(result, wordBlock{Text: strings.Join(cells, " | ")})
	}
	return result
}

func normalizeInlineText(value string) string {
	lines := strings.Split(normalizeExtractedText(value), "\n")
	for index := range lines {
		lines[index] = strings.Join(strings.Fields(lines[index]), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
