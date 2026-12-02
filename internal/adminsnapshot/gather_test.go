// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/centrifugal/centrifuge"
	"github.com/centrifugal/protocol"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"
)

type inspectionControlMesh struct {
	mu       sync.Mutex
	handlers map[string]centrifuge.ControlEventHandler
	dropped  map[string]bool
	blocked  map[string]chan struct{}
	publish  func(from, target string)
}

type inspectionController struct {
	mesh  *inspectionControlMesh
	local string
}

func (c inspectionController) RegisterControlEventHandler(h centrifuge.ControlEventHandler) error {
	c.mesh.mu.Lock()
	defer c.mesh.mu.Unlock()
	c.mesh.handlers[c.local] = h
	return nil
}

func (c inspectionController) PublishControl(data []byte, target, _ string) error {
	c.mesh.mu.Lock()
	var handlers []centrifuge.ControlEventHandler
	block := c.mesh.blocked[target]
	publish := c.mesh.publish
	for peer, handler := range c.mesh.handlers {
		if !c.mesh.dropped[c.local] && !c.mesh.dropped[peer] && (target == "" || target == peer) {
			handlers = append(handlers, handler)
		}
	}
	c.mesh.mu.Unlock()
	if block != nil {
		<-block
	}
	for _, handler := range handlers {
		if err := handler.HandleControl(data); err != nil {
			return err
		}
	}
	if publish != nil {
		publish(c.local, target)
	}
	return nil
}

type inspectionTestWriter struct {
	mu   sync.Mutex
	rows map[string][]Row
}

func (w *inspectionTestWriter) WriteRows(ctx context.Context, meta Meta, _ string, rows []Row) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rows[meta.ID] = append(w.rows[meta.ID], rows...)
	return nil
}

func newInspectionTestNode(t testing.TB, mesh *inspectionControlMesh, writer RowWriter, liveEnabled bool) (*centrifuge.Node, *Gatherer) {
	t.Helper()
	node, err := centrifuge.New(centrifuge.Config{})
	require.NoError(t, err)
	if mesh != nil {
		node.SetController(inspectionController{mesh: mesh, local: node.ID()})
	}
	g := NewGatherer(node, survey.NewCaller(node, liveEnabled), writer, liveEnabled)
	node.OnConnecting(func(_ context.Context, event centrifuge.ConnectEvent) (centrifuge.ConnectReply, error) {
		var channels []string
		if err := json.Unmarshal(event.Data, &channels); err != nil {
			return centrifuge.ConnectReply{}, err
		}
		subs := make(map[string]centrifuge.SubscribeOptions, len(channels))
		for _, channel := range channels {
			subs[channel] = centrifuge.SubscribeOptions{}
		}
		return centrifuge.ConnectReply{
			Credentials:   &centrifuge.Credentials{UserID: event.Name, Info: []byte(`{"private":"not-for-inspection"}`)},
			Labels:        map[string]string{"group": event.Version},
			Subscriptions: subs,
		}, nil
	})
	require.NoError(t, node.Run())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, g.Close(ctx))
		require.NoError(t, node.Shutdown(ctx))
	})
	return node, g
}

type stalledInspectionWriter struct {
	started  chan struct{}
	canceled chan struct{}
}

func (w stalledInspectionWriter) WriteRows(ctx context.Context, _ Meta, _ string, _ []Row) error {
	close(w.started)
	<-ctx.Done()
	close(w.canceled)
	return ctx.Err()
}

func TestGathererRemoteWriteDoesNotBlockControl(t *testing.T) {
	mesh := &inspectionControlMesh{
		handlers: map[string]centrifuge.ControlEventHandler{}, dropped: map[string]bool{},
	}
	local, initiator := newInspectionTestNode(t, mesh, &inspectionTestWriter{rows: make(map[string][]Row)}, true)
	stalled := stalledInspectionWriter{started: make(chan struct{}), canceled: make(chan struct{})}
	remote, responder := newInspectionTestNode(t, mesh, stalled, true)
	dispatched := make(chan struct{})
	finishDispatch := sync.OnceFunc(func() { close(dispatched) })
	mesh.mu.Lock()
	mesh.publish = func(from, target string) {
		if from == local.ID() && target == remote.ID() {
			finishDispatch()
		}
	}
	mesh.mu.Unlock()
	req := Request{Kind: Connections}
	meta := Meta{ID: "closing", Kind: Connections, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	type result struct {
		known, responded []string
		err              error
	}
	done := make(chan result, 1)
	go func() {
		known, responded, err := initiator.Gather(ctx, meta, req)
		done <- result{known, responded, err}
	}()
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatal("timed out waiting for control event")
		}
	}
	await(stalled.started)
	await(dispatched)
	require.NoError(t, responder.Close(ctx))
	await(stalled.canceled)
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.ElementsMatch(t, []string{local.ID(), remote.ID()}, got.known)
		require.Equal(t, []string{local.ID()}, got.responded)
	case <-ctx.Done():
		t.Fatal("timed out waiting for snapshot coverage")
	}
}

func connectInspectionTestClient(t testing.TB, node *centrifuge.Node, user, group string, channels ...string) string {
	t.Helper()
	conn, closeConn, err := centrifuge.NewClient(t.Context(), node, tools.NewTestTransport())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeConn()) })
	subscriptions, err := json.Marshal(channels)
	require.NoError(t, err)
	data, err := protocol.NewJSONCommandEncoder().Encode(&protocol.Command{
		Id: 1, Connect: &protocol.ConnectRequest{Name: user, Version: group, Data: subscriptions},
	})
	require.NoError(t, err)
	require.True(t, centrifuge.HandleReadFrame(conn, bytes.NewReader(data), 1<<20))
	return conn.ID()
}

func TestGathererClusterContributions(t *testing.T) {
	mesh := &inspectionControlMesh{
		handlers: map[string]centrifuge.ControlEventHandler{}, dropped: map[string]bool{},
	}
	writer := &inspectionTestWriter{rows: make(map[string][]Row)}
	local, gatherer := newInspectionTestNode(t, mesh, writer, true)
	remote, _ := newInspectionTestNode(t, mesh, writer, true)
	knownNodes := []string{local.ID(), remote.ID()}
	slices.Sort(knownNodes)

	anonymous := connectInspectionTestClient(t, local, "", "blue", "counts", "alpha")
	knownUser := connectInspectionTestClient(t, remote, "user", "blue", "counts")
	connectInspectionTestClient(t, remote, "ignored", "red", "counts", "other")
	filter := &apiproto.FilterNode{Key: "group", Cmp: "eq", Val: "blue"}

	for _, kind := range []string{Connections, Channels} {
		meta := Meta{ID: kind, Kind: kind, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
		known, responded, err := gatherer.Gather(t.Context(), meta, Request{Kind: kind, LabelFilter: filter})
		require.NoError(t, err)
		require.Equal(t, knownNodes, known)
		require.Equal(t, knownNodes, responded)
	}
	require.ElementsMatch(t, []Row{
		{Node: local.ID(), Key: anonymous, Labels: map[string]string{"group": "blue"}, Channels: []string{"alpha", "counts"}, Transport: "test_transport"},
		{Node: remote.ID(), Key: knownUser, User: "user", Labels: map[string]string{"group": "blue"}, Channels: []string{"counts"}, Transport: "test_transport"},
	}, writer.rows[Connections])
	require.ElementsMatch(t, []Row{
		{Node: local.ID(), Key: "alpha", NumClients: 1},
		{Node: local.ID(), Key: "counts", NumClients: 1},
		{Node: remote.ID(), Key: "counts", NumClients: 1},
	}, writer.rows[Channels])

	anonymousUser := ""
	anonMeta := Meta{ID: "anonymous-only", Kind: Connections, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	_, _, err := gatherer.Gather(t.Context(), anonMeta, Request{Kind: Connections, User: &anonymousUser, LabelFilter: filter})
	require.NoError(t, err)
	require.Len(t, writer.rows[anonMeta.ID], 1)
	require.Equal(t, anonymous, writer.rows[anonMeta.ID][0].Key)
	req := Request{Kind: Connections, LabelFilter: filter}
	page, known, responded, err := gatherer.Live(t.Context(), req, Page{Limit: 1, Channel: "counts"})
	require.NoError(t, err)
	require.Equal(t, knownNodes, known)
	require.Equal(t, knownNodes, responded)
	require.Len(t, page, 1)
	require.Equal(t, knownNodes[0], page[0].Node)
	next, _, _, err := gatherer.Live(t.Context(), req, Page{Limit: 1, AfterNode: page[0].Node, AfterKey: page[0].Key, Channel: "counts"})
	require.NoError(t, err)
	require.Len(t, next, 1)
	require.Equal(t, knownNodes[1], next[0].Node)
	require.NotEqual(t, page[0].Key, next[0].Key)

	narrowed, _, _, err := gatherer.Live(t.Context(), req, Page{Limit: 2, User: "user"})
	require.NoError(t, err)
	require.Len(t, narrowed, 1)
	require.Equal(t, knownUser, narrowed[0].Key)
	body, err := json.Marshal(narrowed)
	require.NoError(t, err)
	require.NotContains(t, string(body), "not-for-inspection")

	release := make(chan struct{})
	releaseBlocked := sync.OnceFunc(func() { close(release) })
	defer releaseBlocked()
	mesh.mu.Lock()
	mesh.blocked = map[string]chan struct{}{remote.ID(): release}
	mesh.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer cancel()
	meta := Meta{ID: "partial", Kind: Connections, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	known, responded, err = gatherer.Gather(ctx, meta, req)
	require.NoError(t, err)
	require.Equal(t, knownNodes, known)
	require.Equal(t, []string{local.ID()}, responded)
	require.Len(t, writer.rows[meta.ID], 1)
	releaseBlocked()
	require.Eventually(t, func() bool { return len(gatherer.dispatch) == 0 }, time.Second, time.Millisecond)

	mesh.mu.Lock()
	delete(mesh.blocked, remote.ID())
	mesh.dropped[remote.ID()] = true
	mesh.mu.Unlock()
	liveCtx, liveCancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer liveCancel()
	page, known, responded, err = gatherer.Live(liveCtx, req, Page{Limit: 2})
	require.NoError(t, err)
	require.Equal(t, knownNodes, known)
	require.Equal(t, []string{local.ID()}, responded)
	require.Len(t, page, 1)
	require.Equal(t, anonymous, page[0].Key)
}

func FuzzGatherSurveyCommand(f *testing.F) {
	filter, err := proto.Marshal(&apiproto.FilterNode{Key: "group", Cmp: "eq", Val: "blue"})
	require.NoError(f, err)
	command, err := json.Marshal(gatherCommand{
		Kind: Connections, LabelFilter: filter, Deadline: time.Unix(1, 0), Live: &Page{Limit: 2},
	})
	require.NoError(f, err)
	f.Add(command)
	f.Add([]byte(`{"Kind":"connections","LabelFilter":"not-base64!"}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		cmd, filter, err := decodeGatherCommand(data)
		if err != nil {
			return
		}
		match, err := validateGatherCommand(cmd, filter)
		if err == nil && match != nil {
			match(map[string]string{"group": "blue"})
		}
	})
}

type failingInspectionWriter struct{}

func (failingInspectionWriter) WriteRows(context.Context, Meta, string, []Row) error {
	return errors.New("test storage unavailable")
}

func TestGathererRejectsInvalidAndFailedContributions(t *testing.T) {
	node, gatherer := newInspectionTestNode(t, nil, failingInspectionWriter{}, true)
	meta := Meta{ID: "failed", Kind: Connections, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	req := Request{Kind: Connections}
	known, responded, err := gatherer.Gather(t.Context(), meta, req)
	require.ErrorIs(t, err, ErrNoNodes)
	require.Equal(t, []string{node.ID()}, known)
	require.Empty(t, responded)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = gatherer.Gather(ctx, meta, req)
	require.ErrorIs(t, err, context.Canceled)

	for _, tc := range []struct {
		request Request
		page    Page
	}{
		{req, Page{}},
		{req, Page{Limit: maxLiveLimit + 1}},
		{req, Page{Limit: 1, AfterNode: node.ID()}},
		{Request{Kind: Channels}, Page{Limit: 1}},
		{Request{Kind: Connections, LabelFilter: &apiproto.FilterNode{Op: "and"}}, Page{Limit: 1}},
		{req, Page{Limit: 1, User: strings.Repeat("x", maxGatherWireRequest)}},
	} {
		_, _, _, err = gatherer.Live(t.Context(), tc.request, tc.page)
		require.ErrorIs(t, err, centrifuge.ErrorBadRequest)
	}

	for range cap(gatherer.incoming) {
		gatherer.incoming <- struct{}{}
	}
	_, known, responded, err = gatherer.Live(t.Context(), req, Page{Limit: 1})
	require.ErrorIs(t, err, ErrNoNodes)
	require.Equal(t, []string{node.ID()}, known)
	require.Empty(t, responded)
}

func TestGathererLiveRequiresOptInOnPeer(t *testing.T) {
	mesh := &inspectionControlMesh{
		handlers: map[string]centrifuge.ControlEventHandler{}, dropped: map[string]bool{},
	}
	local, enabled := newInspectionTestNode(t, mesh, nil, true)
	writer := &inspectionTestWriter{rows: make(map[string][]Row)}
	peer, disabled := newInspectionTestNode(t, mesh, writer, false)
	connectInspectionTestClient(t, peer, "hidden", "blue", "counts")
	req := Request{Kind: Connections}
	page := Page{Limit: 1}
	_, _, _, err := disabled.Live(t.Context(), req, page)
	require.ErrorIs(t, err, centrifuge.ErrorMethodNotFound)
	rows, known, responded, err := enabled.Live(t.Context(), req, page)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.ElementsMatch(t, []string{local.ID(), peer.ID()}, known)
	require.Equal(t, []string{local.ID()}, responded)

	meta := Meta{ID: "snapshot-only", Kind: Connections, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	known, responded, err = disabled.Gather(t.Context(), meta, req)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{local.ID(), peer.ID()}, known)
	require.Equal(t, []string{peer.ID()}, responded)
	require.Len(t, writer.rows[meta.ID], 1)
}

func BenchmarkGathererLivePage(b *testing.B) {
	node, gatherer := newInspectionTestNode(b, nil, nil, true)
	for range 1_000 {
		connectInspectionTestClient(b, node, "user", "blue", "counts")
	}
	req := Request{Kind: Connections, LabelFilter: &apiproto.FilterNode{Key: "group", Cmp: "eq", Val: "blue"}}
	page := Page{Limit: 100}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rows, _, _, err := gatherer.Live(b.Context(), req, page)
		if err != nil || len(rows) != page.Limit {
			b.Fatalf("live page: %d rows, %v", len(rows), err)
		}
	}
}
