// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package capability

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCapabilityMatching(t *testing.T) {
	rules := []Rule{
		{Channels: []string{"news", "news:editor"}, Allow: []string{"sub", "unsupported"}},
		{Channels: []string{"news:editor"}, Allow: []string{"pub"}},
		{Channels: []string{"news:*"}, Allow: []string{"hst"}, Match: "wildcard"},
		{Channels: []string{"x"}, Allow: []string{"not-an-operation"}},
		{Channels: []string{"/tenant/?/users/*", "a?b", "array[*]"}, Allow: []string{"sub"}, Match: "wildcard"},
		{Channels: []string{"^news:editor$", "posts_[0-9]+"}, Allow: []string{"prs"}, Match: "regex"},
		{Channels: []string{"literal*"}, Allow: []string{"sub"}},
	}
	tests := []struct {
		channel string
		want    Mask
	}{
		{channel: "news", want: Sub},
		{channel: "news:editor", want: Sub | Pub | Hst | Prs},
		{channel: "news:editor-extra", want: Hst},
		{channel: "news:", want: Hst},
		{channel: "news:child/channel", want: Hst},
		{channel: "xposts_1y", want: Prs},
		{channel: "posts_x"},
		{channel: "/tenant/é/users/alice", want: Sub},
		{channel: "/tenant/b/users/a/b", want: Sub},
		{channel: "/tenant//users/alice"},
		{channel: "/tenant/ab/users/alice"},
		{channel: "/tenant/a/users"},
		{channel: "a/b", want: Sub},
		{channel: "array[0]", want: Sub},
		{channel: "array0"},
		{channel: "literal*", want: Sub},
		{channel: "literal1"},
		{channel: "x"},
		{channel: "other"},
	}
	for _, reverse := range []bool{false, true} {
		if reverse {
			slices.Reverse(rules)
		}
		set, err := Compile(rules)
		require.NoError(t, err)
		for _, tt := range tests {
			for _, op := range []Mask{Sub, Pub, Hst, Prs} {
				require.Equal(t, tt.want&op != 0, set.Allows(tt.channel, op), "channel %q operation %d reverse %v", tt.channel, op, reverse)
			}
		}
	}
}

func TestCapabilityCompilation(t *testing.T) {
	for _, rule := range []Rule{
		{Channels: []string{"news"}, Allow: []string{"sub"}, Match: "unsupported"},
		{Channels: []string{"news", "["}, Allow: []string{"sub"}, Match: "regex"},
	} {
		_, err := Compile([]Rule{rule})
		require.Error(t, err)
	}
	require.Zero(t, Grants(nil))
	require.Equal(t, Sub|Pub|Hst|Prs, Grants([]string{"sub", "pub", "hst", "prs", "unsupported", "sub"}))
	require.Zero(t, Grants([]string{"SUB", "", "publish"}))
}

func TestCapabilityEquality(t *testing.T) {
	empty, err := Compile(nil)
	require.NoError(t, err)
	require.True(t, empty.Equal(nil))
	for _, op := range []Mask{Sub, Pub, Hst, Prs} {
		require.False(t, empty.Allows("news:room", op))
	}

	original, err := Compile([]Rule{
		{Channels: []string{"news:room", "news:other"}, Allow: []string{"sub", "pub"}},
		{Channels: []string{"news:*"}, Allow: []string{"hst"}, Match: "wildcard"},
	})
	require.NoError(t, err)
	reordered, err := Compile([]Rule{
		{Channels: []string{"news:*"}, Allow: []string{"hst"}, Match: "wildcard"},
		{Channels: []string{"news:other", "news:room", "news:room"}, Allow: []string{"pub"}},
		{Channels: []string{"news:room", "news:other"}, Allow: []string{"sub", "unsupported"}},
	})
	require.NoError(t, err)
	require.True(t, original.Equal(reordered))
	require.True(t, reordered.Equal(original))
	require.False(t, original.Equal(empty))
	require.False(t, empty.Equal(original))

	narrowed, err := Compile([]Rule{
		{Channels: []string{"news:room", "news:other"}, Allow: []string{"sub"}},
		{Channels: []string{"news:*"}, Allow: []string{"hst"}, Match: "wildcard"},
	})
	require.NoError(t, err)
	require.False(t, original.Equal(narrowed))
}

func TestCapabilityCompilationLimits(t *testing.T) {
	const resourceLimit = 256
	maxSize := strings.Repeat("x", 1024)
	rules := []Rule{{Channels: []string{maxSize}, Allow: []string{"sub"}}}
	_, err := Compile(rules)
	require.NoError(t, err)
	rules[0].Channels = []string{maxSize + "x"}
	_, err = Compile(rules)
	require.Error(t, err)

	rules[0].Channels = slices.Repeat([]string{"room"}, resourceLimit)
	_, err = Compile(rules)
	require.NoError(t, err)
	rules[0].Channels = append(rules[0].Channels, "other")
	_, err = Compile(rules)
	require.Error(t, err)

	rules = slices.Repeat([]Rule{{Channels: []string{"room"}, Allow: []string{"sub"}}}, resourceLimit+1)
	_, err = Compile(rules)
	require.Error(t, err)

	rules = []Rule{{Channels: slices.Repeat([]string{maxSize}, 64), Allow: []string{"sub"}}}
	_, err = Compile(rules)
	require.NoError(t, err)
	rules[0].Channels = append(rules[0].Channels, "x")
	_, err = Compile(rules)
	require.Error(t, err)
}

func FuzzCapability(f *testing.F) {
	f.Add("/a/*", "[a-z]+", "/a/é")
	f.Add("?", "^.$", "é")
	f.Add("news:*", "[", "news:room")
	f.Add("*", "posts_[0-9]+", "xposts_123y")
	f.Fuzz(func(t *testing.T, wildcard, regex, ch string) {
		rules := []Rule{
			{Channels: []string{ch}, Allow: []string{"sub", "unsupported"}},
			{Channels: []string{wildcard}, Allow: []string{"hst"}, Match: "wildcard"},
			{Channels: []string{regex}, Allow: []string{"pub"}, Match: "regex"},
		}
		set, err := Compile(rules)
		if err != nil {
			return
		}
		slices.Reverse(rules)
		reversed, err := Compile(rules)
		require.NoError(t, err)
		require.True(t, set.Equal(reversed))
		require.True(t, set.Allows(ch, Sub), "exact match must grant subscribe")
		require.False(t, set.Allows(ch, Prs), "an unrelated grant must not authorize presence")
		for _, op := range []Mask{Sub, Pub, Hst, Prs} {
			require.Equal(t, set.Allows(ch, op), reversed.Allows(ch, op))
		}
	})
}
