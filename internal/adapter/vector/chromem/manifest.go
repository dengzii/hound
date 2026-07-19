package chromem

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	collectionManifestFile    = "collections.json"
	collectionManifestVersion = 1
)

type collectionDefinition struct {
	Dimensions int    `json:"dimensions"`
	Metric     string `json:"metric"`
}

type collectionManifest struct {
	Version     int                             `json:"version"`
	Collections map[string]collectionDefinition `json:"collections"`
}

func loadCollectionDefinitions(path string) (map[string]collectionDefinition, error) {
	manifestPath := filepath.Join(path, collectionManifestFile)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return make(map[string]collectionDefinition), nil
		}
		return nil, fmt.Errorf("read chromem collection manifest: %w", err)
	}
	var manifest collectionManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("decode chromem collection manifest: %w", err)
	}
	if manifest.Version != collectionManifestVersion {
		return nil, fmt.Errorf("unsupported chromem collection manifest version %d", manifest.Version)
	}
	if manifest.Collections == nil {
		manifest.Collections = make(map[string]collectionDefinition)
	}
	for name, definition := range manifest.Collections {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("chromem collection manifest contains an empty name")
		}
		if definition.Dimensions <= 0 {
			return nil, fmt.Errorf("chromem collection %q has invalid dimension %d", name, definition.Dimensions)
		}
		if definition.Metric != "cosine" {
			return nil, fmt.Errorf("chromem collection %q has unsupported metric %q", name, definition.Metric)
		}
	}
	return manifest.Collections, nil
}

func writeCollectionDefinitions(path string, definitions map[string]collectionDefinition) error {
	manifest := collectionManifest{
		Version:     collectionManifestVersion,
		Collections: definitions,
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("encode chromem collection manifest: %w", err)
	}
	data = append(data, '\n')
	manifestPath := filepath.Join(path, collectionManifestFile)
	if err := os.WriteFile(manifestPath, data, 0o600); err != nil {
		return fmt.Errorf("write chromem collection manifest: %w", err)
	}
	if err := os.Chmod(manifestPath, 0o600); err != nil {
		return fmt.Errorf("secure chromem collection manifest: %w", err)
	}
	return nil
}
