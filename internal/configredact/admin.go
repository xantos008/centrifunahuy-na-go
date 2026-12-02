// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configredact

import (
	"net/url"
	"reflect"
	"strings"
)

// BuildAdmin projects the serving node's configuration for browser clients.
func BuildAdmin(effective, defaults interface{}, nonDefaults bool) Response {
	response := Build(effective, defaults, Options{admin: true})
	if nonDefaults {
		response.Fields = nonDefaultFields(response.Fields)
	}
	if response.Fields == nil {
		response.Fields = []Node{}
	}
	return response
}

func nonDefaultFields(nodes []Node) []Node {
	out := nodes[:0]
	for _, n := range nodes {
		if retainNonDefaultField(&n) {
			// Keep the full array order and preserve existing indices. Within
			// each object element, keep only the fields that differ.
			out = append(out, n)
		}
	}
	return out
}

func retainNonDefaultField(n *Node) bool {
	n.Children = nonDefaultFields(n.Children)
	retain := n.Overridden || len(n.Children) > 0
	for i := range n.Items {
		if retainNonDefaultField(&n.Items[i]) {
			retain = true
		}
	}
	return retain
}

func defaultArrayLength(def reflect.Value, defaultTag string) int {
	if def.IsValid() && (def.Kind() == reflect.Slice || def.Kind() == reflect.Array) {
		return def.Len()
	}
	if defaultTag == "" || defaultTag == "[]" {
		return 0
	}
	return strings.Count(defaultTag, " ") + 1
}

func opaqueAdminNode(key, defaultTag string, val, def reflect.Value) Node {
	set := !val.IsZero()
	changed := overridden(val, def, defaultTag)
	switch val.Kind() {
	case reflect.Map:
		set = val.Len() != 0
		if !set && (!def.IsValid() || def.Len() == 0) {
			changed = false
		}
	case reflect.Slice, reflect.Array:
		set = val.Len() != 0
	}
	return Node{Key: key, Kind: "secret", Set: &set, Overridden: changed}
}

func redactAdminDoc(doc *Doc, kind, expose, defaultTag string) {
	if expose == exposeURL && defaultTag != "" {
		doc.Default = nil
		if _, display := maskAdminURL(defaultTag); display != "" {
			doc.Default = display
		}
	} else if kind == "secret" || (kind == "array" && expose != exposeFull) {
		doc.Default = nil
	}
}

// Keep the origin for known URL forms. Paths, query keys, query values, fragments
// and all user information can contain credentials. An opaque, malformed, or
// non-URL DSN exposes presence only.
func maskAdminURL(s string) (kind, display string) {
	if s == "*" {
		return "url", s // Wildcard for allowed origins.
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Hostname() == "" || !validAdminURLHost(u.Host) ||
		strings.Contains(u.Path, "://") {
		return "secret", ""
	}
	var b strings.Builder
	b.WriteString(u.Scheme)
	b.WriteString("://")
	if u.User != nil {
		b.WriteString(maskShort + "@")
	}
	b.WriteString(u.Host)
	if u.Path != "" {
		b.WriteString("/")
		if u.Path != "/" {
			b.WriteString(maskShort)
		}
	}
	if u.RawQuery != "" || u.ForceQuery {
		b.WriteString("?" + maskShort)
	}
	if u.Fragment != "" {
		b.WriteString("#" + maskShort)
	}
	return "url", b.String()
}

func validAdminURLHost(host string) bool {
	for _, r := range host {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') &&
			!strings.ContainsRune(".-_:,[]", r) {
			return false
		}
	}
	return true
}
