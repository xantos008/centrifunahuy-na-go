package epoch

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGenerate(t *testing.T) {
	e := Generate()
	require.Len(t, e, 8)
	for _, c := range e {
		require.Contains(t, letters, string(c))
	}
	t.Run("batch", func(t *testing.T) {
		require.Empty(t, GenerateBatch(0))
		const count = 4
		batch := GenerateBatch(count)
		require.Len(t, batch, count*Size)
		seen := make(map[string]struct{}, count)
		for offset := 0; offset < len(batch); offset += Size {
			candidate := batch[offset : offset+Size]
			for _, c := range candidate {
				require.Contains(t, letters, string(c))
			}
			_, exists := seen[candidate]
			require.False(t, exists, "duplicate epoch in batch: %s", candidate)
			seen[candidate] = struct{}{}
		}
	})
}

func TestGenerateUniqueness(t *testing.T) {
	seen := make(map[string]struct{}, 1000)
	for i := 0; i < 1000; i++ {
		e := Generate()
		_, exists := seen[e]
		require.False(t, exists, "duplicate epoch generated: %s", e)
		seen[e] = struct{}{}
	}
}
