package transport

import (
	"encoding/binary"
	"io"

	"keepsafe/internal/seal"
)

// UploadPartSize is how much plaintext the browser puts in each Upload Part,
// well under the 100 MB request limit of the reverse proxy (ADR-0006) once
// sealed.
const UploadPartSize = 16 << 20

// transportEpoch fills the header's Master Key epoch. Transport objects are
// never stored, so they belong to no epoch.
const transportEpoch = 0

// SealUploadPart seals one Upload Part, as the browser does. It opens only
// for its upload at its byte offset, so Parts can't be reordered, replayed
// or moved to another upload.
func SealUploadPart(sessionSecret []byte, uploadID string, offset int64, plaintext []byte) ([]byte, error) {
	return seal.Seal(seal.Keys{V1: Key(sessionSecret, Upload, []byte(uploadID))}, transportEpoch, partContext(uploadID, offset), plaintext)
}

// OpenUploadPart reverses SealUploadPart on the Gateway.
func OpenUploadPart(sessionSecret []byte, uploadID string, offset int64, sealed []byte) ([]byte, error) {
	return seal.OpenBytes(seal.Keys{V1: Key(sessionSecret, Upload, []byte(uploadID))}, partContext(uploadID, offset), sealed)
}

// NewUploadPartReader opens a sealed Upload Part of sealedSize bytes as it
// arrives, one authenticated segment at a time.
func NewUploadPartReader(sessionSecret []byte, uploadID string, offset int64, sealed io.Reader, sealedSize int64) (*seal.Reader, error) {
	return seal.NewReader(sealed, sealedSize, seal.Keys{V1: Key(sessionSecret, Upload, []byte(uploadID))}, partContext(uploadID, offset))
}

func partContext(uploadID string, offset int64) []byte {
	return seal.Context("upload-part", []byte(uploadID), binary.BigEndian.AppendUint64(nil, uint64(offset)))
}

// SealDownload starts sealing one download response on the Gateway: the
// plaintext range of a Version that starts at rangeStart, requested at path.
// Each response is its own sealed object, so any range works, and it opens
// only for that path, Version and range (ADR-0006). Close the Writer to
// finish it.
func SealDownload(destination io.Writer, sessionSecret []byte, path, versionID string, rangeStart int64) (*seal.Writer, error) {
	return seal.NewWriter(destination, seal.Keys{V1: Key(sessionSecret, Download, []byte(versionID))}, transportEpoch, downloadContext(path, versionID, rangeStart))
}

// OpenDownload opens one download response in the browser.
//
// shortcut: it opens the whole response at once, so the browser holds it all
// in memory; open it segment by segment when #21 plays large media.
func OpenDownload(sessionSecret []byte, path, versionID string, rangeStart int64, sealed []byte) ([]byte, error) {
	return seal.OpenBytes(seal.Keys{V1: Key(sessionSecret, Download, []byte(versionID))}, downloadContext(path, versionID, rangeStart), sealed)
}

func downloadContext(path, versionID string, rangeStart int64) []byte {
	return seal.Context("download", []byte(path), []byte(versionID), binary.BigEndian.AppendUint64(nil, uint64(rangeStart)))
}

// SealRequest seals a request body, as the browser does. requestID is random
// per request and travels in a header; the body opens only for that request
// ID, method and path.
func SealRequest(sessionSecret []byte, requestID, method, path string, plaintext []byte) ([]byte, error) {
	return seal.Seal(seal.Keys{V1: Key(sessionSecret, Upload, []byte(requestID))}, transportEpoch, bodyContext("request", method, path), plaintext)
}

// OpenRequest reverses SealRequest on the Gateway.
func OpenRequest(sessionSecret []byte, requestID, method, path string, sealed []byte) ([]byte, error) {
	return seal.OpenBytes(seal.Keys{V1: Key(sessionSecret, Upload, []byte(requestID))}, bodyContext("request", method, path), sealed)
}

// SealResponse seals a response body on the Gateway. It opens only as the
// response to the request it answers.
func SealResponse(sessionSecret []byte, requestID, method, path string, plaintext []byte) ([]byte, error) {
	return seal.Seal(seal.Keys{V1: Key(sessionSecret, Download, []byte(requestID))}, transportEpoch, bodyContext("response", method, path), plaintext)
}

// OpenResponse reverses SealResponse in the browser.
func OpenResponse(sessionSecret []byte, requestID, method, path string, sealed []byte) ([]byte, error) {
	return seal.OpenBytes(seal.Keys{V1: Key(sessionSecret, Download, []byte(requestID))}, bodyContext("response", method, path), sealed)
}

func bodyContext(purpose, method, path string) []byte {
	return seal.Context(purpose, []byte(method), []byte(path))
}
