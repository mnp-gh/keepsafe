package keys

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

// english.txt is the official BIP39 English wordlist, unmodified
// (sha256 2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda).
//
//go:embed english.txt
var englishWordlist string

const (
	phraseLength = 24 // words
	bitsPerWord  = 11 // 2^11 = 2048 words in the list

	// A phrase carries 264 bits: the 256-bit key followed by an 8-bit
	// checksum (the first byte of the key's SHA-256), so typos are caught.
	phraseBytes = 33
)

var (
	wordlist     = strings.Fields(englishWordlist)
	wordPosition = indexWordlist(wordlist)
)

func indexWordlist(words []string) map[string]int {
	if len(words) != 1<<bitsPerWord {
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
	data := append(key[:], checksum[0])

	words := make([]string, phraseLength)
	for wordNumber := range words {
		position := 0
		for bitInWord := range bitsPerWord {
			position = position<<1 | readBit(data, wordNumber*bitsPerWord+bitInWord)
		}
		words[wordNumber] = wordlist[position]
	}
	return strings.Join(words, " ")
}

// ParseRecoveryPhrase turns 24 words back into the Master Key. Case and
// extra whitespace don't matter, so a phrase pasted from anywhere works.
func ParseRecoveryPhrase(phrase string) (MasterKey, error) {
	words := strings.Fields(strings.ToLower(phrase))
	if len(words) != phraseLength {
		return MasterKey{}, fmt.Errorf("keys: a recovery phrase has %d words, got %d", phraseLength, len(words))
	}

	var data [phraseBytes]byte
	for wordNumber, word := range words {
		position, known := wordPosition[word]
		if !known {
			return MasterKey{}, fmt.Errorf("keys: word %d (%q) is not in the recovery phrase wordlist", wordNumber+1, word)
		}
		for bitInWord := range bitsPerWord {
			bit := position >> (bitsPerWord - 1 - bitInWord) & 1
			writeBit(data[:], wordNumber*bitsPerWord+bitInWord, bit)
		}
	}

	var key MasterKey
	copy(key[:], data[:32])
	if sha256.Sum256(key[:])[0] != data[32] {
		return MasterKey{}, ErrPhraseChecksum
	}
	return key, nil
}

// readBit returns bit number n of data, counting from the most significant
// bit of the first byte.
func readBit(data []byte, n int) int {
	return int(data[n/8]>>(7-n%8)) & 1
}

// writeBit sets bit number n of data (same numbering as readBit) when bit is 1.
func writeBit(data []byte, n int, bit int) {
	if bit == 1 {
		data[n/8] |= 1 << (7 - n%8)
	}
}
