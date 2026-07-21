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
				`app-header`,
				`top-navigation`,
				`tab-nav-item`,
				`content-scroll`,
			},
		},
		{
			path: "endpoints.js",
			markers: []string{
				`path: "/api/v1/collections"`,
				`body: { collection: "wikipedia", query: "Example query"`,
				`chunkingDefaultsForDocumentType`,
				`size: 800, overlap: 120, parent_size: 2400`,
				`hnsw_ef: 128`,
				`min_score: 0.5`,
				`hnsw_ef: "HNSW EF"`,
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
				`useState("search")`,
				`form="api-test-form" type="submit"`,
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
				"fetch(`/api/v1/admin/database${query ? `?${query}` : \"\"}`)",
				`/api/v1/admin/database/records`,
				`parameters.set("collection"`,
				`CollectionSelect`,
				`collectionCatalog`,
				`onChange=${selectCollection}`,
				`loadStatus(value)`,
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

func TestAPITesterUsesTopRequestActionWithoutJSONPreview(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("open embedded assets: %v", err)
	}
	for _, path := range []string{"components/ApiTester.js", "styles.css"} {
		content, err := fs.ReadFile(assets, path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, forbidden := range []string{"RequestPreview", "request-preview", "Preview request JSON"} {
			if strings.Contains(string(content), forbidden) {
				t.Errorf("%s unexpectedly contains %q", path, forbidden)
			}
		}
	}

	content, err := fs.ReadFile(assets, "components/ApiTester.js")
	if err != nil {
		t.Fatalf("read API Tester: %v", err)
	}
	sendButtonIndex := strings.Index(string(content), `<button class="primary-button" form="api-test-form"`)
	formIndex := strings.Index(string(content), `<form id="api-test-form"`)
	if sendButtonIndex < 0 || formIndex < 0 || sendButtonIndex > formIndex {
		t.Errorf("Request button must be rendered in the Request header above the form")
	}

	styles, err := fs.ReadFile(assets, "styles.css")
	if err != nil {
		t.Fatalf("read styles: %v", err)
	}
	for _, marker := range []string{
		`--workspace-content-width: 1680px;`,
		`grid-template-columns: repeat(2, 104px);`,
		`.panel-header-actions > button`,
	} {
		if !strings.Contains(string(styles), marker) {
			t.Errorf("styles.css does not contain %q", marker)
		}
	}
}

func TestSearchPresetsIncludeNumericTuningDefaults(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("open embedded assets: %v", err)
	}
	endpoints, err := fs.ReadFile(assets, "endpoints.js")
	if err != nil {
		t.Fatalf("read endpoints: %v", err)
	}
	for marker, want := range map[string]int{
		`hnsw_ef: 128`:   2,
		`min_score: 0.5`: 2,
	} {
		if count := strings.Count(string(endpoints), marker); count != want {
			t.Errorf("endpoints.js contains %q %d times, want %d", marker, count, want)
		}
	}

	apiTester, err := fs.ReadFile(assets, "components/ApiTester.js")
	if err != nil {
		t.Fatalf("read API Tester: %v", err)
	}
	if !strings.Contains(string(apiTester), `${pending ? "Sending…" : "Request"}`) {
		t.Error("API Tester submit action is not labeled Request")
	}
}

func TestAPITesterOmitsRedundantSimpleFieldHelp(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("open embedded assets: %v", err)
	}
	content, err := fs.ReadFile(assets, "endpoints.js")
	if err != nil {
		t.Fatalf("read endpoints: %v", err)
	}
	for _, forbidden := range []string{
		"Leave blank to use the server default.",
		"Leave blank to use the configured model.",
		"Leave blank to return results at any score.",
		"Maximum matching child chunks returned per parent.",
		"Vector contribution to hybrid result fusion.",
		"Keyword contribution to hybrid result fusion.",
		"Auto works for most content; select a format to override detection.",
		"Prefilled from the selected document profile",
		"Optional conservative token ceiling",
		"Leave blank to use the configured safety level.",
	} {
		if strings.Contains(string(content), forbidden) {
			t.Errorf("endpoints.js unexpectedly contains redundant helper text %q", forbidden)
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

func TestAppUsesTopTabNavigation(t *testing.T) {
	assets, err := FS()
	if err != nil {
		t.Fatalf("open embedded assets: %v", err)
	}
	content, err := fs.ReadFile(assets, "components/AppShell.js")
	if err != nil {
		t.Fatalf("read AppShell: %v", err)
	}
	for _, marker := range []string{
		`{ id: "api", label: "API" }`,
		`{ id: "upload", label: "Upload" }`,
		`{ id: "queue", label: "Ingest" }`,
		`{ id: "database", label: "Database" }`,
		`<nav class="top-navigation"`,
	} {
		if !strings.Contains(string(content), marker) {
			t.Errorf("AppShell.js does not contain %q", marker)
		}
	}
	for _, forbidden := range []string{`app-sidebar`, `sidebar-navigation`, `nav-icon`} {
		if strings.Contains(string(content), forbidden) {
			t.Errorf("AppShell.js unexpectedly contains %q", forbidden)
		}
	}
}
