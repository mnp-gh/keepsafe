package seal

import (
	"os"

	"obsignet/internal/atomicfile"
)

// ReadFile opens the sealed file at path and returns its plaintext. A file
// in an older format than keys write is sealed again in place first (#266).
// A missing file returns an error satisfying errors.Is(err, fs.ErrNotExist).
func ReadFile(path string, keys Keys, epoch uint32, context []byte) ([]byte, error) {
	sealed, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	plaintext, err := OpenBytes(keys, context, sealed)
	if err != nil {
		return nil, err
	}
	if keys.Outdated(sealed) {
		if err := WriteFile(path, keys, epoch, context, plaintext); err != nil {
			clear(plaintext)
			return nil, err
		}
	}
	return plaintext, nil
}

// WriteFile seals plaintext and replaces the file at path with it all at
// once, readable by its owner only.
func WriteFile(path string, keys Keys, epoch uint32, context, plaintext []byte) error {
	sealed, err := Seal(keys, epoch, context, plaintext)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, sealed)
}
