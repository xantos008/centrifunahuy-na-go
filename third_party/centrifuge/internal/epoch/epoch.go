// Package epoch provides epoch string generation for stream position tracking.
package epoch

import (
	"crypto/rand"
)

// Size is the byte length of a generated epoch.
const Size = 8

const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// Generate creates a random 8-character epoch string using crypto/rand.
// With 52^8 ≈ 5.3×10^13 possible values, collision probability is negligible.
func Generate() string {
	return generate(make([]byte, Size))
}

// GenerateBatch draws independent candidates for a bounded history broadcast.
func GenerateBatch(count int) string {
	return generate(make([]byte, count*Size))
}

func generate(b []byte) string {
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = letters[b[i]%byte(len(letters))]
	}
	return string(b)
}
