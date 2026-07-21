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
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	chunkersmart "github.com/dengzii/hound/internal/adapter/chunker/smart"
	preprocessorsmart "github.com/dengzii/hound/internal/adapter/preprocessor/smart"
	"github.com/dengzii/hound/internal/chunkquality"
	"github.com/dengzii/hound/internal/domain"
)

const defaultExtensions = ".txt,.md,.markdown,.xml,.xsd,.xsl,.xslt,.pdf,.docx,.docm,.doc,.json,.jsonl,.csv,.log,.html,.htm,.yaml,.yml,.go,.py,.js,.jsx,.ts,.tsx,.rs,.java,.c,.h,.cc,.cpp,.hpp,.cs,.rb,.php,.swift,.kt,.kts,.scala,.sh,.ps1"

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
	excludes          pathList
	directory         string
	manifest          string
	corpusProfile     string
	strategy          string
	size              int
	overlap           int
	parentSize        int
	maxTokens         int
	maxExtractedBytes int64
	minFileSize       int64
	maxFileSize       int64
	extensions        string
	preview           int
	json              bool
	summaryOnly       bool
	deduplicate       bool
	deduplicateChunks bool
}

type report struct {
	Summary summaryResult `json:"summary"`
	Files   []fileResult  `json:"files,omitempty"`
	Skipped []string      `json:"skipped,omitempty"`
	Failed  int           `json:"failed"`
}

type summaryResult struct {
	Files         fileStatistics            `json:"files"`
	Chunks        lengthStatistics          `json:"chunks"`
	Parents       lengthStatistics          `json:"parents"`
	ParentRate    float64                   `json:"parents_per_chunk"`
	Strategies    map[string]int            `json:"strategies"`
	Errors        map[string]int            `json:"errors"`
	ErrorExamples map[string][]errorExample `json:"error_examples,omitempty"`
	Duplicates    chunkquality.Statistics   `json:"duplicates"`
}

type errorExample struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type fileStatistics struct {
	Discovered int   `json:"discovered"`
	Processed  int   `json:"processed"`
	Succeeded  int   `json:"succeeded"`
	Failed     int   `json:"failed"`
	Skipped    int   `json:"skipped"`
	Bytes      int64 `json:"bytes"`
}

type lengthStatistics struct {
	Count   int     `json:"count"`
	Min     int     `json:"min"`
	Max     int     `json:"max"`
	Average float64 `json:"average"`
}

type lengthAccumulator struct {
	count int
	min   int
	max   int
	total int64
}

type fileResult struct {
	Path          string                  `json:"path"`
	Filename      string                  `json:"filename,omitempty"`
	MIMEType      string                  `json:"mime_type,omitempty"`
	Size          int64                   `json:"size,omitempty"`
	Strategy      string                  `json:"strategy,omitempty"`
	ChunkCount    int                     `json:"chunk_count"`
	ParentCount   int                     `json:"parent_count"`
	Parents       []parentResult          `json:"parents,omitempty"`
	Chunks        []chunkResult           `json:"chunks,omitempty"`
	Error         string                  `json:"error,omitempty"`
	Duplicates    chunkquality.Statistics `json:"duplicates"`
	chunkLengths  lengthAccumulator
	parentLengths lengthAccumulator
}

type excludeMatcher struct {
	pattern string
	regexp  *regexp.Regexp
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
	flags.Var(&config.excludes, "exclude", "exclude glob matched against relative path or filename; repeat for multiple patterns")
	flags.StringVar(&config.directory, "dir", "", "recursively scan a directory")
	flags.StringVar(&config.manifest, "manifest", "", "text file containing one input path per line")
	flags.StringVar(&config.corpusProfile, "corpus-profile", "none", "corpus file-selection profile: none, rwkv, laws")
	flags.StringVar(&config.strategy, "strategy", "auto", "preprocessing strategy: auto, plain, text, markdown, pdf, word, xml, json, jsonl, csv, html, code, wikipedia, legal")
	flags.IntVar(&config.size, "size", 800, "child chunk size in Unicode characters")
	flags.IntVar(&config.overlap, "overlap", 120, "child chunk overlap in Unicode characters")
	flags.IntVar(&config.parentSize, "parent-size", 2400, "parent chunk size in Unicode characters")
	flags.IntVar(&config.maxTokens, "max-tokens", 0, "estimated token ceiling per child chunk; zero disables the ceiling")
	flags.Int64Var(&config.maxExtractedBytes, "max-extracted-bytes", 32<<20, "maximum extracted bytes for structured documents")
	flags.Int64Var(&config.minFileSize, "min-file-size", 0, "minimum input file size in bytes")
	flags.Int64Var(&config.maxFileSize, "max-file-size", 0, "maximum input file size in bytes; zero means unlimited")
	flags.StringVar(&config.extensions, "extensions", defaultExtensions, "comma-separated extensions for -dir; empty means all files")
	flags.IntVar(&config.preview, "preview", 160, "maximum preview characters in text output; zero disables previews")
	flags.BoolVar(&config.json, "json", false, "emit one machine-readable JSON report")
	flags.BoolVar(&config.summaryOnly, "summary-only", false, "emit aggregate statistics without per-file chunk content")
	flags.BoolVar(&config.deduplicate, "deduplicate", true, "skip files with an exact SHA-256 content duplicate")
	flags.BoolVar(&config.deduplicateChunks, "deduplicate-chunks", true, "remove conservative within-document exact and near-duplicate chunks")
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
	if config.minFileSize < 0 {
		return errors.New("-min-file-size must not be negative")
	}
	if config.maxFileSize < 0 {
		return errors.New("-max-file-size must not be negative")
	}
	if config.maxFileSize > 0 && config.maxFileSize < config.minFileSize {
		return errors.New("-max-file-size must be greater than or equal to -min-file-size")
	}

	extensions, err := parseExtensions(config.extensions)
	if err != nil {
		return err
	}
	profileExcludes, err := corpusProfileExcludes(config.corpusProfile)
	if err != nil {
		return err
	}
	allExcludes := append(append(pathList(nil), profileExcludes...), config.excludes...)
	excludes, err := compileExcludeMatchers(allExcludes)
	if err != nil {
		return err
	}
	paths, skipped, err := discoverInputs(config.inputs, config.directory, config.manifest, extensions, excludes, config.minFileSize, config.maxFileSize)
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
		MaxTokens:  config.maxTokens,
	}
	results := make([]fileResult, 0, len(paths))
	seenHashes := make(map[string]string, len(paths))
	for _, path := range paths {
		result, duplicateOf := processFile(
			context.Background(), preprocessor, chunker, path,
			domain.PreprocessingOptions{Strategy: config.strategy}, chunking,
			!config.summaryOnly, config.deduplicate, config.deduplicateChunks, seenHashes,
		)
		if duplicateOf != "" {
			skipped = append(skipped, skippedReason(path, "duplicate content of "+duplicateOf))
			continue
		}
		results = append(results, result)
	}

	reportValue := report{Files: results, Skipped: skipped}
	for _, result := range results {
		if result.Error != "" {
			reportValue.Failed++
		}
	}
	reportValue.Summary = summarizeResults(results, skipped)
	if config.summaryOnly {
		reportValue.Files = nil
		reportValue.Skipped = nil
	}
	if config.json {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(reportValue); err != nil {
			return fmt.Errorf("encode report: %w", err)
		}
	} else {
		printTextReport(stdout, reportValue, config.preview, config.summaryOnly)
	}
	if reportValue.Failed > 0 {
		return fmt.Errorf("%d input file(s) failed", reportValue.Failed)
	}
	return nil
}

func discoverInputs(
	inputs []string,
	directory string,
	manifest string,
	extensions map[string]struct{},
	excludes []excludeMatcher,
	minFileSize int64,
	maxFileSize int64,
) ([]string, []string, error) {
	paths := make([]string, 0, len(inputs))
	skipped := make([]string, 0)
	seen := make(map[string]struct{})
	add := func(path string, relativeRoot string) error {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve input %q: %w", path, err)
		}
		absolute = filepath.Clean(absolute)
		if matcher, matched := matchingExclude(absolute, relativeRoot, excludes); matched {
			skipped = append(skipped, skippedReason(absolute, "excluded by "+matcher))
			return nil
		}
		if info, statErr := os.Stat(absolute); statErr == nil && !info.IsDir() {
			if info.Size() < minFileSize {
				skipped = append(skipped, skippedReason(absolute, fmt.Sprintf("smaller than %d bytes", minFileSize)))
				return nil
			}
			if maxFileSize > 0 && info.Size() > maxFileSize {
				skipped = append(skipped, skippedReason(absolute, fmt.Sprintf("larger than %d bytes", maxFileSize)))
				return nil
			}
		}
		key := strings.ToLower(absolute)
		if _, exists := seen[key]; exists {
			return nil
		}
		seen[key] = struct{}{}
		paths = append(paths, absolute)
		return nil
	}
	for _, path := range inputs {
		if err := add(path, ""); err != nil {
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
				if path != root {
					if _, matched := matchingExclude(path, root, excludes); matched {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if matcher, matched := matchingExclude(path, root, excludes); matched {
				skipped = append(skipped, skippedReason(path, "excluded by "+matcher))
				return nil
			}
			if len(extensions) > 0 && !isAllowedExtension(filepath.Ext(path), extensions) {
				skipped = append(skipped, skippedReason(path, "extension filter"))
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
			if err := add(path, root); err != nil {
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
			if err := add(line, baseDirectory); err != nil {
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

func compileExcludeMatchers(patterns []string) ([]excludeMatcher, error) {
	result := make([]excludeMatcher, 0, len(patterns))
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(filepath.ToSlash(pattern))
		if pattern == "" {
			return nil, errors.New("-exclude patterns must not be empty")
		}
		expression := strings.Builder{}
		expression.WriteString("(?i)^")
		for index := 0; index < len(pattern); {
			switch pattern[index] {
			case '*':
				if index+1 < len(pattern) && pattern[index+1] == '*' {
					if index+2 < len(pattern) && pattern[index+2] == '/' {
						expression.WriteString("(?:.*/)?")
						index += 3
					} else {
						expression.WriteString(".*")
						index += 2
					}
				} else {
					expression.WriteString("[^/]*")
					index++
				}
			case '?':
				expression.WriteString("[^/]")
				index++
			default:
				current, size := utf8.DecodeRuneInString(pattern[index:])
				expression.WriteString(regexp.QuoteMeta(string(current)))
				index += size
			}
		}
		expression.WriteString("$")
		compiled, err := regexp.Compile(expression.String())
		if err != nil {
			return nil, fmt.Errorf("compile -exclude %q: %w", pattern, err)
		}
		result = append(result, excludeMatcher{pattern: pattern, regexp: compiled})
	}
	return result, nil
}

func corpusProfileExcludes(profile string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "", "none":
		return nil, nil
	case "rwkv":
		return []string{
			"**/cache", "**/cache/**",
			"**/records", "**/records/**",
			"**/rwkv_records", "**/rwkv_records/**",
			"**/searches", "**/searches/**",
			"**/merges.txt", "**/full_word_list.txt",
			"./collect_rwkv.py", "./failures.csv", "./manifest.csv", "./manifest.jsonl",
			"./README.md", "./TOPIC_GUIDE.md",
		}, nil
	case "laws":
		return []string{
			"./catalog", "./catalog/**",
			"./download_laws.py", "./failures.csv", "./manifest.csv", "./manifest.jsonl",
			"./README.md", "./*.json",
		}, nil
	default:
		return nil, fmt.Errorf("-corpus-profile must be one of none, rwkv, or laws, got %q", profile)
	}
}

func matchingExclude(path string, relativeRoot string, matchers []excludeMatcher) (string, bool) {
	if len(matchers) == 0 {
		return "", false
	}
	absolute := filepath.ToSlash(filepath.Clean(path))
	candidates := []string{absolute, filepath.Base(path)}
	if relativeRoot != "" {
		if relative, err := filepath.Rel(relativeRoot, path); err == nil {
			relative = filepath.ToSlash(relative)
			candidates = append(candidates, relative, "./"+relative)
		}
	}
	for _, matcher := range matchers {
		for _, candidate := range candidates {
			if matcher.regexp.MatchString(candidate) {
				return matcher.pattern, true
			}
		}
	}
	return "", false
}

func skippedReason(path string, reason string) string {
	return path + " (" + reason + ")"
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

func processFile(
	ctx context.Context,
	preprocessor *preprocessorsmart.Preprocessor,
	chunker *chunkersmart.Chunker,
	path string,
	preprocessing domain.PreprocessingOptions,
	chunking domain.ChunkingOptions,
	includeDetails bool,
	deduplicate bool,
	deduplicateChunks bool,
	seenHashes map[string]string,
) (fileResult, string) {
	result := fileResult{Path: path}
	info, err := os.Stat(path)
	if err != nil {
		result.Error = err.Error()
		return result, ""
	}
	if info.IsDir() {
		result.Error = "input path is a directory"
		return result, ""
	}
	file, err := os.Open(path)
	if err != nil {
		result.Error = err.Error()
		return result, ""
	}
	defer file.Close()

	mimeType := mimeTypeForPath(path)
	fileSize := info.Size()
	if deduplicate {
		digest := sha256.New()
		if _, err := io.Copy(digest, io.NewSectionReader(file, 0, fileSize)); err != nil {
			result.Error = fmt.Sprintf("hash file content: %v", err)
			return result, ""
		}
		contentHash := hex.EncodeToString(digest.Sum(nil))
		if original, exists := seenHashes[contentHash]; exists {
			return result, original
		}
		seenHashes[contentHash] = path
	}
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
		return result, ""
	}
	chunks, err := chunker.Chunk(ctx, preprocessed, chunking)
	if err != nil {
		result.Error = err.Error()
		return result, ""
	}
	quality := chunkquality.Filter(chunks, deduplicateChunks)
	chunks = quality.Chunks
	result.Duplicates = quality.Statistics
	result.Strategy = preprocessed.Strategy
	result.ChunkCount = len(chunks)
	result.Chunks, result.Parents, result.chunkLengths, result.parentLengths = formatChunks(chunks, includeDetails)
	result.ParentCount = result.parentLengths.count
	return result, ""
}

func formatChunks(chunks []domain.Chunk, includeDetails bool) ([]chunkResult, []parentResult, lengthAccumulator, lengthAccumulator) {
	parents := make([]parentResult, 0)
	parentPositions := make(map[*domain.ParentChunk]int)
	formatted := make([]chunkResult, 0, len(chunks))
	chunkLengths := lengthAccumulator{}
	parentLengths := lengthAccumulator{}
	for _, chunk := range chunks {
		chunkLengths.add(utf8.RuneCountInString(chunk.Content))
		parentPosition := (*int)(nil)
		if chunk.Parent != nil {
			position, exists := parentPositions[chunk.Parent]
			if !exists {
				position = len(parents)
				parentPositions[chunk.Parent] = position
				parentLengths.add(utf8.RuneCountInString(chunk.Parent.Content))
				if includeDetails {
					parents = append(parents, parentResult{
						Position: chunk.Parent.Position,
						Start:    chunk.Parent.Start,
						End:      chunk.Parent.End,
						Content:  chunk.Parent.Content,
						Metadata: chunk.Parent.Metadata,
					})
				} else {
					parents = append(parents, parentResult{})
				}
			}
			parentPosition = &position
		}
		if includeDetails {
			formatted = append(formatted, chunkResult{
				Position:       chunk.Position,
				Start:          chunk.Start,
				End:            chunk.End,
				ParentPosition: parentPosition,
				Content:        chunk.Content,
				Metadata:       chunk.Metadata,
			})
		}
	}
	if !includeDetails {
		parents = nil
	}
	return formatted, parents, chunkLengths, parentLengths
}

func (accumulator *lengthAccumulator) add(length int) {
	if accumulator.count == 0 || length < accumulator.min {
		accumulator.min = length
	}
	if length > accumulator.max {
		accumulator.max = length
	}
	accumulator.count++
	accumulator.total += int64(length)
}

func (accumulator *lengthAccumulator) merge(other lengthAccumulator) {
	if other.count == 0 {
		return
	}
	if accumulator.count == 0 || other.min < accumulator.min {
		accumulator.min = other.min
	}
	if other.max > accumulator.max {
		accumulator.max = other.max
	}
	accumulator.count += other.count
	accumulator.total += other.total
}

func (accumulator lengthAccumulator) statistics() lengthStatistics {
	statistics := lengthStatistics{Count: accumulator.count, Min: accumulator.min, Max: accumulator.max}
	if accumulator.count > 0 {
		statistics.Average = float64(accumulator.total) / float64(accumulator.count)
	}
	return statistics
}

func summarizeResults(results []fileResult, skipped []string) summaryResult {
	summary := summaryResult{
		Strategies:    make(map[string]int),
		Errors:        make(map[string]int),
		ErrorExamples: make(map[string][]errorExample),
	}
	summary.Files.Processed = len(results)
	summary.Files.Skipped = len(skipped)
	summary.Files.Discovered = len(results) + len(skipped)
	chunkLengths := lengthAccumulator{}
	parentLengths := lengthAccumulator{}
	for _, result := range results {
		summary.Files.Bytes += result.Size
		if result.Error != "" {
			summary.Files.Failed++
			category := classifyError(result.Error)
			summary.Errors[category]++
			if len(summary.ErrorExamples[category]) < 32 {
				summary.ErrorExamples[category] = append(summary.ErrorExamples[category], errorExample{Path: result.Path, Error: result.Error})
			}
			continue
		}
		summary.Files.Succeeded++
		summary.Strategies[result.Strategy]++
		chunkLengths.merge(result.chunkLengths)
		parentLengths.merge(result.parentLengths)
		summary.Duplicates.ExactRemoved += result.Duplicates.ExactRemoved
		summary.Duplicates.NearRemoved += result.Duplicates.NearRemoved
	}
	summary.Chunks = chunkLengths.statistics()
	summary.Parents = parentLengths.statistics()
	if summary.Chunks.Count > 0 {
		summary.ParentRate = float64(summary.Parents.Count) / float64(summary.Chunks.Count)
	}
	return summary
}

func classifyError(message string) string {
	message = strings.ToLower(message)
	switch {
	case strings.Contains(message, "text extraction quality is too low"):
		return "poor_text_quality"
	case strings.Contains(message, "scanned pdf"), strings.Contains(message, "requires ocr"), strings.Contains(message, "pdf has no extractable text"), strings.Contains(message, "pdf document contains no extractable text"):
		return "ocr_required"
	case strings.Contains(message, "legacy .doc"), strings.Contains(message, "convert it to docx"):
		return "legacy_doc"
	case strings.Contains(message, "empty"), strings.Contains(message, "no non-empty"), strings.Contains(message, "contains no extractable text"):
		return "empty_content"
	case strings.Contains(message, "extraction limit"), strings.Contains(message, "exceeds the"):
		return "size_limit"
	case strings.Contains(message, "unsupported"):
		return "unsupported_format"
	case strings.Contains(message, "valid utf-8"):
		return "invalid_utf8"
	default:
		return "other"
	}
}

func printTextReport(output io.Writer, value report, previewLimit int, summaryOnly bool) {
	summary := value.Summary
	_, _ = fmt.Fprintf(
		output,
		"chunker inspect: processed=%d succeeded=%d failed=%d skipped=%d bytes=%d\n",
		summary.Files.Processed, summary.Files.Succeeded, summary.Files.Failed, summary.Files.Skipped, summary.Files.Bytes,
	)
	_, _ = fmt.Fprintf(
		output,
		"chunks: count=%d min=%d max=%d average=%.1f\nparents: count=%d min=%d max=%d average=%.1f ratio=%.4f\n",
		summary.Chunks.Count, summary.Chunks.Min, summary.Chunks.Max, summary.Chunks.Average,
		summary.Parents.Count, summary.Parents.Min, summary.Parents.Max, summary.Parents.Average, summary.ParentRate,
	)
	_, _ = fmt.Fprintf(
		output,
		"duplicates: exact_removed=%d near_removed=%d total_removed=%d\n",
		summary.Duplicates.ExactRemoved, summary.Duplicates.NearRemoved, summary.Duplicates.TotalRemoved(),
	)
	_, _ = fmt.Fprintf(output, "strategies: %s\n", compactJSON(summary.Strategies))
	if len(summary.Errors) > 0 {
		_, _ = fmt.Fprintf(output, "errors: %s\n", compactJSON(summary.Errors))
		_, _ = fmt.Fprintf(output, "error examples: %s\n", compactJSON(summary.ErrorExamples))
	}
	if summaryOnly {
		return
	}
	if len(value.Skipped) > 0 {
		_, _ = fmt.Fprintf(output, "skipped inputs: %d\n", len(value.Skipped))
	}
	for index, file := range value.Files {
		_, _ = fmt.Fprintf(output, "\n[%d] %s\n", index+1, file.Path)
		if file.Error != "" {
			_, _ = fmt.Fprintf(output, "  ERROR: %s\n", file.Error)
			continue
		}
		_, _ = fmt.Fprintf(output, "  filename=%s mime=%s size=%d strategy=%s chunks=%d parents=%d duplicates=%d\n", file.Filename, file.MIMEType, file.Size, file.Strategy, file.ChunkCount, file.ParentCount, file.Duplicates.TotalRemoved())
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
