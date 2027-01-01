// Package contenttest makes Versions for tests.
package contenttest

import (
	"bytes"
	"context"
	"io"

	"obsignet/internal/content"
	"obsignet/internal/keys"
	"obsignet/internal/storage"
)

// Store seals size bytes of plaintext as a Version and puts its Chunks in
// store, as Staging would seal and upload them.
func Store(ctx context.Context, store storage.Store, masterKey keys.MasterKeys, plaintext io.Reader, size int64) (content.Version, error) {
	var chunks []*bytes.Buffer
	writer, err := content.NewWriter(masterKey, size, func(int) (io.WriteCloser, error) {
		chunk := &bytes.Buffer{}
		chunks = append(chunks, chunk)
		return nopCloser{chunk}, nil
	})
	if err != nil {
		return content.Version{}, err
	}
	if _, err := io.Copy(writer, plaintext); err != nil {
		writer.Close()
		return content.Version{}, err
	}
	if err := writer.Close(); err != nil {
		return content.Version{}, err
	}
	version := writer.Version()
	for i := range version.Chunks {
		if err := content.PutChunk(ctx, store, &version.Chunks[i], chunks[i]); err != nil {
			return content.Version{}, err
		}
	}
	return version, nil
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }
