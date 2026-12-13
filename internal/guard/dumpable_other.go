//go:build !linux

package guard

func makeUndumpable() error { return nil }
