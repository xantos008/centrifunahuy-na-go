// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/centrifugal/centrifuge"
	"github.com/stretchr/testify/require"

	"github.com/xantos008/centrifunahuy-na-go/internal/config"
)

type testNotificationSource struct {
	attempts atomic.Int32
	closed   atomic.Bool
}

func (*testNotificationSource) Publish(context.Context, []byte) error {
	return errors.New("unexpected publish")
}

func (s *testNotificationSource) Subscribe(ctx context.Context, handler func([]byte)) error {
	if s.attempts.Add(1) == 1 {
		return errors.New("subscription interrupted")
	}
	handler([]byte(`{"items":[{"channel":"poll:room","key":"a"}]}`))
	<-ctx.Done()
	return ctx.Err()
}

func (s *testNotificationSource) Close() error {
	s.closed.Store(true)
	return nil
}

func TestSharedPollNotificationsRetryAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		source := &testNotificationSource{}
		got := make(chan []centrifuge.SharedPollNotificationItem, 1)
		go runSharedPollNotifications(ctx, source, func(items []centrifuge.SharedPollNotificationItem) {
			got <- items
		})
		synctest.Wait()
		require.EqualValues(t, 1, source.attempts.Load())
		require.False(t, source.closed.Load())

		select {
		case <-time.After(sharedPollNotificationRetry + time.Millisecond):
			t.Fatal("notification subscription did not retry")
		case items := <-got:
			require.Equal(t, []centrifuge.SharedPollNotificationItem{{Channel: "poll:room", Key: "a"}}, items)
		}
		cancel()
		synctest.Wait()
		require.EqualValues(t, 2, source.attempts.Load())
		require.True(t, source.closed.Load())
	})
}

func TestSharedPollNotificationStartupRedactsCredentials(t *testing.T) {
	const secret = "unlogged-notification-credential"
	for _, backend := range []string{"redis", "nats"} {
		t.Run(backend, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.SharedPoll.Notification.Enabled = true
			cfg.SharedPoll.Notification.Type = backend
			cfg.SharedPoll.Notification.Redis.Address = []string{"redis://user:" + secret + "@invalid:bad-port"}
			cfg.SharedPoll.Notification.Nats.URL = "nats://user:" + secret + "@invalid:bad-port"
			app := &App{cfg: cfg}
			err := app.startSharedPollNotifications()
			require.ErrorContains(t, err, "shared_poll.notification."+backend)
			require.NotContains(t, err.Error(), secret)
		})
	}
}

func TestDecodeSharedPollNotification(t *testing.T) {
	tests := []struct {
		name string
		data string
		want []centrifuge.SharedPollNotificationItem
	}{
		{
			name: "routing values",
			data: `{"items":[{"channel":"poll:room","key":"a"},{"channel":"poll:other","key":"b","metadata":1}]}`,
			want: []centrifuge.SharedPollNotificationItem{{Channel: "poll:room", Key: "a"}, {Channel: "poll:other", Key: "b"}},
		},
		{
			name: "incomplete items",
			data: `{"items":[{},{"channel":"poll:room"},{"key":"a"},null,{"channel":"poll:room","key":"b"}]}`,
			want: []centrifuge.SharedPollNotificationItem{{Channel: "poll:room", Key: "b"}},
		},
		{name: "invalid JSON", data: `{"items":["a"]}`},
		{name: "trailing JSON", data: `{"items":[{"channel":"poll:room","key":"a"}]}{}`},
		{name: "invalid UTF-8", data: "{\"items\":[{\"channel\":\"poll:room\",\"key\":\"\xff\"}]}"},
		{name: "large document", data: strings.Repeat(" ", maxSharedPollNotificationBytes) + `{"items":[]}`},
		{name: "too many items", data: `{"items":[` + strings.Repeat(`{"channel":"poll:room","key":"a"},`, maxSharedPollNotificationItems) + `{}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, decodeSharedPollNotification([]byte(tt.data)))
		})
	}
}

func FuzzDecodeSharedPollNotification(f *testing.F) {
	f.Add([]byte(`{"items":[{"channel":"poll:room","key":"a"}]}`))
	f.Add([]byte(`{"items":[null,{"channel":true}]}`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		items := decodeSharedPollNotification(data)
		require.LessOrEqual(t, len(items), maxSharedPollNotificationItems)
		for _, item := range items {
			require.NotEmpty(t, item.Channel)
			require.NotEmpty(t, item.Key)
		}
		if len(items) > 0 {
			require.LessOrEqual(t, len(data), maxSharedPollNotificationBytes)
			require.True(t, utf8.Valid(data))
		}
	})
}
