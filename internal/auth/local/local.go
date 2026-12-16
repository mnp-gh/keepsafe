// Package local is an auth.Identity for a Gateway run on the Owner's own
// machine, with no identity provider in front of it: every request is the
// Owner's. Only requests addressed to this machine by name (localhost,
// 127.0.0.1 or [::1]) are let through, so a website the browser has open
// can't reach the drive by pointing its own domain at 127.0.0.1 (DNS
// rebinding). Keeping other machines out is the listener's job: publish the
// port on 127.0.0.1 only.
package local

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"keepsafe/internal/auth"
)

// never is the Login's expiry: sessions end only on Lock, logout or restart.
var never = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// New is the Identity that names owner on every request addressed to this
// machine.
func New(owner string) auth.Identity {
	return func(r *http.Request) (auth.Login, error) {
		switch (&url.URL{Host: r.Host}).Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return auth.Login{Email: owner, Expires: never}, nil
		}
		return auth.Login{}, errors.New("local: request not addressed to localhost")
	}
}
