// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package labels

import (
	"encoding/json"
	"testing"
)

func FuzzConnectLabelValue(f *testing.F) {
	for _, value := range []string{`"east"`, `""`, `"\uD83C\uDF31"`, `null`, `false`, `42`, `[]`, `{}`} {
		f.Add(value)
	}
	f.Fuzz(func(t *testing.T, value string) {
		raw := []byte(value)
		if !json.Valid(raw) {
			return
		}

		var want *string
		valueErr := json.Unmarshal(raw, &want)
		got, err := FromClaims([]byte(`{"labels":{"tenant":` + value + `}}`))
		if valueErr != nil || want == nil {
			if err == nil {
				t.Fatalf("expected a decoding error for %q", value)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if tenant, ok := got["tenant"]; !ok || tenant != *want || len(got) != 1 {
			t.Fatalf("expected tenant label %q, got %v", *want, got)
		}
	})
}
