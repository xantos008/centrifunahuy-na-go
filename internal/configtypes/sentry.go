// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package configtypes

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Sentry struct {
	Enabled     bool    `mapstructure:"enabled" json:"enabled" envconfig:"enabled" yaml:"enabled" toml:"enabled" doc:"Reports server errors to Sentry."`
	DSN         string  `mapstructure:"dsn" json:"dsn" envconfig:"dsn" yaml:"dsn" toml:"dsn" doc:"Public project DSN for the Sentry receiver."`
	Environment string  `mapstructure:"environment" json:"environment" envconfig:"environment" yaml:"environment" toml:"environment" expose:"full" doc:"Optional deployment environment included in error reports."`
	SampleRate  float64 `mapstructure:"sample_rate" default:"1" json:"sample_rate" envconfig:"sample_rate" yaml:"sample_rate" toml:"sample_rate" doc:"Fraction of eligible errors to send, from zero to one. Default <<1>>."`
}

var sentryPublicKey = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func (s Sentry) Validate() error {
	if !(s.SampleRate >= 0 && s.SampleRate <= 1) {
		return errors.New("sentry.sample_rate must be between zero and one")
	}
	if utf8.RuneCountInString(s.Environment) > 64 || s.Environment == "None" || strings.ContainsRune(s.Environment, '/') ||
		strings.IndexFunc(s.Environment, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return errors.New("invalid sentry.environment: use up to 64 characters without whitespace, controls or slashes, excluding None")
	}
	if !s.Enabled && s.DSN == "" {
		return nil
	}
	// url.Parse errors can contain the complete input, including credentials.
	invalid := errors.New("invalid sentry.dsn: expected an HTTP(S) public project DSN")
	u, err := url.Parse(s.DSN)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || !sentryPublicKey.MatchString(u.User.Username()) ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(s.DSN, "#") || strings.HasSuffix(u.Path, "/") {
		return invalid
	}
	if _, present := u.User.Password(); present {
		return invalid
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return invalid
		}
	}
	if _, err := strconv.ParseUint(path.Base(u.Path), 10, 64); err != nil {
		return invalid
	}
	return nil
}
