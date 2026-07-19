package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/parquet-go/parquet-go"

	chunkersmart "github.com/dengzii/hound/internal/adapter/chunker/smart"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	"github.com/dengzii/hound/internal/application"
	"github.com/dengzii/hound/internal/domain"
)

const wikipediaDatasetName = "wikipedia-monthly-zh"

type wikipediaRow struct {
	ID    *string `parquet:"id,optional"`
	URL   *string `parquet:"url,optional"`
	Title *string `parquet:"title,optional"`
	Text  *string `parquet:"text,optional"`
}

type inspectionReport struct {
	Source      string          `json:"source"`
	GeneratedAt time.Time       `json:"generated_at"`
	Options     reportOptions   `json:"options"`
	RowsRead    int64           `json:"rows_read"`
	RowsSkipped int64           `json:"rows_skipped"`
	Articles    []articleResult `json:"articles"`
}

type reportOptions struct {
	SkipRows     int64 `json:"skip_rows"`
	ArticleLimit int   `json:"article_limit"`
	MinimumChars int   `json:"minimum_article_characters"`
	ChunkSize    int   `json:"chunk_size"`
	Overlap      int   `json:"overlap"`
	ParentSize   int   `json:"parent_size"`
	Preview      int   `json:"preview"`
}

type articleResult struct {
	Row             int64           `json:"row"`
	ID              string          `json:"id"`
	Title           string          `json:"title,omitempty"`
	URL             string          `json:"url,omitempty"`
	InputCharacters int             `json:"input_characters"`
	Strategy        string          `json:"strategy"`
	Statistics      chunkStatistics `json:"statistics"`
	Sections        []sectionResult `json:"sections"`
	Parents         []parentResult  `json:"parents"`
	Chunks          []chunkResult   `json:"chunks"`
}

type chunkStatistics struct {
	SectionCount       int     `json:"section_count"`
	ParentCount        int     `json:"parent_count"`
	ChunkCount         int     `json:"chunk_count"`
	MinimumChunkChars  int     `json:"minimum_chunk_characters"`
	MaximumChunkChars  int     `json:"maximum_chunk_characters"`
	AverageChunkChars  float64 `json:"average_chunk_characters"`
	MaximumParentChars int     `json:"maximum_parent_characters"`
}

type sectionResult struct {
	Position   int            `json:"position"`
	Characters int            `json:"characters"`
	Preview    string         `json:"preview,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type parentResult struct {
	Position   int            `json:"position"`
	Start      int            `json:"start"`
	End        int            `json:"end"`
	Characters int            `json:"characters"`
	Preview    string         `json:"preview,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type chunkResult struct {
	Position       int            `json:"position"`
	ParentPosition int            `json:"parent_position"`
	Start          int            `json:"start"`
	End            int            `json:"end"`
	Characters     int            `json:"characters"`
	Preview        string         `json:"preview,omitempty"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

func inspect(ctx context.Context, config options, output io.Writer) error {
	path, source, cleanup, err := materializeSource(ctx, config)
	if err != nil {
		return err
	}
	defer cleanup()

	report, err := inspectParquet(ctx, path, source, config)
	if err != nil {
		return err
	}
	if config.json {
		encoder := json.NewEncoder(output)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(report); err != nil {
			return fmt.Errorf("encode inspection report: %w", err)
		}
		return nil
	}
	printTextReport(output, report)
	return nil
}

func materializeSource(ctx context.Context, config options) (string, string, func(), error) {
	source := strings.TrimSpace(config.source)
	if filepath.IsAbs(source) {
		return localSource(source)
	}
	parsed, err := url.Parse(source)
	if err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") {
		path, err := downloadSource(ctx, source, config.maxDownloadBytes, config.requestTimeout)
		if err != nil {
			return "", "", func() {}, err
		}
		return path, source, func() { _ = os.Remove(path) }, nil
	}
	if err == nil && parsed.Scheme != "" {
		return "", "", func() {}, fmt.Errorf("unsupported source URL scheme %q", parsed.Scheme)
	}
	return localSource(source)
}

func localSource(source string) (string, string, func(), error) {
	absolute, err := filepath.Abs(source)
	if err != nil {
		return "", "", func() {}, fmt.Errorf("resolve parquet source %q: %w", source, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", "", func() {}, fmt.Errorf("inspect parquet source %q: %w", absolute, err)
	}
	if info.IsDir() {
		return "", "", func() {}, fmt.Errorf("parquet source %q is a directory", absolute)
	}
	return absolute, absolute, func() {}, nil
}

func downloadSource(ctx context.Context, source string, maximumBytes int64, timeout time.Duration) (path string, resultErr error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return "", fmt.Errorf("create parquet request: %w", err)
	}
	client := &http.Client{Timeout: timeout}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("download parquet source: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download parquet source: HTTP %d", response.StatusCode)
	}
	if response.ContentLength > maximumBytes {
		return "", fmt.Errorf("parquet source is %d bytes, limit is %d", response.ContentLength, maximumBytes)
	}

	temporary, err := os.CreateTemp("", "retrieval-wikipedia-inspect-*.parquet")
	if err != nil {
		return "", fmt.Errorf("create temporary parquet file: %w", err)
	}
	path = temporary.Name()
	defer func() {
		closeErr := temporary.Close()
		if resultErr == nil && closeErr != nil {
			resultErr = fmt.Errorf("close temporary parquet file: %w", closeErr)
		}
		if resultErr != nil {
			_ = os.Remove(path)
		}
	}()
	written, err := io.Copy(temporary, io.LimitReader(response.Body, maximumBytes+1))
	if err != nil {
		return "", fmt.Errorf("download parquet source: %w", err)
	}
	if written > maximumBytes {
		return "", fmt.Errorf("parquet source exceeds the %d-byte limit", maximumBytes)
	}
	return path, nil
}

func inspectParquet(ctx context.Context, path, source string, config options) (inspectionReport, error) {
	file, err := os.Open(path)
	if err != nil {
		return inspectionReport{}, fmt.Errorf("open parquet source: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return inspectionReport{}, fmt.Errorf("inspect parquet source: %w", err)
	}
	if _, err := parquet.OpenFile(file, info.Size()); err != nil {
		return inspectionReport{}, fmt.Errorf("open parquet source: %w", err)
	}
	reader := parquet.NewGenericReader[wikipediaRow](file)
	defer reader.Close()

	preprocessing, chunking := application.WikipediaProfileDefaults()
	chunking.Size = config.chunkSize
	chunking.Overlap = config.chunkOverlap
	chunking.ParentSize = config.parentSize
	preprocessor := preprocessorsmart.New(preprocessorsmart.Config{})
	chunker := chunkersmart.New(chunkersmart.Config{
		DefaultSize:       config.chunkSize,
		DefaultOverlap:    config.chunkOverlap,
		DefaultParentSize: config.parentSize,
	})
	report := inspectionReport{
		Source:      source,
		GeneratedAt: time.Now().UTC(),
		Options: reportOptions{
			SkipRows:     config.skipRows,
			ArticleLimit: config.articles,
			MinimumChars: config.minimumChars,
			ChunkSize:    config.chunkSize,
			Overlap:      config.chunkOverlap,
			ParentSize:   config.parentSize,
			Preview:      config.preview,
		},
		Articles: make([]articleResult, 0, config.articles),
	}
	remainingSkip := config.skipRows
	rows := make([]wikipediaRow, 64)
	rowIndex := int64(0)
	partName := sourceFilename(source, path)
	for len(report.Articles) < config.articles {
		if err := ctx.Err(); err != nil {
			return inspectionReport{}, err
		}
		count, readErr := reader.Read(rows)
		for index := 0; index < count && len(report.Articles) < config.articles; index++ {
			currentRow := rowIndex
			rowIndex++
			report.RowsRead++
			if remainingSkip > 0 {
				remainingSkip--
				report.RowsSkipped++
				continue
			}
			document, ok := wikipediaDocument(rows[index], partName, source, currentRow)
			if !ok {
				report.RowsSkipped++
				continue
			}
			if utf8.RuneCountInString(document.Content) < config.minimumChars {
				report.RowsSkipped++
				continue
			}
			result, err := inspectArticle(ctx, document, currentRow, preprocessor, chunker, preprocessing, chunking, config.preview)
			if err != nil {
				return inspectionReport{}, fmt.Errorf("inspect row %d (%q): %w", currentRow, document.Title, err)
			}
			report.Articles = append(report.Articles, result)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return inspectionReport{}, fmt.Errorf("read parquet source: %w", readErr)
		}
	}
	if len(report.Articles) == 0 {
		return inspectionReport{}, errors.New("parquet source contains no Wikipedia articles matching the selected range and minimum length")
	}
	return report, nil
}

func inspectArticle(
	ctx context.Context,
	document domain.Document,
	row int64,
	preprocessor *preprocessorsmart.Preprocessor,
	chunker *chunkersmart.Chunker,
	preprocessing domain.PreprocessingOptions,
	chunking domain.ChunkingOptions,
	preview int,
) (articleResult, error) {
	preprocessed, err := preprocessor.Preprocess(ctx, document, preprocessing)
	if err != nil {
		return articleResult{}, err
	}
	chunks, err := chunker.Chunk(ctx, preprocessed, chunking)
	if err != nil {
		return articleResult{}, err
	}
	result := articleResult{
		Row:             row,
		ID:              document.ID,
		Title:           document.Title,
		URL:             document.URI,
		InputCharacters: utf8.RuneCountInString(document.Content),
		Strategy:        preprocessed.Strategy,
		Sections:        make([]sectionResult, 0, len(preprocessed.Sections)),
		Parents:         make([]parentResult, 0),
		Chunks:          make([]chunkResult, 0, len(chunks)),
	}
	for position, section := range preprocessed.Sections {
		result.Sections = append(result.Sections, sectionResult{
			Position:   position,
			Characters: utf8.RuneCountInString(section.Content),
			Preview:    previewText(section.Content, preview),
			Metadata:   maps.Clone(section.Metadata),
		})
	}
	parents := make(map[int]parentResult)
	minimumChunkCharacters := 0
	totalChunkCharacters := 0
	maximumChunkCharacters := 0
	maximumParentCharacters := 0
	for _, chunk := range chunks {
		if chunk.Parent == nil {
			return articleResult{}, fmt.Errorf("chunk %d has no parent", chunk.Position)
		}
		parentPosition := chunk.Parent.Position
		parentCharacters := utf8.RuneCountInString(chunk.Parent.Content)
		if _, exists := parents[parentPosition]; !exists {
			parents[parentPosition] = parentResult{
				Position:   parentPosition,
				Start:      chunk.Parent.Start,
				End:        chunk.Parent.End,
				Characters: parentCharacters,
				Preview:    previewText(chunk.Parent.Content, preview),
				Metadata:   maps.Clone(chunk.Parent.Metadata),
			}
		}
		maximumParentCharacters = max(maximumParentCharacters, parentCharacters)
		characters := utf8.RuneCountInString(chunk.Content)
		if minimumChunkCharacters == 0 || characters < minimumChunkCharacters {
			minimumChunkCharacters = characters
		}
		maximumChunkCharacters = max(maximumChunkCharacters, characters)
		totalChunkCharacters += characters
		result.Chunks = append(result.Chunks, chunkResult{
			Position:       chunk.Position,
			ParentPosition: parentPosition,
			Start:          chunk.Start,
			End:            chunk.End,
			Characters:     characters,
			Preview:        previewText(chunk.Content, preview),
			Metadata:       maps.Clone(chunk.Metadata),
		})
	}
	parentPositions := make([]int, 0, len(parents))
	for position := range parents {
		parentPositions = append(parentPositions, position)
	}
	sort.Ints(parentPositions)
	for _, position := range parentPositions {
		result.Parents = append(result.Parents, parents[position])
	}
	result.Statistics = chunkStatistics{
		SectionCount:       len(result.Sections),
		ParentCount:        len(result.Parents),
		ChunkCount:         len(result.Chunks),
		MinimumChunkChars:  minimumChunkCharacters,
		MaximumChunkChars:  maximumChunkCharacters,
		MaximumParentChars: maximumParentCharacters,
	}
	if len(result.Chunks) > 0 {
		result.Statistics.AverageChunkChars = float64(totalChunkCharacters) / float64(len(result.Chunks))
	}
	return result, nil
}

func wikipediaDocument(row wikipediaRow, partName, source string, rowIndex int64) (domain.Document, bool) {
	content := pointerText(row.Text)
	if content == "" {
		return domain.Document{}, false
	}
	title := pointerText(row.Title)
	articleURL := pointerText(row.URL)
	rowID := pointerText(row.ID)
	metadata := map[string]any{
		"content_type":      "encyclopedia",
		"content_subtype":   "wikipedia_article",
		"retrieval_intents": []string{"factoid", "definition", "conceptual", "reference"},
		"language":          "zh",
		"authority":         "community",
		"dataset":           wikipediaDatasetName,
		"dataset_part":      partName,
		"dataset_row":       rowIndex,
	}
	if rowID != "" {
		metadata["dataset_row_id"] = rowID
	}
	if title != "" {
		metadata["entity_name"] = title
	}
	return domain.Document{
		ID:       wikipediaDocumentID(rowID, articleURL, title),
		URI:      articleURL,
		Title:    title,
		Content:  content,
		MIMEType: "text/plain",
		Source: &domain.DocumentSource{
			Type:     "dataset",
			URI:      source,
			Path:     partName + "#row=" + strconv.FormatInt(rowIndex, 10),
			Filename: partName,
		},
		Metadata: metadata,
	}, true
}

func wikipediaDocumentID(rowID, articleURL, title string) string {
	if rowID = strings.TrimSpace(rowID); rowID != "" {
		return "wikipedia-zh-" + rowID
	}
	digest := sha256.Sum256([]byte(articleURL + "\x00" + title))
	return "wikipedia-zh-" + hex.EncodeToString(digest[:16])
}

func pointerText(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

func sourceFilename(source, fallbackPath string) string {
	if parsed, err := url.Parse(source); err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") {
		if name := filepath.Base(parsed.Path); name != "." && name != "/" && name != "" {
			return name
		}
	}
	return filepath.Base(fallbackPath)
}

func previewText(value string, limit int) string {
	if limit == 0 {
		return ""
	}
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "..."
}

func printTextReport(output io.Writer, report inspectionReport) {
	_, _ = fmt.Fprintf(output, "source=%s rows_read=%d rows_skipped=%d articles=%d min_chars=%d size=%d overlap=%d parent_size=%d\n",
		report.Source, report.RowsRead, report.RowsSkipped, len(report.Articles), report.Options.MinimumChars, report.Options.ChunkSize, report.Options.Overlap, report.Options.ParentSize)
	for articleIndex, article := range report.Articles {
		stats := article.Statistics
		_, _ = fmt.Fprintf(output, "\nARTICLE %d row=%d id=%s title=%q input_chars=%d strategy=%s\n",
			articleIndex+1, article.Row, article.ID, article.Title, article.InputCharacters, article.Strategy)
		_, _ = fmt.Fprintf(output, "  result sections=%d parents=%d chunks=%d child_chars[min=%d avg=%.1f max=%d] max_parent_chars=%d\n",
			stats.SectionCount, stats.ParentCount, stats.ChunkCount, stats.MinimumChunkChars, stats.AverageChunkChars, stats.MaximumChunkChars, stats.MaximumParentChars)
		for _, section := range article.Sections {
			_, _ = fmt.Fprintf(output, "  SECTION %d name=%q kind=%q level=%v chars=%d path=%s\n",
				section.Position, metadataText(section.Metadata, "section"), metadataText(section.Metadata, "wikipedia_section_kind"), section.Metadata["heading_level"], section.Characters, metadataPath(section.Metadata["section_path"]))
			if section.Preview != "" {
				_, _ = fmt.Fprintf(output, "    %s\n", section.Preview)
			}
		}
		for _, parent := range article.Parents {
			_, _ = fmt.Fprintf(output, "  PARENT %d range=[%d,%d) chars=%d section=%q kind=%q\n",
				parent.Position, parent.Start, parent.End, parent.Characters, metadataText(parent.Metadata, "section"), metadataText(parent.Metadata, "wikipedia_section_kind"))
			if parent.Preview != "" {
				_, _ = fmt.Fprintf(output, "    %s\n", parent.Preview)
			}
		}
		for _, chunk := range article.Chunks {
			_, _ = fmt.Fprintf(output, "  CHUNK %d parent=%d range=[%d,%d) chars=%d section=%q kind=%q\n",
				chunk.Position, chunk.ParentPosition, chunk.Start, chunk.End, chunk.Characters, metadataText(chunk.Metadata, "section"), metadataText(chunk.Metadata, "wikipedia_section_kind"))
			if chunk.Preview != "" {
				_, _ = fmt.Fprintf(output, "    %s\n", chunk.Preview)
			}
		}
	}
}

func metadataText(metadata map[string]any, key string) string {
	value, _ := metadata[key].(string)
	return value
}

func metadataPath(value any) string {
	switch path := value.(type) {
	case []string:
		return strings.Join(path, " > ")
	case []any:
		parts := make([]string, 0, len(path))
		for _, item := range path {
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, " > ")
	default:
		return ""
	}
}
