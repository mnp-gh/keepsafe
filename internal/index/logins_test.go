package index

import (
	"testing"
	"time"

	"obsignet/internal/journal"
)

func TestLoginsSurviveASnapshot(t *testing.T) {
	built := New()
	apply := func(change journal.Change) error {
		return built.Apply(journal.Record{Time: time.Now(), Changes: []journal.Change{change}})
	}
	if err := apply(journal.Change{Kind: journal.AccountLogin, Account: "telegram-2", User: "42", Login: "@me"}); err != nil {
		t.Fatal(err)
	}
	if err := apply(journal.Change{Kind: journal.AccountEmail, Account: "gdrive", Email: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	if apply(journal.Change{Kind: journal.AccountLogin, Account: "telegram-3"}) == nil {
		t.Error("a login with no user")
	}
	snapshot, _ := built.Snapshot()
	restored := New()
	if err := restored.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if got := restored.Logins(); len(got) != 1 || got["telegram-2"] != (Login{User: "42", Login: "@me"}) {
		t.Errorf("logins %v", got)
	}
	if got := restored.Emails(); got["gdrive"] != "me@example.com" {
		t.Errorf("emails %v", got)
	}
}
