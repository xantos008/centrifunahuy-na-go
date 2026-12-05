// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"io"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

type groupedEventRecorder struct {
	BrokerEventHandler
	mu        sync.Mutex
	delivered []string
}

func (r *groupedEventRecorder) HandlePublication(ch string, _ *Publication, _ StreamPosition, _ bool, _ *Publication) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delivered = append(r.delivered, ch)
	return nil
}

func (r *groupedEventRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.delivered)
}

type busyPublishBroker struct {
	Broker
	release chan struct{}
}

func (b busyPublishBroker) Publish(string, []byte, PublishOptions) (PublishResult, error) {
	<-b.release
	return PublishResult{}, nil
}

func testPublicationGrouping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, err := New(Config{})
		require.NoError(t, err)
		delivered := &groupedEventRecorder{}
		n.broker.(*MemoryBroker).eventHandler = delivered
		n.config.GetPublicationGrouping = func(ch string) (bool, time.Duration) {
			switch ch {
			case "disabled":
				return true, time.Hour
			case "delayed":
				return false, time.Hour
			default:
				return false, 0
			}
		}
		single := func(ch string) {
			_, err := n.Publish(ch, nil)
			if err != nil {
				t.Errorf("publish %s: %v", ch, err)
			}
		}
		start := time.Now()
		single("idle")
		single("disabled")
		require.Equal(t, time.Duration(0), time.Since(start))
		go single("delayed")
		synctest.Wait()
		require.Equal(t, []string{"idle", "disabled"}, delivered.snapshot())
		for range maxPublicationGroup - 1 {
			go single("delayed")
		}
		synctest.Wait()
		require.Len(t, delivered.snapshot(), 2+maxPublicationGroup)
		require.Equal(t, time.Duration(0), time.Since(start))
		for _, finishEarly := range []bool{false, true} {
			b := busyPublishBroker{release: make(chan struct{})}
			for range 2 {
				go func() { _, _ = n.groupSingle(b, BrokerPublication{}, 0) }()
			}
			synctest.Wait()
			before := len(delivered.snapshot())
			go single("waiting")
			go single("waiting")
			synctest.Wait()
			require.Len(t, delivered.snapshot(), before)
			if finishEarly {
				close(b.release)
			} else {
				time.Sleep(busyPublicationDelay)
			}
			synctest.Wait()
			require.Len(t, delivered.snapshot(), before+2)
			if !finishEarly {
				close(b.release)
			}
			synctest.Wait()
		}
		go single("delayed")
		synctest.Wait()
		before := len(delivered.snapshot())
		time.Sleep(time.Hour)
		synctest.Wait()
		require.Len(t, delivered.snapshot(), before+1)
		cancelled := make(chan error, 1)
		go func() { _, err := n.Publish("delayed", nil); cancelled <- err }()
		synctest.Wait()
		n.grouping.stop()
		require.ErrorIs(t, <-cancelled, io.EOF)
	})
}
