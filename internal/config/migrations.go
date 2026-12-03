// Modified by the Cedrazeka authors, 2026. See NOTICE.

package config

func applyConfigMigrations(cfg Config) (Config, []string) {
	var warnings []string
	limits := &cfg.Client.RateLimit
	for _, layer := range []struct {
		name string
		set  bool
	}{
		{"client_command", limits.ClientCommand.RPC.MethodOverride != nil},
		{"user_command", limits.UserCommand.RPC.MethodOverride != nil},
		{"redis_user_command", limits.RedisUserCommand.RPC.MethodOverride != nil},
	} {
		if layer.set {
			warnings = append(warnings, rateLimitPath+layer.name+".rpc.method_override is deprecated; use method_overrides")
		}
	}
	return cfg, warnings
}
