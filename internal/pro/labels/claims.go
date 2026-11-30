// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package labels

import (
	"encoding/json"
	"errors"

	"github.com/tidwall/gjson"
)

// FromClaims reads the optional labels object from validated connection JWT claims.
func FromClaims(payload []byte) (map[string]string, error) {
	var claim gjson.Result
	// JWT claim names are case-sensitive. For repeated names, keep the last
	// occurrence, as the standard JSON decoder does for registered claims.
	gjson.ParseBytes(payload).ForEach(func(key, value gjson.Result) bool {
		if key.Str == "labels" {
			claim = value
		}
		return true
	})
	if claim.Type == gjson.Null {
		return nil, nil
	}

	// A pointer distinguishes a JSON null from an explicitly empty string.
	var values map[string]*string
	errInvalid := errors.New("labels must be an object with string values")
	if err := json.Unmarshal([]byte(claim.Raw), &values); err != nil {
		return nil, errInvalid
	}
	if len(values) == 0 {
		return nil, nil
	}
	result := make(map[string]string, len(values))
	for key, value := range values {
		if value == nil {
			return nil, errInvalid
		}
		result[key] = *value
	}
	return result, nil
}
