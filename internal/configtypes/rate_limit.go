// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import "encoding/json"

// ClientRateLimit holds the independent client operation and error layers.
type ClientRateLimit struct {
	ClientCommand    RateLimitClientCommand    `mapstructure:"client_command" json:"client_command" envconfig:"client_command" yaml:"client_command" toml:"client_command" doc:"Limits operations per connection."`
	UserCommand      RateLimitUserCommand      `mapstructure:"user_command" json:"user_command" envconfig:"user_command" yaml:"user_command" toml:"user_command" doc:"Limits operations per authenticated user on this node."`
	RedisUserCommand RateLimitRedisUserCommand `mapstructure:"redis_user_command" json:"redis_user_command" envconfig:"redis_user_command" yaml:"redis_user_command" toml:"redis_user_command" doc:"Limits operations per authenticated user across nodes using Redis."`
	ClientError      RateLimitClientError      `mapstructure:"client_error" json:"client_error" envconfig:"client_error" yaml:"client_error" toml:"client_error" doc:"Disconnects connections that exceed the command error limit."`
}

type RateLimitLayer struct {
	Enabled bool `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables this rate limit layer."`
	DryRun  bool `mapstructure:"dry_run" json:"dry_run" envconfig:"dry_run" yaml:"dry_run" toml:"dry_run" doc:"Records over-limit decisions without enforcing the limit."`
}

type RateLimitBucket struct {
	Interval Duration `mapstructure:"interval" json:"interval" envconfig:"interval" yaml:"interval" toml:"interval" doc:"Token bucket interval between 1s and 1h, inclusive."`
	Rate     int      `mapstructure:"rate" json:"rate" envconfig:"rate" yaml:"rate" toml:"rate" doc:"Positive number of operations per interval."`
}

type RateLimitBuckets []RateLimitBucket

func (b *RateLimitBuckets) Decode(value string) error {
	return json.Unmarshal([]byte(value), b)
}

type RateLimitPolicy struct {
	Enabled bool             `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables this policy."`
	Buckets RateLimitBuckets `mapstructure:"buckets" json:"buckets,omitempty" envconfig:"buckets" yaml:"buckets,omitempty" toml:"buckets,omitempty" envredact:"true" doc:"Token buckets for this policy. Provide an array of objects in a file or a JSON array in the corresponding environment variable."`
}

type RateLimitNamespaceOverride struct {
	NamespaceName   string `mapstructure:"namespace_name" json:"namespace_name" envconfig:"namespace_name" yaml:"namespace_name" toml:"namespace_name" expose:"full" doc:"Channel namespace to match."`
	RateLimitPolicy `mapstructure:",squash" yaml:",inline"`
}

type RateLimitNamespaceOverrides []RateLimitNamespaceOverride

func (o *RateLimitNamespaceOverrides) Decode(value string) error {
	return json.Unmarshal([]byte(value), o)
}

type RateLimitRPCOverride struct {
	Method          string `mapstructure:"method" json:"method" envconfig:"method" yaml:"method" toml:"method" expose:"full" doc:"Exact RPC method to match."`
	RateLimitPolicy `mapstructure:",squash" yaml:",inline"`
}

type RateLimitRPCOverrides []RateLimitRPCOverride

func (o *RateLimitRPCOverrides) Decode(value string) error {
	return json.Unmarshal([]byte(value), o)
}

type RateLimitLegacyRPCOverrides map[string]RateLimitPolicy

func (o *RateLimitLegacyRPCOverrides) Decode(value string) error {
	return json.Unmarshal([]byte(value), o)
}

type RateLimitRPC struct {
	RateLimitPolicy `mapstructure:",squash" yaml:",inline"`
	MethodOverrides RateLimitRPCOverrides       `mapstructure:"method_overrides" json:"method_overrides,omitempty" envconfig:"method_overrides" yaml:"method_overrides,omitempty" toml:"method_overrides,omitempty" envredact:"true" doc:"Overrides the RPC policy for individual methods. Provide an array of objects in a file or a JSON array in the corresponding environment variable."`
	MethodOverride  RateLimitLegacyRPCOverrides `mapstructure:"method_override" json:"method_override,omitempty" envconfig:"method_override" yaml:"method_override,omitempty" toml:"method_override,omitempty" envredact:"true" doc:"Deprecated legacy map of RPC method policies. Use <<method_overrides>>."`
}

type RateLimitChannelCommand struct {
	RateLimitPolicy    `mapstructure:",squash" yaml:",inline"`
	NamespaceOverrides RateLimitNamespaceOverrides `mapstructure:"namespace_overrides" json:"namespace_overrides,omitempty" envconfig:"namespace_overrides" yaml:"namespace_overrides,omitempty" toml:"namespace_overrides,omitempty" envredact:"true" doc:"Overrides this policy for individual channel namespaces. Provide an array of objects in a file or a JSON array in the corresponding environment variable."`
}

// RateLimitCommonCommands contains the policies supported by all command layers.
type RateLimitCommonCommands struct {
	Default       RateLimitPolicy         `mapstructure:"default" json:"default" envconfig:"default" yaml:"default" toml:"default" doc:"Fallback policy applied independently per command."`
	Subscribe     RateLimitChannelCommand `mapstructure:"subscribe" json:"subscribe" envconfig:"subscribe" yaml:"subscribe" toml:"subscribe" doc:"Policy for <<subscribe>> commands."`
	Publish       RateLimitChannelCommand `mapstructure:"publish" json:"publish" envconfig:"publish" yaml:"publish" toml:"publish" doc:"Policy for <<publish>> commands."`
	History       RateLimitChannelCommand `mapstructure:"history" json:"history" envconfig:"history" yaml:"history" toml:"history" doc:"Policy for <<history>> commands."`
	Presence      RateLimitChannelCommand `mapstructure:"presence" json:"presence" envconfig:"presence" yaml:"presence" toml:"presence" doc:"Policy for <<presence>> commands."`
	PresenceStats RateLimitChannelCommand `mapstructure:"presence_stats" json:"presence_stats" envconfig:"presence_stats" yaml:"presence_stats" toml:"presence_stats" doc:"Policy for <<presence_stats>> commands."`
	SubRefresh    RateLimitChannelCommand `mapstructure:"sub_refresh" json:"sub_refresh" envconfig:"sub_refresh" yaml:"sub_refresh" toml:"sub_refresh" doc:"Policy for <<sub_refresh>> commands."`
	MapPublish    RateLimitChannelCommand `mapstructure:"map_publish" json:"map_publish" envconfig:"map_publish" yaml:"map_publish" toml:"map_publish" doc:"Policy for <<map_publish>> commands."`
	MapRemove     RateLimitChannelCommand `mapstructure:"map_remove" json:"map_remove" envconfig:"map_remove" yaml:"map_remove" toml:"map_remove" doc:"Policy for <<map_remove>> commands."`
	Track         RateLimitChannelCommand `mapstructure:"track" json:"track" envconfig:"track" yaml:"track" toml:"track" doc:"Policy for <<track>> commands."`
	Refresh       RateLimitPolicy         `mapstructure:"refresh" json:"refresh" envconfig:"refresh" yaml:"refresh" toml:"refresh" doc:"Policy for <<refresh>> commands."`
	RPC           RateLimitRPC            `mapstructure:"rpc" json:"rpc" envconfig:"rpc" yaml:"rpc" toml:"rpc" doc:"Policy for RPC commands."`
}

// RateLimitMemoryCommands contains the policies shared by in-memory command layers.
type RateLimitMemoryCommands struct {
	RateLimitCommonCommands `mapstructure:",squash" yaml:",inline"`
	Total                   RateLimitPolicy         `mapstructure:"total" json:"total" envconfig:"total" yaml:"total" toml:"total" doc:"Combined limit across commands."`
	Unsubscribe             RateLimitChannelCommand `mapstructure:"unsubscribe" json:"unsubscribe" envconfig:"unsubscribe" yaml:"unsubscribe" toml:"unsubscribe" doc:"Counts <<unsubscribe>> commands and allows them when their limit is exceeded."`
	Untrack                 RateLimitChannelCommand `mapstructure:"untrack" json:"untrack" envconfig:"untrack" yaml:"untrack" toml:"untrack" doc:"Counts <<untrack>> commands and allows them when their limit is exceeded."`
}

type RateLimitClientCommand struct {
	RateLimitLayer          `mapstructure:",squash" yaml:",inline"`
	RateLimitMemoryCommands `mapstructure:",squash" yaml:",inline"`
}

type RateLimitUserCommand struct {
	RateLimitLayer          `mapstructure:",squash" yaml:",inline"`
	RateLimitMemoryCommands `mapstructure:",squash" yaml:",inline"`
	Connect                 RateLimitPolicy `mapstructure:"connect" json:"connect" envconfig:"connect" yaml:"connect" toml:"connect" doc:"Policy for authenticated <<connect>> commands."`
}

type RateLimitRedisUserCommand struct {
	RateLimitLayer          `mapstructure:",squash" yaml:",inline"`
	RateLimitCommonCommands `mapstructure:",squash" yaml:",inline"`
	Connect                 RateLimitPolicy `mapstructure:"connect" json:"connect" envconfig:"connect" yaml:"connect" toml:"connect" doc:"Policy for authenticated <<connect>> commands."`
	Redis                   RateLimitRedis  `mapstructure:"redis" json:"redis" envconfig:"redis" yaml:"redis" toml:"redis" doc:"Redis connection settings for operation rate limiting."`
}

type RateLimitRedis struct {
	RedisPrefixed   `mapstructure:",squash" yaml:",inline"`
	ReuseFromEngine bool `mapstructure:"reuse_from_engine" json:"reuse_from_engine" envconfig:"reuse_from_engine" yaml:"reuse_from_engine" toml:"reuse_from_engine" doc:"Uses the configured Redis engine connection settings and prefix."`
}

type RateLimitClientError struct {
	RateLimitLayer `mapstructure:",squash" yaml:",inline"`
	Total          RateLimitPolicy `mapstructure:"total" json:"total" envconfig:"total" yaml:"total" toml:"total" doc:"Combined limit across counted client errors."`
}

// Command returns the policy and optional namespace overrides for a command.
func (c *RateLimitCommonCommands) Command(name string) (RateLimitPolicy, []RateLimitNamespaceOverride) {
	var channel *RateLimitChannelCommand
	switch name {
	case "subscribe":
		channel = &c.Subscribe
	case "publish":
		channel = &c.Publish
	case "history":
		channel = &c.History
	case "presence":
		channel = &c.Presence
	case "presence_stats":
		channel = &c.PresenceStats
	case "sub_refresh":
		channel = &c.SubRefresh
	case "map_publish":
		channel = &c.MapPublish
	case "map_remove":
		channel = &c.MapRemove
	case "track":
		channel = &c.Track
	case "refresh":
		return c.Refresh, nil
	case "rpc":
		return c.RPC.RateLimitPolicy, nil
	default:
		return RateLimitPolicy{}, nil
	}
	return channel.RateLimitPolicy, channel.NamespaceOverrides
}

func (c *RateLimitMemoryCommands) Command(name string) (RateLimitPolicy, []RateLimitNamespaceOverride) {
	switch name {
	case "unsubscribe":
		return c.Unsubscribe.RateLimitPolicy, c.Unsubscribe.NamespaceOverrides
	case "untrack":
		return c.Untrack.RateLimitPolicy, c.Untrack.NamespaceOverrides
	default:
		return c.RateLimitCommonCommands.Command(name)
	}
}

func (c *RateLimitUserCommand) Command(name string) (RateLimitPolicy, []RateLimitNamespaceOverride) {
	if name == "connect" {
		return c.Connect, nil
	}
	return c.RateLimitMemoryCommands.Command(name)
}

func (c *RateLimitRedisUserCommand) Command(name string) (RateLimitPolicy, []RateLimitNamespaceOverride) {
	if name == "connect" {
		return c.Connect, nil
	}
	return c.RateLimitCommonCommands.Command(name)
}
