// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"fmt"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"

	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

// The legacy map uses case-sensitive RPC method names. Viper treats map keys
// as case-insensitive config keys and can interpret dots in them as paths.
// Extract the legacy map before Viper processes the rest of the file.
type rateLimitDecoder struct {
	registry viper.DecoderRegistry
	legacy   map[string]configtypes.RateLimitLegacyRPCOverrides
	unknown  []string
}

type configDecodeFunc func([]byte, map[string]any) error

func (f configDecodeFunc) Decode(b []byte, values map[string]any) error { return f(b, values) }

func (d *rateLimitDecoder) Decoder(format string) (viper.Decoder, error) {
	decoder, err := d.registry.Decoder(format)
	if err != nil {
		return nil, err
	}
	return configDecodeFunc(func(b []byte, values map[string]any) error {
		if err := decoder.Decode(b, values); err != nil {
			return err
		}
		return d.extract(values)
	}), nil
}

func (d *rateLimitDecoder) extract(values map[string]any) error {
	rates := rateLimitObject(rateLimitObject(values, "client"), "rate_limit")
	distributed := rateLimitObject(rates, "redis_user_command")
	for _, forbidden := range []string{"total", "unsubscribe", "untrack"} {
		if _, _, ok := rateLimitValue(distributed, forbidden); ok {
			return fmt.Errorf("%sredis_user_command.%s is unsupported", rateLimitPath, forbidden)
		}
	}

	for _, layer := range []string{"client_command", "user_command", "redis_user_command"} {
		commands := rateLimitObject(rates, layer)
		rpc := rateLimitObject(commands, "rpc")
		key, value, ok := rateLimitValue(rpc, "method_override")
		if !ok {
			continue
		}
		path := rateLimitPath + layer + ".rpc"
		if _, _, hasArray := rateLimitValue(rpc, "method_overrides"); hasArray {
			return fmt.Errorf("%s cannot use both method_overrides and method_override", path)
		}
		var legacy configtypes.RateLimitLegacyRPCOverrides
		var metadata mapstructure.Metadata
		decoder, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
			DecodeHook:       configtypes.StringToDurationHookFunc(),
			Metadata:         &metadata,
			Result:           &legacy,
			WeaklyTypedInput: true,
		})
		if err != nil {
			return err
		}
		if value != nil {
			if _, ok := value.(map[string]any); !ok {
				return fmt.Errorf("%s.method_override must be an object", path)
			}
			if err := decoder.Decode(value); err != nil {
				return fmt.Errorf("%s.method_override: %w", path, err)
			}
		}
		for _, key := range metadata.Unused {
			d.unknown = append(d.unknown, path+".method_override"+key)
		}
		if d.legacy == nil {
			d.legacy = make(map[string]configtypes.RateLimitLegacyRPCOverrides)
		}
		d.legacy[layer] = legacy
		delete(rpc, key)
	}
	return nil
}

func (d *rateLimitDecoder) apply(cfg *Config) {
	limits := &cfg.Client.RateLimit
	limits.ClientCommand.RPC.MethodOverride = d.legacy["client_command"]
	limits.UserCommand.RPC.MethodOverride = d.legacy["user_command"]
	limits.RedisUserCommand.RPC.MethodOverride = d.legacy["redis_user_command"]
}

func rateLimitObject(values map[string]any, name string) map[string]any {
	_, value, _ := rateLimitValue(values, name)
	result, _ := value.(map[string]any)
	return result
}

func rateLimitValue(values map[string]any, name string) (string, any, bool) {
	for key, value := range values {
		if strings.EqualFold(name, key) {
			return key, value, true
		}
	}
	return "", nil, false
}

func rejectUnsupportedRateLimitEnvs(lookup func(string) (string, bool)) error {
	for _, forbidden := range []string{"total", "unsubscribe", "untrack"} {
		prefix := brand.EnvVar("CLIENT_RATE_LIMIT_REDIS_USER_COMMAND_" + strings.ToUpper(forbidden))
		for _, option := range []string{"", "_ENABLED", "_BUCKETS", "_NAMESPACE_OVERRIDES"} {
			if _, found := lookup(prefix + option); found {
				return fmt.Errorf("%sredis_user_command.%s is unsupported", rateLimitPath, forbidden)
			}
		}
	}
	return nil
}
