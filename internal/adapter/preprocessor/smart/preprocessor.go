package smart

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/dengzii/hound/internal/domain"
	"github.com/dengzii/hound/internal/ports"
)

const defaultMaxExtractedBytes int64 = 32 << 20

type Config struct {
	MaxExtractedBytes int64
	PDFTextCommand    []string
	OCRCommand        []string
	LegacyDOCCommand  []string
}

type Preprocessor struct {
	config Config
}

var _ ports.Preprocessor = (*Preprocessor)(nil)

func New(config Config) *Preprocessor {
	config.PDFTextCommand = append([]string(nil), config.PDFTextCommand...)
	config.OCRCommand = append([]string(nil), config.OCRCommand...)
	config.LegacyDOCCommand = append([]string(nil), config.LegacyDOCCommand...)
	return &Preprocessor{config: config}
}

func (preprocessor *Preprocessor) Preprocess(ctx context.Context, document domain.Document, options domain.PreprocessingOptions) (domain.PreprocessedDocument, error) {
	reader := strings.NewReader(document.Content)
	return preprocessor.PreprocessReader(ctx, document, reader, int64(reader.Len()), options)
}

func (preprocessor *Preprocessor) PreprocessReader(ctx context.Context, document domain.Document, source io.ReaderAt, contentSize int64, options domain.PreprocessingOptions) (domain.PreprocessedDocument, error) {
	if err := ctx.Err(); err != nil {
		return domain.PreprocessedDocument{}, err
	}
	if source == nil || contentSize <= 0 {
		return domain.PreprocessedDocument{}, fmt.Errorf("%w: document content must not be empty", domain.ErrInvalidArgument)
	}

	strategy, err := resolveStrategy(document, options.Strategy, source, contentSize)
	if err != nil {
		return domain.PreprocessedDocument{}, err
	}
	var sections []domain.PreprocessedSection
	if strategy == "legal" {
		sourceStrategy, detectErr := detectStrategy(document, source, contentSize)
		if detectErr != nil {
			return domain.PreprocessedDocument{}, detectErr
		}
		sections, err = preprocessor.extractSections(ctx, document, source, contentSize, sourceStrategy)
		if err == nil {
			sections = normalizeSections(sections, sourceStrategy)
			sections = extractLegalSections(sections)
		}
	} else {
		sections, err = preprocessor.extractSections(ctx, document, source, contentSize, strategy)
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.PreprocessedDocument{}, ctxErr
		}
		return domain.PreprocessedDocument{}, fmt.Errorf("%w: preprocess %s document: %v", domain.ErrInvalidArgument, strategy, err)
	}

	sections = normalizeSections(sections, strategy)
	if len(sections) == 0 {
		return domain.PreprocessedDocument{}, fmt.Errorf("%w: %s document contains no extractable text", domain.ErrInvalidArgument, strategy)
	}
	return domain.PreprocessedDocument{Document: document, Strategy: strategy, Sections: sections}, nil
}

func (preprocessor *Preprocessor) extractSections(ctx context.Context, document domain.Document, source io.ReaderAt, contentSize int64, strategy string) ([]domain.PreprocessedSection, error) {
	var sections []domain.PreprocessedSection
	var err error
	switch strategy {
	case "plain", "text":
		var content string
		content, err = preprocessor.readTextContent(ctx, source, contentSize)
		if err == nil {
			sections = []domain.PreprocessedSection{{Content: content, Metadata: map[string]any{"document_type": "text"}}}
		}
	case "markdown":
		var content string
		content, err = preprocessor.readTextContent(ctx, source, contentSize)
		if err == nil {
			sections, err = extractMarkdown(content)
		}
	case "wikipedia":
		var content string
		content, err = preprocessor.readTextContent(ctx, source, contentSize)
		if err == nil {
			sections, err = extractWikipedia(content, document.Title)
		}
	case "json", "jsonl", "csv", "code", "html":
		var content string
		content, err = preprocessor.readTextContent(ctx, source, contentSize)
		if err == nil {
			switch strategy {
			case "json":
				sections, err = extractJSON(content)
			case "jsonl":
				sections, err = extractJSONL(content)
			case "csv":
				sections, err = extractCSV(content)
			case "code":
				sections, err = extractCode(content, documentFilename(document))
			case "html":
				sections, err = extractHTML(content)
			}
		}
	case "pdf":
		sections, err = preprocessor.extractPDF(ctx, source, contentSize)
	case "word":
		sections, err = preprocessor.extractWord(ctx, source, contentSize, documentFilename(document))
	case "xml":
		if contentSize > preprocessor.maxExtractedBytes() {
			return nil, fmt.Errorf("document exceeds the %d-byte extraction limit", preprocessor.maxExtractedBytes())
		}
		sections, err = extractXML(ctx, io.NewSectionReader(source, 0, contentSize))
	default:
		return nil, fmt.Errorf("unsupported preprocessing strategy %q", strategy)
	}
	return sections, err
}

func normalizeSections(sections []domain.PreprocessedSection, strategy string) []domain.PreprocessedSection {
	normalized := make([]domain.PreprocessedSection, 0, len(sections))
	for _, section := range sections {
		content := section.Content
		if strategy != "plain" {
			content = normalizeExtractedText(content)
		}
		if strings.TrimSpace(content) == "" {
			continue
		}
		metadata := section.Metadata
		if metadata == nil {
			metadata = make(map[string]any, 3)
		}
		metadata["preprocessing_strategy"] = strategy
		metadata["offset_basis"] = "preprocessed_text"
		section.Content = content
		section.Metadata = metadata
		normalized = append(normalized, section)
	}
	return normalized
}

func normalizeExtractedText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = strings.ReplaceAll(value, "\x00", "")
	return strings.TrimSpace(value)
}

func (preprocessor *Preprocessor) maxExtractedBytes() int64 {
	if preprocessor.config.MaxExtractedBytes > 0 {
		return preprocessor.config.MaxExtractedBytes
	}
	return defaultMaxExtractedBytes
}

func (preprocessor *Preprocessor) readTextContent(ctx context.Context, source io.ReaderAt, contentSize int64) (string, error) {
	if contentSize > preprocessor.maxExtractedBytes() {
		return "", fmt.Errorf("%w: document exceeds the %d-byte extraction limit", domain.ErrInvalidArgument, preprocessor.maxExtractedBytes())
	}
	reader := io.NewSectionReader(source, 0, contentSize)
	buffer := make([]byte, 64<<10)
	var content strings.Builder
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		read, err := reader.Read(buffer)
		if read > 0 {
			_, _ = content.Write(buffer[:read])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read document content: %w", err)
		}
	}
	value := content.String()
	if !utf8.ValidString(value) {
		return "", fmt.Errorf("content must be valid UTF-8")
	}
	return value, nil
}

func resolveStrategy(document domain.Document, requested string, source io.ReaderAt, contentSize int64) (string, error) {
	strategy := strings.ToLower(strings.TrimSpace(requested))
	switch strategy {
	case "", "auto":
		return detectStrategy(document, source, contentSize)
	case "plain", "text", "markdown", "pdf", "word", "xml", "wikipedia", "legal", "json", "jsonl", "csv", "code", "html":
		return strategy, nil
	case "docx":
		return "word", nil
	default:
		return "", fmt.Errorf("%w: unsupported preprocessing strategy %q", domain.ErrInvalidArgument, requested)
	}
}

func detectStrategy(document domain.Document, source io.ReaderAt, contentSize int64) (string, error) {
	mediaType := normalizedMediaType(document.MIMEType)
	extension := strings.ToLower(filepath.Ext(documentFilename(document)))
	prefix := make([]byte, min(contentSize, 4096))
	read, err := source.ReadAt(prefix, 0)
	if err != nil && err != io.EOF {
		return "", fmt.Errorf("read document signature: %w", err)
	}
	prefix = prefix[:read]
	trimmed := bytes.TrimSpace(prefix)

	if mediaType == "application/pdf" || extension == ".pdf" || bytes.HasPrefix(trimmed, []byte("%PDF-")) {
		return "pdf", nil
	}
	if isWordMediaType(mediaType) || extension == ".docx" || extension == ".docm" || extension == ".doc" {
		return "word", nil
	}
	if isXMLMediaType(mediaType) || extension == ".xml" || extension == ".xsd" || extension == ".xsl" || extension == ".xslt" {
		return "xml", nil
	}
	if mediaType == "application/json" || extension == ".json" {
		return "json", nil
	}
	if extension == ".jsonl" || mediaType == "application/x-ndjson" {
		return "jsonl", nil
	}
	if extension == ".csv" || mediaType == "text/csv" {
		return "csv", nil
	}
	if extension == ".html" || extension == ".htm" || mediaType == "text/html" {
		return "html", nil
	}
	if isCodeExtension(extension) {
		return "code", nil
	}
	if mediaType == "text/markdown" || mediaType == "text/x-markdown" || extension == ".md" || extension == ".markdown" {
		return "markdown", nil
	}
	if utf8.Valid(prefix) {
		if bytes.HasPrefix(trimmed, []byte("<?xml")) {
			return "xml", nil
		}
		if looksLikeSourceCode(string(prefix)) {
			return "code", nil
		}
		return "text", nil
	}

	label := mediaType
	if label == "" {
		label = extension
	}
	if label == "" {
		label = "unknown binary"
	}
	return "", fmt.Errorf("%w: unsupported document type %q", domain.ErrInvalidArgument, label)
}

func normalizedMediaType(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return strings.ToLower(value)
	}
	return strings.ToLower(mediaType)
}

func isWordMediaType(mediaType string) bool {
	switch mediaType {
	case "application/msword",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.ms-word.document.macroenabled.12":
		return true
	default:
		return false
	}
}

func isXMLMediaType(mediaType string) bool {
	return mediaType == "application/xml" || mediaType == "text/xml" || strings.HasSuffix(mediaType, "+xml")
}

func documentFilename(document domain.Document) string {
	if document.Source != nil {
		if filename := strings.TrimSpace(document.Source.Filename); filename != "" {
			return filepath.Base(filename)
		}
		if path := strings.TrimSpace(document.Source.Path); path != "" {
			return filepath.Base(path)
		}
	}
	if title := strings.TrimSpace(document.Title); title != "" {
		return filepath.Base(title)
	}
	if parsed, err := url.Parse(strings.TrimSpace(document.URI)); err == nil {
		return filepath.Base(parsed.Path)
	}
	return ""
}
