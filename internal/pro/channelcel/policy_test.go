// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package channelcel

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPolicyAllows(t *testing.T) {
	tests := []struct {
		name       string
		expression string
		meta       string
		allow      bool
	}{
		{
			name: "activation variables",
			expression: "subscribed && user == 'alice' && channel == '/org/acme' && " +
				"vars.org == 'acme' && labels.tier == 'pro' && meta.org == vars.org && 'editor' in meta.roles",
			meta:  `{"org":"acme","roles":["editor"]}`,
			allow: true,
		},
		{name: "true dynamic result", expression: "meta.allow", meta: `{"allow":true}`, allow: true},
		{name: "false dynamic result", expression: "meta.allow", meta: `{"allow":false}`},
		{name: "string dynamic result", expression: "meta.allow", meta: `{"allow":"true"}`},
		{name: "null dynamic result", expression: "meta.allow", meta: `{"allow":null}`},
		{name: "null comparison", expression: "meta.allow == null", meta: `{"allow":null}`, allow: true},
		{name: "large integer is exact", expression: "meta.id == 9007199254740993", meta: `{"id":9007199254740993}`, allow: true},
		{name: "large neighbor stays distinct", expression: "meta.id == 9007199254740993", meta: `{"id":9007199254740992}`},
		{name: "large unsigned integer is exact", expression: "meta.id == 18446744073709551615u", meta: `{"id":18446744073709551615}`, allow: true},
		{name: "unrepresentable integer", expression: "true", meta: `{"id":18446744073709551616}`},
		{name: "fractional number", expression: "meta.price == 1.25", meta: `{"price":1.25}`, allow: true},
		{name: "missing key fails closed", expression: "meta.allow", meta: `{}`},
		{name: "broken nested comparison", expression: "meta.roles.exists(r, r == 'editor')", meta: `{"roles":true}`},
		{name: "missing metadata is empty", expression: "size(meta) == 0", allow: true},
		{name: "malformed metadata", expression: "true", meta: `{"allow":`},
		{name: "trailing JSON value", expression: "true", meta: `{} {}`},
		{name: "array metadata", expression: "true", meta: `[]`},
		{name: "null metadata", expression: "true", meta: `null`},
		{name: "boolean metadata", expression: "true", meta: `true`},
		{name: "false result", expression: "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			program, err := Compile(tt.expression)
			require.NoError(t, err)
			require.Equal(t, tt.allow, program.Allows(t.Context(), "alice", "/org/acme", true,
				[]byte(tt.meta), map[string]string{"org": "acme"}, map[string]string{"tier": "pro"}))
		})
	}

	program, err := Compile("!subscribed && size(vars) == 0 && size(labels) == 0")
	require.NoError(t, err)
	require.True(t, program.Allows(t.Context(), "", "legacy", false, nil, nil, nil))
}

func TestPolicyCompile(t *testing.T) {
	for _, expression := range []string{"user ==", "user", "42", "operation == 'subscribe'", "client == '123'"} {
		t.Run(expression, func(t *testing.T) {
			_, err := Compile(expression)
			require.Error(t, err)
		})
	}

	// Each é occupies two bytes. Both expressions are valid CEL.
	prefix, suffix := "true //", " "
	expression := prefix + strings.Repeat("é", 2044) + suffix
	require.Len(t, expression, 4096)
	program, err := Compile(expression)
	require.NoError(t, err)
	require.True(t, program.Allows(t.Context(), "", "room", false, nil, nil, nil))

	_, err = Compile(expression + suffix)
	require.Error(t, err)
}

func TestPolicyCost(t *testing.T) {
	program, err := Compile("meta.items.all(a, meta.items.all(b, a == b))")
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		require.True(t, program.Allows(t.Context(), "", "room", false, []byte(`{"items":[0,0]}`), nil, nil))

		// All comparisons are true. Both loops must run to completion for a grant.
		largeList := []byte(`{"items":[` + strings.Repeat("0,", 149) + `0]}`)
		require.False(t, program.Allows(t.Context(), "", "room", false, largeList, nil, nil))
	})
}

func TestPolicyMetadataLimits(t *testing.T) {
	program, err := Compile("true")
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		metadata := []byte("{}" + strings.Repeat(" ", (64<<10)-2))
		require.True(t, program.Allows(t.Context(), "", "room", false, metadata, nil, nil))
		require.False(t, program.Allows(t.Context(), "", "room", false, append(metadata, ' '), nil, nil))

		// The root object is depth zero. The innermost null is at depth 64.
		value := `{"n":` + strings.Repeat("[", 63) + "null" + strings.Repeat("]", 63) + "}"
		require.True(t, program.Allows(t.Context(), "", "room", false, []byte(value), nil, nil))
		wrapped := []byte(`{"deeper":` + value + "}")
		require.False(t, program.Allows(t.Context(), "", "room", false, wrapped, nil, nil))
	})
}

func TestPolicyContextCancellation(t *testing.T) {
	program, err := Compile("true")
	require.NoError(t, err)
	require.True(t, program.Allows(t.Context(), "", "room", false, nil, nil, nil))

	expired, cancelExpired := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancelExpired()
	require.ErrorIs(t, expired.Err(), context.DeadlineExceeded)
	require.False(t, program.Allows(expired, "", "room", false, nil, nil, nil))

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	require.False(t, program.Allows(canceled, "", "room", false, nil, nil, nil))
}

type delayedDeadlineContext struct{ context.Context }

func (c delayedDeadlineContext) Deadline() (time.Time, bool) {
	time.Sleep(10 * time.Millisecond)
	return c.Context.Deadline()
}

func TestPolicyEvaluationDeadline(t *testing.T) {
	program, err := Compile("true")
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		// Consume the child timeout during context creation. The parent stays live.
		ctx := delayedDeadlineContext{t.Context()}
		require.False(t, program.Allows(ctx, "", "room", false, nil, nil, nil))
		require.NoError(t, ctx.Err())
	})
}

func FuzzPolicy(f *testing.F) {
	f.Add("true", []byte(`{}`))
	f.Add("meta.allow", []byte(`{"allow":true}`))
	f.Add("meta.allow", []byte(`{"allow":"true"}`))
	f.Add("size(vars) == 0", []byte(`[]`))
	f.Add("operation == 'publish'", []byte(`{}`))
	f.Add("meta.items.all(a, meta.items.all(b, a == b))", []byte(`{"items":[0,0]}`))
	f.Fuzz(func(t *testing.T, expression string, meta []byte) {
		program, err := Compile(expression)
		if err != nil {
			return
		}
		allowed := program.Allows(t.Context(), "alice", "room", false, meta, nil, nil)
		if allowed && len(meta) != 0 && (!json.Valid(meta) || !bytes.HasPrefix(bytes.TrimSpace(meta), []byte("{"))) {
			t.Fatal("invalid metadata granted access")
		}
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if program.Allows(canceled, "alice", "room", false, meta, nil, nil) {
			t.Fatal("canceled evaluation granted access")
		}
	})
}
