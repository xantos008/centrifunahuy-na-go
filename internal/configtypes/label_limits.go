// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import "errors"

// LabelLimits configures optional limits for connection labels.
type LabelLimits struct {
	MaxCount      int `mapstructure:"max_count" json:"max_count" envconfig:"max_count" yaml:"max_count" toml:"max_count" doc:"Maximum number of labels on a connection. Zero disables this limit."`
	MaxKeyBytes   int `mapstructure:"max_key_bytes" json:"max_key_bytes" envconfig:"max_key_bytes" yaml:"max_key_bytes" toml:"max_key_bytes" doc:"Maximum size of each connection label key in bytes. Zero disables this limit."`
	MaxValueBytes int `mapstructure:"max_value_bytes" json:"max_value_bytes" envconfig:"max_value_bytes" yaml:"max_value_bytes" toml:"max_value_bytes" doc:"Maximum size of each connection label value in bytes. Zero disables this limit."`
}

// Check checks the final labels at admission. Zero disables each limit.
func (limits LabelLimits) Check(values map[string]string) error {
	if limits.MaxCount > 0 && len(values) > limits.MaxCount {
		return errors.New("connection label count exceeds max_count")
	}
	if limits.MaxKeyBytes == 0 && limits.MaxValueBytes == 0 {
		return nil
	}
	for key, value := range values {
		if limits.MaxKeyBytes > 0 && len(key) > limits.MaxKeyBytes {
			return errors.New("connection label key exceeds max_key_bytes")
		}
		if limits.MaxValueBytes > 0 && len(value) > limits.MaxValueBytes {
			return errors.New("connection label value exceeds max_value_bytes")
		}
	}
	return nil
}
