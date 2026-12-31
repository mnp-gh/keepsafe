// Package guard keeps the Master Key out of places memory can leak to: core
// dumps and swap. It narrows the exposure; it cannot remove it (see
// docs/setup.md, "Memory hardening limits").
package guard

import (
	"os"

	"golang.org/x/sys/unix"
)

// DisableDumps stops the process writing its memory to a core file and, where
// the OS supports it, stops other non-root users from reading it.
func DisableDumps() error {
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}); err != nil {
		return err
	}
	return makeUndumpable()
}

// Secret is bytes held in their own memory pages, pinned out of swap.
type Secret struct {
	page []byte
	size int
}

// NewSecret copies value into pinned memory, as many whole pages as it
// needs. The caller should zero its own copy.
func NewSecret(value []byte) (*Secret, error) {
	pageSize := os.Getpagesize()
	length := max(1, (len(value)+pageSize-1)/pageSize) * pageSize
	page, err := unix.Mmap(-1, 0, length, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if err != nil {
		return nil, err
	}
	if err := unix.Mlock(page); err != nil {
		_ = unix.Munmap(page) // the Mlock failure is the error to report
		return nil, err
	}
	copy(page, value)
	return &Secret{page: page, size: len(value)}, nil
}

// Bytes is the secret, in place. Don't keep slices of it past Destroy.
func (secret *Secret) Bytes() []byte {
	if secret.page == nil {
		return nil
	}
	return secret.page[:secret.size]
}

// Destroy zeroes the secret and releases its page.
func (secret *Secret) Destroy() {
	secret.wipe()
	// The page is already zeroed; a failure here only leaves it mapped.
	_ = unix.Munlock(secret.page)
	_ = unix.Munmap(secret.page)
	secret.page = nil
}

func (secret *Secret) wipe() { clear(secret.Bytes()) }
