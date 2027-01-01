package gateway

import (
	"errors"
	"time"

	"obsignet/internal/journal"
	"obsignet/internal/vault"
)

func stagingStatus(status vault.Status, now time.Time) map[string]any {
	staging := map[string]any{"files": status.Staged.Versions, "bytes": status.Staged.Bytes, "cap": status.Staged.Cap}
	if saving := status.Saving; saving.Records > 0 {
		staging["saving"] = map[string]any{"records": saving.Records, "seconds": int64(now.Sub(saving.Since).Seconds())}
	}
	switch stopped := status.Saving.Stopped; {
	case errors.Is(stopped, journal.ErrSecondWriter):
		staging["stopped"] = "second_writer"
	case errors.Is(stopped, journal.ErrSetAside):
		staging["stopped"] = "set_aside"
	}
	return staging
}
