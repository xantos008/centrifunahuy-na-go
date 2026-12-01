// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package jwtutils

import (
	"strings"
	"unicode"
)

// BearerToken extracts a single Bearer credential from Authorization values.
// An empty token with present set means the Bearer credential was malformed or
// ambiguous. Callers must still use bearer authentication in that case.
func BearerToken(values []string) (token string, present bool) {
	const scheme = "Bearer"
	for _, value := range values {
		// Authorization is a single-credential field. Recognize Bearer even if
		// an intermediary combined multiple values into a comma-separated field.
		for credential := range strings.SplitSeq(value, ",") {
			credential = strings.Trim(credential, " \t")
			if len(credential) < len(scheme) || !strings.EqualFold(credential[:len(scheme)], scheme) {
				continue
			}
			suffix := credential[len(scheme):]
			if len(suffix) > 0 && isAuthSchemeChar(suffix[0]) {
				continue
			}
			if present || strings.Contains(value, ",") || suffix == "" || !strings.ContainsRune(" \t", rune(suffix[0])) {
				return "", true
			}
			token = strings.Trim(suffix, " \t")
			if strings.ContainsFunc(token, unicode.IsSpace) {
				return "", true
			}
			present = true
		}
	}
	return token, present
}

// HTTP authentication scheme names use the HTTP token character set.
func isAuthSchemeChar(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c))
}
