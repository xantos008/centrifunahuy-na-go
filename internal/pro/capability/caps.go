// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package capability

import (
	"errors"
	"maps"
	"regexp"
	"strings"
)

// Rule is the backend's connection-level grant for one or more channels.
type Rule struct {
	Channels []string `json:"channels"`
	Allow    []string `json:"allow"`
	Match    string   `json:"match,omitempty"`
}

type Mask uint8

const (
	Sub Mask = 1 << iota
	Pub
	Hst
	Prs
)

// Grants ignores operations this server does not implement.
func Grants(names []string) Mask {
	var m Mask
	for _, name := range names {
		switch name {
		case "sub":
			m |= Sub
		case "pub":
			m |= Pub
		case "hst":
			m |= Hst
		case "prs":
			m |= Prs
		}
	}
	return m
}

type resource struct{ mode, text string }
type matcher struct {
	allow      Mask
	expression *regexp.Regexp
}

// Set is immutable. Equal compares normalized grants across refreshes.
type Set struct {
	rules    map[resource]Mask
	patterns []matcher
}

func Compile(input []Rule) (*Set, error) {
	const maxRoutes = 256
	const maxBytes = 64 << 10
	if len(input) > maxRoutes {
		return nil, errors.New("too many capability rules")
	}
	var count, size int
	rules := make(map[resource]Mask)
	for _, rule := range input {
		if rule.Match != "" && rule.Match != "wildcard" && rule.Match != "regex" {
			return nil, errors.New("unknown capability match mode")
		}
		count += len(rule.Channels)
		if count > maxRoutes {
			return nil, errors.New("too many capability resources")
		}
		allow := Grants(rule.Allow)
		for _, ch := range rule.Channels {
			size += len(ch)
			if size > maxBytes || len(ch) > 1024 {
				return nil, errors.New("capability resource too long")
			}
			if allow != 0 {
				rules[resource{rule.Match, ch}] |= allow
			}
		}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	s := &Set{rules: rules}
	for rule, grants := range rules {
		if rule.mode == "" {
			continue
		}
		expr := rule.text
		if rule.mode == "wildcard" {
			// Flat wildcard matching: only * and ? are special, including across /.
			expr = "(?s)\\A" + strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(expr)) + "\\z"
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, errors.New("invalid capability expression")
		}
		s.patterns = append(s.patterns, matcher{grants, re})
	}
	return s, nil
}

func (s *Set) Allows(channel string, op Mask) bool {
	if s == nil {
		return false
	}
	if s.rules[resource{"", channel}]&op != 0 {
		return true
	}
	for _, rule := range s.patterns {
		if rule.allow&op != 0 && rule.expression.MatchString(channel) {
			return true
		}
	}
	return false
}

func (s *Set) Equal(other *Set) bool {
	if s == nil || other == nil {
		return s == other
	}
	return maps.Equal(s.rules, other.rules)
}
