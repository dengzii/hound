package ports

import (
	"context"
	"io"
)

type StoredUpload struct {
	Key           string
	Filename      string
	MIMEType      string
	Size          int64
	ContentSHA256 string
}

type SaveUploadRequest struct {
	Filename string
	MIMEType string
	Content  io.Reader
}

type ReadSeekAtCloser interface {
	io.Reader
	io.ReaderAt
	io.Seeker
	io.Closer
}

type UploadStore interface {
	Save(context.Context, SaveUploadRequest) (StoredUpload, error)
	Open(context.Context, string) (ReadSeekAtCloser, error)
	Delete(context.Context, string) error
}
