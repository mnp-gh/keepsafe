package accounts

import (
	"context"
	"errors"
)

// ErrLogin means the service refused a code or password typed to sign in:
// it may be typed again.
var ErrLogin = errors.New("accounts: the code or password is wrong")

// SignIn is a sign-in in steps, begun from the browser (#544): the code the
// service sent, then the password if the login has one. A wrong code or
// password gives ErrLogin.
type SignIn interface {
	// Code answers the code sent, and says whether a password is needed
	// next.
	Code(ctx context.Context, code string) (password bool, err error)
	Password(ctx context.Context, password string) error
	// Login is who it signed in as: user, a stable ID, and login, as
	// shown. Secrets are what to seal for the account.
	Login() (user, login string)
	Secrets() (map[string]string, error)
	// Close ends the sign-in, done or not.
	Close()
}
