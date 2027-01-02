package vault

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"obsignet/internal/content"
	"obsignet/internal/journal"
	"obsignet/internal/placement"
)

type settingsBody struct {
	Asking string `json:"asking,omitempty"`
	// Scheme is how new files are kept on the Storage Accounts (#362).
	Scheme *content.Scheme `json:"scheme,omitempty"`
	// Convert is whether files already stored are converted to Scheme too
	// (#626). Set only with Scheme; absent, they are not.
	Convert bool `json:"convert,omitempty"`
	// ConvertBytes is how much stored data converting to each of Offered
	// would convert. Read, not set.
	ConvertBytes []int64 `json:"convert_bytes,omitempty"`
	// Offered are the schemes it may be set to: only with Storage Accounts,
	// and read, not set.
	Offered []content.Scheme `json:"offered,omitempty"`
	// Places are how many accounts with room new files spread over,
	// Telegram among them (#465, #543): a scheme with more pieces doubles
	// some up. Read, not set.
	Places int `json:"places,omitempty"`
	// Accounts are the only Storage Accounts a Compartment keeps its files
	// on (#424): absent or empty for every one. Read where it may be set.
	Accounts *[]string `json:"accounts,omitempty"`
	// Where is how a Compartment's One copy files go among them where no
	// folder chose (#573): journal.WhereOrder or journal.WhereSpread.
	// Absent when set keeps it as it is.
	Where string `json:"where,omitempty"`
}

// Settings answers the settings of the drive, or of the Compartment the
// request names.
func (vault *Vault) Settings(request Request) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		scheme := session.files.Scheme()
		body := settingsBody{Asking: session.files.Asking(), Scheme: &scheme, Offered: vault.offered(session)}
		if body.Offered != nil {
			body.Places = len(session.files.Rooms())
			body.Convert, body.ConvertBytes = session.files.Converting(), session.files.ConvertBytes(body.Offered)
		}
		if session.compartment && session.files.Placing() {
			chosen := session.files.Chosen()
			if chosen == nil {
				chosen = []string{}
			}
			body.Accounts = &chosen
			body.Where = oneCopyRule(session.files.ChosenSpread())
		}
		return body, nil
	})
}

// SetSettings changes them; only the Owner may.
func (vault *Vault) SetSettings(ctx context.Context, request Request) ([]byte, error) {
	var body settingsBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		refusal := refuseChosen(session, body.Accounts, body.Where)
		if refusal == nil {
			refusal = vault.refuseScheme(session, body.Scheme, body.Convert)
		}
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case body.Asking == "" && body.Scheme == nil && body.Accounts == nil && body.Where == "":
			return nil, ErrBadRequest
		case refusal != nil:
			return nil, refusal
		case body.Asking != "" && body.Asking != journal.AskAlways && body.Asking != journal.AskOptional:
			return nil, ErrBadRequest
		}
		if body.Asking != "" {
			if err := session.files.SetAsking(ctx, body.Asking); err != nil {
				return nil, err
			}
		}
		if err := vault.setChosen(ctx, session, body.Accounts, body.Where); err != nil {
			return nil, err
		}
		return nil, vault.setScheme(ctx, session, body.Scheme, body.Convert)
	})
}

func (vault *Vault) refuseScheme(session opened, scheme *content.Scheme, convert bool) error {
	switch {
	case convert && (scheme == nil || !session.files.Placing()):
		return ErrBadRequest
	case scheme != nil && !offers(vault.offered(session), *scheme) && *scheme != session.files.Scheme():
		return ErrBadRequest
	}
	return nil
}

func (vault *Vault) setScheme(ctx context.Context, session opened, scheme *content.Scheme, convert bool) error {
	if scheme == nil || *scheme == session.files.Scheme() && convert == session.files.Converting() {
		return nil
	}
	if err := session.files.SetScheme(ctx, *scheme, convert); err != nil {
		return err
	}
	vault.urge()
	return nil
}

func (vault *Vault) setChosen(ctx context.Context, session opened, accounts *[]string, where string) error {
	chosen, spread := session.files.Chosen(), session.files.ChosenSpread()
	moved := accounts != nil && !slices.Equal(slices.Sorted(slices.Values(*accounts)), chosen)
	if !moved && (where == "" || (where == journal.WhereSpread) == spread) {
		return nil
	}
	if accounts != nil {
		chosen = *accounts
	}
	if where != "" {
		spread = where == journal.WhereSpread
	}
	if err := session.files.SetChosen(ctx, chosen, spread); err != nil || !moved {
		return err
	}
	vault.urge()
	if each := vault.spaceOf(session.files); each != nil {
		select {
		case each.place <- struct{}{}:
		default:
		}
	}
	return nil
}

func refuseChosen(session opened, accounts *[]string, where string) error {
	switch {
	case accounts == nil && where == "":
		return nil
	case where != "" && where != journal.WhereOrder && where != journal.WhereSpread:
		return ErrBadRequest
	case !session.compartment || !session.files.Placing():
		return ErrRefused
	case accounts != nil && unlisted(session.files.Placement.Listed, *accounts):
		return ErrNotFound
	case accounts != nil && slices.Equal(*accounts, []string{placement.Overflow}):
		return ErrBadRequest
	}
	return nil
}

func unlisted(listed func(string) bool, accounts []string) bool {
	return slices.ContainsFunc(accounts, func(id string) bool { return id != placement.Overflow && !listed(id) })
}

func (vault *Vault) offered(session opened) []content.Scheme {
	if !session.files.Placing() {
		return nil
	}
	offered := placement.Offered()
	if session.compartment {
		offered = append(offered, placement.OneCopy)
	}
	return offered
}

func offers(offered []content.Scheme, scheme content.Scheme) bool {
	for _, each := range offered {
		if each == scheme {
			return true
		}
	}
	return false
}

// SetLimit sets the most Obsignet uses of a Storage Account, 0 for no
// limit, for the Owner, from the drive: the drive's Journal records it, and
// an account at its limit takes no new pieces (#443).
func (vault *Vault) SetLimit(ctx context.Context, request Request, account string) ([]byte, error) {
	var body struct {
		Bytes int64 `json:"bytes"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case body.Bytes < 0:
			return nil, ErrBadRequest
		case open == nil || account != placement.Overflow && !open.Listed(account):
			return nil, ErrNotFound
		}
		if err := session.files.SetLimit(ctx, account, body.Bytes); err != nil {
			return nil, err
		}
		open.SetLimits(session.files.Limits())
		return nil, nil
	})
}

// SetDraining drains a Storage Account, "" for Telegram, or stops, for the
// Owner, from the drive: the drive's Journal records it (#438, #545).
// Draining, it takes nothing new, and the repair pass moves what it holds
// onto the other accounts, so it can be removed once empty.
func (vault *Vault) SetDraining(ctx context.Context, request Request, account string) ([]byte, error) {
	var body struct {
		Draining bool `json:"draining"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case open == nil || account != placement.Overflow && !open.Listed(account) || open.Removed(account):
			return nil, ErrNotFound
		}
		if err := session.files.SetDraining(ctx, account, body.Draining); err != nil {
			return nil, err
		}
		open.SetDrained(session.files.Drained())
		vault.urge()
		return nil, nil
	})
}

// RetryAccount tries a Storage Account whose login was refused again at
// once, for the Owner, from the drive, instead of when its wait is over
// (#598).
func (vault *Vault) RetryAccount(ctx context.Context, request Request, account string) ([]byte, error) {
	return vault.respond(request, nil, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case open == nil || !open.Listed(account):
			return nil, ErrNotFound
		}
		open.TryNow(ctx, account)
		return nil, nil
	})
}

const maxAccountName = 64

// SetAccountName sets the name a Storage Account shows as, "" for its ID
// again, for the Owner, from the drive: the drive's Journal records it
// (#457). Nothing stored uses it; the ID stays.
func (vault *Vault) SetAccountName(ctx context.Context, request Request, account string) ([]byte, error) {
	var body struct {
		Name string `json:"name"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		name := strings.TrimSpace(body.Name)
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case utf8.RuneCountInString(name) > maxAccountName || strings.ContainsFunc(name, unicode.IsControl):
			return nil, ErrBadRequest
		case open == nil || account != placement.Overflow && !open.Listed(account):
			return nil, ErrNotFound
		}
		return nil, session.files.SetName(ctx, account, name)
	})
}

// SetAccountOrder sets the drive's account order, highest first, "" for
// Telegram, for the Owner, from the drive: the drive's Journal records it,
// and new pieces go to the highest accounts with room (#543).
func (vault *Vault) SetAccountOrder(ctx context.Context, request Request) ([]byte, error) {
	var body struct {
		Accounts []string `json:"accounts"`
	}
	return vault.respond(request, &body, func(session opened) (any, error) {
		vault.mu.Lock()
		open := vault.current().accounts
		vault.mu.Unlock()
		switch {
		case session.by != "":
			return nil, ErrForbidden
		case session.compartment:
			return nil, ErrRefused
		case len(slices.Compact(slices.Sorted(slices.Values(body.Accounts)))) != len(body.Accounts):
			return nil, ErrBadRequest
		case open == nil || unlisted(open.Listed, body.Accounts):
			return nil, ErrNotFound
		}
		if err := session.files.SetOrder(ctx, body.Accounts); err != nil {
			return nil, err
		}
		open.SetOrder(session.files.Order())
		return nil, nil
	})
}
