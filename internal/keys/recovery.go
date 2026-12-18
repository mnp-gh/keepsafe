package keys

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// english.txt is the official BIP39 English wordlist, unmodified
// (sha256 2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda).
//
//go:embed english.txt
var englishWordlist string

const (
	wordlistSize = 2048

	// 24 words × 11 bits = 264 bits: the 256-bit key plus an 8-bit checksum
	// (the first byte of the key's SHA-256), so typos are caught.
	phraseLength = 24
	phraseBytes  = 33
)

var (
	wordlist     = strings.Fields(englishWordlist)
	wordPosition = indexWordlist(wordlist)
	base         = big.NewInt(wordlistSize) // each word is one base-2048 digit
)

func indexWordlist(words []string) map[string]int {
	if len(words) != wordlistSize {
		panic("keys: the BIP39 wordlist must have exactly 2048 words")
	}
	positions := make(map[string]int, len(words))
	for position, word := range words {
		positions[word] = position
	}
	return positions
}

// ErrPhraseChecksum means every word is valid but the phrase doesn't add up,
// usually because a word was mistyped as another valid word or two were swapped.
var ErrPhraseChecksum = errors.New("keys: recovery phrase checksum does not match; check the words and their order")

// RecoveryPhrase writes the Master Key as 24 words.
//
// This is the BIP39 encoding, used only as a way to write 256 bits down
// reliably: the words ARE the key. Unlike a crypto wallet, the phrase is
// never stretched or salted into a different seed.
func (key MasterKey) RecoveryPhrase() string {
	checksum := sha256.Sum256(key[:])
	number := new(big.Int).SetBytes(append(key[:], checksum[0]))

	// Peel off base-2048 digits from the right, so the last word comes first.
	words := make([]string, phraseLength)
	digit := new(big.Int)
	for wordNumber := phraseLength - 1; wordNumber >= 0; wordNumber-- {
		number.QuoRem(number, base, digit)
		words[wordNumber] = wordlist[digit.Int64()]
	}
	return strings.Join(words, " ")
}

// ParseRecoveryPhrase turns 24 words back into the Master Key. Case and
// extra whitespace don't matter, so a phrase pasted from anywhere works.
// It takes bytes, so callers can clear the phrase after (#204).
func ParseRecoveryPhrase(phrase []byte) (MasterKey, error) {
	lower := bytes.ToLower(phrase)
	defer clear(lower)
	words := bytes.Fields(lower)
	if len(words) != phraseLength {
		return MasterKey{}, fmt.Errorf("keys: a recovery phrase has %d words, got %d", phraseLength, len(words))
	}
	return parseWords(words)
}

// parseWords turns 24 lowercase words into the Master Key they encode.
func parseWords(words [][]byte) (MasterKey, error) {
	number := new(big.Int)
	for wordNumber, word := range words {
		position, known := wordPosition[string(word)]
		if !known {
			return MasterKey{}, fmt.Errorf("keys: word %d (%q) is not in the recovery phrase wordlist", wordNumber+1, word)
		}
		number.Mul(number, base).Add(number, big.NewInt(int64(position)))
	}

	var data [phraseBytes]byte
	number.FillBytes(data[:])

	var key MasterKey
	copy(key[:], data[:32])
	if sha256.Sum256(key[:])[0] != data[32] {
		return MasterKey{}, ErrPhraseChecksum
	}
	return key, nil
}
