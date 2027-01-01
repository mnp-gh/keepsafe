package keys

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

//go:embed english.txt
var englishWordlist string

const (
	wordlistSize = 2048

	phraseLength = 24
	phraseBytes  = 33
)

var (
	wordlist     = strings.Fields(englishWordlist)
	wordPosition = indexWordlist(wordlist)
	base         = big.NewInt(wordlistSize)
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

	words := make([]string, phraseLength)
	digit := new(big.Int)
	for wordNumber := phraseLength - 1; wordNumber >= 0; wordNumber-- {
		number.QuoRem(number, base, digit)
		words[wordNumber] = wordlist[digit.Int64()]
	}
	return strings.Join(words, " ")
}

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
