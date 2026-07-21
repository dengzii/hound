package ports

import (
	"context"
	"io"

	"github.com/dengzii/hound/internal/domain"
)

type CollectionSpec struct {
	Name       string
	Dimensions int
	Metric     string
}

type VectorRecordKind string

type VectorPayloadMode string

const (
	VectorRecordChild   VectorRecordKind = "child"
	VectorRecordParent  VectorRecordKind = "parent"
	VectorRecordSummary VectorRecordKind = "summary"

	VectorPayloadFull      VectorPayloadMode = "full"
	VectorPayloadCandidate VectorPayloadMode = "candidate"
	VectorPayloadIdentity  VectorPayloadMode = "identity"
)

type VectorRecord struct {
	ID             string
	DocumentID     string
	ChunkID        string
	ParentID       string
	Kind           VectorRecordKind
	Vector         []float32
	Content        string
	Metadata       map[string]any
	ParentContent  string
	ParentMetadata map[string]any
}

type VectorQuery struct {
	Collection  string
	Vector      []float32
	TopK        int
	HNSWEf      *int
	MinScore    float64
	Filter      domain.Filter
	RecordKind  VectorRecordKind
	DocumentIDs []string
	PayloadMode VectorPayloadMode
}

type VectorListQuery struct {
	Collection string
	Limit      int
	Cursor     string
	RecordKind VectorRecordKind
	DocumentID string
}

type VectorRecordPage struct {
	Records    []VectorRecord
	NextCursor string
}

type DeleteSelector struct {
	Collection  string
	IDs         []string
	DocumentIDs []string
	Filter      domain.Filter
}

type VectorStoreStats struct {
	Status              string
	PointsCount         uint64
	IndexedVectorsCount uint64
	SegmentsCount       uint64
}

type VectorCollectionLister interface {
	Collections(context.Context) ([]string, error)
}

type VectorStore interface {
	io.Closer
	EnsureCollection(context.Context, CollectionSpec) error
	Upsert(context.Context, string, []VectorRecord) error
	Get(context.Context, string, []string) ([]domain.SearchHit, error)
	Search(context.Context, VectorQuery) ([]domain.SearchHit, error)
	List(context.Context, VectorListQuery) (VectorRecordPage, error)
	Delete(context.Context, DeleteSelector) error
	Ping(context.Context) error
	Stats(context.Context, string) (VectorStoreStats, error)
}
