// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package labels

import (
	"encoding/json"
	"errors"
)

// FromJSON decodes the optional string map shared by JWTs and HTTP connect replies.
func FromJSON(data []byte) (map[string]string, error) {
	// A pointer distinguishes a JSON null from an explicitly empty string.
	var values map[string]*string
	errInvalid := errors.New("labels must be an object with string values")
	if err := json.Unmarshal(data, &values); err != nil {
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
