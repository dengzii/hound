package application

import (
	"fmt"
	"strings"

	"github.com/dengzii/hound/internal/domain"
)

type IngestionDocumentType string

const (
	IngestionDocumentTypeDocument  IngestionDocumentType = "document"
	IngestionDocumentTypeQA        IngestionDocumentType = "qa"
	IngestionDocumentTypeBook      IngestionDocumentType = "book"
	IngestionDocumentTypeWikipedia IngestionDocumentType = "wikipedia"
	IngestionDocumentTypeLegal     IngestionDocumentType = "legal"
)

const (
	wikipediaChunkSize       = 600
	wikipediaChunkOverlap    = 80
	wikipediaParentChunkSize = 1800
	legalChunkSize           = 800
	legalChunkOverlap        = 80
	legalParentChunkSize     = 2400
)

// WikipediaProfileDefaults exposes the production preprocessing and chunking
// defaults to diagnostic commands without duplicating profile constants.
func WikipediaProfileDefaults() (domain.PreprocessingOptions, domain.ChunkingOptions) {
	return domain.PreprocessingOptions{Strategy: "wikipedia"}, domain.ChunkingOptions{
		Size:       wikipediaChunkSize,
		Overlap:    wikipediaChunkOverlap,
		ParentSize: wikipediaParentChunkSize,
	}
}

type ingestionDocumentProfile struct {
	Type                  IngestionDocumentType
	Collection            string
	ContentType           domain.ContentType
	ContentSubtype        string
	PreprocessingStrategy string
	RetrievalIntents      []string
	Domain                string
	ChunkSize             int
	ChunkOverlap          int
	ParentChunkSize       int
}

var ingestionDocumentProfiles = map[IngestionDocumentType]ingestionDocumentProfile{
	IngestionDocumentTypeDocument: {
		Type:        IngestionDocumentTypeDocument,
		Collection:  "documents",
		ContentType: domain.ContentTypeDocument,
	},
	IngestionDocumentTypeQA: {
		Type:        IngestionDocumentTypeQA,
		Collection:  "qa",
		ContentType: domain.ContentTypeQA,
	},
	IngestionDocumentTypeBook: {
		Type:        IngestionDocumentTypeBook,
		Collection:  "books",
		ContentType: domain.ContentTypeBook,
	},
	IngestionDocumentTypeWikipedia: {
		Type:                  IngestionDocumentTypeWikipedia,
		Collection:            "wikipedia",
		ContentType:           domain.ContentTypeEncyclopedia,
		ContentSubtype:        "wikipedia_article",
		PreprocessingStrategy: "wikipedia",
		RetrievalIntents:      []string{"factoid", "definition", "conceptual", "reference"},
		ChunkSize:             wikipediaChunkSize,
		ChunkOverlap:          wikipediaChunkOverlap,
		ParentChunkSize:       wikipediaParentChunkSize,
	},
	IngestionDocumentTypeLegal: {
		Type:                  IngestionDocumentTypeLegal,
		Collection:            "laws",
		ContentType:           domain.ContentTypeDocument,
		ContentSubtype:        "legal_document",
		PreprocessingStrategy: "legal",
		RetrievalIntents:      []string{"factoid", "reference"},
		Domain:                "law",
		ChunkSize:             legalChunkSize,
		ChunkOverlap:          legalChunkOverlap,
		ParentChunkSize:       legalParentChunkSize,
	},
}

func resolveIngestionDocumentProfile(value IngestionDocumentType) (ingestionDocumentProfile, bool, error) {
	normalized := IngestionDocumentType(strings.ToLower(strings.TrimSpace(string(value))))
	if normalized == "" {
		return ingestionDocumentProfile{}, false, nil
	}
	profile, exists := ingestionDocumentProfiles[normalized]
	if !exists {
		return ingestionDocumentProfile{}, false, fmt.Errorf(
			"%w: document_type must be one of document, qa, book, wikipedia, or legal",
			domain.ErrInvalidArgument,
		)
	}
	return profile, true, nil
}

func resolveIngestionCollection(requested, fallback string, profile ingestionDocumentProfile, hasProfile bool) (string, error) {
	requested = strings.TrimSpace(requested)
	if hasProfile {
		if requested != "" && requested != profile.Collection {
			return "", fmt.Errorf(
				"%w: collection %q conflicts with document_type %q; use collection %q or omit collection",
				domain.ErrInvalidArgument,
				requested,
				profile.Type,
				profile.Collection,
			)
		}
		return profile.Collection, nil
	}
	if requested != "" {
		return requested, nil
	}
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		return "", fmt.Errorf("%w: collection is required", domain.ErrInvalidArgument)
	}
	return fallback, nil
}

func applyIngestionDocumentProfile(document *domain.Document, profile ingestionDocumentProfile, hasProfile bool) error {
	if !hasProfile {
		return nil
	}
	if document.Metadata == nil {
		document.Metadata = make(map[string]any, 6)
	}
	if err := requireCompatibleMetadataValue(document.Metadata, domain.MetadataContentType, string(profile.ContentType)); err != nil {
		return err
	}
	document.Metadata[domain.MetadataContentType] = string(profile.ContentType)
	document.Metadata["ingestion_document_type"] = string(profile.Type)
	if profile.Domain != "" {
		document.Metadata[domain.MetadataDomain] = profile.Domain
	}
	if profile.ContentSubtype != "" {
		if err := requireCompatibleMetadataValue(document.Metadata, domain.MetadataContentSubtype, profile.ContentSubtype); err != nil {
			return err
		}
		document.Metadata[domain.MetadataContentSubtype] = profile.ContentSubtype
	}
	if len(profile.RetrievalIntents) > 0 {
		if _, exists := document.Metadata[domain.MetadataRetrievalIntents]; !exists {
			document.Metadata[domain.MetadataRetrievalIntents] = append([]string(nil), profile.RetrievalIntents...)
		}
	}
	if profile.Type == IngestionDocumentTypeWikipedia && strings.TrimSpace(document.Title) != "" {
		if _, exists := document.Metadata["entity_name"]; !exists {
			document.Metadata["entity_name"] = strings.TrimSpace(document.Title)
		}
	}
	return nil
}

func requireCompatibleMetadataValue(metadata map[string]any, key, expected string) error {
	value, exists := metadata[key]
	if !exists || value == nil {
		return nil
	}
	text, ok := value.(string)
	if !ok || !strings.EqualFold(strings.TrimSpace(text), expected) {
		return fmt.Errorf(
			"%w: metadata.%s conflicts with document_type; expected %q",
			domain.ErrInvalidArgument,
			key,
			expected,
		)
	}
	return nil
}

func applyIngestionProfileOptions(
	preprocessing domain.PreprocessingOptions,
	chunking domain.ChunkingOptions,
	profile ingestionDocumentProfile,
	hasProfile bool,
) (domain.PreprocessingOptions, domain.ChunkingOptions, error) {
	if !hasProfile || profile.PreprocessingStrategy == "" {
		return preprocessingOptions(preprocessing, chunking), chunking, nil
	}
	requestedStrategy := strings.ToLower(strings.TrimSpace(preprocessing.Strategy))
	if requestedStrategy == "" {
		requestedStrategy = strings.ToLower(strings.TrimSpace(chunking.Strategy))
	}
	if requestedStrategy != "" && requestedStrategy != "auto" && requestedStrategy != profile.PreprocessingStrategy {
		return domain.PreprocessingOptions{}, domain.ChunkingOptions{}, fmt.Errorf(
			"%w: preprocessing strategy %q conflicts with document_type %q; use %q or auto",
			domain.ErrInvalidArgument,
			requestedStrategy,
			profile.Type,
			profile.PreprocessingStrategy,
		)
	}
	preprocessing.Strategy = profile.PreprocessingStrategy
	chunking.Strategy = ""
	if chunking.Size == 0 {
		chunking.Size = profile.ChunkSize
		if chunking.Overlap == 0 {
			chunking.Overlap = profile.ChunkOverlap
		}
	}
	if chunking.ParentSize == 0 {
		chunking.ParentSize = profile.ParentChunkSize
		if chunking.Size > chunking.ParentSize && chunking.Size <= int(^uint(0)>>1)/3 {
			chunking.ParentSize = chunking.Size * 3
		}
	}
	return preprocessing, chunking, nil
}
