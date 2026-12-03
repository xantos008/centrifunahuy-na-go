// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package metriclabels

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	maxKeys      = 4
	valuesPerKey = 16
	maxTuples    = 64
	overflow     = "other"
)

var (
	keyPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	valuePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// ValidateKeys checks the configured dimensions before the node creates any collectors.
func ValidateKeys(keys []string) error {
	if len(keys) > maxKeys {
		return fmt.Errorf("prometheus.client_labels supports at most %d keys", maxKeys)
	}
	for i, key := range keys {
		if !keyPattern.MatchString(key) || slices.Contains(keys[:i], key) {
			return fmt.Errorf("prometheus.client_labels[%d] must be a unique ASCII label name of at most 64 bytes", i)
		}
		// Common identifiers and credential fields have no place in a scrape.
		normalized := strings.ToLower(strings.ReplaceAll(key, "_", ""))
		switch normalized {
		case "user", "userid", "username", "email", "channel", "channelid", "channelname",
			"id", "client", "clientid", "connection", "connectionid", "session", "sessionid", "requestid", "ip", "ipaddress",
			"token", "accesstoken", "refreshtoken", "sessiontoken", "bearertoken", "idtoken", "jwt", "authorization",
			"authorizationheader", "cookie", "password", "secret", "clientsecret", "apikey", "accesskey", "privatekey":
			return fmt.Errorf("prometheus.client_labels[%d] identifies a user, connection, channel or credential", i)
		}
	}
	return nil
}

// Projection admits a stable, bounded vocabulary per node. Slots stay assigned
// until restart because counters and downstream observer caches outlive clients.
type Projection struct {
	mu     sync.Mutex
	keys   []string
	values []map[string]string
	tuples map[[maxKeys]string]struct{}
}

// New constructs a projection for keys already checked by ValidateKeys.
func New(keys []string) *Projection {
	p := &Projection{keys: slices.Clone(keys), values: make([]map[string]string, len(keys)), tuples: make(map[[maxKeys]string]struct{})}
	for i := range keys {
		p.values[i] = make(map[string]string)
	}
	return p
}

// Labels runs once per accepted connection, before any metrics cache lookup.
func (p *Projection) Labels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var tuple [maxKeys]string
	for i, key := range p.keys {
		value := labels[key]
		if value == "" {
			continue
		}
		tuple[i] = p.admitValue(i, value)
	}
	if tuple == ([maxKeys]string{}) {
		return nil
	}
	if _, ok := p.tuples[tuple]; !ok {
		if len(p.tuples) < maxTuples {
			p.tuples[tuple] = struct{}{}
		} else {
			for i, value := range tuple {
				if value != "" {
					tuple[i] = overflow
				}
			}
		}
	}
	projected := make(map[string]string, len(p.keys))
	for i, key := range p.keys {
		projected[key] = tuple[i]
	}
	return projected
}

// admitValue returns a canonical string owned by the projection. Call with mu held.
func (p *Projection) admitValue(i int, value string) string {
	if len(value) > 64 || value == overflow {
		return overflow
	}
	admitted := p.values[i]
	if canonical, ok := admitted[value]; ok {
		return canonical
	}
	if len(admitted) == valuesPerKey || !valuePattern.MatchString(value) {
		return overflow
	}
	canonical := strings.Clone(value)
	admitted[canonical] = canonical
	return canonical
}
