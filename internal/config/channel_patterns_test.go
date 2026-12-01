// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func patternNamespace(name, pattern string) configtypes.ChannelNamespace {
	return configtypes.ChannelNamespace{
		Name:           name,
		ChannelOptions: configtypes.ChannelOptions{Pattern: pattern},
	}
}

func TestChannelPatternRouting(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.Channel.Patterns = true
	cfg.Channel.WithoutNamespace.Presence = true
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
		patternNamespace("variable", "/a/:x/e"),
		patternNamespace("variable_base", "/a/:x"),
		patternNamespace("static", "/a/c/d"),
		patternNamespace("static_prefix", "/a/c/:y"),
		patternNamespace("static_dead_end", "/a/f/g"),
		patternNamespace("prefixed", "/personal/user_:user"),
		patternNamespace("root", "/"),
		patternNamespace("trailing", "/trail/:id/"),
		patternNamespace("regular", ""),
	}
	tests := []struct {
		name    string
		channel string
		wantNS  string
		rest    string
		found   bool
		vars    map[string]string
	}{
		{name: "static match", channel: "/a/c/d", wantNS: "static", rest: "/a/c/d", found: true},
		{name: "earlier static wins", channel: "/a/c/e", wantNS: "static_prefix", rest: "/a/c/e", found: true, vars: map[string]string{"y": "e"}},
		{name: "backtrack at dead end", channel: "/a/f/e", wantNS: "variable", rest: "/a/f/e", found: true, vars: map[string]string{"x": "f"}},
		{name: "match terminal variable", channel: "/a/c", wantNS: "variable_base", rest: "/a/c", found: true, vars: map[string]string{"x": "c"}},
		{name: "partial segment", channel: "/personal/user_mary", wantNS: "prefixed", rest: "/personal/user_mary", found: true, vars: map[string]string{"user": "mary"}},
		{name: "namespace boundary inside capture", channel: "/personal/user_a:b", wantNS: "prefixed", rest: "/personal/user_a:b", found: true, vars: map[string]string{"user": "a:b"}},
		{name: "partial segment without capture", channel: "/personal/user_"},
		{name: "empty segment", channel: "/a//e"},
		{name: "extra segment", channel: "/personal/user_mary/settings"},
		{name: "unknown slash channel", channel: "/unknown"},
		{name: "root", channel: "/", wantNS: "root", rest: "/", found: true},
		{name: "trailing slash", channel: "/trail/42/", wantNS: "trailing", rest: "/trail/42/", found: true, vars: map[string]string{"id": "42"}},
		{name: "missing trailing slash", channel: "/trail/42"},
		{name: "unexpected trailing slash", channel: "/a/c/d/"},
		{name: "legacy namespace", channel: "regular:foo/bar", wantNS: "regular", rest: "foo/bar", found: true},
		{name: "legacy private namespace", channel: "$regular:foo/bar", wantNS: "regular", rest: "foo/bar", found: true},
		{name: "legacy default", channel: "foo/bar", rest: "foo/bar", found: true},
		{name: "pattern namespace used as legacy prefix", channel: "prefixed:mary"},
	}
	// Show that literal precedence and backtracking are independent of declaration order.
	for _, order := range []string{"forward", "reversed"} {
		t.Run(order, func(t *testing.T) {
			if order == "reversed" {
				slices.Reverse(cfg.Channel.Namespaces)
			}
			container, err := NewContainer(cfg)
			require.NoError(t, err)
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					ns, rest, opts, found, err := container.ChannelOptions(tt.channel)
					require.NoError(t, err)
					ref, refFound, err := container.ChannelOptionsRef(tt.channel)
					require.NoError(t, err)
					require.Equalf(t, tt.found, found, "namespace %q, remaining channel %q", ns, rest)
					require.Equal(t, found, refFound)
					if !found {
						return
					}
					require.Equal(t, tt.wantNS, ns)
					require.Equal(t, tt.rest, rest)
					require.Equal(t, opts, *ref)
					require.Equal(t, tt.wantNS == "", opts.Presence)
					if tt.channel[0] != '/' {
						require.Nil(t, opts.Compiled.ChannelPattern)
						return
					}
					require.NotNil(t, opts.Compiled.ChannelPattern)
					vars := opts.Compiled.ChannelPattern.Vars(tt.channel)
					if tt.vars == nil {
						require.Empty(t, vars)
					} else {
						require.Equal(t, tt.vars, vars)
					}
				})
			}
		})
	}
}

func TestChannelPatternValidation(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		unscoped string
	}{
		{name: "identical static paths", patterns: []string{"/users/mary", "/users/mary"}},
		{name: "same shape", patterns: []string{"/users/:name", "/users/:id"}},
		{name: "same shape with literal prefix", patterns: []string{"/users/user_:name", "/users/user_:id"}},
		{name: "duplicate variable", patterns: []string{"/users/:name/:name"}},
		{name: "outside a namespace", unscoped: "/users/:name"},
		{name: "missing leading slash", patterns: []string{"users/:name"}},
		{name: "non-ASCII", patterns: []string{"/équipe/:name"}},
		{name: "wildcard", patterns: []string{"/users/*"}},
		{name: "consecutive slashes", patterns: []string{"/users//latest"}},
		{name: "empty variable name", patterns: []string{"/users/:"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultConfig(t)
			cfg.Channel.Patterns = true
			cfg.Channel.WithoutNamespace.Pattern = tt.unscoped
			for i, pattern := range tt.patterns {
				cfg.Channel.Namespaces = append(cfg.Channel.Namespaces, patternNamespace("users_"+strconv.Itoa(i), pattern))
			}
			require.Error(t, cfg.Validate())
			_, err := NewContainer(cfg)
			require.Error(t, err)
		})
	}
}

func TestChannelPatternRegexUsesEntireChannel(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.Channel.Patterns = true
	users := patternNamespace("users", "/users/:id")
	users.ChannelRegex = `^/users/[0-9]+$`
	regular := patternNamespace("regular", "")
	regular.ChannelRegex = `^[0-9]+$`
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{users, regular}
	container, err := NewContainer(cfg)
	require.NoError(t, err)
	for _, tt := range []struct {
		channel string
		valid   bool
	}{
		{channel: "/users/42", valid: true},
		{channel: "/users/mary"},
		{channel: "regular:42", valid: true},
		{channel: "regular:mary"},
	} {
		t.Run(tt.channel, func(t *testing.T) {
			_, rest, opts, found, err := container.ChannelOptions(tt.channel)
			require.NoError(t, err)
			require.True(t, found)
			valid, err := container.ValidChannelName(tt.channel, rest, opts)
			require.NoError(t, err)
			require.Equal(t, tt.valid, valid)
		})
	}
}

func TestDisabledChannelPatternsKeepLegacyChannels(t *testing.T) {
	cfg := defaultConfig(t)
	require.False(t, cfg.Channel.Patterns)
	cfg.Channel.WithoutNamespace.Presence = true
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
		patternNamespace("users", "/users/:id"),
	}
	container, err := NewContainer(cfg)
	require.NoError(t, err)
	for _, tt := range []struct {
		channel  string
		wantNS   string
		wantRest string
	}{
		{channel: "/users/42", wantRest: "/users/42"},
		{channel: "/otherwise/unknown", wantRest: "/otherwise/unknown"},
		{channel: "users:42", wantNS: "users", wantRest: "42"},
	} {
		t.Run(tt.channel, func(t *testing.T) {
			ns, rest, opts, found, err := container.ChannelOptions(tt.channel)
			require.NoError(t, err)
			require.Truef(t, found, "namespace %q, remaining channel %q", ns, rest)
			require.Equal(t, tt.wantNS, ns)
			require.Equal(t, tt.wantRest, rest)
			require.Equal(t, tt.wantNS == "", opts.Presence)
			require.Nil(t, opts.Compiled.ChannelPattern)
		})
	}
}

func TestChannelPatternReload(t *testing.T) {
	cfg := defaultConfig(t)
	cfg.Channel.Patterns = true
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{patternNamespace("users", "/users/:id")}
	container, err := NewContainer(cfg)
	require.NoError(t, err)
	oldConfig := container.ConfigRef()
	oldOpts, found, err := container.ChannelOptionsRef("/users/42")
	require.NoError(t, err)
	require.True(t, found)

	conflict := cfg
	conflict.Channel.Namespaces = configtypes.ChannelNamespaces{
		patternNamespace("users", "/users/:id"),
		patternNamespace("names", "/users/:name"),
	}
	require.Error(t, container.Reload(conflict))
	require.Same(t, oldConfig, container.ConfigRef())
	opts, found, err := container.ChannelOptionsRef("/users/42")
	require.NoError(t, err)
	require.True(t, found)
	require.Same(t, oldOpts, opts)
	require.Equal(t, map[string]string{"id": "42"}, opts.Compiled.ChannelPattern.Vars("/users/42"))

	replacement := cfg
	replacement.Channel.Namespaces = configtypes.ChannelNamespaces{patternNamespace("projects", "/projects/:project")}
	require.NoError(t, container.Reload(replacement))
	_, found, err = container.ChannelOptionsRef("/users/42")
	require.NoError(t, err)
	require.False(t, found)
	opts, found, err = container.ChannelOptionsRef("/projects/42")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, map[string]string{"project": "42"}, opts.Compiled.ChannelPattern.Vars("/projects/42"))
	require.Equal(t, map[string]string{"id": "42"}, oldOpts.Compiled.ChannelPattern.Vars("/users/42"))
}

func FuzzChannelPatternRouting(f *testing.F) {
	cfg := defaultConfig(f)
	cfg.Channel.Patterns = true
	cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
		patternNamespace("variable", "/a/:x/e"),
		patternNamespace("variable_prefix", "/:first/c/:last"),
		patternNamespace("static", "/a/c/d"),
		patternNamespace("static_prefix", "/a/c/:y"),
		patternNamespace("prefixed", "/personal/user_:user"),
		patternNamespace("personal", "/personal/:account"),
		patternNamespace("root", "/"),
	}
	container, err := NewContainer(cfg)
	require.NoError(f, err)

	// Hand-written regular expressions describe the same routes in precedence
	// order. This oracle does not share the production tokenizer or matcher.
	routes := []struct {
		namespace string
		match     *regexp.Regexp
	}{
		{namespace: "static", match: regexp.MustCompile(`^/a/c/d$`)},
		{namespace: "static_prefix", match: regexp.MustCompile(`^/a/c/(?P<y>[^/]+)$`)},
		{namespace: "variable", match: regexp.MustCompile(`^/a/(?P<x>[^/]+)/e$`)},
		{namespace: "prefixed", match: regexp.MustCompile(`^/personal/user_(?P<user>[^/]+)$`)},
		{namespace: "personal", match: regexp.MustCompile(`^/personal/(?P<account>[^/]+)$`)},
		{namespace: "root", match: regexp.MustCompile(`^/$`)},
		{namespace: "variable_prefix", match: regexp.MustCompile(`^/(?P<first>[^/]+)/c/(?P<last>[^/]+)$`)},
	}

	for _, path := range []string{"a/c/d", "a/c/e", "a/f/e", "a//e", "b/c/d", "personal/user_mary", "personal/user_", "", "unknown/", "a/é/e", "a/c/one:two"} {
		f.Add(path)
	}
	f.Fuzz(func(t *testing.T, path string) {
		channel := "/" + path
		wantNS := ""
		wantVars := make(map[string]string)
		for _, route := range routes {
			matches := route.match.FindStringSubmatch(channel)
			if matches == nil {
				continue
			}
			wantNS = route.namespace
			for i, name := range route.match.SubexpNames() {
				if name != "" {
					wantVars[name] = matches[i]
				}
			}
			break
		}

		ns, rest, opts, found, err := container.ChannelOptions(channel)
		require.NoError(t, err)
		require.Equal(t, wantNS != "", found)
		if !found {
			return
		}
		require.Equal(t, wantNS, ns)
		require.Equal(t, channel, rest)
		require.NotNil(t, opts.Compiled.ChannelPattern)
		vars := opts.Compiled.ChannelPattern.Vars(channel)
		if len(wantVars) == 0 {
			require.Empty(t, vars)
			return
		}
		require.Equal(t, wantVars, vars)
		for name := range vars {
			vars[name] = "caller mutation"
		}
		require.Equal(t, wantVars, opts.Compiled.ChannelPattern.Vars(channel))
		other, found, err := container.ChannelOptionsRef("/a/c/capture_isolation")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, map[string]string{"y": "capture_isolation"}, other.Compiled.ChannelPattern.Vars("/a/c/capture_isolation"))
		require.Equal(t, wantVars, opts.Compiled.ChannelPattern.Vars(channel))
		for name := range wantVars {
			require.Equal(t, "caller mutation", vars[name])
		}
	})
}

func BenchmarkChannelPatternLookup(b *testing.B) {
	for _, bench := range []struct {
		name    string
		enabled bool
		channel string
	}{
		{name: "legacy_patterns_disabled", channel: "regular:42"},
		{name: "legacy_patterns_enabled", enabled: true, channel: "regular:42"},
		{name: "pattern_match", enabled: true, channel: "/users/42"},
	} {
		b.Run(bench.name, func(b *testing.B) {
			cfg := defaultConfig(b)
			cfg.Channel.Patterns = bench.enabled
			cfg.Channel.Namespaces = configtypes.ChannelNamespaces{
				patternNamespace("regular", ""),
				patternNamespace("users", "/users/:id"),
			}
			container, err := NewContainer(cfg)
			require.NoError(b, err)
			_, found, err := container.ChannelOptionsRef(bench.channel)
			require.NoError(b, err)
			require.True(b, found)
			b.ReportAllocs()
			for b.Loop() {
				_, _, _ = container.ChannelOptionsRef(bench.channel)
			}
		})
	}
}
