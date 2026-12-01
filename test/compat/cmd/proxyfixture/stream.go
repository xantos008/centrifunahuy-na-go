package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	p "github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// One signal per active bidirectional probe, keyed by the scenario's channel
// suffix. Its companion subscription opens after the client sees the publish
// reply. This keeps the echo from racing that reply on the WebSocket.
var streamReleases sync.Map
var streamFilterStages sync.Map

const (
	streamFilterFeed    = "filter-feed-"
	streamFilterControl = "streamuni:filter-control-"
)

type streamFilterSender interface {
	Context() context.Context
	Send(*p.StreamSubscribeResponse) error
}

func streamFilterProbe(key string, stream streamFilterSender) error {
	stages := make(chan string)
	if _, loaded := streamFilterStages.LoadOrStore(key, stages); loaded {
		return stream.Send(streamDenied())
	}
	defer streamFilterStages.CompareAndDelete(key, stages)

	ack := streamAck(p.Raw(`"ready"`))
	ack.SubscribeResponse.Result.ServerTagsFilter = &p.FilterNode{Key: "source", Cmp: "eq", Val: "engineering"}
	if err := stream.Send(ack); err != nil {
		return err
	}
	for {
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case stage := <-stages:
			allowed, denied := "engineering", "sales"
			if stage != `"initial"` {
				allowed, denied = denied, allowed
			}
			if err := stream.Send(streamPublication(p.Raw(`"filtered publication"`), denied)); err != nil {
				return err
			}
			if err := stream.Send(streamPublication(p.Raw(stage), allowed)); err != nil {
				return err
			}
		}
	}
}

func releaseStreamFilterStage(key string, stage string, stream streamFilterSender) error {
	switch stage {
	case `"initial"`, `"replaced"`, `"omitted"`, `"after-error"`:
	default:
		return status.Error(codes.InvalidArgument, fmt.Sprintf("unknown filter probe stage %s", stage))
	}
	stages, ok := streamFilterStages.Load(key)
	if !ok {
		return stream.Send(streamDenied())
	}
	select {
	case stages.(chan string) <- stage:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	if err := stream.Send(streamAck(p.Raw(stage))); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func streamKey(r *p.SubscribeRequest, prefix string) (string, bool) {
	key, ok := strings.CutPrefix(r.GetChannel(), prefix)
	return key, ok && key != "" && r.GetUser() == "proxy-user" && r.GetClient() != "" &&
		r.GetTransport() == "websocket" && r.GetProtocol() == "json" && r.GetEncoding() == "json"
}

func streamAck(data p.Raw) *p.StreamSubscribeResponse {
	return &p.StreamSubscribeResponse{SubscribeResponse: &p.SubscribeResponse{Result: &p.SubscribeResult{Data: data}}}
}

func streamDenied() *p.StreamSubscribeResponse {
	return &p.StreamSubscribeResponse{SubscribeResponse: &p.SubscribeResponse{Error: denied()}}
}

func streamPublication(data p.Raw, source string) *p.StreamSubscribeResponse {
	return &p.StreamSubscribeResponse{Publication: &p.Publication{Data: data, Tags: map[string]string{"source": source}}}
}

const alternateLease = "alternate_lease"

// The named proxy allows one second for the first reply. Delay a normal
// reply or a subsequent publication to distinguish that from a stream TTL.
func namedLeaseStream(r *p.SubscribeRequest, stream p.CentrifugoProxy_SubscribeUnidirectionalServer) error {
	if callbackRoute(stream.Context()) != alternateLease {
		return stream.Send(streamDenied())
	}
	first := streamAck(p.Raw(`"alternate_lease"`))
	var delayed *p.StreamSubscribeResponse
	switch string(r.Data) {
	case `"slow"`:
		delayed = first
	case `"ready"`:
		if err := stream.Send(first); err != nil {
			return err
		}
		delayed = streamPublication(p.Raw(`"still-active"`), alternateLease)
	default:
		return stream.Send(streamDenied())
	}
	select {
	case <-time.After(2 * time.Second):
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	if err := stream.Send(delayed); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (fixture) SubscribeUnidirectional(r *p.SubscribeRequest, stream p.CentrifugoProxy_SubscribeUnidirectionalServer) error {
	if key, ok := streamKey(r, "streamuni:"+streamFilterFeed); ok {
		return streamFilterProbe("uni-"+key, stream)
	}
	if key, ok := streamKey(r, streamFilterControl); ok {
		return releaseStreamFilterStage(key, string(r.Data), stream)
	}
	if _, ok := streamKey(r, "namedstream:feed-"); ok {
		return namedLeaseStream(r, stream)
	}
	key, ok := streamKey(r, "streamuni:feed-")
	if !ok {
		return stream.Send(streamDenied())
	}
	if err := stream.Send(streamAck(r.Data)); err != nil {
		return err
	}
	if err := stream.Send(streamPublication(p.Raw(`{"event":"welcome"}`), "backend")); err != nil {
		return err
	}
	if release, ok := streamReleases.LoadAndDelete(key); ok {
		close(release.(chan struct{}))
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (fixture) SubscribeBidirectional(stream p.CentrifugoProxy_SubscribeBidirectionalServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	r := first.GetSubscribeRequest()
	if key, ok := streamKey(r, "streambi:"+streamFilterFeed); ok && first.Publication == nil {
		return streamFilterProbe("bidi-"+key, stream)
	}
	key, ok := streamKey(r, "streambi:feed-")
	if !ok || first.Publication != nil {
		return stream.Send(streamDenied())
	}
	release := make(chan struct{})
	if _, loaded := streamReleases.LoadOrStore(key, release); loaded {
		return stream.Send(streamDenied())
	}
	defer streamReleases.CompareAndDelete(key, release)
	if err := stream.Send(streamAck(r.Data)); err != nil {
		return err
	}
	next, err := stream.Recv()
	if err != nil {
		return err
	}
	if next.Publication == nil || next.SubscribeRequest != nil {
		return status.Error(codes.InvalidArgument, "expected a publication")
	}
	select {
	case <-release:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	if err := stream.Send(streamPublication(next.Publication.Data, "client")); err != nil {
		return err
	}
	return status.Error(codes.Unavailable, "fixture stream interrupted")
}
