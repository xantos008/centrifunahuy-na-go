// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLabelLimits(t *testing.T) {
	values := map[string]string{"é": "🌱", "a": "b"}
	tests := []struct {
		name   string
		values map[string]string
		limits LabelLimits
		reject bool
	}{
		{
			name:   "nil labels",
			limits: LabelLimits{MaxCount: 1, MaxKeyBytes: 1, MaxValueBytes: 1},
		},
		{
			name:   "empty labels",
			values: map[string]string{},
			limits: LabelLimits{MaxCount: 1, MaxKeyBytes: 1, MaxValueBytes: 1},
		},
		{
			name:   "empty label value",
			values: map[string]string{"a": ""},
			limits: LabelLimits{MaxCount: 1, MaxKeyBytes: 1, MaxValueBytes: 1},
		},
		{
			name:   "disabled limits",
			values: values,
		},
		{
			name:   "all maxima are inclusive",
			values: values,
			limits: LabelLimits{MaxCount: 2, MaxKeyBytes: 2, MaxValueBytes: 4},
		},
		{
			name:   "only count limited",
			values: values,
			limits: LabelLimits{MaxCount: 2},
		},
		{
			name:   "only key bytes limited",
			values: values,
			limits: LabelLimits{MaxKeyBytes: 2},
		},
		{
			name:   "only value bytes limited",
			values: values,
			limits: LabelLimits{MaxValueBytes: 4},
		},
		{
			name:   "too many labels",
			values: values,
			limits: LabelLimits{MaxCount: 1},
			reject: true,
		},
		{
			name:   "key exceeds byte limit",
			values: values,
			limits: LabelLimits{MaxKeyBytes: 1},
			reject: true,
		},
		{
			name:   "value exceeds byte limit",
			values: values,
			limits: LabelLimits{MaxValueBytes: 3},
			reject: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.limits.Check(tt.values)
			if tt.reject {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestLabelLimitsErrorsOmitLabelContents(t *testing.T) {
	const privateKey = "private-label-name"
	const privateValue = "private-label-value"
	const otherPrivateKey = "other-private-label-name"
	const otherPrivateValue = "other-private-label-value"
	values := map[string]string{privateKey: privateValue, otherPrivateKey: otherPrivateValue}
	for _, tt := range []struct {
		name   string
		limits LabelLimits
	}{
		{name: "count", limits: LabelLimits{MaxCount: 1}},
		{name: "key", limits: LabelLimits{MaxKeyBytes: 1}},
		{name: "value", limits: LabelLimits{MaxValueBytes: 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.limits.Check(values)
			require.Error(t, err)
			for key, value := range values {
				require.NotContains(t, err.Error(), key)
				require.NotContains(t, err.Error(), value)
			}
		})
	}
}

func FuzzLabelLimits(f *testing.F) {
	f.Add("é", "🌱", uint8(2), uint8(2), uint8(4))
	f.Add("é", "🌱", uint8(1), uint8(2), uint8(4))
	f.Add("é", "🌱", uint8(2), uint8(1), uint8(4))
	f.Add("é", "🌱", uint8(2), uint8(2), uint8(3))
	f.Add("é", "🌱", uint8(0), uint8(0), uint8(0))
	f.Add("two", "values", uint8(0), uint8(4), uint8(6))
	f.Fuzz(func(t *testing.T, key, value string, maxCount, maxKeyBytes, maxValueBytes uint8) {
		if len(key) > 1024 || len(value) > 1024 {
			t.Skip()
		}
		values := map[string]string{key: value}
		if key != "x" {
			values["x"] = ""
		}
		limits := LabelLimits{
			MaxCount:      int(maxCount),
			MaxKeyBytes:   int(maxKeyBytes),
			MaxValueBytes: int(maxValueBytes),
		}
		wantError := (limits.MaxCount > 0 && len(values) > limits.MaxCount) ||
			(limits.MaxKeyBytes > 0 && len(key) > limits.MaxKeyBytes) ||
			(limits.MaxValueBytes > 0 && len(value) > limits.MaxValueBytes)
		require.Equal(t, wantError, limits.Check(values) != nil)
	})
}
