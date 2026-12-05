// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateClientPublishDebounceInterval(t *testing.T) {
	for _, tt := range []struct {
		value string
		valid bool
	}{
		{value: "0s", valid: true},
		{value: "1ms", valid: true},
		{value: "2147483647ms", valid: true},
		{value: "-1ms"},
		{value: "1500us"},
		{value: "2147483648ms"},
	} {
		t.Run(tt.value, func(t *testing.T) {
			cfg := DefaultConfig()
			err := cfg.Channel.Namespaces.Decode(fmt.Sprintf(
				`[{"name":"cursors","client_publish_debounce_interval":%q}]`, tt.value))
			require.NoError(t, err)
			err = cfg.Validate()
			if tt.valid {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "client_publish_debounce_interval")
			}
		})
	}
}
