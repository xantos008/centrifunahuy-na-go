// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package envconfig

import "github.com/xantos008/centrifunahuy-na-go/internal/brand"

// ApplyDefaults decodes the declared defaults without consulting the process
// environment. The caller supplies a zero-valued configuration.
func ApplyDefaults(spec interface{}) error {
	infos, err := gatherInfo("", spec)
	if err != nil {
		return err
	}
	for _, info := range infos {
		value := brand.MapDefault(info.Tags.Get("default"))
		if err := processField(value, info.Field, true); err != nil {
			return &ParseError{
				KeyName: info.Key, FieldName: info.Name, TypeName: info.Field.Type().String(),
				Value: value, Err: err,
			}
		}
	}
	return nil
}
