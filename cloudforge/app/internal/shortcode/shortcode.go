// Package shortcode generates short, URL-safe codes for links.
package shortcode

import (
	"crypto/rand"
	"math/big"
)

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// DefaultLength is the number of characters in a generated short code.
const DefaultLength = 6

// New returns a random base62 short code of DefaultLength characters using a
// cryptographically secure source.
func New() (string, error) {
	return NewN(DefaultLength)
}

// NewN returns a random base62 short code of n characters.
func NewN(n int) (string, error) {
	if n <= 0 {
		n = DefaultLength
	}
	b := make([]byte, n)
	max := big.NewInt(int64(len(alphabet)))
	for i := range b {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[idx.Int64()]
	}
	return string(b), nil
}

// Encode renders a non-negative integer (e.g. a DB sequence) as base62. It is
// provided so callers can derive a deterministic code from a sequence value.
func Encode(n int64) string {
	if n == 0 {
		return string(alphabet[0])
	}
	base := int64(len(alphabet))
	var out []byte
	for n > 0 {
		out = append([]byte{alphabet[n%base]}, out...)
		n /= base
	}
	return string(out)
}
