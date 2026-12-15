package vault

import (
	"context"

	"keepsafe/internal/journal"
)

// copyBody is the sealed body of POST /copies. An empty Compartment is the
// drive.
type copyBody struct {
	From struct {
		Compartment string          `json:"compartment"`
		Entry       journal.EntryID `json:"entry"`
	} `json:"from"`
	To struct {
		Compartment string          `json:"compartment"`
		Parent      journal.EntryID `json:"parent"`
	} `json:"to"`
	OnClash string `json:"on_clash"` // "keep_both" or "skip"
}

type copiedBody struct {
	entryBody
	LeftOut []journal.EntryID `json:"left_out"` // files skipped for having nothing Stored yet
}

// Copy copies a file or folder between the drive and a Compartment, or
// between Compartments (ADR-0010). Only the Owner copies, and only between
// two spaces. The copy is Staged and Stored in the background, without
// decrypting anything.
func (vault *Vault) Copy(ctx context.Context, request Request) ([]byte, error) {
	var body copyBody
	return vault.respond(request, &body, func(session opened) (any, error) {
		if session.by != "" {
			return nil, ErrForbidden
		}
		if body.From.Compartment == body.To.Compartment {
			return nil, ErrBadRequest
		}
		from, err := vault.spaceFiles(body.From.Compartment)
		if err != nil {
			return nil, err
		}
		to, err := vault.spaceFiles(body.To.Compartment)
		if err != nil {
			return nil, err
		}
		source, ok := from.Entry(body.From.Entry)
		if !ok {
			return nil, ErrNotFound
		}
		copyName, skipped, err := place(to, body.To.Parent, source.Name, source.Folder, "", body.OnClash)
		if err != nil || skipped != nil {
			if skipped != nil {
				return copiedBody{entryBody: *skipped, LeftOut: []journal.EntryID{}}, nil
			}
			return nil, err
		}
		entry, leftOut, err := to.Copy(ctx, from, body.From.Compartment, body.From.Entry, body.To.Parent, copyName)
		if leftOut == nil {
			leftOut = []journal.EntryID{}
		}
		return copiedBody{entryBody: entryBody{Entry: entry, Name: copyName}, LeftOut: leftOut}, err
	})
}
