package accounts

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

const loginsFile = "accounts-logins"

const loginsKeys = "accounts-logins"

var loginsContext = seal.Context("accounts-logins")

type login struct {
	Until   time.Time     `json:"until,omitzero"`
	Next    time.Duration `json:"next,omitempty"`
	TooMany bool          `json:"too_many,omitempty"`
	AsSaved bool          `json:"as_saved,omitempty"`
}

func (runner *Runner) loginsPath() string { return filepath.Join(runner.Secrets.DataDir, loginsFile) }

func (runner *Runner) readLogins(key keys.MasterKeys) {
	plain, err := seal.ReadFile(runner.loginsPath(), key.BackendKeys(loginsKeys), keys.Epoch, loginsContext)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var logins map[string]login
	if err == nil {
		err = json.Unmarshal(plain, &logins)
	}
	if err != nil {
		log.Printf("Storage Accounts: the logins kept: %v", err)
		return
	}
	runner.mu.Lock()
	defer runner.mu.Unlock()
	runner.waits = logins
}

func (open *Open) keepLogins() {
	open.runner.mu.Lock()
	plain, err := json.Marshal(open.runner.waits)
	open.runner.mu.Unlock()
	if err == nil {
		err = seal.WriteFile(open.runner.loginsPath(), open.loginKeys, keys.Epoch, loginsContext, plain)
	}
	if err != nil {
		log.Printf("Storage Accounts: keeping the logins: %v", err)
	}
}

func (runner *Runner) clock() time.Time {
	if runner.now != nil {
		return runner.now()
	}
	return time.Now()
}

func (runner *Runner) change(id string, change func(*login)) login {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	if runner.waits == nil {
		runner.waits = map[string]login{}
	}
	each := runner.waits[id]
	change(&each)
	runner.waits[id] = each
	return each
}

func (runner *Runner) get(id string) login {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	return runner.waits[id]
}

func (runner *Runner) refused(id string, err error) login {
	return runner.change(id, func(each *login) {
		if each.Next == 0 {
			each.Next = FirstWait
		}
		each.Until, each.TooMany = runner.clock().Add(each.Next), errors.Is(err, ErrTooManyTries)
		each.Next = min(2*each.Next, LongestWait)
	})
}

func (open *Open) signedIn(id string) {
	if open.runner.get(id).Until.IsZero() {
		return
	}
	open.runner.change(id, func(each *login) { each.Until, each.Next, each.TooMany = time.Time{}, 0, false })
	open.keepLogins()
}

func (runner *Runner) read(id string, asSaved bool) bool {
	if runner.get(id).AsSaved == asSaved {
		return false
	}
	runner.change(id, func(each *login) { each.AsSaved = asSaved })
	return true
}

func (runner *Runner) asSaved(id string) bool { return runner.get(id).AsSaved }

func (runner *Runner) waiting(id string) (login, bool) {
	each := runner.get(id)
	return each, !each.Until.IsZero() && runner.clock().Before(each.Until)
}

func (runner *Runner) due(id string) bool {
	each := runner.get(id)
	return !each.Until.IsZero() && !runner.clock().Before(each.Until)
}

func (runner *Runner) hurry(id string) bool {
	if runner.get(id).Until.IsZero() {
		return false
	}
	runner.change(id, func(each *login) { each.Until = runner.clock() })
	return true
}

func (runner *Runner) forget(id string) {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	delete(runner.waits, id)
}
