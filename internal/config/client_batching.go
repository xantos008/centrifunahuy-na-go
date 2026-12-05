// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package config

import "errors"

func (c Config) validateClientBatching() error {
	client := c.Client
	if client.WriteDelay < 0 {
		return errors.New("client.write_delay must be non-negative")
	}
	if client.WriteDelay == 0 {
		if client.WriteWithTimer {
			return errors.New("client.write_with_timer requires a positive client.write_delay")
		}
		if client.QueueShrinkDelay > 0 {
			return errors.New("positive client.queue_shrink_delay requires a positive client.write_delay")
		}
	}
	if client.MaxMessagesInFrame < -1 {
		return errors.New("client.max_messages_in_frame must be positive, zero for the default, or -1 for no limit")
	}
	return nil
}
