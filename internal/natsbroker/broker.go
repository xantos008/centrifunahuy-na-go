// Modified by the Cedrazeka authors, 2026. See NOTICE.

// Package natsbroker defines custom Nats Broker for Centrifuge library.
package natsbroker

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

type (
	// channelID is unique channel identifier in Nats.
	channelID string
)

type Config = configtypes.NatsBroker

type subWrapper struct {
	sub         *nats.Subscription
	origChannel string
}

// NatsBroker is a broker on top of Nats messaging system.
type NatsBroker struct {
	node           *centrifuge.Node
	config         Config
	postgresFanout bool

	initConnOnce        sync.Once
	initConnErr         error
	nc                  *nats.Conn
	subsMu              sync.RWMutex
	subs                map[channelID]subWrapper
	eventHandler        centrifuge.BrokerEventHandler
	controlEventHandler centrifuge.ControlEventHandler
	clientChannelPrefix string
	rawModeReplacer     *strings.Replacer
	rawModeDataCheck    func(channel string, data []byte) error
}

var _ centrifuge.Broker = (*NatsBroker)(nil)
var _ centrifuge.Controller = (*NatsBroker)(nil)

// New creates NatsBroker.
func New(n *centrifuge.Node, conf Config) (*NatsBroker, error) {
	b := &NatsBroker{
		node:                n,
		config:              conf,
		subs:                make(map[channelID]subWrapper),
		clientChannelPrefix: conf.Prefix + ".client.",
	}
	if conf.RawMode.Enabled {
		log.Info().Str("raw_mode_prefix", conf.RawMode.Prefix).Msg("raw mode of Nats enabled")
		if len(conf.RawMode.ChannelReplacements) > 0 {
			var replacerArgs []string
			for k, v := range conf.RawMode.ChannelReplacements {
				replacerArgs = append(replacerArgs, k, v)
			}
			b.rawModeReplacer = strings.NewReplacer(replacerArgs...)
		}
	}
	return b, nil
}

// NewPostgresFanout transports publications whose position and map metadata
// have already been assigned by the PostgreSQL broker.
func NewPostgresFanout(n *centrifuge.Node, conf configtypes.NatsPrefixed) (*NatsBroker, error) {
	b, err := New(n, Config{NatsPrefixed: conf})
	if err != nil {
		return nil, err
	}
	b.postgresFanout = true
	return b, nil
}

// SetRawModeDataCheck sets a function to check the data of messages which come
// from Nats in raw mode. Such messages are published to Nats by other systems,
// so nothing has looked at them before: a message the function returns an
// error for is not delivered to subscribers. Must be called before the broker
// is used.
func (b *NatsBroker) SetRawModeDataCheck(check func(channel string, data []byte) error) {
	b.rawModeDataCheck = check
}

func (b *NatsBroker) controlChannel() channelID {
	return channelID(b.config.Prefix + ".control")
}

func (b *NatsBroker) nodeChannel(nodeID string) channelID {
	return channelID(b.config.Prefix + ".node." + nodeID)
}

func (b *NatsBroker) clientChannel(ch string) channelID {
	if b.postgresFanout {
		// PG treats wildcard and whitespace characters literally. Encode the
		// channel as one NATS subject token to preserve that identity.
		return channelID(b.clientChannelPrefix + base64.RawURLEncoding.EncodeToString([]byte(ch)))
	}
	if b.config.RawMode.Enabled {
		if b.rawModeReplacer != nil {
			ch = b.rawModeReplacer.Replace(ch)
		}
		return channelID(b.config.RawMode.Prefix + ch)
	}
	return channelID(b.clientChannelPrefix + ch)
}

func (b *NatsBroker) initConnection() error {
	b.initConnOnce.Do(func() {
		b.initConnErr = b.connect()
	})
	return b.initConnErr
}

func (b *NatsBroker) connect() error {
	serverURL := b.config.URL
	if serverURL == "" {
		serverURL = nats.DefaultURL
	}
	options := []nats.Option{
		nats.ReconnectBufSize(-1),
		nats.MaxReconnects(-1),
		nats.Timeout(b.config.DialTimeout.ToDuration()),
		nats.FlusherTimeout(b.config.WriteTimeout.ToDuration()),
	}
	if b.postgresFanout {
		// The PostgreSQL outbox owns the retry buffer during a disconnect.
		options = append(options, nats.ReconnectBufSize(0))
	}
	if b.config.TLS.Enabled {
		tlsConfig, err := b.config.TLS.ToGoTLSConfig("nats")
		if err != nil {
			return fmt.Errorf("error creating TLS config: %w", err)
		}
		options = append(options, nats.Secure(tlsConfig))
	}
	nc, err := nats.Connect(serverURL, options...)
	if err != nil {
		// Parse errors can contain the complete configured URL, including credentials.
		var parseErr *url.Error
		if errors.As(err, &parseErr) {
			return errors.New("invalid NATS server URL")
		}
		return fmt.Errorf("error connecting to NATS: %w", err)
	}
	b.nc = nc
	return nil
}

func (b *NatsBroker) RegisterControlEventHandler(h centrifuge.ControlEventHandler) error {
	b.controlEventHandler = h
	err := b.initConnection()
	if err != nil {
		return fmt.Errorf("error initializing nats connection: %w", err)
	}
	_, err = b.nc.Subscribe(string(b.controlChannel()), b.handleControl)
	if err != nil {
		return err
	}
	_, err = b.nc.Subscribe(string(b.nodeChannel(b.node.ID())), b.handleControl)
	if err != nil {
		return err
	}
	return nil
}

func (b *NatsBroker) RegisterBrokerEventHandler(h centrifuge.BrokerEventHandler) error {
	b.eventHandler = h
	err := b.initConnection()
	if err != nil {
		return fmt.Errorf("error initializing nats connection: %w", err)
	}
	log.Info().Str("broker", "nats").Str("address", b.nc.ConnectedAddr()).Msg("broker running")
	return nil
}

// Close closes the connection. A broker closed before it connected never
// connects. It may be called more than once.
func (b *NatsBroker) Close(_ context.Context) error {
	b.initConnOnce.Do(func() { b.initConnErr = nats.ErrConnectionClosed })
	b.nc.Close()
	return nil
}

func (b *NatsBroker) IsSupportedSubscribeChannel(ch string) bool {
	if b.config.AllowWildcards || b.postgresFanout {
		return true
	}
	if strings.Contains(ch, "*") || strings.Contains(ch, ">") {
		return false
	}
	return true
}

func (b *NatsBroker) IsSupportedPublishChannel(ch string) bool {
	if b.postgresFanout {
		return true
	}
	if strings.Contains(ch, "*") || strings.Contains(ch, ">") {
		return false
	}
	return true
}

// Publish - see Broker interface description.
func (b *NatsBroker) Publish(ch string, data []byte, opts centrifuge.PublishOptions) (centrifuge.PublishResult, error) {
	if !b.IsSupportedPublishChannel(ch) {
		// Do not support wildcard subscriptions.
		return centrifuge.PublishResult{}, centrifuge.ErrorBadRequest
	}
	if b.config.RawMode.Enabled {
		return centrifuge.PublishResult{}, b.nc.Publish(string(b.clientChannel(ch)), data)
	}
	push := &protocol.Push{
		Channel: ch,
		Pub: &protocol.Publication{
			Data:  data,
			Info:  infoToProto(opts.ClientInfo),
			Tags:  opts.Tags,
			Delta: opts.UseDelta, // Will be cleaned up before passing to Node.
			Time:  time.Now().UnixMilli(),
		},
	}
	if b.postgresFanout {
		push.Pub.Offset = opts.Offset
		push.Pub.Epoch = opts.Epoch
		push.Pub.Key = opts.Key
		push.Pub.Removed = opts.Removed
		push.Pub.PrevData = opts.PrevData
	}
	byteMessage, err := push.MarshalCF()
	if err != nil {
		return centrifuge.PublishResult{}, err
	}
	if err := b.nc.Publish(string(b.clientChannel(ch)), byteMessage); err != nil {
		return centrifuge.PublishResult{}, err
	}
	if b.postgresFanout {
		return centrifuge.PublishResult{}, b.nc.FlushTimeout(b.nc.Opts.Timeout)
	}
	return centrifuge.PublishResult{}, nil
}

// We experimentally support attaching epoch to publication.
const epochTagsKey = "__centrifugo_epoch"

func (b *NatsBroker) PublishWithStreamPosition(ch string, data []byte, opts centrifuge.PublishOptions, sp centrifuge.StreamPosition) error {
	if !b.IsSupportedPublishChannel(ch) {
		// Do not support wildcard subscriptions.
		return centrifuge.ErrorBadRequest
	}
	if b.config.RawMode.Enabled {
		// Do not support stream positions in raw mode.
		return centrifuge.ErrorBadRequest
	}
	// Copy: opts.Tags belongs to the caller and may be shared between
	// concurrent publishes (API broadcast passes one map to every channel).
	tags := make(map[string]string, len(opts.Tags)+1)
	maps.Copy(tags, opts.Tags)
	tags[epochTagsKey] = sp.Epoch
	push := &protocol.Push{
		Channel: ch,
		Pub: &protocol.Publication{
			Offset: sp.Offset,
			Data:   data,
			Info:   infoToProto(opts.ClientInfo),
			Tags:   tags,
			Delta:  opts.UseDelta, // Will be cleaned up before passing to Node.
		},
	}
	byteMessage, err := push.MarshalCF()
	if err != nil {
		return err
	}
	return b.nc.Publish(string(b.clientChannel(ch)), byteMessage)
}

// PublishJoin - see Broker interface description.
func (b *NatsBroker) PublishJoin(ch string, info *centrifuge.ClientInfo) error {
	if b.config.RawMode.Enabled {
		return nil
	}
	push := &protocol.Push{
		Channel: ch,
		Join: &protocol.Join{
			Info: infoToProto(info),
		},
	}
	byteMessage, err := push.MarshalCF()
	if err != nil {
		return err
	}
	return b.nc.Publish(string(b.clientChannel(ch)), byteMessage)
}

// PublishLeave - see Broker interface description.
func (b *NatsBroker) PublishLeave(ch string, info *centrifuge.ClientInfo) error {
	if b.config.RawMode.Enabled {
		return nil
	}
	push := &protocol.Push{
		Channel: ch,
		Leave: &protocol.Leave{
			Info: infoToProto(info),
		},
	}
	byteMessage, err := push.MarshalCF()
	if err != nil {
		return err
	}
	return b.nc.Publish(string(b.clientChannel(ch)), byteMessage)
}

// PublishControl - see Broker interface description.
func (b *NatsBroker) PublishControl(data []byte, nodeID, _ string) error {
	var channelID channelID
	if nodeID == "" {
		channelID = b.controlChannel()
	} else {
		channelID = b.nodeChannel(nodeID)
	}
	return b.nc.Publish(string(channelID), data)
}

// History ...
func (b *NatsBroker) History(_ string, _ centrifuge.HistoryOptions) ([]*centrifuge.Publication, centrifuge.StreamPosition, error) {
	return nil, centrifuge.StreamPosition{}, centrifuge.ErrorNotAvailable
}

// RemoveHistory ...
func (b *NatsBroker) RemoveHistory(_ string) error {
	return centrifuge.ErrorNotAvailable
}

func (b *NatsBroker) handleClientMessage(subject string, data []byte, sub *nats.Subscription) {
	if b.config.RawMode.Enabled {
		b.subsMu.RLock()
		subWrap, ok := b.subs[channelID(sub.Subject)]
		b.subsMu.RUnlock()
		if !ok {
			return
		}
		channel := subWrap.origChannel
		if b.rawModeDataCheck != nil {
			if err := b.rawModeDataCheck(channel, data); err != nil {
				log.Info().Err(err).Str("channel", channel).Str("subject", subject).Msg("skip raw mode message: data validation failed")
				return
			}
		}
		_ = b.eventHandler.HandlePublication(
			channel,
			&centrifuge.Publication{Data: data, Channel: strings.TrimPrefix(subject, b.config.RawMode.Prefix)},
			centrifuge.StreamPosition{}, false, nil)
		return
	}

	var push protocol.Push
	err := push.UnmarshalCF(data)
	if err != nil {
		log.Error().Err(err).Msg("error unmarshal push from Nats")
		return
	}
	if string(b.clientChannel(push.Channel)) != subject {
		return
	}

	if push.Pub != nil {
		var subChannel = push.Channel
		var specificChannel string
		if b.config.AllowWildcards {
			subChannel = strings.TrimPrefix(sub.Subject, b.clientChannelPrefix)
			specificChannel = push.Channel
		}
		sp := centrifuge.StreamPosition{}
		if b.postgresFanout {
			pub := pubFromProto(push.Pub, "")
			pub.Epoch, pub.Key, pub.Removed = push.Pub.Epoch, push.Pub.Key, push.Pub.Removed
			var previous *centrifuge.Publication
			if len(push.Pub.PrevData) != 0 {
				previous = &centrifuge.Publication{Data: push.Pub.PrevData}
			}
			sp.Offset, sp.Epoch = pub.Offset, pub.Epoch
			_ = b.eventHandler.HandlePublication(subChannel, pub, sp, push.Pub.Delta, previous)
			return
		}
		if push.Pub.Offset > 0 && push.Pub.Tags != nil {
			sp.Offset = push.Pub.Offset
			sp.Epoch = push.Pub.Tags[epochTagsKey]
		}
		// Strip the internal epoch tag so it isn't delivered to clients as if it
		// were an application tag (no-op when absent).
		delete(push.Pub.Tags, epochTagsKey)
		delta := push.Pub.Delta
		push.Pub.Delta = false
		_ = b.eventHandler.HandlePublication(subChannel, pubFromProto(push.Pub, specificChannel), sp, delta, nil)
	} else if push.Join != nil {
		_ = b.eventHandler.HandleJoin(push.Channel, infoFromProto(push.Join.Info))
	} else if push.Leave != nil {
		_ = b.eventHandler.HandleLeave(push.Channel, infoFromProto(push.Leave.Info))
	} else {
		log.Warn().Str("push", fmt.Sprintf("%v", &push)).Msg("unknown push from Nats")
	}
}

func (b *NatsBroker) handleClient(m *nats.Msg) {
	b.handleClientMessage(m.Subject, m.Data, m.Sub)
}

func (b *NatsBroker) handleControl(m *nats.Msg) {
	_ = b.controlEventHandler.HandleControl(m.Data)
}

// Subscribe - see Broker interface description.
func (b *NatsBroker) Subscribe(channels ...string) error {
	for _, ch := range channels {
		if !b.IsSupportedSubscribeChannel(ch) {
			// Do not support wildcard subscriptions.
			return centrifuge.ErrorBadRequest
		}
		clientChannel := b.clientChannel(ch)
		b.subsMu.RLock()
		_, ok := b.subs[clientChannel]
		b.subsMu.RUnlock()
		if ok {
			continue
		}
		subscription, err := b.nc.Subscribe(string(clientChannel), b.handleClient)
		if err != nil {
			return err
		}
		b.subsMu.Lock()
		b.subs[clientChannel] = subWrapper{
			sub:         subscription,
			origChannel: ch,
		}
		b.subsMu.Unlock()
	}
	return nil
}

// Unsubscribe - see Broker interface description.
func (b *NatsBroker) Unsubscribe(channels ...string) error {
	for _, ch := range channels {
		clientChannel := b.clientChannel(ch)
		b.subsMu.RLock()
		subWrap, ok := b.subs[clientChannel]
		b.subsMu.RUnlock()
		if ok {
			err := subWrap.sub.Unsubscribe()
			if err != nil {
				return err
			}
			b.subsMu.Lock()
			delete(b.subs, clientChannel)
			b.subsMu.Unlock()
		}
	}
	return nil
}

func infoFromProto(v *protocol.ClientInfo) *centrifuge.ClientInfo {
	if v == nil {
		return nil
	}
	info := &centrifuge.ClientInfo{
		ClientID: v.GetClient(),
		UserID:   v.GetUser(),
	}
	if len(v.ConnInfo) > 0 {
		info.ConnInfo = v.ConnInfo
	}
	if len(v.ChanInfo) > 0 {
		info.ChanInfo = v.ChanInfo
	}
	return info
}

func infoToProto(v *centrifuge.ClientInfo) *protocol.ClientInfo {
	if v == nil {
		return nil
	}
	info := &protocol.ClientInfo{
		Client: v.ClientID,
		User:   v.UserID,
	}
	if len(v.ConnInfo) > 0 {
		info.ConnInfo = v.ConnInfo
	}
	if len(v.ChanInfo) > 0 {
		info.ChanInfo = v.ChanInfo
	}
	return info
}

func pubFromProto(pub *protocol.Publication, specificChannel string) *centrifuge.Publication {
	if pub == nil {
		return nil
	}
	return &centrifuge.Publication{
		Offset:  pub.GetOffset(),
		Data:    pub.Data,
		Info:    infoFromProto(pub.GetInfo()),
		Channel: specificChannel,
		Tags:    pub.GetTags(),
		Time:    pub.Time,
	}
}
