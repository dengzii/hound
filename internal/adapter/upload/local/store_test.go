package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/ports"
)

func TestStorePersistsUploadWithBoundedReads(t *testing.T) {
	store, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("create upload store: %v", err)
	}
	content := bytes.Repeat([]byte("streamed-content-"), 16<<10)
	reader := &trackingReader{reader: bytes.NewReader(content)}
	stored, err := store.Save(context.Background(), ports.SaveUploadRequest{
		Filename: "docs/guide.txt",
		MIMEType: "text/plain",
		Content:  reader,
	})
	if err != nil {
		t.Fatalf("save upload: %v", err)
	}
	if reader.maxRead > copyBufferSize {
		t.Fatalf("upload read buffer exceeded limit: %d", reader.maxRead)
	}
	hash := sha256.Sum256(content)
	if stored.Filename != "guide.txt" || stored.Size != int64(len(content)) || stored.ContentSHA256 != hex.EncodeToString(hash[:]) {
		t.Fatalf("unexpected stored upload: %#v", stored)
	}
	if strings.Contains(stored.Key, "\\") || strings.HasPrefix(stored.Key, "/") {
		t.Fatalf("storage key is not portable: %q", stored.Key)
	}

	file, err := store.Open(context.Background(), stored.Key)
	if err != nil {
		t.Fatalf("open upload: %v", err)
	}
	var restored bytes.Buffer
	buffer := make([]byte, 17<<10)
	if _, err := io.CopyBuffer(&restored, file, buffer); err != nil {
		_ = file.Close()
		t.Fatalf("read upload: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close upload: %v", err)
	}
	if !bytes.Equal(restored.Bytes(), content) {
		t.Fatal("stored upload content changed")
	}
	if err := store.Delete(context.Background(), stored.Key); err != nil {
		t.Fatalf("delete upload: %v", err)
	}
	if _, err := store.Open(context.Background(), stored.Key); err == nil {
		t.Fatal("deleted upload is still readable")
	}
}

func TestStoreRejectsTraversalKey(t *testing.T) {
	store, err := New(Config{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("create upload store: %v", err)
	}
	if _, err := store.Open(context.Background(), "../outside"); err == nil {
		t.Fatal("expected traversal key rejection")
	}
	if _, err := store.Save(context.Background(), ports.SaveUploadRequest{Filename: "..", Content: strings.NewReader("content")}); err == nil {
		t.Fatal("expected unsafe filename rejection")
	}
}

type trackingReader struct {
	reader  io.Reader
	maxRead int
}

func (reader *trackingReader) Read(buffer []byte) (int, error) {
	reader.maxRead = max(reader.maxRead, len(buffer))
	return reader.reader.Read(buffer)
}
