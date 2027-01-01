package vault

import (
	"context"
	"errors"
	"strings"

	"obsignet/internal/compartment"
	"obsignet/internal/keys"
	"obsignet/internal/name"
	"obsignet/internal/storage"
)

var (
	// ErrOwned means a Compartment already has another Guest as its Keeper.
	ErrOwned = compartment.ErrOwned
	// ErrOnAccounts means a Compartment on the Storage Accounts can't be
	// handed to a Keeper (#361).
	ErrOnAccounts = compartment.ErrOnAccounts
	// ErrHandRefused means the Storage Backend refused to hand a
	// Compartment over, for example over a wrong password.
	ErrHandRefused = storage.ErrRefused

	errNoSharing = errors.New("vault: the Storage Backend can't hold Compartments")
)

type compartmentBody struct {
	Name   string `json:"name"`
	Secure bool   `json:"secure"` // sealed under Master Key C too, for its whole life (#300)
}

// guestBody adds a Guest; Telegram and Password are only for a Hand.
type guestBody struct {
	Email    string     `json:"email"`
	Telegram string     `json:"telegram"`
	Password secretText `json:"password"`
}

type compartmentItem struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Guests       []guestItem `json:"guests"`
	Size         int64       `json:"size"`             // its files' newest Versions, the Trash left out
	VersionsSize int64       `json:"versions_size"`    // every Version its files keep
	Stores       []storeItem `json:"stores,omitempty"` // the Owner's only
	Secure       bool        `json:"secure,omitempty"`
	// Closed is a secure Compartment while phrase C is not given: listed to
	// the Owner only, with no name, Guests or sizes.
	Closed bool `json:"closed,omitempty"`
	// OnAccounts is a Compartment on the Storage Accounts (#361), which
	// can't be handed to a Keeper.
	OnAccounts bool `json:"on_accounts,omitempty"`
}

// storeItem is one of a Compartment's Stores as the Storage Backend names it.
type storeItem struct {
	Role  string `json:"role"` // content or journal
	ID    string `json:"id"`
	Title string `json:"title"`
	// On are the accounts a Journal Store on the Storage Accounts is kept
	// on, with "" for Telegram (#424).
	On []string `json:"on,omitempty"`
}

// guestItem is a listed Guest. Telegram is set only for the Keeper, who owns
// both Stores.
type guestItem struct {
	Email    string `json:"email"`
	Telegram string `json:"telegram,omitempty"`
}

// CreateCompartment makes a Compartment shared with nobody yet. A secure
// one needs Master Key C, given since the last Unlock.
func (vault *Vault) CreateCompartment(ctx context.Context, request Request) ([]byte, error) {
	var body compartmentBody
	return vault.respond(request, &body, func(opened) (any, error) {
		cleaned, err := name.Clean(body.Name)
		if err != nil {
			return nil, ErrInvalidName
		}
		vault.mu.Lock()
		sharing, key, period, opening := vault.sharing, vault.masterKey(), vault.period, vault.opening
		var secureErr error
		switch {
		case !body.Secure:
		case vault.keyChecks.C == nil:
			secureErr = ErrNoKeyC
		case vault.keyC == nil:
			secureErr = ErrSecureClosed
		case !request.Secure:
			secureErr = ErrNeedsSecure
		default:
			key = key.WithC(keys.MasterKeyC(vault.keyC.Bytes()))
		}
		vault.mu.Unlock()
		defer key.Clear()
		switch {
		case period == nil:
			return nil, ErrLocked
		case opening:
			return nil, ErrNotReady // the ones there are still opening (#459)
		case sharing == nil:
			return nil, errNoSharing
		case secureErr != nil:
			return nil, secureErr
		}
		created, err := compartment.Create(ctx, sharing, key, vault.local(key), cleaned, body.Secure)
		if err != nil {
			return nil, err
		}
		opened := vault.openSpace(period, created)
		vault.mu.Lock()
		vault.compartments = append(vault.compartments, opened)
		vault.mu.Unlock()
		return map[string]string{"id": created.ID}, nil
	})
}

// RenameCompartment renames Compartment id, the Owner's alone (#291). The
// name follows the rules for Entries, and one another open Compartment
// already has is refused; a secure one needs the secure Compartments open.
func (vault *Vault) RenameCompartment(ctx context.Context, request Request, id string) ([]byte, error) {
	var body compartmentBody
	return vault.respond(request, &body, func(opened) (any, error) {
		if !request.Owner {
			return nil, ErrForbidden
		}
		cleaned, err := name.Clean(body.Name)
		if err != nil {
			return nil, ErrInvalidName
		}
		vault.mu.Lock()
		key, opening := vault.masterKey(), vault.opening
		var found *space
		taken := false
		for _, listed := range vault.compartments {
			if listed.ID == id {
				found = listed
			} else if name.Same(listed.Name(), cleaned) {
				taken = true
			}
		}
		var secureErr error
		switch {
		case found == nil || !found.Secure():
		case vault.keyC == nil:
			secureErr = ErrSecureClosed
		case !request.Secure:
			secureErr = ErrNeedsSecure
		default:
			key = key.WithC(keys.MasterKeyC(vault.keyC.Bytes()))
		}
		vault.mu.Unlock()
		defer key.Clear()
		switch {
		case found == nil:
			return nil, notFound(opening)
		case secureErr != nil:
			return nil, secureErr
		case taken:
			return nil, ErrConflict // another Compartment has that name
		}
		if err := found.Rename(ctx, key, cleaned); err != nil {
			return nil, err
		}
		return map[string]string{"name": cleaned}, nil
	})
}

// IsGuest says whether email is a Guest of any Compartment. While Locked,
// or before the Compartments are opened, nobody is.
func (vault *Vault) IsGuest(email string) bool {
	vault.mu.Lock()
	defer vault.mu.Unlock()
	for _, listed := range vault.compartments {
		if listed.HasGuest(email) {
			return true
		}
	}
	return false
}

// ListCompartments lists every Compartment and its Guests to the Owner, and
// to a Guest the Compartments they are a Guest of.
func (vault *Vault) ListCompartments(request Request) ([]byte, error) {
	return vault.respond(request, nil, func(opened) (any, error) {
		vault.mu.Lock()
		list, closed, opening, openErr := vault.compartments, vault.closed, vault.opening, vault.openErr
		vault.mu.Unlock()
		switch {
		case opening:
			return nil, ErrNotReady // asked again after Retry-After (#459)
		case openErr != nil:
			return nil, openErr
		}
		items := []compartmentItem{}
		if request.Owner {
			for _, each := range closed {
				items = append(items, compartmentItem{ID: each.ID, Guests: []guestItem{}, Secure: true, Closed: true})
			}
		}
		for _, listed := range list {
			if !request.Owner && !listed.HasGuest(request.Email) {
				continue
			}
			// Only a list sealed in suite 2 names a secure Compartment
			// (#310); others show it as closed, to whoever may open it.
			if listed.Secure() && !request.Secure {
				items = append(items, compartmentItem{ID: listed.ID, Guests: []guestItem{}, Secure: true, Closed: true})
				continue
			}
			totals := listed.Drive.Index.Totals("")
			item := compartmentItem{ID: listed.ID, Name: listed.Name(), Guests: []guestItem{}, Size: totals.Size, VersionsSize: totals.VersionsSize, Secure: listed.Secure(), OnAccounts: listed.OnAccounts()}
			if request.Owner {
				content, journal := listed.Stores()
				item.Stores = []storeItem{{"content", content.ID, name.Strip(content.Title), nil}, {"journal", journal.ID, name.Strip(journal.Title), listed.JournalOn()}}
			}
			keeper, kept := listed.Keeper()
			for _, guest := range listed.Guests() {
				shown := guestItem{Email: guest.Email}
				if kept && guest.Email == keeper.Email {
					shown.Telegram = keeper.Telegram
				}
				item.Guests = append(item.Guests, shown)
			}
			items = append(items, item)
		}
		return map[string]any{"compartments": items}, nil
	})
}

// AddGuest shares a Compartment with a Guest, who gets no part in the
// Storage Backend unless later made the Keeper.
func (vault *Vault) AddGuest(ctx context.Context, request Request, id string) ([]byte, error) {
	var body guestBody
	defer func() { clear(body.Password) }()
	return vault.respond(request, &body, func(opened) (any, error) {
		found, email, err := vault.guestOf(id, body)
		if err != nil {
			return nil, err
		}
		return nil, found.AddGuest(ctx, email)
	})
}

// HandCompartment shares a Compartment with a Guest, if it isn't already,
// and makes them the Keeper by handing both its Stores to their Telegram account, confirmed with the
// Storage Account's 2FA password, which is used once and never kept.
func (vault *Vault) HandCompartment(ctx context.Context, request Request, id string) ([]byte, error) {
	var body guestBody
	return vault.respond(request, &body, func(opened) (any, error) {
		found, email, err := vault.guestOf(id, body)
		if err != nil {
			return nil, err
		}
		telegram := strings.TrimSpace(body.Telegram)
		if strings.TrimPrefix(telegram, "@") == "" || len(body.Password) == 0 {
			return nil, ErrBadRequest
		}
		vault.mu.Lock()
		sharing := vault.sharing
		vault.mu.Unlock()
		return nil, found.Hand(ctx, sharing, email, telegram, body.Password)
	})
}

// notFound is what a Compartment that isn't open answers: ErrNotReady
// while the Compartments are still opening after Unlock (#459).
func notFound(opening bool) error {
	if opening {
		return ErrNotReady
	}
	return ErrNotFound
}

// guestOf finds Compartment id and checks the Guest's email.
func (vault *Vault) guestOf(id string, body guestBody) (*space, string, error) {
	email := strings.TrimSpace(body.Email)
	if !strings.Contains(email, "@") {
		return nil, "", ErrBadRequest
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	for _, listed := range vault.compartments {
		if listed.ID == id {
			return listed, email, nil
		}
	}
	return nil, "", notFound(vault.opening)
}

// ShredCompartment destroys a Compartment, for the Owner or its Keeper, once
// they have typed its name (ADR-0010): its Journal Store first, then its
// Content Store, and everything this Gateway keeps of it. Channels the
// Storage Account still owns are deleted; handed ones are emptied.
func (vault *Vault) ShredCompartment(ctx context.Context, request Request, id string) ([]byte, error) {
	var body compartmentBody
	return vault.respond(request, &body, func(opened) (any, error) {
		vault.mu.Lock()
		sharing, opening := vault.sharing, vault.opening
		var found *space
		for _, listed := range vault.compartments {
			if listed.ID == id {
				found = listed
			}
		}
		vault.mu.Unlock()
		if found == nil {
			return nil, notFound(opening)
		}
		if !request.Owner {
			keeper, kept := found.Keeper()
			if !kept || !strings.EqualFold(keeper.Email, request.Email) {
				return nil, ErrForbidden
			}
		}
		if !name.Same(body.Name, found.Name()) {
			return nil, ErrConflict
		}
		vault.dropSpace(found)
		if err := found.Shred(ctx, sharing, vault.compartmentsDir); err != nil {
			return nil, err
		}
		vault.mu.Lock()
		drive := vault.files
		vault.mu.Unlock()
		if drive != nil {
			return nil, drive.ForgetHome(ctx, found.ID)
		}
		return nil, nil
	})
}
