// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

type NamedBrokers []NamedBroker

func (d *NamedBrokers) Decode(value string) error {
	return decodeNamedEngines(value, d)
}

type NamedBroker struct {
	Name   string `mapstructure:"name" json:"name" yaml:"name" toml:"name" expose:"full" envconfig:"-" doc:"Unique name used in channel broker_name settings."`
	Broker `mapstructure:",squash" yaml:",inline"`
}

type NamedPresenceManagers []NamedPresenceManager

func (d *NamedPresenceManagers) Decode(value string) error {
	return decodeNamedEngines(value, d)
}

type NamedPresenceManager struct {
	Name            string `mapstructure:"name" json:"name" yaml:"name" toml:"name" expose:"full" envconfig:"-" doc:"Unique name used in channel presence_manager_name settings."`
	PresenceManager `mapstructure:",squash" yaml:",inline"`
}

type NamedMapBrokers []NamedMapBroker

func (d *NamedMapBrokers) Decode(value string) error {
	return decodeNamedEngines(value, d)
}

type NamedMapBroker struct {
	Name      string `mapstructure:"name" json:"name" yaml:"name" toml:"name" expose:"full" envconfig:"-" doc:"Unique name used in channel map.broker_name settings."`
	Enabled   bool   `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Enables the named map broker for channel routing."`
	MapBroker `mapstructure:",squash" yaml:",inline"`
}

var namedEngineNameRE = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// ValidNamedEngineName reports whether a name can address a named backend.
func ValidNamedEngineName(name string) bool {
	return namedEngineNameRE.MatchString(name)
}

func decodeNamedEngines(value string, target interface{}) error {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "[") {
		if err := json.Unmarshal([]byte(value), target); err != nil {
			// Backend settings in the array can contain credentials. JSON
			// and custom field decoder errors may contain the supplied value.
			return errors.New("invalid named engine JSON array")
		}
		return nil
	}
	names := strings.Fields(value)
	for _, name := range names {
		if !ValidNamedEngineName(name) {
			return errors.New("expected a JSON array or a space-separated list of named engine names")
		}
	}
	return decodeToNamedSlice(strings.Join(names, " "), target)
}
