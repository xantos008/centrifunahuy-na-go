// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package centrifuge

import (
	"io"
	"slices"
	"sync"
	"time"
)

// BrokerPublication carries one publication and its history and delivery options.
type BrokerPublication struct {
	Channel string
	Data    []byte
	Options PublishOptions
}

// BrokerPublicationResult corresponds to the input at the same index.
type BrokerPublicationResult struct {
	Result PublishResult
	Err    error
}

type groupedPublisher interface {
	Broker
	publishMany([]BrokerPublication, []BrokerPublicationResult)
}

// A wrapper may embed a built-in broker and override Publish. Preserve its
// wrapper semantics by grouping only the two concrete built-in brokers.
func asGroupedPublisher(b Broker) (groupedPublisher, bool) {
	switch broker := b.(type) {
	case *MemoryBroker:
		return broker, true
	case *RedisBroker:
		return broker, true
	default:
		return nil, false
	}
}

const maxPublicationGroup = 64
const busyPublicationDelay = 250 * time.Microsecond

type publicationGroup struct {
	items    []BrokerPublication
	results  []BrokerPublicationResult
	done     chan struct{}
	timer    *time.Timer
	deadline time.Time
}

// Separate queues prevent the completion of a busy send from flushing a namespace
// that explicitly waits for a full group or its timer.
type publicationGrouper struct {
	mu      sync.Mutex
	pending [2]*publicationGroup
	active  int
	stopped bool
}

func (g *publicationGrouper) stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	for i, batch := range g.pending {
		if batch != nil {
			batch.timer.Stop()
			batch.results = make([]BrokerPublicationResult, len(batch.items))
			for j := range batch.results {
				batch.results[j].Err = io.EOF
			}
			g.pending[i] = nil
			close(batch.done)
		}
	}
}

// PublishPrepared publishes a single item, honoring the namespace's delay.
func (n *Node) PublishPrepared(item BrokerPublication) (PublishResult, error) {
	broker := n.getBroker(item.Channel)
	n.metrics.incMessagesSent("publication", item.Channel)
	var result PublishResult
	var err error
	disabled, delay := true, time.Duration(0)
	if n.config.GetPublicationGrouping != nil {
		if _, supported := asGroupedPublisher(broker); supported {
			disabled, delay = n.config.GetPublicationGrouping(item.Channel)
		}
	}
	if disabled {
		result, err = broker.Publish(item.Channel, item.Data, item.Options)
	} else {
		result, err = n.groupSingle(broker, item, delay)
	}
	if err != nil {
		return PublishResult{}, err
	}
	n.observePublication(item, result, nil)
	return result, nil
}

func (n *Node) groupSingle(broker Broker, item BrokerPublication, delay time.Duration) (PublishResult, error) {
	g := &n.grouping
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		return PublishResult{}, io.EOF
	}
	if delay == 0 && g.active < 2 && g.pending[0] == nil {
		g.active++
		g.mu.Unlock()
		result, err := broker.Publish(item.Channel, item.Data, item.Options)
		g.finished()
		return result, err
	}
	queue := 1
	if delay == 0 {
		queue, delay = 0, busyPublicationDelay
	}
	batch := g.pending[queue]
	deadline := time.Now().Add(delay)
	if batch == nil {
		batch = &publicationGroup{done: make(chan struct{}), deadline: deadline}
		g.pending[queue] = batch
		batch.timer = time.AfterFunc(delay, func() { n.flushPublications(queue, batch) })
	} else if deadline.Before(batch.deadline) {
		batch.deadline = deadline
		batch.timer.Reset(delay)
	}
	index := len(batch.items)
	batch.items = append(batch.items, item)
	if len(batch.items) == maxPublicationGroup {
		batch.timer.Stop()
		g.pending[queue] = nil
		g.active++
		g.mu.Unlock()
		n.sendPublicationGroup(batch)
	} else {
		g.mu.Unlock()
		<-batch.done
	}
	return batch.results[index].Result, batch.results[index].Err
}

func (g *publicationGrouper) finished() {
	g.mu.Lock()
	g.active--
	if batch := g.pending[0]; batch != nil {
		batch.timer.Reset(0)
	}
	g.mu.Unlock()
}

func (n *Node) flushPublications(queue int, batch *publicationGroup) {
	g := &n.grouping
	g.mu.Lock()
	if g.pending[queue] != batch {
		g.mu.Unlock()
		return
	}
	g.pending[queue] = nil
	g.active++
	g.mu.Unlock()
	n.sendPublicationGroup(batch)
}

func (n *Node) sendPublicationGroup(batch *publicationGroup) {
	batch.results = make([]BrokerPublicationResult, len(batch.items))
	n.publishRun(batch.items, batch.results, false)
	close(batch.done)
	n.grouping.finished()
}

// PublishMany immediately sends an explicit series. Disabled namespaces form
// barriers, including between two runs routed to the same broker.
func (n *Node) PublishMany(items []BrokerPublication) []BrokerPublicationResult {
	return n.publishMany(items, false)
}

// PublishBroadcast publishes the destinations of an explicit multi-channel broadcast.
// Standalone Redis can send larger byte-bounded runs of plain PUBLISH commands.
func (n *Node) PublishBroadcast(items []BrokerPublication) []BrokerPublicationResult {
	return n.publishMany(items, true)
}

func (n *Node) publishMany(items []BrokerPublication, broadcast bool) []BrokerPublicationResult {
	results := make([]BrokerPublicationResult, len(items))
	if len(items) == 0 {
		return results
	}
	g := &n.grouping
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		for i := range results {
			results[i].Err = io.EOF
		}
		return results
	}
	g.active++
	g.mu.Unlock()
	defer g.finished()
	start := 0
	for i, item := range items {
		n.metrics.incMessagesSent("publication", item.Channel)
		if n.config.GetPublicationGrouping != nil {
			disabled, _ := n.config.GetPublicationGrouping(item.Channel)
			if disabled {
				n.publishRun(items[start:i], results[start:i], broadcast)
				results[i].Result, results[i].Err = n.getBroker(item.Channel).Publish(item.Channel, item.Data, item.Options)
				start = i + 1
			}
		}
	}
	n.publishRun(items[start:], results[start:], broadcast)
	for i, outcome := range results {
		n.observePublication(items[i], outcome.Result, outcome.Err)
	}
	return results
}

func (n *Node) publishRun(items []BrokerPublication, results []BrokerPublicationResult, broadcast bool) {
	// Each synchronous Redis history group fills and clears this storage before the next group.
	var historyArgs []string
	for len(items) > 0 {
		first, supported := asGroupedPublisher(n.getBroker(items[0].Channel))
		redis, _ := first.(*RedisBroker)
		standalone := broadcast && redis != nil && !redis.sharding && redis.shards[0].shard.Mode() == RedisShardModeStandalone && !redis.config.SkipPubSub
		plain := standalone && plainBroadcastOptions(items[0].Options)
		stream := standalone && !plain && !redis.config.UseLists
		limit := maxPublicationGroup
		if plain {
			limit = redisBroadcastCommandLimit
		} else if stream {
			limit = redisHistoryBroadcastLimit
		}
		end := 1
		for end < min(limit, len(items)) {
			next, ok := asGroupedPublisher(n.getBroker(items[end].Channel))
			if supported != ok || first != next || (standalone && plain != plainBroadcastOptions(items[end].Options)) {
				break
			}
			end++
		}
		if stream {
			if count := redisHistoryBroadcastLen(items[:end]); count > 0 {
				end = count
			} else {
				stream = false
				end = min(end, maxPublicationGroup)
			}
		}
		if plain {
			redis.publishPlainBroadcast(items[:end], results[:end])
		} else if stream {
			historyArgs = slices.Grow(historyArgs, end*historyArgsPerItem)
			redis.publishHistoryBroadcast(items[:end], results[:end], historyArgs)
		} else if supported {
			first.publishMany(items[:end], results[:end])
		} else {
			n.publishIndependent(items[:end], results[:end])
		}
		items, results = items[end:], results[end:]
	}
}

// Each channel has one worker so repeated channels preserve their order even
// on brokers that implement only individual network writes.
func (n *Node) publishIndependent(items []BrokerPublication, results []BrokerPublicationResult) {
	send := func(i int) {
		p := &items[i]
		results[i].Result, results[i].Err = n.getBroker(p.Channel).Publish(p.Channel, p.Data, p.Options)
	}
	if len(items) == 1 {
		send(0)
		return
	}
	var lanes [8][]int
	for i, item := range items {
		lane := consistentIndex(item.Channel, len(lanes))
		lanes[lane] = append(lanes[lane], i)
	}
	var wg sync.WaitGroup
	for _, indexes := range lanes {
		if len(indexes) != 0 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for _, i := range indexes {
					send(i)
				}
			}()
		}
	}
	wg.Wait()
}
