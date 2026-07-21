package smart

import (
	"context"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	pdfreader "github.com/ledongthuc/pdf"

	"github.com/dengzii/hound/internal/domain"
)

var (
	pdfGazetteFooterPattern = regexp.MustCompile(`\s*(?:[—–-]\s*[0-9０-９]{1,8}\s*[—–-]\s*)?全国人民代表大会常务委员会公报\s*[0-9０-９]{4}\s*[·.．]\s*[0-9０-９]+\s*$`)
	pdfDecoratedPagePattern = regexp.MustCompile(`\s*[—–-]\s*[0-9０-９]{1,8}\s*[—–-]\s*$`)
)

type pdfTextQuality struct {
	Runes           int
	Whitespace      int
	Latin           int
	Replacements    int
	LongestLatinRun int
	Reasons         []string
	Warnings        []string
}

func (quality pdfTextQuality) low() bool {
	return len(quality.Reasons) > 0
}

func (quality pdfTextQuality) degraded() bool {
	return len(quality.Warnings) > 0
}

func (preprocessor *Preprocessor) extractPDF(ctx context.Context, source io.ReaderAt, contentSize int64) ([]domain.PreprocessedSection, error) {
	nativeSections, nativeErr := preprocessor.extractNativePDF(ctx, source, contentSize)
	if nativeErr == nil && len(nativeSections) > 0 {
		quality := analyzePDFTextQuality(nativeSections)
		annotatePDFTextQuality(nativeSections, quality, "native_layout")
		if !quality.low() {
			return nativeSections, nil
		}
	}

	var fallbackErr error
	if len(preprocessor.config.PDFTextCommand) > 0 {
		content, err := preprocessor.runExternalTextCommand(ctx, preprocessor.config.PDFTextCommand, source, contentSize, ".pdf")
		if err == nil {
			sections := cleanRepeatedPDFMargins(externalTextSections(content, "pdf", "external_pdf_text"))
			quality := analyzePDFTextQuality(sections)
			annotatePDFTextQuality(sections, quality, "external_pdf_text")
			if len(sections) > 0 && !quality.low() {
				return sections, nil
			}
			fallbackErr = lowPDFTextQualityError(quality)
		} else {
			fallbackErr = fmt.Errorf("external PDF text extraction: %w", err)
		}
	}

	if len(preprocessor.config.OCRCommand) > 0 {
		content, err := preprocessor.runExternalTextCommand(ctx, preprocessor.config.OCRCommand, source, contentSize, ".pdf")
		if err == nil {
			sections := cleanRepeatedPDFMargins(externalTextSections(content, "pdf", "external_ocr"))
			quality := analyzePDFTextQuality(sections)
			annotatePDFTextQuality(sections, quality, "external_ocr")
			if len(sections) > 0 && !quality.low() {
				return sections, nil
			}
			fallbackErr = lowPDFTextQualityError(quality)
		} else {
			fallbackErr = fmt.Errorf("OCR extraction: %w", err)
		}
	}

	if nativeErr != nil {
		if fallbackErr != nil {
			return nil, fmt.Errorf("native PDF extraction failed (%v); fallback failed: %w", nativeErr, fallbackErr)
		}
		return nil, nativeErr
	}
	if len(nativeSections) == 0 {
		if fallbackErr != nil {
			return nil, fmt.Errorf("PDF has no extractable text; fallback failed: %w", fallbackErr)
		}
		return nil, fmt.Errorf("PDF has no extractable text; scanned PDFs require OCR before ingestion")
	}
	quality := analyzePDFTextQuality(nativeSections)
	if fallbackErr != nil {
		return nil, fmt.Errorf("%w; fallback failed: %v", lowPDFTextQualityError(quality), fallbackErr)
	}
	return nil, lowPDFTextQualityError(quality)
}

func (preprocessor *Preprocessor) extractNativePDF(ctx context.Context, source io.ReaderAt, contentSize int64) (sections []domain.PreprocessedSection, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			sections = nil
			err = fmt.Errorf("invalid PDF structure: %v", recovered)
		}
	}()

	reader, err := pdfreader.NewReader(source, contentSize)
	if err != nil {
		return nil, fmt.Errorf("open PDF: %w", err)
	}
	pageCount := reader.NumPage()
	if pageCount <= 0 {
		return nil, fmt.Errorf("PDF contains no pages")
	}

	sections = make([]domain.PreprocessedSection, 0, pageCount)
	extractedBytes := int64(0)
	for pageNumber := 1; pageNumber <= pageCount; pageNumber++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page := reader.Page(pageNumber)
		if page.V.IsNull() {
			continue
		}
		text := layoutPDFText(page.Content().Text)
		text = normalizePDFText(text)
		if text == "" {
			continue
		}
		extractedBytes += int64(len(text))
		if extractedBytes > preprocessor.maxExtractedBytes() {
			return nil, fmt.Errorf("extracted text exceeds the %d-byte limit", preprocessor.maxExtractedBytes())
		}
		sections = append(sections, domain.PreprocessedSection{
			Content: text,
			Metadata: map[string]any{
				"document_type":  "pdf",
				"page":           pageNumber,
				"page_count":     pageCount,
				"text_extractor": "native_layout",
			},
		})
	}
	return cleanRepeatedPDFMargins(sections), nil
}

type pdfTextRow struct {
	y        float64
	fontSize float64
	parts    []pdfreader.Text
}

func layoutPDFText(fragments []pdfreader.Text) string {
	fragments = append([]pdfreader.Text(nil), fragments...)
	sort.SliceStable(fragments, func(left, right int) bool {
		if fragments[left].Y == fragments[right].Y {
			return fragments[left].X < fragments[right].X
		}
		return fragments[left].Y > fragments[right].Y
	})
	rows := make([]pdfTextRow, 0, 32)
	for _, fragment := range fragments {
		if strings.TrimSpace(fragment.S) == "" {
			continue
		}
		if len(rows) == 0 || math.Abs(rows[len(rows)-1].y-fragment.Y) > pdfRowTolerance(rows[len(rows)-1].fontSize, fragment.FontSize) {
			rows = append(rows, pdfTextRow{y: fragment.Y, fontSize: fragment.FontSize, parts: []pdfreader.Text{fragment}})
			continue
		}
		row := &rows[len(rows)-1]
		row.parts = append(row.parts, fragment)
		if fragment.FontSize > row.fontSize {
			row.fontSize = fragment.FontSize
		}
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		sort.SliceStable(row.parts, func(left, right int) bool { return row.parts[left].X < row.parts[right].X })
		if line := joinPDFTextRow(row.parts); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func pdfRowTolerance(leftFontSize float64, rightFontSize float64) float64 {
	fontSize := leftFontSize
	if fontSize <= 0 || (rightFontSize > 0 && rightFontSize < fontSize) {
		fontSize = rightFontSize
	}
	if fontSize <= 0 {
		return 1.5
	}
	return math.Max(1.5, fontSize*0.2)
}

func joinPDFTextRow(parts []pdfreader.Text) string {
	var result strings.Builder
	previousEnd := 0.0
	previousFontSize := 0.0
	previousRune := rune(0)
	for _, part := range parts {
		value := strings.Join(strings.Fields(part.S), " ")
		if value == "" {
			continue
		}
		if result.Len() > 0 {
			gap := part.X - previousEnd
			threshold := math.Max(0.75, math.Min(positiveFontSize(previousFontSize), positiveFontSize(part.FontSize))*0.12)
			if gap > threshold && needsPDFWordSpace(previousRune, firstRune(value)) {
				result.WriteByte(' ')
			}
		}
		result.WriteString(value)
		previousRune = lastRune(value)
		previousEnd = part.X + pdfTextWidth(part, value)
		previousFontSize = part.FontSize
	}
	return strings.TrimSpace(result.String())
}

func positiveFontSize(value float64) float64 {
	if value > 0 {
		return value
	}
	return 10
}

func pdfTextWidth(part pdfreader.Text, value string) float64 {
	if part.W > 0 {
		return part.W
	}
	return positiveFontSize(part.FontSize) * 0.5 * float64(max(1, utf8.RuneCountInString(value)))
}

func needsPDFWordSpace(left rune, right rune) bool {
	return isLatinWordRune(left) && isLatinWordRune(right)
}

func firstRune(value string) rune {
	current, _ := utf8.DecodeRuneInString(value)
	return current
}

func lastRune(value string) rune {
	current, _ := utf8.DecodeLastRuneInString(value)
	return current
}

func isLatinWordRune(value rune) bool {
	return unicode.Is(unicode.Latin, value) || unicode.IsDigit(value)
}

func analyzePDFTextQuality(sections []domain.PreprocessedSection) pdfTextQuality {
	quality := pdfTextQuality{}
	latinRun := 0
	for _, section := range sections {
		for _, current := range section.Content {
			quality.Runes++
			if unicode.IsSpace(current) {
				quality.Whitespace++
			}
			if current == unicode.ReplacementChar {
				quality.Replacements++
			}
			if isLatinWordRune(current) {
				quality.Latin++
				latinRun++
				if latinRun > quality.LongestLatinRun {
					quality.LongestLatinRun = latinRun
				}
			} else {
				latinRun = 0
			}
		}
		latinRun = 0
	}
	if quality.Runes == 0 {
		return quality
	}
	whitespaceRatio := float64(quality.Whitespace) / float64(quality.Runes)
	replacementRatio := float64(quality.Replacements) / float64(quality.Runes)
	if quality.Latin >= 160 && quality.LongestLatinRun >= 80 && whitespaceRatio < 0.015 {
		quality.Reasons = append(quality.Reasons, "concatenated_latin_text")
	}
	if quality.Latin >= 400 && quality.LongestLatinRun >= 48 && whitespaceRatio < 0.004 {
		quality.Reasons = append(quality.Reasons, "low_whitespace")
	}
	if quality.Replacements >= 3 && (replacementRatio >= 0.1 || (replacementRatio >= 0.02 && whitespaceRatio < 0.03)) {
		quality.Reasons = append(quality.Reasons, "replacement_characters")
	} else if quality.Replacements >= 3 && replacementRatio >= 0.002 {
		quality.Warnings = append(quality.Warnings, "replacement_characters")
	}
	return quality
}

func annotatePDFTextQuality(sections []domain.PreprocessedSection, quality pdfTextQuality, extractor string) {
	label := "good"
	if quality.low() {
		label = "low"
	} else if quality.degraded() {
		label = "degraded"
	}
	whitespaceRatio := 0.0
	if quality.Runes > 0 {
		whitespaceRatio = float64(quality.Whitespace) / float64(quality.Runes)
	}
	for index := range sections {
		if sections[index].Metadata == nil {
			sections[index].Metadata = make(map[string]any, 6)
		}
		sections[index].Metadata["text_extractor"] = extractor
		sections[index].Metadata["text_quality"] = label
		sections[index].Metadata["text_quality_whitespace_ratio"] = whitespaceRatio
		sections[index].Metadata["text_quality_replacement_count"] = quality.Replacements
		sections[index].Metadata["text_quality_longest_latin_run"] = quality.LongestLatinRun
		if quality.low() {
			sections[index].Metadata["text_quality_reasons"] = append([]string(nil), quality.Reasons...)
		}
		if quality.degraded() {
			sections[index].Metadata["text_quality_warnings"] = append([]string(nil), quality.Warnings...)
		}
	}
}

func lowPDFTextQualityError(quality pdfTextQuality) error {
	reasons := strings.Join(quality.Reasons, ", ")
	if reasons == "" {
		reasons = "no usable text"
	}
	whitespaceRatio := 0.0
	if quality.Runes > 0 {
		whitespaceRatio = float64(quality.Whitespace) / float64(quality.Runes)
	}
	return fmt.Errorf(
		"PDF text extraction quality is too low (%s; runes=%d replacements=%d whitespace_ratio=%.4f longest_latin_run=%d); configure preprocessing.pdf_text_command or preprocessing.ocr_command",
		reasons, quality.Runes, quality.Replacements, whitespaceRatio, quality.LongestLatinRun,
	)
}

func cleanRepeatedPDFMargins(sections []domain.PreprocessedSection) []domain.PreprocessedSection {
	for index := range sections {
		content := pdfGazetteFooterPattern.ReplaceAllString(sections[index].Content, "")
		content = pdfDecoratedPagePattern.ReplaceAllString(content, "")
		sections[index].Content = strings.TrimSpace(content)
	}
	if len(sections) < 3 {
		return sections
	}
	firstCounts := make(map[string]int)
	lastCounts := make(map[string]int)
	for _, section := range sections {
		lines := nonemptyPDFLines(section.Content)
		if len(lines) < 3 {
			continue
		}
		firstCounts[lines[0]]++
		lastCounts[lines[len(lines)-1]]++
	}
	threshold := max(3, (len(sections)+1)/2)
	for index := range sections {
		lines := strings.Split(sections[index].Content, "\n")
		for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
			lines = lines[1:]
		}
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) >= 3 && firstCounts[strings.TrimSpace(lines[0])] >= threshold {
			lines = lines[1:]
		}
		if len(lines) > 0 {
			last := strings.TrimSpace(lines[len(lines)-1])
			if lastCounts[last] >= threshold || isPDFPageNumber(last) {
				lines = lines[:len(lines)-1]
			}
		}
		sections[index].Content = strings.TrimSpace(strings.Join(lines, "\n"))
	}
	return sections
}

func nonemptyPDFLines(content string) []string {
	result := make([]string, 0, 8)
	for _, line := range strings.Split(content, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			result = append(result, line)
		}
	}
	return result
}

func isPDFPageNumber(value string) bool {
	value = strings.TrimSpace(strings.Trim(value, "-—– "))
	if strings.HasPrefix(value, "第") && strings.HasSuffix(value, "页") {
		value = strings.TrimSuffix(strings.TrimPrefix(value, "第"), "页")
	}
	if value == "" || len([]rune(value)) > 8 {
		return false
	}
	for _, current := range value {
		if (current < '0' || current > '9') && (current < '０' || current > '９') {
			return false
		}
	}
	return true
}

func normalizePDFText(value string) string {
	value = normalizeExtractedText(value)
	lines := strings.Split(value, "\n")
	normalized := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			if len(normalized) > 0 && !blank {
				normalized = append(normalized, "")
			}
			blank = true
			continue
		}
		normalized = append(normalized, line)
		blank = false
	}
	return strings.TrimSpace(strings.Join(normalized, "\n"))
}
