package vault

import (
	"encoding/hex"
	"errors"
	"unicode/utf16"
	"unicode/utf8"
)

// secretText is a JSON string, such as a Recovery Phrase or a password,
// decoded into bytes instead of a Go string so it can be cleared after use
// (#204).
type secretText []byte

var errNotAString = errors.New("vault: not a JSON string")

// UnmarshalJSON decodes a JSON string without making a Go string of it.
func (text *secretText) UnmarshalJSON(data []byte) error {
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return errNotAString
	}
	data = data[1 : len(data)-1]
	decoded := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			decoded = append(decoded, data[i])
			continue
		}
		if i++; i == len(data) {
			return errNotAString
		}
		switch data[i] {
		case '"', '\\', '/':
			decoded = append(decoded, data[i])
		case 'b':
			decoded = append(decoded, '\b')
		case 'f':
			decoded = append(decoded, '\f')
		case 'n':
			decoded = append(decoded, '\n')
		case 'r':
			decoded = append(decoded, '\r')
		case 't':
			decoded = append(decoded, '\t')
		case 'u':
			r, ok := hex4(data[i+1:])
			if !ok {
				return errNotAString
			}
			i += 4
			if utf16.IsSurrogate(r) && i+2 < len(data) && data[i+1] == '\\' && data[i+2] == 'u' {
				if low, ok := hex4(data[i+3:]); ok {
					r, i = utf16.DecodeRune(r, low), i+6
				}
			}
			decoded = utf8.AppendRune(decoded, r) // a lone surrogate becomes U+FFFD, as encoding/json does
		default:
			return errNotAString
		}
	}
	*text = decoded
	return nil
}

// hex4 reads the four hex digits of a \uXXXX escape.
func hex4(data []byte) (rune, bool) {
	var digits [2]byte
	if len(data) < 4 {
		return 0, false
	}
	if _, err := hex.Decode(digits[:], data[:4]); err != nil {
		return 0, false
	}
	return rune(digits[0])<<8 | rune(digits[1]), true
}
