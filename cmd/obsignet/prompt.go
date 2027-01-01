package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"obsignet/internal/config"
	"obsignet/internal/keys"
)

func askRecoveryPhrase(cfg config.Config) (keys.MasterKeys, error) {
	checks, err := readKeyChecks(cfg)
	if err != nil || checks.Empty() {
		return keys.MasterKeys{}, errors.Join(errors.New("run `obsignet init` first"), err)
	}
	phrases, err := typePhrases(checks.Phrases())
	if err != nil {
		return keys.MasterKeys{}, err
	}
	roots, err := keys.ParseRecoveryPhrases(phrases)
	clear(phrases)
	if err == nil {
		err = checks.Verify(roots)
	}
	return roots, err
}

func typePhrases(count int) ([]byte, error) {
	if count == 2 {
		return typeSecrets("Recovery Phrase A", "Recovery Phrase B")
	}
	return typeSecrets("Recovery Phrase")
}

func typeSecrets(names ...string) ([]byte, error) {
	phrases := make([]byte, 0, 4096)
	for _, name := range names {
		fmt.Printf("%s: ", name)
		phrase, err := readSecret()
		fmt.Println()
		phrases = append(append(phrases, phrase...), '\n')
		clear(phrase)
		if err != nil {
			clear(phrases)
			return nil, err
		}
	}
	return phrases, nil
}

func readLine() (string, error) {
	var line []byte
	for buffer := make([]byte, 1); ; {
		if _, err := os.Stdin.Read(buffer); err != nil {
			return "", err
		}
		if buffer[0] == '\n' {
			return strings.TrimSpace(string(line)), nil
		}
		line = append(line, buffer[0])
	}
}
