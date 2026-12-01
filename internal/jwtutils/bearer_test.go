// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtutils

import (
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"
)

func TestBearerToken(t *testing.T) {
	for _, tc := range []struct {
		name    string
		values  []string
		token   string
		present bool
	}{
		{name: "no fields"},
		{name: "different scheme", values: []string{"Bearer-extra token"}},
		{name: "case and whitespace", values: []string{" bEaReR\t token "}, token: "token", present: true},
		{name: "bearer after API key", values: []string{"apikey fixture", "Bearer token"}, token: "token", present: true},
		{name: "bare scheme", values: []string{"Bearer"}, present: true},
		{name: "empty token", values: []string{"Bearer \t"}, present: true},
		{name: "invalid separator", values: []string{"Bearer=token"}, present: true},
		{name: "extra fields", values: []string{"Bearer token token"}, present: true},
		{name: "combined values", values: []string{"apikey fixture, Bearer token"}, present: true},
		{name: "duplicate fields", values: []string{"bearer token", "Bearer token"}, present: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, present := BearerToken(tc.values)
			require.Equal(t, tc.token, token)
			require.Equal(t, tc.present, present)
		})
	}
}

func FuzzBearerToken(f *testing.F) {
	f.Add("Bearer token", "apikey fixture")
	f.Add("apikey fixture", "bEaReR token")
	f.Add("Bearer token", "Bearer token")
	f.Add("Bearer", "")
	f.Add("apikey fixture, Bearer token", "")
	f.Fuzz(func(t *testing.T, first, second string) {
		token, present := BearerToken([]string{first, second})
		if token == "" {
			return
		}
		require.True(t, present)
		require.False(t, strings.ContainsFunc(token, unicode.IsSpace))
		require.NotContains(t, token, ",")
		repeatedToken, repeatedPresent := BearerToken([]string{first, second, "Bearer token"})
		require.Empty(t, repeatedToken)
		require.True(t, repeatedPresent)
	})
}
