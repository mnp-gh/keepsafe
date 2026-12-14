package transport

import (
	"bytes"
	"testing"
)

func TestUploadPartOpensOnlyWhereItWasSealed(t *testing.T) {
	secret := bytes.Repeat([]byte{1}, SecretSize)
	part := bytes.Repeat([]byte("part"), 1000)
	sealed, err := SealUploadPart(secret, "upload-1", UploadPartSize, part)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenUploadPart(secret, "upload-1", UploadPartSize, sealed); err != nil || !bytes.Equal(got, part) {
		t.Fatalf("OpenUploadPart = %v", err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"other offset": func() ([]byte, error) { return OpenUploadPart(secret, "upload-1", 0, sealed) },
		"other upload": func() ([]byte, error) { return OpenUploadPart(secret, "upload-2", UploadPartSize, sealed) },
		"other session": func() ([]byte, error) {
			return OpenUploadPart(make([]byte, SecretSize), "upload-1", UploadPartSize, sealed)
		},
		"as a download": func() ([]byte, error) { return OpenDownload(secret, "/x", "upload-1", UploadPartSize, sealed) },
	} {
		if _, err := open(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
}

func TestDownloadOpensOnlyForItsRequest(t *testing.T) {
	secret := bytes.Repeat([]byte{2}, SecretSize)
	content := bytes.Repeat([]byte("video"), 30_000) // several segments
	var sealed bytes.Buffer
	writer, err := SealDownload(&sealed, secret, "/versions/v1", "v1", 4096)
	if err != nil {
		t.Fatal(err)
	}
	writer.Write(content)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	if got, err := OpenDownload(secret, "/versions/v1", "v1", 4096, sealed.Bytes()); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("OpenDownload = %v", err)
	}
	for name, request := range map[string]struct {
		path, version string
		start         int64
	}{
		"other path":    {"/versions/v2", "v1", 4096},
		"other Version": {"/versions/v1", "v2", 4096},
		"other range":   {"/versions/v1", "v1", 0},
	} {
		if _, err := OpenDownload(secret, request.path, request.version, request.start, sealed.Bytes()); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
}

func TestBodiesOpenOnlyForTheirRequest(t *testing.T) {
	secret := bytes.Repeat([]byte{3}, SecretSize)
	body := []byte(`{"name":"report.pdf"}`)
	request, err := SealRequest(secret, "r1", "POST", "/uploads", body)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenRequest(secret, "r1", "POST", "/uploads", request); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("OpenRequest = %v", err)
	}
	response, _ := SealResponse(secret, "r1", "POST", "/uploads", body)
	if got, err := OpenResponse(secret, "r1", "POST", "/uploads", response); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("OpenResponse = %v", err)
	}

	for name, open := range map[string]func() ([]byte, error){
		"other request ID": func() ([]byte, error) { return OpenRequest(secret, "r2", "POST", "/uploads", request) },
		"other method":     func() ([]byte, error) { return OpenRequest(secret, "r1", "PUT", "/uploads", request) },
		"other path":       func() ([]byte, error) { return OpenRequest(secret, "r1", "POST", "/trash", request) },
		"request as response": func() ([]byte, error) {
			return OpenResponse(secret, "r1", "POST", "/uploads", request)
		},
		"response as request": func() ([]byte, error) {
			return OpenRequest(secret, "r1", "POST", "/uploads", response)
		},
	} {
		if _, err := open(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
}
