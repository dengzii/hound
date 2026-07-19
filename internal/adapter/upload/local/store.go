package local

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dengzii/hound/internal/ports"
)

const copyBufferSize = 64 << 10

type Config struct {
	Root string
}

type Store struct {
	root string
}

var _ ports.UploadStore = (*Store)(nil)

func New(config Config) (*Store, error) {
	root := strings.TrimSpace(config.Root)
	if root == "" {
		return nil, fmt.Errorf("upload storage root is required")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve upload storage root: %w", err)
	}
	if err := os.MkdirAll(absoluteRoot, 0o750); err != nil {
		return nil, fmt.Errorf("create upload storage root: %w", err)
	}
	return &Store{root: absoluteRoot}, nil
}

func (store *Store) Save(ctx context.Context, request ports.SaveUploadRequest) (ports.StoredUpload, error) {
	if err := ctx.Err(); err != nil {
		return ports.StoredUpload{}, err
	}
	if request.Content == nil {
		return ports.StoredUpload{}, fmt.Errorf("upload content is required")
	}
	filename, err := safeFilename(request.Filename)
	if err != nil {
		return ports.StoredUpload{}, err
	}
	uploadID, err := randomID()
	if err != nil {
		return ports.StoredUpload{}, fmt.Errorf("create upload ID: %w", err)
	}
	directory := filepath.Join(store.root, time.Now().UTC().Format("2006-01-02"), uploadID)
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return ports.StoredUpload{}, fmt.Errorf("create upload directory: %w", err)
	}

	temporary, err := os.CreateTemp(directory, ".upload-*")
	if err != nil {
		_ = os.Remove(directory)
		return ports.StoredUpload{}, fmt.Errorf("create upload file: %w", err)
	}
	temporaryPath := temporary.Name()
	removeTemporary := true
	defer func() {
		if removeTemporary {
			_ = os.Remove(temporaryPath)
			_ = os.Remove(directory)
		}
	}()

	hasher := sha256.New()
	buffer := make([]byte, copyBufferSize)
	written, copyErr := io.CopyBuffer(io.MultiWriter(temporary, hasher), contextReader{ctx: ctx, reader: request.Content}, buffer)
	syncErr := temporary.Sync()
	closeErr := temporary.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return ports.StoredUpload{}, fmt.Errorf("persist upload %q: %w", filename, err)
	}

	finalPath := filepath.Join(directory, filename)
	if err := os.Rename(temporaryPath, finalPath); err != nil {
		return ports.StoredUpload{}, fmt.Errorf("publish upload %q: %w", filename, err)
	}
	removeTemporary = false
	key, err := filepath.Rel(store.root, finalPath)
	if err != nil {
		return ports.StoredUpload{}, fmt.Errorf("create upload storage key: %w", err)
	}
	return ports.StoredUpload{
		Key:           filepath.ToSlash(key),
		Filename:      filename,
		MIMEType:      strings.TrimSpace(request.MIMEType),
		Size:          written,
		ContentSHA256: hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

func (store *Store) Open(ctx context.Context, key string) (ports.ReadSeekAtCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := store.resolve(key)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open stored upload: %w", err)
	}
	return file, nil
}

func (store *Store) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := store.resolve(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete stored upload: %w", err)
	}
	_ = os.Remove(filepath.Dir(path))
	return nil
}

func (store *Store) resolve(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", fmt.Errorf("upload storage key is required")
	}
	clean := filepath.Clean(filepath.FromSlash(key))
	if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid upload storage key %q", key)
	}
	path := filepath.Join(store.root, clean)
	relative, err := filepath.Rel(store.root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid upload storage key %q", key)
	}
	return path, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (reader contextReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.reader.Read(buffer)
}

func safeFilename(value string) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	filename := filepath.Base(value)
	if filename == "" || filename == "." || filename == ".." || filename == "/" {
		return "", fmt.Errorf("upload filename is required")
	}
	return filename, nil
}

func randomID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}
