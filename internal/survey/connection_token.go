// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package survey

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"github.com/centrifugal/centrifuge"
	"github.com/xantos008/centrifunahuy-na-go/internal/client"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/userstatus"
)

const (
	inspectSessionOperation = "cedrazeka.inspect.session.v1"
	maxConnectionTokenUID   = 1024 // The storage limit for revocation subjects.
)

type connectionTokenRequest struct {
	User   string `json:"user"`
	Client string `json:"client"`
}

// ConnectionTokenUID asks one node for one user's selected connection token ID.
// An empty result means the connection or a usable token ID is absent.
func (c *Caller) ConnectionTokenUID(ctx context.Context, node, user, clientID string) (string, error) {
	if node == "" || !userstatus.ValidUser(user) || clientID == "" || len(clientID) > 64 {
		return "", centrifuge.ErrorBadRequest
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	select {
	case c.outgoing <- struct{}{}:
		defer func() { <-c.outgoing }()
	default:
		return "", centrifuge.ErrorTooManyRequests
	}
	data, err := json.Marshal(connectionTokenRequest{User: user, Client: clientID})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, surveyTimeout)
	defer cancel()
	replies, err := c.node.Survey(ctx, inspectSessionOperation, data, node)
	if err != nil {
		return "", err
	}
	reply, ok := replies[node]
	if !ok || reply.Code != 0 || len(reply.Data) > maxConnectionTokenUID || !utf8.Valid(reply.Data) {
		return "", centrifuge.ErrorNotAvailable
	}
	return string(reply.Data), nil
}

func (c *Caller) respondConnectionToken(node *centrifuge.Node, data []byte) centrifuge.SurveyReply {
	select {
	case c.incoming <- struct{}{}:
		defer func() { <-c.incoming }()
	default:
		return centrifuge.SurveyReply{Code: surveyBusy}
	}
	var req connectionTokenRequest
	if len(data) > 8<<10 || json.Unmarshal(data, &req) != nil || !userstatus.ValidUser(req.User) ||
		req.Client == "" || len(req.Client) > 64 {
		return centrifuge.SurveyReply{Code: InvalidRequest}
	}
	if node.Hub().NumClients() > maxSurveyClients {
		return centrifuge.SurveyReply{Code: surveyBusy}
	}
	conn := node.Hub().UserConnections(req.User)[req.Client]
	if conn == nil {
		return centrifuge.SurveyReply{}
	}
	uid := client.VerifiedConnectionTokenUID(conn)
	if len(uid) > maxConnectionTokenUID || !utf8.ValidString(uid) {
		return centrifuge.SurveyReply{}
	}
	return centrifuge.SurveyReply{Data: []byte(uid)}
}
