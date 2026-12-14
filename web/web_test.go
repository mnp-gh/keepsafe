package web

import (
	"io/fs"
	"testing"
)

// Built or not, the Gateway has a page to serve.
func TestAppHasIndex(t *testing.T) {
	if _, err := fs.Stat(App, "index.html"); err != nil {
		t.Fatal(err)
	}
}
