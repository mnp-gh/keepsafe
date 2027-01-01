package telegram

import (
	"context"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// waitOutFloodWait retries a request after the wait Telegram asks for
// (FLOOD_WAIT_n), so a burst of uploads slows down instead of failing.
// sleep returns early with an error when ctx ends, for example at Lock;
// noted hears of each wait first (#474).
func waitOutFloodWait(sleep func(context.Context, time.Duration) error, noted func(time.Duration)) telegram.Middleware {
	return telegram.MiddlewareFunc(func(next tg.Invoker) telegram.InvokeFunc {
		return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
			for {
				err := next.Invoke(ctx, input, output)
				wait, isFloodWait := tgerr.AsFloodWait(err)
				if !isFloodWait {
					return err
				}
				noted(wait)
				if err := sleep(ctx, wait+time.Second); err != nil {
					return err
				}
			}
		}
	})
}

func sleep(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
