package accounts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"obsignet/internal/atomicfile"
	"obsignet/internal/keys"
	"obsignet/internal/seal"
)

// ErrNotLoggedIn means `obsignet login account <id>` has not been run.
var ErrNotLoggedIn = errors.New("not logged in")

// Secrets keeps each account's secret options in the data directory, in a
// file of its own sealed under that account's backend keys
// (`backend/account/<id>`, docs/keys.md).
type Secrets struct {
	DataDir string
}

// BackendName is the name an account's backend keys are derived under:
// HKDF(A, keepsafe/v2/backend/account/<id>/aes) and HKDF(B, …/xchacha).
func BackendName(id string) string { return "account/" + id }

func (secrets Secrets) path(id string) string {
	return filepath.Join(secrets.DataDir, "account-"+id)
}

func secretsContext(id string) []byte { return seal.Context("rclone-account", []byte(id)) }

// Login asks for each secret option named, with hidden input, and seals
// them for the account.
func (secrets Secrets) Login(id string, names []string, key seal.Keys, out io.Writer, readSecret func() (string, error)) error {
	if len(names) == 0 {
		return fmt.Errorf("account %s lists no secrets to enter", id)
	}
	values := map[string]string{}
	for _, name := range names {
		fmt.Fprintf(out, "%s for %s: ", name, id)
		value, err := readSecret()
		fmt.Fprintln(out)
		if err != nil {
			return err
		}
		if values[name] = strings.TrimSpace(value); values[name] == "" {
			return fmt.Errorf("%s is empty", name)
		}
	}
	return secrets.write(id, key, values)
}

func (secrets Secrets) write(id string, key seal.Keys, values map[string]string) error {
	plain, err := json.Marshal(values)
	if err != nil {
		return err
	}
	sealed, err := seal.Seal(key, keys.Epoch, secretsContext(id), plain)
	clear(plain)
	if err != nil {
		return err
	}
	return atomicfile.Write(secrets.path(id), sealed)
}

// Save seals values as the account's secrets, replacing any it had: for
// an account added in the browser (#431).
func (secrets Secrets) Save(id string, key seal.Keys, values map[string]string) error {
	return secrets.write(id, key, values)
}

// Read opens the account's secrets, sealing them again first if they are
// in an older format (#266).
func (secrets Secrets) Read(id string, key seal.Keys) (map[string]string, error) {
	sealed, err := os.ReadFile(secrets.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: run `obsignet login account %s`", ErrNotLoggedIn, id)
	}
	if err != nil {
		return nil, err
	}
	plain, err := seal.OpenBytes(key, secretsContext(id), sealed)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var values map[string]string
	if err := json.Unmarshal(plain, &values); err != nil {
		return nil, err
	}
	if key.Outdated(sealed) {
		if err := secrets.write(id, key, values); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// Keep seals again whichever of the account's secrets the sidecar now holds
// differently, such as an OAuth token it refreshed (Pool.Options).
func (secrets Secrets) Keep(id string, key seal.Keys, options map[string]string) error {
	values, err := secrets.Read(id, key)
	if err != nil {
		return err
	}
	changed := maps.Clone(values)
	for name := range values {
		if value, ok := options[name]; ok && value != "" {
			changed[name] = value
		}
	}
	if maps.Equal(changed, values) {
		return nil
	}
	return secrets.write(id, key, changed)
}
