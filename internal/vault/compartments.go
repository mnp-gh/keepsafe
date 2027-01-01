package vault

import (
	"context"
	"errors"
	"strings"

	"obsignet/internal/compartment"
	"obsignet/internal/keys"
	"obsignet/internal/name"
)

var (
	errNoSharing = errors.New("vault: the Storage Backend can't hold Compartments")
)

type compartmentBody struct {
	Name   string `json:"name"`
	Secure bool   `json:"secure"`
}

type guestBody struct {
	Email string `json:"email"`
}

type compartmentItem struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Guests       []guestItem `json:"guests"`
	Size         int64       `json:"size"`
	VersionsSize int64       `json:"versions_size"`
	Stores       []storeItem `json:"stores,omitempty"`
	Secure       bool        `json:"secure,omitempty"`
	// Closed is a secure Compartment while phrase C is not given: listed to
	// the Owner only, with no name, Guests or sizes.
	Closed bool `json:"closed,omitempty"`
	// OnAccounts is a Compartment on the Storage Accounts (#361).
	OnAccounts bool `json:"on_accounts,omitempty"`
	// Mirrored is a Compartment Mirrored whole, for the Owner (#546).
	Mirrored bool `json:"mirrored,omitempty"`
	// Held is how many bytes each account holds of it, as the repair pass
	// last counted, for the Owner; null before it has (#575).
	Held map[string]int64 `json:"held"`
}

type storeItem struct {
	Role  string `json:"role"`
	ID    string `json:"id"`
	Title string `json:"title"`
	// On are the accounts a Journal Store on the Storage Accounts is kept
	// on, with "" for Telegram (#424).
	On []string `json:"on,omitempty"`
}

type guestItem struct {
	Email string `json:"email"`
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
		u := vault.current()
		sharing, key, period, opening := u.sharing, vault.masterKey(), u.period, u.opening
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
			return nil, ErrNotReady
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
		u = vault.current()
		u.compartments = append(u.compartments, opened)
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
		key, opening := vault.masterKey(), vault.current().opening
		var found *space
		taken := false
		for _, listed := range vault.current().compartments {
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
			return nil, ErrConflict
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
	for _, listed := range vault.current().compartments {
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
		u := vault.current()
		list, closed, opening, openErr := u.compartments, u.closed, u.opening, u.openErr
		var mirrored map[string]bool
		if u.drive != nil {
			mirrored = u.drive.Index.MirroredCompartments()
		}
		held := map[string]map[string]int64{}
		for id, report := range u.repaired {
			held[id] = report.Held
		}
		vault.mu.Unlock()
		switch {
		case opening:
			return nil, ErrNotReady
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
			if listed.Secure() && !request.Secure {
				items = append(items, compartmentItem{ID: listed.ID, Guests: []guestItem{}, Secure: true, Closed: true})
				continue
			}
			totals := listed.Drive.Index.Totals("")
			item := compartmentItem{ID: listed.ID, Name: listed.Name(), Guests: []guestItem{}, Size: totals.Size, VersionsSize: totals.VersionsSize, Secure: listed.Secure(), OnAccounts: listed.OnAccounts()}
			if request.Owner {
				item.Mirrored, item.Held = mirrored[listed.ID], held[listed.ID]
				content, journal := listed.Stores()
				item.Stores = []storeItem{{"content", content.ID, name.Strip(content.Title), nil}, {"journal", journal.ID, name.Strip(journal.Title), listed.JournalOn()}}
			}
			for _, guest := range listed.Guests() {
				item.Guests = append(item.Guests, guestItem{Email: guest.Email})
			}
			items = append(items, item)
		}
		return map[string]any{"compartments": items}, nil
	})
}

// AddGuest shares a Compartment with a Guest, who gets no part in the
// Storage Backend.
func (vault *Vault) AddGuest(ctx context.Context, request Request, id string) ([]byte, error) {
	var body guestBody
	return vault.respond(request, &body, func(opened) (any, error) {
		found, email, err := vault.guestOf(id, body)
		if err != nil {
			return nil, err
		}
		return nil, found.AddGuest(ctx, email)
	})
}

func notFound(opening bool) error {
	if opening {
		return ErrNotReady
	}
	return ErrNotFound
}

func (vault *Vault) guestOf(id string, body guestBody) (*space, string, error) {
	email := strings.TrimSpace(body.Email)
	if !strings.Contains(email, "@") {
		return nil, "", ErrBadRequest
	}
	vault.mu.Lock()
	defer vault.mu.Unlock()
	for _, listed := range vault.current().compartments {
		if listed.ID == id {
			return listed, email, nil
		}
	}
	return nil, "", notFound(vault.current().opening)
}

// ShredCompartment destroys a Compartment, for the Owner, once they have
// typed its name (ADR-0010): its Journal Store first, then its Content
// Store, and everything this Gateway keeps of it.
func (vault *Vault) ShredCompartment(ctx context.Context, request Request, id string) ([]byte, error) {
	var body compartmentBody
	return vault.respond(request, &body, func(opened) (any, error) {
		vault.mu.Lock()
		u := vault.current()
		sharing, opening := u.sharing, u.opening
		var found *space
		for _, listed := range vault.current().compartments {
			if listed.ID == id {
				found = listed
			}
		}
		vault.mu.Unlock()
		if found == nil {
			return nil, notFound(opening)
		}
		if !request.Owner {
			return nil, ErrForbidden
		}
		if !name.Same(body.Name, found.Name()) {
			return nil, ErrConflict
		}
		vault.dropSpace(found)
		if err := found.Shred(ctx, sharing, vault.compartmentsDir); err != nil {
			return nil, err
		}
		vault.shredMirror(found.ID)
		vault.mu.Lock()
		drive := vault.current().files
		vault.mu.Unlock()
		if drive != nil {
			return nil, drive.ForgetHome(ctx, found.ID)
		}
		return nil, nil
	})
}
