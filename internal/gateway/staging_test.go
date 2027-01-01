package gateway

import (
	"encoding/json"
	"testing"
	"time"

	"obsignet/internal/journal"
	"obsignet/internal/staging"
	"obsignet/internal/vault"
)

func TestStagingSaysWhatTheJournalsStillSave(t *testing.T) {
	now := time.Unix(1000, 0)
	cases := map[string]struct {
		saving journal.Saving
		want   string
	}{
		"nothing waits": {journal.Saving{}, `{"bytes":0,"cap":8,"files":0}`},
		"saving":        {journal.Saving{Records: 2, Since: now.Add(-11 * time.Minute)}, `{"bytes":0,"cap":8,"files":0,"saving":{"records":2,"seconds":660}}`},
		"second writer": {journal.Saving{Records: 1, Since: now, Stopped: journal.ErrSecondWriter}, `{"bytes":0,"cap":8,"files":0,"saving":{"records":1,"seconds":0},"stopped":"second_writer"}`},
		"set aside":     {journal.Saving{Stopped: journal.ErrSetAside}, `{"bytes":0,"cap":8,"files":0,"stopped":"set_aside"}`},
	}
	for name, c := range cases {
		got, err := json.Marshal(stagingStatus(vault.Status{Staged: staging.Usage{Cap: 8}, Saving: c.saving}, now))
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %s, %v; want %s", name, got, err, c.want)
		}
	}
}
