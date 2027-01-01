package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"

	"obsignet/internal/config"
	"obsignet/internal/keys"
	"obsignet/internal/transport"
)

func controlClient(cfg config.Config) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", cfg.ControlSocketPath())
		},
	}}
}

func unlock(cfg config.Config) error {
	checks, err := readKeyChecks(cfg)
	if err != nil {
		return err
	}
	phrase, err := typePhrases(checks.Phrases())
	if err != nil {
		return err
	}
	response, err := controlClient(cfg).Post("http://gateway/unlock", "text/plain", bytes.NewReader(phrase))
	clear(phrase)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		reason, _ := io.ReadAll(response.Body)
		return fmt.Errorf("unlock failed: %s: %s", response.Status, strings.TrimSpace(string(reason)))
	}
	fmt.Println("Unlocked")
	return nil
}

func lock(cfg config.Config) error {
	response, err := controlClient(cfg).Post("http://gateway/lock", "", nil)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("lock failed: %s", response.Status)
	}
	fmt.Println("Locked")
	return nil
}

func migrate(cfg config.Config) error {
	client := controlClient(cfg)
	response, err := client.Post("http://gateway/key-b", "", nil)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	phrase, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("migrate failed: %s: %s", response.Status, strings.TrimSpace(string(phrase)))
	}
	fmt.Printf("Your new Recovery Phrase B. Write it down, labelled B, next to phrase A; it is shown only once. Unlocking will take both.\n\nRecovery Phrase B:\n%s\n\n", phrase)
	words := map[int]string{}
	for _, position := range slices.Sorted(slices.Values(rand.Perm(24)[:3])) {
		fmt.Printf("Word %d of phrase B: ", position+1)
		word, err := readLine()
		if err != nil {
			return err
		}
		words[position+1] = word
	}
	body, _ := json.Marshal(words)
	response, err = client.Post("http://gateway/key-b/confirm", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	reason, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("phrase B not added: %s: %s", response.Status, strings.TrimSpace(string(reason)))
	}
	fmt.Println("Phrase B added. From now on, Unlocking takes both phrases.")
	if _, err := os.Stat(cfg.UnlockPasskeyPath()); err == nil {
		fmt.Println("Passkey Unlock holds phrase A only, so it no longer Unlocks: set it up again in More.")
	}
	return nil
}

func keyC(cfg config.Config) error {
	client := controlClient(cfg)
	response, err := client.Post("http://gateway/key-c", "", nil)
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	phrase, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("key-c failed: %s: %s", response.Status, strings.TrimSpace(string(phrase)))
	}
	halves := strings.SplitN(string(phrase), "\n", 2)
	clear(phrase)
	if len(halves) != 2 {
		return errors.New("key-c failed: the Gateway did not answer two phrases")
	}
	fmt.Printf("Your new Recovery Phrase C, in two halves. Write both down, labelled C1 and C2, and keep them apart from phrases A and B; they are shown only once. Opening secure Compartments will take both.\n\nRecovery Phrase C1:\n%s\n\nRecovery Phrase C2:\n%s\n\n", halves[0], halves[1])
	words := map[int]string{}
	for _, position := range slices.Sorted(slices.Values(rand.Perm(48)[:3])) {
		fmt.Printf("Word %d of phrase C%d: ", position%24+1, position/24+1)
		word, err := readLine()
		if err != nil {
			return err
		}
		words[position+1] = word
	}
	body, _ := json.Marshal(words)
	return post(cfg, "/key-c/confirm", body, "Phrase C added. The secure Compartments are open until the drive Locks or you run `obsignet close-secure`.")
}

func openSecure(cfg config.Config) error {
	phrase, err := typeSecrets("Recovery Phrase C1", "Recovery Phrase C2")
	if err != nil {
		return err
	}
	defer clear(phrase)
	return post(cfg, "/secure/open", phrase, "Secure Compartments open")
}

func post(cfg config.Config, path string, body []byte, done string) error {
	response, err := controlClient(cfg).Post("http://gateway"+path, "application/octet-stream", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		reason, _ := io.ReadAll(response.Body)
		return fmt.Errorf("%s failed: %s: %s", strings.TrimPrefix(path, "/"), response.Status, strings.TrimSpace(string(reason)))
	}
	fmt.Println(done)
	return nil
}

func fingerprint(cfg config.Config) error {
	unlockKeys, err := readUnlockKeys(cfg)
	if err != nil {
		return fmt.Errorf("run `obsignet init` first: %w", err)
	}
	fmt.Printf("Unlock Key:    %s\n", keys.Fingerprint(transport.PublicKeys(unlockKeys)))
	transportKeys, err := runningTransportKey(cfg)
	if err != nil {
		fmt.Printf("Transport key: unavailable: %v\n", err)
		return nil
	}
	fmt.Printf("Transport key: %s\n", keys.Fingerprint(transportKeys))
	return nil
}

func runningTransportKey(cfg config.Config) ([]byte, error) {
	response, err := controlClient(cfg).Get("http://gateway/transport-key")
	if err != nil {
		return nil, fmt.Errorf("is the Gateway running? %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusLocked {
		return nil, errors.New("the Gateway is Locked; Unlock it first")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fingerprint failed: %s", response.Status)
	}
	return io.ReadAll(response.Body)
}
