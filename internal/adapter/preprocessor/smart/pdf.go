package smart

import (
	"context"
	"fmt"
	"io"
	"strings"

	pdfreader "github.com/ledongthuc/pdf"

	"github.com/dengzii/hound/internal/domain"
)

func (preprocessor *Preprocessor) extractPDF(ctx context.Context, source io.ReaderAt, contentSize int64) (sections []domain.PreprocessedSection, err error) {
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
		text, err := page.GetPlainText(nil)
		if err != nil {
			return nil, fmt.Errorf("extract page %d: %w", pageNumber, err)
		}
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
				"document_type": "pdf",
				"page":          pageNumber,
				"page_count":    pageCount,
			},
		})
	}
	if len(sections) == 0 {
		return nil, fmt.Errorf("PDF has no extractable text; scanned PDFs require OCR before ingestion")
	}
	return sections, nil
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
