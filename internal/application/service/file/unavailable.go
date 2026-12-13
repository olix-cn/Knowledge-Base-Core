package file

import (
	"context"
	"io"
	"mime/multipart"
)

// Unavailable preserves an explicit binding failure for callers that resolve
// a FileService before they know which operation will be performed.
type Unavailable struct{ Err error }

func (s Unavailable) CheckConnectivity(context.Context) error { return s.Err }
func (s Unavailable) SaveFile(context.Context, *multipart.FileHeader, uint64, string) (string, error) {
	return "", s.Err
}
func (s Unavailable) SaveBytes(context.Context, []byte, uint64, string, bool) (string, error) {
	return "", s.Err
}
func (s Unavailable) GetFile(context.Context, string) (io.ReadCloser, error) { return nil, s.Err }
func (s Unavailable) GetFileURL(context.Context, string) (string, error)     { return "", s.Err }
func (s Unavailable) DeleteFile(context.Context, string) error               { return s.Err }
func (s Unavailable) CopyFile(context.Context, string, uint64, string) (string, error) {
	return "", s.Err
}
