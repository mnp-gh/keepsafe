package telegram

import (
	"context"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	timedOut    = -503
	readRetries = 5
)

func retryTimedOutReads(sleep func(context.Context, time.Duration) error) telegram.Middleware {
	return telegram.MiddlewareFunc(func(next tg.Invoker) telegram.InvokeFunc {
		return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
			_, reading := input.(*tg.UploadGetFileRequest)
			for retry := 0; ; retry++ {
				err := next.Invoke(ctx, input, output)
				if !reading || retry == readRetries || !tgerr.IsCode(err, timedOut) {
					return err
				}
				if err := sleep(ctx, time.Second<<retry); err != nil {
					return err
				}
			}
		}
	})
}
