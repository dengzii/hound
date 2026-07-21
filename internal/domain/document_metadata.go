package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
	"time"
)

const (
	MetadataContentType      = "content_type"
	MetadataContentSubtype   = "content_subtype"
	MetadataChunkRole        = "chunk_role"
	MetadataRetrievalIntents = "retrieval_intents"
	MetadataLanguage         = "language"
	MetadataDomain           = "domain"
	MetadataTopics           = "topics"
	MetadataAuthority        = "authority"
	MetadataQualityScore     = "quality_score"
	MetadataUpdatedAt        = "updated_at"
	MetadataValidFrom        = "valid_from"
	MetadataValidTo          = "valid_to"
	MetadataVersion          = "version"
	MetadataStatus           = "status"
)

type ContentType string

const (
	ContentTypeQA           ContentType = "qa"
	ContentTypeBook         ContentType = "book"
	ContentTypeEncyclopedia ContentType = "encyclopedia"
	ContentTypeDocument     ContentType = "document"
)

type ChunkRole string

const (
	ChunkRoleQAPair     ChunkRole = "qa_pair"
	ChunkRoleQuestion   ChunkRole = "question"
	ChunkRoleAnswer     ChunkRole = "answer"
	ChunkRoleDefinition ChunkRole = "definition"
	ChunkRoleProcedure  ChunkRole = "procedure"
	ChunkRoleBody       ChunkRole = "body"
	ChunkRoleSummary    ChunkRole = "summary"
	ChunkRoleTable      ChunkRole = "table"
	ChunkRoleCode       ChunkRole = "code"
	ChunkRoleTitle      ChunkRole = "title"
	ChunkRoleExample    ChunkRole = "example"
)

type RetrievalIntent string

const (
	RetrievalIntentFactoid         RetrievalIntent = "factoid"
	RetrievalIntentDefinition      RetrievalIntent = "definition"
	RetrievalIntentHowTo           RetrievalIntent = "how_to"
	RetrievalIntentTroubleshooting RetrievalIntent = "troubleshooting"
	RetrievalIntentComparison      RetrievalIntent = "comparison"
	RetrievalIntentConceptual      RetrievalIntent = "conceptual"
	RetrievalIntentReference       RetrievalIntent = "reference"
	RetrievalIntentNavigational    RetrievalIntent = "navigational"
	RetrievalIntentSummarization   RetrievalIntent = "summarization"
)

const (
	DocumentStatusActive     = "active"
	DocumentStatusDraft      = "draft"
	DocumentStatusArchived   = "archived"
	DocumentStatusDeprecated = "deprecated"
)

var contentTypes = stringSet(
	string(ContentTypeQA),
	string(ContentTypeBook),
	string(ContentTypeEncyclopedia),
	string(ContentTypeDocument),
)

var chunkRoles = stringSet(
	string(ChunkRoleQAPair),
	string(ChunkRoleQuestion),
	string(ChunkRoleAnswer),
	string(ChunkRoleDefinition),
	string(ChunkRoleProcedure),
	string(ChunkRoleBody),
	string(ChunkRoleSummary),
	string(ChunkRoleTable),
	string(ChunkRoleCode),
	string(ChunkRoleTitle),
	string(ChunkRoleExample),
)

var retrievalIntents = stringSet(
	string(RetrievalIntentFactoid),
	string(RetrievalIntentDefinition),
	string(RetrievalIntentHowTo),
	string(RetrievalIntentTroubleshooting),
	string(RetrievalIntentComparison),
	string(RetrievalIntentConceptual),
	string(RetrievalIntentReference),
	string(RetrievalIntentNavigational),
	string(RetrievalIntentSummarization),
)

var documentStatuses = stringSet(
	DocumentStatusActive,
	DocumentStatusDraft,
	DocumentStatusArchived,
	DocumentStatusDeprecated,
)

func IsValidRetrievalIntent(intent RetrievalIntent) bool {
	_, exists := retrievalIntents[string(intent)]
	return exists
}

// NormalizeDocumentMetadata validates the standardized retrieval fields while
// preserving application-specific metadata that the service does not own.
func NormalizeDocumentMetadata(input map[string]any) (map[string]any, error) {
	metadata := maps.Clone(input)
	if metadata == nil {
		metadata = make(map[string]any)
	}

	contentType, err := normalizeRequiredEnum(metadata, MetadataContentType, string(ContentTypeDocument), contentTypes)
	if err != nil {
		return nil, err
	}
	defaultRole := string(ChunkRoleBody)
	if contentType == string(ContentTypeQA) {
		defaultRole = string(ChunkRoleQAPair)
	}
	if _, err := normalizeRequiredEnum(metadata, MetadataChunkRole, defaultRole, chunkRoles); err != nil {
		return nil, err
	}
	if _, err := normalizeRequiredEnum(metadata, MetadataStatus, DocumentStatusActive, documentStatuses); err != nil {
		return nil, err
	}

	for _, field := range []string{
		MetadataContentSubtype,
		MetadataLanguage,
		MetadataDomain,
		MetadataAuthority,
		MetadataVersion,
		"qa_id",
		"question",
		"answer_type",
		"book_id",
		"isbn",
		"author",
		"edition",
		"chapter",
		"entry_id",
		"entity_name",
		"revision",
		"product",
		"module",
		"doc_kind",
		"legal_unit_type",
		"article_number",
		"clause_number",
	} {
		if err := normalizeOptionalString(metadata, field); err != nil {
			return nil, err
		}
	}

	if err := normalizeEnumList(metadata, MetadataRetrievalIntents, retrievalIntents); err != nil {
		return nil, err
	}
	for _, field := range []string{MetadataTopics, "aliases", "categories"} {
		if err := normalizeStringList(metadata, field, true); err != nil {
			return nil, err
		}
	}
	if err := normalizeStringList(metadata, "section_path", false); err != nil {
		return nil, err
	}
	if err := normalizeQualityScore(metadata); err != nil {
		return nil, err
	}
	for _, field := range []string{MetadataUpdatedAt, MetadataValidFrom, MetadataValidTo} {
		if err := normalizeTimestamp(metadata, field); err != nil {
			return nil, err
		}
	}
	if err := validateValidityWindow(metadata); err != nil {
		return nil, err
	}
	if value, exists := metadata["verified"]; exists {
		if value == nil {
			delete(metadata, "verified")
		} else if _, ok := value.(bool); !ok {
			return nil, fmt.Errorf("metadata.verified must be a boolean")
		}
	}
	return metadata, nil
}

func normalizeRequiredEnum(metadata map[string]any, field, fallback string, allowed map[string]struct{}) (string, error) {
	value, exists := metadata[field]
	if !exists || value == nil {
		metadata[field] = fallback
		return fallback, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("metadata.%s must be a string", field)
	}
	text = strings.ToLower(strings.TrimSpace(text))
	if _, ok := allowed[text]; !ok {
		return "", fmt.Errorf("metadata.%s has unsupported value %q", field, text)
	}
	metadata[field] = text
	return text, nil
}

func normalizeOptionalString(metadata map[string]any, field string) error {
	value, exists := metadata[field]
	if !exists {
		return nil
	}
	if value == nil {
		delete(metadata, field)
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("metadata.%s must be a string", field)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		delete(metadata, field)
		return nil
	}
	metadata[field] = text
	return nil
}

func normalizeEnumList(metadata map[string]any, field string, allowed map[string]struct{}) error {
	items, exists, err := metadataStringList(metadata, field)
	if err != nil || !exists {
		return err
	}
	normalized := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		item = strings.ToLower(item)
		if _, ok := allowed[item]; !ok {
			return fmt.Errorf("metadata.%s contains unsupported value %q", field, item)
		}
		if _, duplicate := seen[item]; duplicate {
			continue
		}
		seen[item] = struct{}{}
		normalized = append(normalized, item)
	}
	if len(normalized) == 0 {
		delete(metadata, field)
		return nil
	}
	metadata[field] = normalized
	return nil
}

func normalizeStringList(metadata map[string]any, field string, deduplicate bool) error {
	items, exists, err := metadataStringList(metadata, field)
	if err != nil || !exists {
		return err
	}
	normalized := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if deduplicate {
			if _, duplicate := seen[item]; duplicate {
				continue
			}
			seen[item] = struct{}{}
		}
		normalized = append(normalized, item)
	}
	if len(normalized) == 0 {
		delete(metadata, field)
		return nil
	}
	metadata[field] = normalized
	return nil
}

func metadataStringList(metadata map[string]any, field string) ([]string, bool, error) {
	value, exists := metadata[field]
	if !exists {
		return nil, false, nil
	}
	if value == nil {
		delete(metadata, field)
		return nil, false, nil
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, false, fmt.Errorf("metadata.%s must be an array of strings", field)
	}
	items := make([]string, 0, reflected.Len())
	for index := 0; index < reflected.Len(); index++ {
		value := reflected.Index(index)
		if value.Kind() == reflect.Interface {
			if value.IsNil() {
				return nil, false, fmt.Errorf("metadata.%s must be an array of strings", field)
			}
			value = value.Elem()
		}
		if value.Kind() != reflect.String {
			return nil, false, fmt.Errorf("metadata.%s must be an array of strings", field)
		}
		item := strings.TrimSpace(value.String())
		if item != "" {
			items = append(items, item)
		}
	}
	return items, true, nil
}

func normalizeQualityScore(metadata map[string]any) error {
	value, exists := metadata[MetadataQualityScore]
	if !exists {
		return nil
	}
	if value == nil {
		delete(metadata, MetadataQualityScore)
		return nil
	}
	score, ok := metadataNumber(value)
	if !ok || math.IsNaN(score) || math.IsInf(score, 0) {
		return fmt.Errorf("metadata.%s must be a finite number", MetadataQualityScore)
	}
	if score < 0 || score > 1 {
		return fmt.Errorf("metadata.%s must be between 0 and 1", MetadataQualityScore)
	}
	metadata[MetadataQualityScore] = score
	return nil
}

func metadataNumber(value any) (float64, bool) {
	if number, ok := value.(json.Number); ok {
		parsed, err := number.Float64()
		return parsed, err == nil
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(reflected.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(reflected.Uint()), true
	case reflect.Float32, reflect.Float64:
		return reflected.Float(), true
	default:
		return 0, false
	}
}

func normalizeTimestamp(metadata map[string]any, field string) error {
	value, exists := metadata[field]
	if !exists {
		return nil
	}
	if value == nil {
		delete(metadata, field)
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("metadata.%s must be an RFC3339 timestamp", field)
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(text))
	if err != nil {
		return fmt.Errorf("metadata.%s must be an RFC3339 timestamp", field)
	}
	metadata[field] = parsed.UTC().Format(time.RFC3339Nano)
	return nil
}

func validateValidityWindow(metadata map[string]any) error {
	fromValue, hasFrom := metadata[MetadataValidFrom].(string)
	toValue, hasTo := metadata[MetadataValidTo].(string)
	if !hasFrom || !hasTo {
		return nil
	}
	from, _ := time.Parse(time.RFC3339Nano, fromValue)
	to, _ := time.Parse(time.RFC3339Nano, toValue)
	if from.After(to) {
		return fmt.Errorf("metadata.%s must not be after metadata.%s", MetadataValidFrom, MetadataValidTo)
	}
	return nil
}

func stringSet(values ...string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}
