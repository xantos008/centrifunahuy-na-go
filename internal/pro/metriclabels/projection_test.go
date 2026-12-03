// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package metriclabels

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateKeys(t *testing.T) {
	for _, keys := range [][]string{nil, {"plan", "transport", "region_2", "Plan"}, {strings.Repeat("a", 64)}} {
		require.NoError(t, ValidateKeys(keys))
	}
	for _, keys := range [][]string{
		{"a", "b", "c", "d", "e"}, {"plan", "plan"}, {""}, {"3d"}, {"na-me"}, {"a\x00b"},
		{strings.Repeat("a", 65)}, {"USER_Id"}, {"access_token"}, {"Authorization"}, {"request_ID"}, {"channel"},
	} {
		require.Error(t, ValidateKeys(keys), "%q", keys)
	}
}

func TestProjectionAdmitsIndependentValues(t *testing.T) {
	p := New([]string{"plan", "region"})
	for i := range valuesPerKey {
		value := fmt.Sprint(i)
		require.Equal(t, value, p.Labels(map[string]string{"plan": value})["plan"])
	}
	raw := map[string]string{"plan": "extra", "region": "eu", "user": "user-001"}
	require.Equal(t, map[string]string{"plan": overflow, "region": "eu"}, p.Labels(raw))
	require.Equal(t, "extra", raw["plan"])
	for _, value := range []string{"a\x00b", "abc def", strings.Repeat("x", 65), "Москва", overflow} {
		require.Equal(t, map[string]string{"plan": "", "region": overflow}, p.Labels(map[string]string{"region": value}))
	}
	require.Equal(t, map[string]string{"plan": "1", "region": ""}, p.Labels(map[string]string{"plan": "1"}))
	require.Nil(t, p.Labels(map[string]string{"user": "user-002"}))
	require.Len(t, p.values[0], valuesPerKey)
	require.Len(t, p.values[1], 1)
}

func FuzzLabels(f *testing.F) {
	f.Add("us", "eu")
	f.Add("x\x00y", "x")
	f.Add("other", "")
	f.Fuzz(func(t *testing.T, left, right string) {
		p := New([]string{"first", "second"})
		raw := map[string]string{"first": left, "second": right, "token": "private"}
		got := p.Labels(raw)
		require.NotContains(t, got, "token")
		for _, k := range p.keys {
			want := raw[k]
			if want != "" && (len(want) > 64 || !valuePattern.MatchString(want)) {
				want = overflow
			}
			require.Equal(t, want, got[k])
		}
		require.Equal(t, got, p.Labels(raw))
	})
}
