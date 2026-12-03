// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package analytics

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
)

const (
	deploymentScope    = "default"
	maxTextBytes       = 1024
	maxMapKeys         = 128
	maxValuesPerHeader = 8
	maxMapBytes        = 8192
)

// ConnectionEvent carries client metadata for a connection sample.
// Producers populate Headers from the HTTP request or Metadata from uni_grpc.
type ConnectionEvent struct {
	Client, User, Name, Version, Transport, Node, Protocol string
	Headers                                                http.Header
	Metadata                                               map[string][]string
	Labels                                                 map[string]string
	Latency                                                int64
	ConnectedAt, Time                                      time.Time
}

type SubscriptionEvent struct {
	Client, User, Channel, Node string
	Time                        time.Time
}

type OperationEvent struct {
	Client, User, Op, Channel, Method, Node string
	Error, Disconnect                       uint32
	Duration                                uint64
	Labels                                  map[string]string
	Time                                    time.Time
}

type PublicationEvent struct {
	UID, Channel, Source, Client, User, Node string
	Size                                     uint64
	Time                                     time.Time
}

// NotificationEvent uses opaque IDs and structured statuses supplied by the
// producer.
type NotificationEvent struct {
	UID, Provider, Type, Recipient, DeviceID, Platform, User, MsgID, Status, ErrorCode string
	Time                                                                               time.Time
}

// BatchAppender is the ClickHouse driver's typed parameter binding boundary.
type BatchAppender interface {
	Append(...any) error
}

// Row contains only projected data and can only be constructed in this package.
type Row interface {
	Kind() string
	AppendTo(BatchAppender) error
	projectedRow()
}

// isProjectedRow checks the concrete type because embedding Row also promotes
// its private marker to an external type.
func isProjectedRow(row Row) bool {
	switch row.(type) {
	case connectionRow, subscriptionRow, operationRow, publicationRow, notificationRow:
		return true
	default:
		return false
	}
}

type connectionRow struct{ event ConnectionEvent }

func (connectionRow) Kind() string  { return configtypes.AnalyticsConnections }
func (connectionRow) projectedRow() {}
func (r connectionRow) AppendTo(batch BatchAppender) error {
	e := r.event
	return batch.Append(e.Client, e.User, e.Name, e.Version, e.Transport, map[string][]string(e.Headers), e.Metadata,
		e.Labels, e.Latency, e.Node, e.Protocol, e.ConnectedAt, e.Time, deploymentScope)
}

type subscriptionRow struct {
	event     SubscriptionEvent
	namespace string
}

func (subscriptionRow) Kind() string  { return configtypes.AnalyticsSubscriptions }
func (subscriptionRow) projectedRow() {}
func (r subscriptionRow) AppendTo(batch BatchAppender) error {
	e := r.event
	return batch.Append(e.Client, e.User, e.Channel, r.namespace, e.Node, e.Time, deploymentScope)
}

type operationRow struct {
	event     OperationEvent
	namespace string
}

func (operationRow) Kind() string  { return configtypes.AnalyticsOperations }
func (operationRow) projectedRow() {}
func (r operationRow) AppendTo(batch BatchAppender) error {
	e := r.event
	return batch.Append(e.Client, e.User, e.Op, e.Channel, e.Method, e.Error, e.Disconnect, e.Duration,
		e.Labels, r.namespace, e.Node, e.Time, deploymentScope)
}

type publicationRow struct {
	event     PublicationEvent
	namespace string
}

func (publicationRow) Kind() string  { return configtypes.AnalyticsPublications }
func (publicationRow) projectedRow() {}
func (r publicationRow) AppendTo(batch BatchAppender) error {
	e := r.event
	return batch.Append(e.UID, e.Channel, e.Source, e.Size, e.Client, e.User, r.namespace, e.Node, e.Time, deploymentScope)
}

type notificationRow struct{ event NotificationEvent }

func (notificationRow) Kind() string  { return configtypes.AnalyticsNotifications }
func (notificationRow) projectedRow() {}
func (r notificationRow) AppendTo(batch BatchAppender) error {
	e := r.event
	return batch.Append(e.UID, e.Provider, e.Type, e.Recipient, e.DeviceID, e.Platform, e.User, e.MsgID, e.Status,
		"", e.ErrorCode, e.Time, deploymentScope)
}

// Projector applies immutable per-process privacy rules before enqueue.
// The namespace resolvers supply configured names and must be safe to call
// concurrently. A nil resolver leaves the column empty.
type Projector struct {
	enabled             map[string]struct{}
	suppressed          map[string]struct{}
	httpHeaders         map[string]struct{}
	grpcMetadata        map[string]struct{}
	connectionUsers     map[string]struct{}
	subscriptionUsers   map[string]struct{}
	operationUsers      map[string]struct{}
	publicationChannels map[string]struct{}
	channelNamespace    func(string) string
	rpcNamespace        func(string) string
}

func NewProjector(cfg configtypes.ClickHouseAnalytics, channelNamespace, rpcNamespace func(string) string) (*Projector, error) {
	if err := cfg.ValidateExports(); err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return &Projector{}, nil
	}
	return &Projector{
		enabled:             stringSet(cfg.Export.EnabledKinds()),
		suppressed:          stringSet(cfg.SuppressFields),
		httpHeaders:         headerSet(cfg.Export.Connections.HTTPHeaders),
		grpcMetadata:        headerSet(cfg.Export.Connections.GRPCMetadata),
		connectionUsers:     stringSet(cfg.Export.Connections.ExportUsers),
		subscriptionUsers:   stringSet(cfg.Export.Subscriptions.ExportUsers),
		operationUsers:      stringSet(cfg.Export.Operations.ExportUsers),
		publicationChannels: stringSet(cfg.Export.Publications.ExportChannels),
		channelNamespace:    channelNamespace,
		rpcNamespace:        rpcNamespace,
	}, nil
}

func (p *Projector) ProjectConnection(e ConnectionEvent) (Row, bool) {
	if !p.accept(configtypes.AnalyticsConnections, p.connectionUsers, e.User, e.Time) {
		return nil, false
	}
	var headers, metadata map[string][]string
	switch e.Transport {
	case "websocket", "sse", "http_stream", "webtransport", "uni_websocket", "uni_sse", "uni_http_stream":
		headers = p.headers("headers", e.Headers, p.httpHeaders, strings.ToLower)
	case "uni_grpc":
		metadata = p.headers("metadata", e.Metadata, p.grpcMetadata, nil)
	}
	return connectionRow{ConnectionEvent{
		Client:      p.text("client", e.Client),
		User:        p.text("user", e.User),
		Name:        p.text("name", e.Name),
		Version:     p.text("version", e.Version),
		Transport:   p.text("transport", e.Transport),
		Headers:     headers,
		Metadata:    metadata,
		Labels:      p.labels(e.Labels),
		Latency:     retainField(p, "latency", e.Latency),
		Node:        p.text("node", e.Node),
		Protocol:    p.text("protocol", e.Protocol),
		ConnectedAt: time.Unix(retainField(p, "connected_at", dateTimeSeconds(e.ConnectedAt)), 0).UTC(),
		Time:        time.Unix(e.Time.Unix(), 0).UTC(),
	}}, true
}

// CaptureHTTPHeaders copies only allowed, bounded values for later connection samples.
func (p *Projector) CaptureHTTPHeaders(headers http.Header) http.Header {
	return p.headers("headers", headers, p.httpHeaders, strings.ToLower)
}

// CaptureGRPCMetadata reads selected keys from the incoming transport metadata.
func (p *Projector) CaptureGRPCMetadata(values func(string) []string) map[string][]string {
	if _, suppressed := p.suppressed["metadata"]; suppressed || len(p.grpcMetadata) == 0 {
		return nil
	}
	input := make(map[string][]string, len(p.grpcMetadata))
	for key := range p.grpcMetadata {
		if v := values(key); len(v) > 0 {
			input[key] = v
		}
	}
	return p.headers("metadata", input, p.grpcMetadata, nil)
}

// SamplesSubscriptions reports whether a user's subscriptions are selected.
func (p *Projector) SamplesSubscriptions(user string) bool {
	return p.selects(configtypes.AnalyticsSubscriptions, p.subscriptionUsers, user)
}

// SamplesConnection reports whether a user's connection is selected.
func (p *Projector) SamplesConnection(user string) bool {
	return p.selects(configtypes.AnalyticsConnections, p.connectionUsers, user)
}

func (p *Projector) ProjectSubscription(e SubscriptionEvent) (Row, bool) {
	if !p.accept(configtypes.AnalyticsSubscriptions, p.subscriptionUsers, e.User, e.Time) {
		return nil, false
	}
	return subscriptionRow{event: SubscriptionEvent{
		Client:  p.text("client", e.Client),
		User:    p.text("user", e.User),
		Channel: p.text("channel", e.Channel),
		Node:    p.text("node", e.Node),
		Time:    time.Unix(e.Time.Unix(), 0).UTC(),
	}, namespace: p.namespace(e.Channel, p.channelNamespace)}, true
}

func (p *Projector) ProjectOperation(e OperationEvent) (Row, bool) {
	if !p.accept(configtypes.AnalyticsOperations, p.operationUsers, e.User, e.Time) {
		return nil, false
	}
	value, resolve := e.Channel, p.channelNamespace
	if e.Channel == "" && e.Op == "rpc" {
		value, resolve = e.Method, p.rpcNamespace
	}
	return operationRow{event: OperationEvent{
		Client:     p.text("client", e.Client),
		User:       p.text("user", e.User),
		Op:         p.text("op", e.Op),
		Channel:    p.text("channel", e.Channel),
		Method:     p.text("method", e.Method),
		Error:      retainField(p, "error", e.Error),
		Disconnect: retainField(p, "disconnect", e.Disconnect),
		Duration:   retainField(p, "duration", e.Duration),
		Labels:     p.labels(e.Labels),
		Node:       p.text("node", e.Node),
		Time:       time.Unix(e.Time.Unix(), 0).UTC(),
	}, namespace: p.namespace(value, resolve)}, true
}

func (p *Projector) ProjectPublication(e PublicationEvent) (Row, bool) {
	if !p.accept(configtypes.AnalyticsPublications, p.publicationChannels, e.Channel, e.Time) {
		return nil, false
	}
	return publicationRow{event: PublicationEvent{
		UID:     p.text("uid", e.UID),
		Channel: p.text("channel", e.Channel),
		Source:  p.text("source", e.Source),
		Size:    retainField(p, "size", e.Size),
		Client:  p.text("client", e.Client),
		User:    p.text("user", e.User),
		Node:    p.text("node", e.Node),
		Time:    time.Unix(e.Time.Unix(), 0).UTC(),
	}, namespace: p.namespace(e.Channel, p.channelNamespace)}, true
}

func (p *Projector) ProjectNotification(e NotificationEvent) (Row, bool) {
	if !p.accept(configtypes.AnalyticsNotifications, nil, "", e.Time) {
		return nil, false
	}
	code := ""
	if len(e.ErrorCode) <= 48 && validErrorCode.MatchString(e.ErrorCode) {
		code = p.text("error_code", e.ErrorCode)
	}
	return notificationRow{NotificationEvent{
		UID:       p.text("uid", e.UID),
		Provider:  p.text("provider", e.Provider),
		Type:      p.text("type", e.Type),
		Recipient: p.text("recipient", e.Recipient),
		DeviceID:  p.text("device_id", e.DeviceID),
		Platform:  p.text("platform", e.Platform),
		User:      p.text("user", e.User),
		MsgID:     p.text("msg_id", e.MsgID),
		Status:    p.text("status", e.Status),
		ErrorCode: code,
		Time:      time.Unix(e.Time.Unix(), 0).UTC(),
	}}, true
}

func (p *Projector) accept(kind string, filter map[string]struct{}, value string, at time.Time) bool {
	return p.selects(kind, filter, value) && validDateTime(at)
}

func (p *Projector) selects(kind string, filter map[string]struct{}, value string) bool {
	if _, enabled := p.enabled[kind]; !enabled {
		return false
	}
	_, matches := filter[value]
	return len(filter) == 0 || matches
}

func validDateTime(at time.Time) bool {
	return at.Unix() >= 0 && at.Unix() <= math.MaxUint32
}

func dateTimeSeconds(at time.Time) int64 {
	if validDateTime(at) {
		return at.Unix()
	}
	return 0
}

func (p *Projector) namespace(value string, resolve func(string) string) string {
	if _, suppressed := p.suppressed["namespace"]; suppressed || resolve == nil || value == "" || !safeText(value) {
		return ""
	}
	return p.text("namespace", resolve(value))
}

func retainField[T comparable](p *Projector, field string, value T) T {
	if _, suppressed := p.suppressed[field]; suppressed {
		var zero T
		return zero
	}
	return value
}

func (p *Projector) text(field, value string) string {
	if value = retainField(p, field, value); !safeText(value) {
		return ""
	}
	return strings.Clone(value)
}

func stringSet(values []string) map[string]struct{} {
	if len(values) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

func headerSet(values []string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		key := strings.ToLower(value)
		if !credentialKey(key) && !strings.HasSuffix(key, "-bin") {
			set[key] = struct{}{}
		}
	}
	return set
}

func (p *Projector) headers(field string, input map[string][]string, allowed map[string]struct{}, normalize func(string) string) map[string][]string {
	if _, suppressed := p.suppressed[field]; suppressed || len(allowed) == 0 || len(input) > maxMapKeys {
		return nil
	}
	var result map[string][]string
	totalBytes := 0
	for name, values := range input {
		if len(name) > maxTextBytes || len(values) > maxValuesPerHeader {
			continue
		}
		if normalize != nil {
			name = normalize(name)
		}
		if _, ok := allowed[name]; !ok {
			continue
		}
		for _, value := range values {
			if !safeText(value) {
				continue
			}
			totalBytes += len(name) + len(value)
			if totalBytes > maxMapBytes || len(result[name]) >= maxValuesPerHeader {
				return nil
			}
			if result == nil {
				result = make(map[string][]string)
			}
			name = strings.Clone(name)
			result[name] = append(result[name], strings.Clone(value))
		}
	}
	return result
}

func (p *Projector) labels(input map[string]string) map[string]string {
	if _, suppressed := p.suppressed["labels"]; suppressed || len(input) > maxMapKeys {
		return nil
	}
	var result map[string]string
	totalBytes := 0
	for key, value := range input {
		if key == "" || !safeText(key) || credentialKey(key) || !safeText(value) {
			continue
		}
		totalBytes += len(key) + len(value)
		if totalBytes > maxMapBytes {
			return nil
		}
		if result == nil {
			result = make(map[string]string)
		}
		result[strings.Clone(key)] = strings.Clone(value)
	}
	return result
}

func credentialKey(key string) bool {
	compact := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, key)
	for _, word := range []string{
		"auth", "cookie", "token", "secret", "password", "passwd", "apikey", "credential", "signature",
		"session", "privatekey", "certificate", "payload", "requestbody", "clientcert", "accesskey",
		"csrf", "xsrf", "websocketprotocol", "websocketkey", "requesturl", "requesturi", "originalurl",
	} {
		if strings.Contains(compact, word) {
			return true
		}
	}
	switch compact {
	case "key", "passphrase", "dpop", "body", "xbody":
		return true
	default:
		return false
	}
}

var (
	tokenPattern   = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	validErrorCode = regexp.MustCompile(`^[A-Za-z0-9_-]{1,48}$`)
)

func safeText(value string) bool {
	if len(value) > maxTextBytes || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	trimmed := strings.TrimSpace(value)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"bearer ", "basic ", "digest ", "aws4-hmac-", "-----begin "} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	if strings.Contains(lower, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
			return false
		}
	}
	return !strings.Contains(value, "eyJ") || !tokenPattern.MatchString(value)
}
