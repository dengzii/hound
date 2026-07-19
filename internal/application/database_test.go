package application

import (
	"context"
	"reflect"
	"testing"

	"github.com/dengzii/hound/internal/ports"
)

func TestListCollectionsNormalizesStoreValues(t *testing.T) {
	vectorStore := &collectionListVectorStore{
		ingestionVectorStoreStub: &ingestionVectorStoreStub{},
		values:                   []string{" wikipedia ", "documents", "", "documents"},
	}
	service := NewService(Dependencies{
		Options:     Options{DefaultCollection: "documents"},
		VectorStore: vectorStore,
	})
	defer closeIngestionTestService(t, service)
	result, err := service.ListCollections(context.Background())
	if err != nil {
		t.Fatalf("list collections: %v", err)
	}
	if result.DefaultCollection != "documents" || !reflect.DeepEqual(result.Collections, []string{"documents", "wikipedia"}) {
		t.Fatalf("unexpected collection result %#v", result)
	}
}

type collectionListVectorStore struct {
	*ingestionVectorStoreStub
	values []string
}

func (store *collectionListVectorStore) Collections(context.Context) ([]string, error) {
	return append([]string(nil), store.values...), nil
}

func TestDatabaseDeleteKeepsVectorAndLexicalStoresInSync(t *testing.T) {
	tests := []struct {
		name     string
		delete   func(*Service) error
		expected ports.DeleteSelector
	}{
		{
			name: "record",
			delete: func(service *Service) error {
				return service.DeleteDatabaseRecord(context.Background(), DeleteDatabaseRecordRequest{ID: "child-1"})
			},
			expected: ports.DeleteSelector{Collection: "documents", IDs: []string{"child-1"}},
		},
		{
			name: "document",
			delete: func(service *Service) error {
				return service.DeleteDatabaseDocument(context.Background(), DeleteDatabaseDocumentRequest{DocumentID: "doc-1"})
			},
			expected: ports.DeleteSelector{Collection: "documents", DocumentIDs: []string{"doc-1"}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			vectorStore := &ingestionVectorStoreStub{}
			lexicalIndex := &applicationLexicalIndexStub{}
			service := NewService(Dependencies{
				Options:      Options{DefaultCollection: "documents"},
				VectorStore:  vectorStore,
				LexicalIndex: lexicalIndex,
			})
			defer closeIngestionTestService(t, service)
			if err := test.delete(service); err != nil {
				t.Fatalf("delete database data: %v", err)
			}
			_, vectorDeletes := vectorStore.snapshot()
			if len(vectorDeletes) != 1 || len(lexicalIndex.deletes) != 1 {
				t.Fatalf("unexpected delete calls vector=%#v lexical=%#v", vectorDeletes, lexicalIndex.deletes)
			}
			assertDeleteSelector(t, vectorDeletes[0], test.expected)
			assertDeleteSelector(t, lexicalIndex.deletes[0], test.expected)
		})
	}
}

func assertDeleteSelector(t *testing.T, actual, expected ports.DeleteSelector) {
	t.Helper()
	if actual.Collection != expected.Collection ||
		len(actual.IDs) != len(expected.IDs) ||
		len(actual.DocumentIDs) != len(expected.DocumentIDs) {
		t.Fatalf("unexpected selector %#v, expected %#v", actual, expected)
	}
	if len(expected.IDs) > 0 && actual.IDs[0] != expected.IDs[0] {
		t.Fatalf("unexpected selector %#v, expected %#v", actual, expected)
	}
	if len(expected.DocumentIDs) > 0 && actual.DocumentIDs[0] != expected.DocumentIDs[0] {
		t.Fatalf("unexpected selector %#v, expected %#v", actual, expected)
	}
}
