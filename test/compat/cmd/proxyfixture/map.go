package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	p "github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"google.golang.org/grpc"
)

func mapWriteAllowed(user, client, transport, protocol, encoding, channel, key string, meta p.Raw) bool {
	return user == "map-writer" && client != "" && transport == "websocket" && protocol == "json" &&
		encoding == "binary" && strings.HasPrefix(channel, "mapproxy:") && key == "input" && string(meta) == `{"name":"map-meta"}`
}

func (fixture) MapPublish(ctx context.Context, req *p.MapPublishRequest) (*p.MapPublishResponse, error) {
	data, err := base64.StdEncoding.DecodeString(req.B64Data)
	if !mapWriteAllowed(req.User, req.Client, req.Transport, req.Protocol, req.Encoding, req.Channel, req.Key, req.Meta) ||
		err != nil || len(req.Data) != 0 || string(data) != `"client"` {
		return &p.MapPublishResponse{Error: denied()}, nil
	}
	tags, err := mapCallbackTags(ctx, req.Channel, "put", req.Client, req.Labels)
	if err != nil {
		return nil, err
	}
	return &p.MapPublishResponse{Result: &p.MapPublishResult{
		Key: "stored", B64Data: base64.StdEncoding.EncodeToString([]byte(`"callback"`)), Tags: tags,
	}}, nil
}

func (fixture) MapRemove(ctx context.Context, req *p.MapRemoveRequest) (*p.MapRemoveResponse, error) {
	if !mapWriteAllowed(req.User, req.Client, req.Transport, req.Protocol, req.Encoding, req.Channel, req.Key, req.Meta) {
		return &p.MapRemoveResponse{Error: denied()}, nil
	}
	tags, err := mapCallbackTags(ctx, req.Channel, "remove", req.Client, req.Labels)
	if err != nil {
		return nil, err
	}
	return &p.MapRemoveResponse{Result: &p.MapRemoveResult{Key: "stored", Tags: tags}}, nil
}

func mapCallbackTags(ctx context.Context, channel, action, client string, labels map[string]string) (map[string]string, error) {
	tags := map[string]string{"action": action}
	if !strings.HasPrefix(channel, "mapproxy:labels-") {
		return tags, nil
	}
	backend := "http"
	if _, ok := grpc.Method(ctx); ok {
		backend = "grpc"
	}
	// Both publishes and removals can carry backend-selected tags.
	data, err := json.Marshal(struct {
		Backend string            `json:"backend"`
		Client  string            `json:"client"`
		Labels  map[string]string `json:"labels"`
	}{Backend: backend, Client: client, Labels: labels})
	if err != nil {
		return nil, err
	}
	tags["callback"] = string(data)
	return tags, nil
}
