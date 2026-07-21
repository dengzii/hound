package webui

import (
	"io/fs"
	"strings"
	"testing"
)

func TestClientRenderedWebAssetsAreEmbedded(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("open embedded assets: %v", err)
	}
	tests := []struct {
		path    string
		markers []string
	}{
		{
			path: "index.html",
			markers: []string{
				`<html lang="en">`,
				`id="app"`,
				`type="module"`,
				`src="./app.js"`,
			},
		},
		{
			path: "app.js",
			markers: []string{
				`import { App }`,
				`render(html`,
				`document.querySelector("#app")`,
			},
		},
		{
			path: "components/App.js",
			markers: []string{
				`ApiTester`,
				`AppShell`,
				`DocumentUpload`,
				`IngestionQueue`,
				`DatabaseManager`,
				`fetch("/api/v1/collections")`,
				`collectionCatalog`,
				`history.pushState`,
			},
		},
		{
			path: "components/AppShell.js",
			markers: []string{
				`app-shell`,
				`app-sidebar`,
				`app-header`,
				`content-scroll`,
			},
		},
		{
			path: "endpoints.js",
			markers: []string{
				`path: "/api/v1/collections"`,
				`chunkingDefaultsForDocumentType`,
				`size: 800, overlap: 120, parent_size: 2400`,
				`hnsw_ef: ""`,
				`hnsw_ef: "HNSW EF"`,
				`configured Qdrant HNSW search breadth`,
			},
		},
		{
			path: "components/ApiTester.js",
			markers: []string{
				`updatePath`,
				`usesChunkingDefaults`,
				`placeholder=${placeholder}`,
				`buildRequestPayload`,
				`validateRequestPayload`,
				`payload.hnsw_ef`,
				`ApiResponseContent`,
				`fetch(endpoint.path`,
				`structured-request-fields`,
				`CollectionSelect`,
				`endpoint-selector`,
				`<select value=${selectedID}`,
				`RequestPreview`,
			},
		},
		{
			path: "components/ApiResponse.js",
			markers: []string{
				`IngestionResponse`,
				`SearchResponse`,
				`EmbeddingResponse`,
				`RerankResponse`,
				`WebSearchResponse`,
				`AgenticSearchResponse`,
				`ResponseDisclosure`,
				`RawResponseDetails`,
				`maxVisibleSearchResults`,
				`maxVisibleEvidence`,
			},
		},
		{
			path: "components/DocumentUpload.js",
			markers: []string{
				`buildUploadFormData`,
				`<option value="legal">Legal</option>`,
				`<option value="json">JSON values</option>`,
				`<option value="code">Source declarations</option>`,
				`CollectionSelect`,
				`fetch("/api/v1/documents/upload"`,
				`upload-dropzone`,
				`UploadTask`,
			},
		},
		{
			path: "components/IngestionQueue.js",
			markers: []string{
				`const queueTaskLimit = 100;`,
				`const queueHistoryLimit = 500;`,
				"fetch(`/api/v1/tasks?limit=${taskLimit}`)",
				`visibilitychange`,
				`Load older tasks`,
				`QueueTaskCard`,
			},
		},
		{
			path: "components/common.js",
			markers: []string{
				`useMemo`,
				`onToggle`,
			},
		},
		{
			path: "components/DatabaseManager.js",
			markers: []string{
				`fetch("/api/v1/admin/database")`,
				`/api/v1/admin/database/records`,
				`parameters.set("collection"`,
				`CollectionSelect`,
				`collectionCatalog`,
				`deleteData`,
				`DatabaseRecordCard`,
			},
		},
		{
			path: "vendor/htm-preact.js",
			markers: []string{
				`as html`,
				`as render`,
				`as useState`,
			},
		},
		{
			path: "styles.css",
			markers: []string{
				`.app-shell`,
				`.content-scroll`,
				`.endpoint-toolbar`,
				`.response-disclosure`,
				`.search-result-list`,
				`.upload-layout`,
				`.queue-overview`,
				`.database-record-card`,
				`.structured-request-fields`,
				`.workspace-section`,
				`.upload-settings-grid`,
				`content-visibility`,
				`.response-list-limit`,
			},
		},
	}
	for _, test := range tests {
		content, err := fs.ReadFile(assets, test.path)
		if err != nil {
			t.Fatalf("read %s: %v", test.path, err)
		}
		for _, marker := range test.markers {
			if !strings.Contains(string(content), marker) {
				t.Errorf("%s does not contain %q", test.path, marker)
			}
		}
	}
}

func TestAppHeaderOmitsServiceStatusAndSubtitle(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("open embedded assets: %v", err)
	}
	tests := []struct {
		path      string
		forbidden []string
	}{
		{path: "components/App.js", forbidden: []string{`fetch("/readyz")`, `Service online`}},
		{path: "components/AppShell.js", forbidden: []string{`page.description`, `service-status`}},
	}
	for _, test := range tests {
		content, err := fs.ReadFile(assets, test.path)
		if err != nil {
			t.Fatalf("read %s: %v", test.path, err)
		}
		for _, forbidden := range test.forbidden {
			if strings.Contains(string(content), forbidden) {
				t.Errorf("%s unexpectedly contains %q", test.path, forbidden)
			}
		}
	}
}
