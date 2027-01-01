package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestNoneHoldsAndTakesNothing(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	connected := make(chan struct{})
	go func() {
		None{}.Run(ctx, func(string, string) { close(connected) })
	}()
	<-connected
	stop()
	store, _ := None{}.Store(t.Context(), "content")
	if _, err := store.Put(t.Context(), "x", strings.NewReader("x"), 1); !errors.Is(err, ErrNoBackend) {
		t.Errorf("Put = %v", err)
	}
	if _, err := store.Get(t.Context(), "x", 0, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get = %v", err)
	}
	if listed, err := store.List(t.Context()); err != nil || len(listed) != 0 {
		t.Errorf("List = %v, %v", listed, err)
	}
	if stores, err := (None{}).Stores(t.Context()); err != nil || len(stores) != 0 {
		t.Errorf("Stores = %v, %v", stores, err)
	}
	if _, err := (None{}).Open(t.Context(), "123"); err != nil {
		t.Errorf("Open = %v", err)
	}
	if _, made, err := (None{}).Create(t.Context(), "title"); err != nil || made == nil {
		t.Errorf("Create = %v", err)
	}
	if err := (None{}).Drop(t.Context(), "123"); err != nil {
		t.Errorf("Drop = %v", err)
	}
}
