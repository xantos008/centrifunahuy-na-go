// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"encoding/json"
	"reflect"
	"testing"
)

func FuzzNamedEngineDecode(f *testing.F) {
	for _, seed := range []string{
		"",
		" one.two  three-four ",
		`[{"name":"updates","enabled":true,"type":"redis","redis":{"io_timeout":"2s"}}]`,
		`[{"name":"updates","enabled":true,"type":"redis","redis":{"io_timeout":"bad"}}]`,
		`[{"name":"updates"`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		var decoded NamedBrokers
		if err := decoded.Decode(input); err != nil {
			return
		}
		encoded, err := json.Marshal(decoded)
		if err != nil {
			t.Fatal(err)
		}
		if decoded == nil {
			return
		}
		var roundTrip NamedBrokers
		if err := roundTrip.Decode(string(encoded)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded, roundTrip) {
			t.Fatal("JSON round trip changed named brokers")
		}
	})
}
