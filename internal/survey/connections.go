// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package survey

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/centrifugal/centrifuge"
	"google.golang.org/protobuf/proto"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/client"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/channelcel"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/labels"
)

const (
	maxSurveyClients        = 100_000
	maxSurveyMatches        = 10_000
	maxSurveyBytes          = 4 << 20
	maxSurveyRequest        = 64 << 10
	surveyTimeout           = 2 * time.Second
	surveyBusy       uint32 = 4
)

func (c *Caller) Connections(ctx context.Context, req *apiproto.ConnectionsRequest) (map[string]*apiproto.ConnectionInfo, error) {
	if req == nil || (req.User == "" && req.Expression == "" && req.LabelFilter == nil) {
		return nil, centrifuge.ErrorBadRequest
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case c.outgoing <- struct{}{}:
		defer func() { <-c.outgoing }()
	default:
		return nil, centrifuge.ErrorTooManyRequests
	}
	// Validate tree depth before invoking recursive protobuf size/marshal.
	if _, _, err := labels.CompileFilter(req.LabelFilter); err != nil || proto.Size(req) > maxSurveyRequest {
		return nil, centrifuge.ErrorBadRequest
	}
	data, err := proto.Marshal(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, surveyTimeout)
	defer cancel()
	replies, err := c.node.Survey(ctx, "connections", data, "")
	if err != nil {
		return nil, err
	}
	result := map[string]*apiproto.ConnectionInfo{}
	size := 0
	for _, reply := range replies {
		switch reply.Code {
		case 0:
		case InvalidRequest:
			return nil, centrifuge.ErrorBadRequest
		case surveyBusy:
			return nil, centrifuge.ErrorTooManyRequests
		default:
			return nil, errors.New("connection inspection failed on a cluster node")
		}
		size += len(reply.Data)
		if size > maxSurveyBytes {
			return nil, centrifuge.ErrorTooManyRequests
		}
		var page apiproto.ConnectionsResult
		if err := proto.Unmarshal(reply.Data, &page); err != nil {
			return nil, err
		}
		if len(result)+len(page.Connections) > maxSurveyMatches {
			return nil, centrifuge.ErrorTooManyRequests
		}
		maps.Copy(result, page.Connections)
	}
	return result, nil
}

func (c *Caller) respondConnections(node *centrifuge.Node, data []byte) centrifuge.SurveyReply {
	select {
	case c.incoming <- struct{}{}:
		defer func() { <-c.incoming }()
	default:
		return centrifuge.SurveyReply{Code: surveyBusy}
	}
	var req apiproto.ConnectionsRequest
	if len(data) > maxSurveyRequest || (proto.UnmarshalOptions{RecursionLimit: 80}).Unmarshal(data, &req) != nil || (req.User == "" && req.LabelFilter == nil && req.Expression == "") {
		return centrifuge.SurveyReply{Code: InvalidRequest}
	}
	ctx, cancel := context.WithTimeout(context.Background(), surveyTimeout)
	defer cancel()
	program, err := channelcel.CompileConnection(req.Expression)
	if err != nil {
		return centrifuge.SurveyReply{Code: InvalidRequest}
	}
	_, match, err := labels.CompileFilter(req.LabelFilter)
	if err != nil {
		return centrifuge.SurveyReply{Code: InvalidRequest}
	}
	var clients map[string]*centrifuge.Client
	if req.User != "" {
		clients = node.Hub().UserConnections(req.User)
	} else {
		if node.Hub().NumClients() > maxSurveyClients {
			return centrifuge.SurveyReply{Code: surveyBusy}
		}
		clients = node.Hub().Connections()
	}
	if len(clients) > maxSurveyClients {
		return centrifuge.SurveyReply{Code: surveyBusy}
	}
	result := &apiproto.ConnectionsResult{Connections: make(map[string]*apiproto.ConnectionInfo)}
	size := 0
	for id, conn := range clients {
		if ctx.Err() != nil {
			return centrifuge.SurveyReply{Code: surveyBusy}
		}
		if match != nil && !match(conn.Labels()) {
			continue
		}
		info := client.InspectConnection(conn)
		if program != nil && !program.MatchesConnection(ctx, info.User, info.Labels, info.State.Meta) {
			continue
		}
		size += len(id) + proto.Size(info) + 16
		if len(result.Connections) >= maxSurveyMatches || size > maxSurveyBytes {
			return centrifuge.SurveyReply{Code: surveyBusy}
		}
		result.Connections[id] = info
	}
	if ctx.Err() != nil {
		return centrifuge.SurveyReply{Code: surveyBusy}
	}
	encoded, err := proto.Marshal(result)
	if err != nil {
		return centrifuge.SurveyReply{Code: InternalError}
	}
	return centrifuge.SurveyReply{Data: encoded}
}
