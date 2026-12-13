package telegram

import (
	"context"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// floodingInvoker fails with FLOOD_WAIT_7 a few times, then succeeds.
type floodingInvoker struct{ floods, calls int }

func (invoker *floodingInvoker) Invoke(context.Context, bin.Encoder, bin.Decoder) error {
	invoker.calls++
	if invoker.calls <= invoker.floods {
		return tgerr.New(420, "FLOOD_WAIT_7")
	}
	return nil
}

func TestFloodWaitIsWaitedOutAndRetried(t *testing.T) {
	invoker := &floodingInvoker{floods: 2}
	var waits []time.Duration
	recordSleep := func(_ context.Context, wait time.Duration) error {
		waits = append(waits, wait)
		return nil
	}

	err := waitOutFloodWait(recordSleep).Handle(invoker).Invoke(context.Background(), &tg.HelpGetConfigRequest{}, &tg.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if invoker.calls != 3 || len(waits) != 2 || waits[0] != 8*time.Second {
		t.Errorf("calls %d, waits %v; want 3 calls and two 8s waits", invoker.calls, waits)
	}
}

func TestFloodWaitStopsWhenContextEnds(t *testing.T) {
	invoker := &floodingInvoker{floods: 1}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := waitOutFloodWait(sleep).Handle(invoker).Invoke(ctx, &tg.HelpGetConfigRequest{}, &tg.Config{})
	if err != context.Canceled || invoker.calls != 1 {
		t.Errorf("err %v after %d calls, want context.Canceled after 1", err, invoker.calls)
	}
}
