// Modified by the Cedrazeka authors, 2026. See NOTICE.

package configtypes

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/go-viper/mapstructure/v2"
)

type StringKeyValue struct {
	// Key is the key of the key/value pair. Must be unique within a StringKeyValues list.
	Key string `mapstructure:"key" json:"key" envconfig:"key" yaml:"key" toml:"key" expose:"full" doc:"Key of the key/value pair. Must be unique within the list."`
	// Value is the value of the key/value pair.
	Value string `mapstructure:"value" json:"value" envconfig:"value" yaml:"value" toml:"value" doc:"Value of the key/value pair. Supports <<\\${ENV_VAR}>> expansion from environment variables."`
}

type StringKeyValues []StringKeyValue

var claimMappingKeyRe = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*$")

// ValidateClaimMapping checks JWT claim mapping keys and dotted lookup paths.
func (s StringKeyValues) ValidateClaimMapping(option string) error {
	keys := make(map[string]struct{}, len(s))
	for i, mapping := range s {
		if !claimMappingKeyRe.MatchString(mapping.Key) {
			return fmt.Errorf("%s[%d].key must match %s", option, i, claimMappingKeyRe)
		}
		if _, ok := keys[mapping.Key]; ok {
			return fmt.Errorf("%s[%d].key %q is already used", option, i, mapping.Key)
		}
		keys[mapping.Key] = struct{}{}
		if err := validateClaimPath(mapping.Value); err != nil {
			return fmt.Errorf("%s[%d].value: %w", option, i, err)
		}
	}
	return nil
}

// validateClaimPath permits dotted lookup paths with escaped literal characters.
func validateClaimPath(path string) error {
	if path == "" {
		return errors.New("claim path cannot be empty")
	}
	escaped := false
	for _, char := range path {
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if strings.ContainsRune("|{}#@*?!()[]", char) {
			return fmt.Errorf("claim path contains unescaped %q", char)
		}
	}
	return nil
}

// ToMap converts StringKeyValues to a map[string]string for easier lookups.
func (s *StringKeyValues) ToMap() map[string]string {
	if s == nil {
		return nil
	}
	m := make(map[string]string, len(*s))
	for _, kv := range *s {
		m[kv.Key] = kv.Value
	}
	return m
}

func (s *StringKeyValues) Decode(value string) error {
	// Try decoding as map[string]string first (simpler syntax).
	var m map[string]string
	if err := json.Unmarshal([]byte(value), &m); err == nil {
		// Convert map to slice, applying env var expansion
		if err := expandEnvVars(m); err != nil {
			return err
		}
		result := make([]StringKeyValue, 0, len(m))
		for k, v := range m {
			result = append(result, StringKeyValue{Key: k, Value: v})
		}
		*s = result
		return nil
	}

	// If that fails, try decoding as slice of key/value objects.
	var kvList []StringKeyValue
	if err := json.Unmarshal([]byte(value), &kvList); err != nil {
		return fmt.Errorf("cannot decode StringKeyValues: %w", err)
	}
	if err := StringKeyValues(kvList).expandValues(); err != nil {
		return err
	}
	*s = kvList
	return nil
}

func (s StringKeyValues) expandValues() error {
	values := make(map[string]string, len(s))
	for i, kv := range s {
		if _, exists := values[kv.Key]; exists {
			return fmt.Errorf("duplicate key %q at element %d", kv.Key, i)
		}
		values[kv.Key] = kv.Value
	}
	if err := expandEnvVars(values); err != nil {
		return err
	}
	for i := range s {
		s[i].Value = values[s[i].Key]
	}
	return nil
}

func StringToStringKeyValuesHookFunc() mapstructure.DecodeHookFunc {
	return func(f reflect.Type, t reflect.Type, data any) (any, error) {
		if t != reflect.TypeOf(StringKeyValues{}) {
			return data, nil
		}

		// Only support slice of key/value objects.
		v, ok := data.([]any)
		if !ok {
			return nil, fmt.Errorf("unsupported type %T for StringKeyValues, expected slice of key/value objects", data)
		}

		result := make([]StringKeyValue, 0, len(v))
		m := make(map[string]string)
		for i, item := range v {
			kvMap, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("expected map for element %d, got %T", i, item)
			}

			keyI, ok := kvMap["key"].(string)
			if !ok {
				return nil, fmt.Errorf("missing or invalid key in element %d", i)
			}

			if _, exists := m[keyI]; exists {
				return nil, fmt.Errorf("duplicate key %q at element %d", keyI, i)
			}

			valI, ok := kvMap["value"].(string)
			if !ok {
				return nil, fmt.Errorf("missing or invalid value in element %d", i)
			}

			m[keyI] = valI
			result = append(result, StringKeyValue{Key: keyI, Value: valI})
		}

		// Apply env var expansion
		if err := expandEnvVars(m); err != nil {
			return nil, err
		}

		// Update values with expanded env vars
		for i := range result {
			result[i].Value = m[result[i].Key]
		}

		return StringKeyValues(result), nil
	}
}
