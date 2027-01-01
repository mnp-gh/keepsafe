package r2

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"obsignet/internal/storage"
	"obsignet/internal/storage/s3"
	"obsignet/internal/storage/storagetest"
)

func TestS3StoreKeepsTheContract(t *testing.T) {
	storagetest.TestNamedStore(t, func(t *testing.T) storage.NamedStore {
		server := httptest.NewServer(&fakeBucket{name: "drive", objects: map[string][]byte{}})
		t.Cleanup(server.Close)
		client, err := minio.New(strings.TrimPrefix(server.URL, "http://"), &minio.Options{
			Creds:        credentials.NewStaticV4("key-id", "secret", ""),
			Region:       "auto",
			BucketLookup: minio.BucketLookupPath,
		})
		if err != nil {
			t.Fatal(err)
		}
		return s3.NewStore(client, "drive", "store")
	})
}
