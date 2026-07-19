package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	chunkersmart "github.com/dengzii/hound/internal/adapter/chunker/smart"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	"github.com/dengzii/hound/internal/domain"
)

const defaultExtensions = ".txt,.md,.markdown,.xml,.xsd,.xsl,.xslt,.pdf,.docx,.docm,.doc,.json,.jsonl,.csv,.log,.html,.htm,.yaml,.yml"

type pathList []string

func (paths *pathList) String() string {
	return strings.Join(*paths, ",")
}

func (paths *pathList) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("path must not be empty")
	}
	*paths = append(*paths, value)
	return nil
}

type options struct {
	inputs            pathList
	directory         string
	manifest          string
	strategy          string
	size              int
	overlap           int
	parentSize        int
	maxExtractedBytes int64
	extensions        string
	preview           int
	json              bool
}

type report struct {
	Files   []fileResult `json:"files"`
	Skipped []string     `json:"skipped,omitempty"`
	Failed  int          `json:"failed"`
}

type fileResult struct {
	Path        string         `json:"path"`
	Filename    string         `json:"filename,omitempty"`
	MIMEType    string         `json:"mime_type,omitempty"`
	Size        int64          `json:"size,omitempty"`
	Strategy    string         `json:"strategy,omitempty"`
	ChunkCount  int            `json:"chunk_count"`
	ParentCount int            `json:"parent_count"`
	Parents     []parentResult `json:"parents,omitempty"`
	Chunks      []chunkResult  `json:"chunks,omitempty"`
	Error       string         `json:"error,omitempty"`
}

type parentResult struct {
	Position int            `json:"position"`
	Start    int            `json:"start"`
	End      int            `json:"end"`
	Content  string         `json:"content"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type chunkResult struct {
	Position       int            `json:"position"`
	Start          int            `json:"start"`
	End            int            `json:"end"`
	ParentPosition *int           `json:"parent_position,omitempty"`
	Content        string         `json:"content"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	config := options{}
	flags := flag.NewFlagSet("chunker-inspect", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Var(&config.inputs, "input", "input file; repeat for multiple files")
	flags.StringVar(&config.directory, "dir", "", "recursively scan a directory")
	flags.StringVar(&config.manifest, "manifest", "", "text file containing one input path per line")
	flags.StringVar(&config.strategy, "strategy", "auto", "preprocessing strategy: auto, plain, text, markdown, pdf, word, xml")
	flags.IntVar(&config.size, "size", 800, "child chunk size in Unicode characters")
	flags.IntVar(&config.overlap, "overlap", 120, "child chunk overlap in Unicode characters")
	flags.IntVar(&config.parentSize, "parent-size", 2400, "parent chunk size in Unicode characters")
	flags.Int64Var(&config.maxExtractedBytes, "max-extracted-bytes", 32<<20, "maximum extracted bytes for structured documents")
	flags.StringVar(&config.extensions, "extensions", defaultExtensions, "comma-separated extensions for -dir; empty means all files")
	flags.IntVar(&config.preview, "preview", 160, "maximum preview characters in text output; zero disables previews")
	flags.BoolVar(&config.json, "json", false, "emit one machine-readable JSON report")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Run the chunker against real files without starting the HTTP service.")
		_, _ = fmt.Fprintln(stderr, "Provide one or more of -input, -dir, or -manifest.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if config.preview < 0 {
		return errors.New("-preview must not be negative")
	}

	extensions, err := parseExtensions(config.extensions)
	if err != nil {
		return err
	}
	paths, skipped, err := discoverInputs(config.inputs, config.directory, config.manifest, extensions)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return errors.New("no input files found; use -input, -dir, or -manifest")
	}

	preprocessor := preprocessorsmart.New(preprocessorsmart.Config{MaxExtractedBytes: config.maxExtractedBytes})
	chunker := chunkersmart.New(chunkersmart.Config{
		DefaultSize:       config.size,
		DefaultOverlap:    config.overlap,
		DefaultParentSize: config.parentSize,
	})
	chunking := domain.ChunkingOptions{
		Size:       config.size,
		Overlap:    config.overlap,
		ParentSize: config.parentSize,
	}
	results := make([]fileResult, 0, len(paths))
	for _, path := range paths {
		results = append(results, processFile(context.Background(), preprocessor, chunker, path, domain.PreprocessingOptions{Strategy: config.strategy}, chunking))
	}

	reportValue := report{Files: results, Skipped: skipped}
	for _, result := range results {
		if result.Error != "" {
			reportValue.Failed++
		}
	}
	if config.json {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(reportValue); err != nil {
			return fmt.Errorf("encode report: %w", err)
		}
	} else {
		printTextReport(stdout, reportValue, config.preview)
	}
	if reportValue.Failed > 0 {
		return fmt.Errorf("%d input file(s) failed", reportValue.Failed)
	}
	return nil
}

func discoverInputs(inputs []string, directory, manifest string, extensions map[string]struct{}) ([]string, []string, error) {
	paths := make([]string, 0, len(inputs))
	skipped := make([]string, 0)
	seen := make(map[string]struct{})
	add := func(path string) error {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve input %q: %w", path, err)
		}
		absolute = filepath.Clean(absolute)
		key := strings.ToLower(absolute)
		if _, exists := seen[key]; exists {
			return nil
		}
		seen[key] = struct{}{}
		paths = append(paths, absolute)
		return nil
	}
	for _, path := range inputs {
		if err := add(path); err != nil {
			return nil, nil, err
		}
	}
	if directory != "" {
		root, err := filepath.Abs(directory)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve directory %q: %w", directory, err)
		}
		info, err := os.Stat(root)
		if err != nil {
			return nil, nil, fmt.Errorf("stat directory %q: %w", directory, err)
		}
		if !info.IsDir() {
			return nil, nil, fmt.Errorf("-dir %q is not a directory", directory)
		}
		directoryPaths := make([]string, 0)
		err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			if len(extensions) > 0 && !isAllowedExtension(filepath.Ext(path), extensions) {
				skipped = append(skipped, path)
				return nil
			}
			directoryPaths = append(directoryPaths, path)
			return nil
		})
		if err != nil {
			return nil, nil, fmt.Errorf("scan directory %q: %w", directory, err)
		}
		sort.Strings(directoryPaths)
		for _, path := range directoryPaths {
			if err := add(path); err != nil {
				return nil, nil, err
			}
		}
	}
	if manifest != "" {
		manifestPath, err := filepath.Abs(manifest)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve manifest %q: %w", manifest, err)
		}
		file, err := os.Open(manifestPath)
		if err != nil {
			return nil, nil, fmt.Errorf("open manifest %q: %w", manifest, err)
		}
		baseDirectory := filepath.Dir(manifestPath)
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64<<10), 2<<20)
		lineNumber := 0
		for scanner.Scan() {
			lineNumber++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !filepath.IsAbs(line) {
				line = filepath.Join(baseDirectory, line)
			}
			if err := add(line); err != nil {
				_ = file.Close()
				return nil, nil, fmt.Errorf("manifest %q line %d: %w", manifest, lineNumber, err)
			}
		}
		if err := scanner.Err(); err != nil {
			_ = file.Close()
			return nil, nil, fmt.Errorf("read manifest %q: %w", manifest, err)
		}
		if err := file.Close(); err != nil {
			return nil, nil, fmt.Errorf("close manifest %q: %w", manifest, err)
		}
	}
	return paths, skipped, nil
}

func parseExtensions(value string) (map[string]struct{}, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	result := make(map[string]struct{})
	for _, item := range strings.Split(value, ",") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, ".") {
			item = "." + item
		}
		result[item] = struct{}{}
	}
	if len(result) == 0 {
		return nil, errors.New("-extensions must contain at least one extension or be empty")
	}
	return result, nil
}

func isAllowedExtension(extension string, extensions map[string]struct{}) bool {
	if extension == "" {
		return true
	}
	_, exists := extensions[strings.ToLower(extension)]
	return exists
}

func processFile(ctx context.Context, preprocessor *preprocessorsmart.Preprocessor, chunker *chunkersmart.Chunker, path string, preprocessing domain.PreprocessingOptions, chunking domain.ChunkingOptions) fileResult {
	result := fileResult{Path: path}
	info, err := os.Stat(path)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	if info.IsDir() {
		result.Error = "input path is a directory"
		return result
	}
	file, err := os.Open(path)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	defer file.Close()

	mimeType := mimeTypeForPath(path)
	fileSize := info.Size()
	document := domain.Document{
		ID:       documentIDForPath(path),
		URI:      fileURI(path),
		Title:    info.Name(),
		MIMEType: mimeType,
		Source: &domain.DocumentSource{
			Type:     "file",
			URI:      fileURI(path),
			Path:     path,
			Filename: info.Name(),
			FileSize: &fileSize,
		},
	}
	preprocessed, err := preprocessor.PreprocessReader(ctx, document, file, fileSize, preprocessing)
	result.Filename = info.Name()
	result.MIMEType = mimeType
	result.Size = fileSize
	if err != nil {
		result.Error = err.Error()
		return result
	}
	chunks, err := chunker.Chunk(ctx, preprocessed, chunking)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Strategy = preprocessed.Strategy
	result.ChunkCount = len(chunks)
	result.Chunks, result.Parents = formatChunks(chunks)
	result.ParentCount = len(result.Parents)
	return result
}

func formatChunks(chunks []domain.Chunk) ([]chunkResult, []parentResult) {
	parents := make([]parentResult, 0)
	parentPositions := make(map[*domain.ParentChunk]int)
	formatted := make([]chunkResult, 0, len(chunks))
	for _, chunk := range chunks {
		parentPosition := (*int)(nil)
		if chunk.Parent != nil {
			position, exists := parentPositions[chunk.Parent]
			if !exists {
				position = len(parents)
				parentPositions[chunk.Parent] = position
				parents = append(parents, parentResult{
					Position: chunk.Parent.Position,
					Start:    chunk.Parent.Start,
					End:      chunk.Parent.End,
					Content:  chunk.Parent.Content,
					Metadata: chunk.Parent.Metadata,
				})
			}
			parentPosition = &position
		}
		formatted = append(formatted, chunkResult{
			Position:       chunk.Position,
			Start:          chunk.Start,
			End:            chunk.End,
			ParentPosition: parentPosition,
			Content:        chunk.Content,
			Metadata:       chunk.Metadata,
		})
	}
	return formatted, parents
}

func printTextReport(output io.Writer, value report, previewLimit int) {
	_, _ = fmt.Fprintf(output, "chunker inspect: %d file(s), %d failed\n", len(value.Files), value.Failed)
	if len(value.Skipped) > 0 {
		_, _ = fmt.Fprintf(output, "skipped by extension filter: %d\n", len(value.Skipped))
	}
	for index, file := range value.Files {
		_, _ = fmt.Fprintf(output, "\n[%d] %s\n", index+1, file.Path)
		if file.Error != "" {
			_, _ = fmt.Fprintf(output, "  ERROR: %s\n", file.Error)
			continue
		}
		_, _ = fmt.Fprintf(output, "  filename=%s mime=%s size=%d strategy=%s chunks=%d parents=%d\n", file.Filename, file.MIMEType, file.Size, file.Strategy, file.ChunkCount, file.ParentCount)
		for _, chunk := range file.Chunks {
			parent := "-"
			if chunk.ParentPosition != nil {
				parent = fmt.Sprintf("%d", *chunk.ParentPosition)
			}
			metadata := compactJSON(chunk.Metadata)
			_, _ = fmt.Fprintf(output, "  chunk[%d] range=[%d,%d) parent=%s metadata=%s\n", chunk.Position, chunk.Start, chunk.End, parent, metadata)
			if previewLimit > 0 {
				_, _ = fmt.Fprintf(output, "    %s\n", previewText(chunk.Content, previewLimit))
			}
		}
	}
}

func mimeTypeForPath(path string) string {
	extension := strings.ToLower(filepath.Ext(path))
	if value := mime.TypeByExtension(extension); value != "" {
		return value
	}
	switch extension {
	case ".md", ".markdown":
		return "text/markdown"
	case ".xml", ".xsd", ".xsl", ".xslt":
		return "application/xml"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "text/yaml"
	case ".txt", ".jsonl", ".csv", ".log":
		return "text/plain"
	default:
		return ""
	}
}

func compactJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}

func previewText(value string, limit int) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = strings.ReplaceAll(value, "\n", "\\n")
	value = strings.ReplaceAll(value, "\t", "\\t")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func documentIDForPath(path string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(path))))
	return "chunker-inspect-" + hex.EncodeToString(digest[:8])
}

func fileURI(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
}
