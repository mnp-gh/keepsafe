package accounts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"obsignet/internal/storage"
)

type throttledPool struct {
	*fakePool
	waits map[string]storage.Waits
}

func (pool throttledPool) Waits() map[string]storage.Waits { return pool.waits }

type throttledSidecar struct {
	fakeSidecar
	waits map[string]storage.Waits
}

func (sidecar *throttledSidecar) Start(ctx context.Context, accounts []Account) (Pool, error) {
	pool, err := sidecar.fakeSidecar.Start(ctx, accounts)
	if err != nil {
		return nil, err
	}
	return throttledPool{pool.(*fakePool), sidecar.waits}, nil
}

// Check goes to the Sidecar for the account's Type, as Start does (#555).
func TestRouterChecksOnTheAccountsSidecar(t *testing.T) {
	rclone, telegram := &fakeSidecar{}, &fakeSidecar{}
	router := Router{ByType: map[string]Sidecar{"telegram": telegram}, Others: rclone}
	for _, account := range []Account{{ID: "koofr-1", Type: "koofr"}, {ID: "tg-1", Type: "telegram"}} {
		if err := router.Check(t.Context(), account); err != nil {
			t.Fatal(err)
		}
	}
	if len(rclone.checked) != 1 || rclone.checked[0].ID != "koofr-1" || len(telegram.checked) != 1 || telegram.checked[0].ID != "tg-1" {
		t.Errorf("rclone checked %+v, telegram %+v", rclone.checked, telegram.checked)
	}
	if err := (Router{ByType: map[string]Sidecar{"telegram": telegram}}).Check(t.Context(), Account{ID: "koofr-1", Type: "koofr"}); err == nil {
		t.Error("an account nothing runs passed its check")
	}
}

func TestRouterStartsEachAccountOnItsSidecar(t *testing.T) {
	rclone, telegram := &fakeSidecar{}, &throttledSidecar{waits: map[string]storage.Waits{"tg-1": {Count: 2, Last: time.Second}}}
	router := Router{ByType: map[string]Sidecar{"telegram": telegram}, Others: rclone}
	pool, err := router.Start(t.Context(), []Account{{ID: "gdrive", Type: "drive"}, {ID: "tg-1", Type: "telegram"}, {ID: "b2-free", Type: "b2"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rclone.started) != 2 || len(telegram.started) != 1 || telegram.started[0].ID != "tg-1" {
		t.Fatalf("rclone started %+v, telegram %+v", rclone.started, telegram.started)
	}
	if _, err := pool.Store("tg-1", "content").Put(t.Context(), "a", strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	if telegram.pool.stores["tg-1"] == nil || rclone.pool.stores["tg-1"] != nil {
		t.Error("tg-1's Store isn't on the Telegram sidecar")
	}
	if _, err := pool.Store("nobody", "content").List(t.Context()); err == nil {
		t.Error("a Store on an account that isn't started answered")
	}
	if waits := pool.(Throttled).Waits(); waits["tg-1"].Count != 2 {
		t.Errorf("waits %+v", waits)
	}

	if err := pool.Add(t.Context(), Account{ID: "tg-2", Type: "telegram"}); err != nil {
		t.Fatal(err)
	}
	if len(telegram.pool.added) != 1 || len(rclone.pool.added) != 0 {
		t.Errorf("tg-2 added to telegram %+v, rclone %+v", telegram.pool.added, rclone.pool.added)
	}
	if err := pool.Stop(t.Context()); err != nil || !rclone.pool.stopped || !telegram.pool.stopped {
		t.Errorf("stop: %v, rclone %v, telegram %v", err, rclone.pool.stopped, telegram.pool.stopped)
	}
}

func TestRouterLeavesOutWhatASidecarCantStart(t *testing.T) {
	failing := errors.New("no proxy")
	router := Router{ByType: map[string]Sidecar{"telegram": &fakeSidecar{fail: failing}}, Others: &fakeSidecar{}}
	pool, err := router.Start(t.Context(), []Account{{ID: "gdrive", Type: "drive"}, {ID: "tg-1", Type: "telegram"}})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(pool.Left()["tg-1"], failing) || pool.Left()["gdrive"] != nil {
		t.Errorf("left %v", pool.Left())
	}

	alone := Router{ByType: map[string]Sidecar{"telegram": &fakeSidecar{}}}
	pool, err = alone.Start(t.Context(), []Account{{ID: "gdrive", Type: "drive"}, {ID: "tg-1", Type: "telegram"}})
	if err != nil || pool.Left()["gdrive"] == nil || pool.Left()["tg-1"] != nil {
		t.Errorf("without rclone: %v, left %v", err, pool.Left())
	}
	if _, err := (Router{ByType: map[string]Sidecar{"telegram": &fakeSidecar{fail: failing}}}).Start(t.Context(), []Account{{ID: "tg-1", Type: "telegram"}}); !errors.Is(err, failing) {
		t.Errorf("every sidecar failing: %v", err)
	}
}

func TestRouterStartsASidecarForItsFirstAccount(t *testing.T) {
	telegram := &fakeSidecar{}
	pool, err := Router{ByType: map[string]Sidecar{"telegram": telegram}, Others: &fakeSidecar{}}.Start(t.Context(), []Account{{ID: "gdrive", Type: "drive"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Add(t.Context(), Account{ID: "tg-1", Type: "telegram"}); err != nil {
		t.Fatal(err)
	}
	if len(telegram.started) != 1 {
		t.Fatalf("telegram started %+v", telegram.started)
	}
	if _, err := pool.Room(t.Context(), "tg-1", 0, false); err != nil {
		t.Error(err)
	}
}

func TestRouterValidID(t *testing.T) {
	router := Router{ByType: map[string]Sidecar{"telegram": &fakeSidecar{}}, Others: &fakeSidecar{}}
	if !router.ValidID("tg-1") || router.ValidID("TG-1") || (Router{}).ValidID("tg-1") {
		t.Error("ValidID")
	}
}
