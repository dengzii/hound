package bleveindex

import (
	bleve "github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/analysis/lang/cjk"
	"github.com/blevesearch/bleve/v2/mapping"
)

func indexMapping() mapping.IndexMapping {
	indexMapping := bleve.NewIndexMapping()
	indexMapping.DefaultAnalyzer = cjk.AnalyzerName
	indexMapping.IndexDynamic = false
	indexMapping.StoreDynamic = false

	documentMapping := bleve.NewDocumentStaticMapping()
	documentMapping.AddFieldMappingsAt(contentField, searchableTextField())
	documentMapping.AddFieldMappingsAt(documentIDField, storedKeywordField())
	documentMapping.AddFieldMappingsAt(chunkIDField, storedKeywordField())
	documentMapping.AddFieldMappingsAt(parentIDField, storedKeywordField())
	documentMapping.AddFieldMappingsAt(metadataJSONField, storedOnlyField())
	documentMapping.AddFieldMappingsAt(filterTokensField, indexedKeywordField())
	indexMapping.DefaultMapping = documentMapping
	return indexMapping
}

func searchableTextField() *mapping.FieldMapping {
	field := bleve.NewTextFieldMapping()
	field.Analyzer = cjk.AnalyzerName
	field.IncludeTermVectors = false
	field.IncludeInAll = false
	field.DocValues = false
	return field
}

func storedKeywordField() *mapping.FieldMapping {
	field := bleve.NewKeywordFieldMapping()
	field.IncludeTermVectors = false
	field.IncludeInAll = false
	field.DocValues = false
	return field
}

func indexedKeywordField() *mapping.FieldMapping {
	field := storedKeywordField()
	field.Store = false
	return field
}

func storedOnlyField() *mapping.FieldMapping {
	field := bleve.NewKeywordFieldMapping()
	field.Index = false
	field.IncludeTermVectors = false
	field.IncludeInAll = false
	field.DocValues = false
	return field
}
