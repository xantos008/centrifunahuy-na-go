// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import (
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

func validateSharedPollNotification(cfg configtypes.SharedPollNotification) error {
	if cfg.BatchMaxSize < 0 {
		return errors.New("shared_poll.notification.batch_max_size cannot be negative")
	}
	if cfg.BatchMaxDelay < 0 {
		return errors.New("shared_poll.notification.batch_max_delay cannot be negative")
	}
	if !cfg.Enabled {
		return nil
	}
	if cfg.Type != "" && cfg.Type != "redis" && cfg.Type != "nats" {
		return errors.New("shared_poll.notification.type must be redis or nats")
	}
	if cfg.Channel == "" {
		return errors.New("shared_poll.notification.channel cannot be empty")
	}
	if cfg.Type == "nats" {
		subject := cfg.Nats.Prefix + cfg.Channel
		if strings.ContainsAny(subject, "*>") || strings.HasPrefix(subject, ".") ||
			strings.HasSuffix(subject, ".") || strings.Contains(subject, "..") ||
			strings.IndexFunc(subject, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return errors.New("shared_poll.notification.channel with nats.prefix must form a literal NATS subject")
		}
	}
	return nil
}

func validateSharedPollOptions(cfg configtypes.SharedPollConfig) error {
	if cfg.Notification.BatchMaxSize != nil && *cfg.Notification.BatchMaxSize < 0 {
		return errors.New("shared_poll.notification.batch_max_size cannot be negative")
	}
	if cfg.Notification.BatchMaxDelay != nil && *cfg.Notification.BatchMaxDelay < 0 {
		return errors.New("shared_poll.notification.batch_max_delay cannot be negative")
	}
	maxInterval := cfg.BackpressureMaxInterval.ToDuration()
	if maxInterval < 0 {
		return errors.New("shared_poll.backpressure_max_interval cannot be negative")
	}
	refreshInterval := cfg.RefreshInterval.ToDuration()
	if refreshInterval <= 0 {
		refreshInterval = 10 * time.Second
	}
	if maxInterval > 0 && maxInterval < refreshInterval {
		return errors.New("shared_poll.backpressure_max_interval cannot be below the effective shared_poll.refresh_interval")
	}
	return nil
}
