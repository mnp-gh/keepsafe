package journal

import (
	"time"

	"github.com/mnp-gh/keepsafe/internal/content"
)

// EntryID names an Entry for its whole life, through renames and moves.
// Changes refer to Entries by ID, never by path.
type EntryID string

// Kind is what a Change does.
type Kind string

const (
	Create     Kind = "create"  // a new file or folder Entry
	NewVersion Kind = "version" // a file Entry gets a new Version
	Rename     Kind = "rename"
	Move       Kind = "move"
	Delete     Kind = "delete" // moves an Entry to the Trash
	Purge      Kind = "purge"  // removes an Entry for good
)

// Change is one alteration to the drive. Its JSON form is part of the stored
// format. Only the fields its Kind needs are set.
type Change struct {
	Kind    Kind             `json:"kind"`
	Entry   EntryID          `json:"entry"`
	Parent  EntryID          `json:"parent,omitempty"`  // Create, Move; empty is the drive's root
	Name    string           `json:"name,omitempty"`    // Create, Rename
	Folder  bool             `json:"folder,omitempty"`  // Create
	Version *content.Version `json:"version,omitempty"` // NewVersion
}

// Record is the plaintext of one Journal Record.
type Record struct {
	Time    time.Time `json:"time"`
	Changes []Change  `json:"changes"`
}
