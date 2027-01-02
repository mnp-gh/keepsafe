package telegram

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type failingInvoker struct {
	err             error
	failures, calls int
}

func (invoker *failingInvoker) Invoke(context.Context, bin.Encoder, bin.Decoder) error {
	invoker.calls++
	if invoker.calls <= invoker.failures {
		return invoker.err
	}
	return nil
}

func TestTimedOutReadsAreRetried(t *testing.T) {
	timeout := tgerr.New(-503, "Timeout")
	all := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	for name, test := range map[string]struct {
		input    bin.Encoder
		err      error
		failures int
		waits    []time.Duration
		fails    bool
	}{
		"a read that recovers":      {&tg.UploadGetFileRequest{}, timeout, 2, all[:2], false},
		"a read on its last retry":  {&tg.UploadGetFileRequest{}, timeout, 5, all, false},
		"a read that never answers": {&tg.UploadGetFileRequest{}, timeout, 9, all, true},
		"another error":             {&tg.UploadGetFileRequest{}, tgerr.New(400, "OFFSET_INVALID"), 1, nil, true},
		"another call":              {&tg.MessagesSendMediaRequest{}, timeout, 1, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			invoker := &failingInvoker{err: test.err, failures: test.failures}
			var waits []time.Duration
			recordSleep := func(_ context.Context, wait time.Duration) error {
				waits = append(waits, wait)
				return nil
			}
			err := retryTimedOutReads(recordSleep).Handle(invoker).Invoke(t.Context(), test.input, &tg.UploadFileBox{})
			if (err != nil) != test.fails || test.fails && !errors.Is(err, test.err) {
				t.Errorf("err = %v", err)
			}
			if !slices.Equal(waits, test.waits) || invoker.calls != len(test.waits)+1 {
				t.Errorf("%d calls, waits %v; want %v", invoker.calls, waits, test.waits)
			}
		})
	}
}

func TestTimedOutReadsStopWhenContextEnds(t *testing.T) {
	invoker := &failingInvoker{err: tgerr.New(-503, "Timeout"), failures: 1}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := retryTimedOutReads(sleep).Handle(invoker).Invoke(ctx, &tg.UploadGetFileRequest{}, &tg.UploadFileBox{})
	if !errors.Is(err, context.Canceled) || invoker.calls != 1 {
		t.Errorf("err %v after %d calls, want context.Canceled after 1", err, invoker.calls)
	}
}
