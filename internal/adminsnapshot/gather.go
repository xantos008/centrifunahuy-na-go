// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package adminsnapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/centrifugal/centrifuge"
	"google.golang.org/protobuf/proto"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/pro/labels"
	"github.com/xantos008/centrifunahuy-na-go/internal/survey"
)

const (
	gatherOperation       = "cedrazeka_admin_snapshot_v1"
	liveGatherTimeout     = 2 * time.Second
	snapshotGatherTimeout = 8 * time.Second
	gatherConcurrency     = 4
	maxGatherNodes        = 64
	maxGatherWireRequest  = 64 << 10
	maxLiveWireReply      = 512 << 10 // Keep control replies below the default NATS payload limit.
	maxLiveLimit          = 501       // Includes the extra row used to detect another page.
)

// ErrNoNodes indicates that no node provided a successful contribution.
var ErrNoNodes = errors.New("no nodes contributed to the admin inspection")

// RowWriter commits one node's snapshot rows to the shared row store.
type RowWriter interface {
	WriteRows(ctx context.Context, meta Meta, node string, rows []Row) error
}

// Gatherer serves and coordinates cluster inspection requests.
type Gatherer struct {
	node        *centrifuge.Node
	writer      RowWriter
	liveEnabled bool
	incoming    chan struct{}
	outgoing    chan struct{}
	dispatch    chan struct{}
	stopCtx     context.Context
	stop        context.CancelFunc
	mu          sync.Mutex
	closing     bool
	active      sync.WaitGroup
	drained     chan struct{}
}

// NewGatherer registers the inspection handler before the node starts.
func NewGatherer(node *centrifuge.Node, caller *survey.Caller, writer RowWriter, liveEnabled bool) *Gatherer {
	stopCtx, stop := context.WithCancel(context.Background())
	g := &Gatherer{
		node:        node,
		writer:      writer,
		liveEnabled: liveEnabled,
		incoming:    make(chan struct{}, gatherConcurrency),
		outgoing:    make(chan struct{}, gatherConcurrency),
		dispatch:    make(chan struct{}, gatherConcurrency*gatherConcurrency),
		stopCtx:     stopCtx,
		stop:        stop,
		drained:     make(chan struct{}),
	}
	caller.RegisterAsync(gatherOperation, g.serve)
	return g
}

// Close cancels gathers and waits for active work before row storage closes.
func (g *Gatherer) Close(ctx context.Context) error {
	g.mu.Lock()
	if !g.closing {
		g.closing = true
		g.stop()
		go func() {
			g.active.Wait()
			close(g.drained)
		}()
	}
	g.mu.Unlock()
	select {
	case <-g.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *Gatherer) begin(slots chan struct{}) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closing {
		return false
	}
	select {
	case slots <- struct{}{}:
		g.active.Add(1)
		return true
	default:
		return false
	}
}

func (g *Gatherer) finish(slots chan struct{}) {
	<-slots
	g.active.Done()
}

type gatherCommand struct {
	User        *string
	Kind        string
	LabelFilter []byte
	SnapshotID  string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	Deadline    time.Time
	Live        *Page
}

func (cmd gatherCommand) timeout() time.Duration {
	if cmd.Live != nil {
		return liveGatherTimeout
	}
	return snapshotGatherTimeout
}

// Gather asks each known node to persist its contribution.
func (g *Gatherer) Gather(ctx context.Context, meta Meta, req Request) (known, responded []string, err error) {
	if g.writer == nil {
		return nil, nil, errors.New("snapshot row storage is unavailable")
	}
	return g.run(ctx, req, gatherCommand{
		Kind: req.Kind, User: req.User, SnapshotID: meta.ID, CreatedAt: meta.CreatedAt, ExpiresAt: meta.ExpiresAt,
	}, nil)
}

// Live reads a bounded page of connections across the known nodes.
func (g *Gatherer) Live(ctx context.Context, req Request, page Page) (rows []Row, known, responded []string, err error) {
	if !g.liveEnabled {
		return nil, nil, nil, centrifuge.ErrorMethodNotFound
	}
	rows = make([]Row, 0)
	known, responded, err = g.run(ctx, req, gatherCommand{Kind: req.Kind, Live: &page}, func(part []Row) {
		rows = append(rows, part...)
		slices.SortFunc(rows, compareInspectionRow)
		if len(rows) > page.Limit {
			rows = slices.Delete(rows, page.Limit, len(rows))
		}
	})
	return rows, known, responded, err
}

func compareInspectionRow(a, b Row) int {
	if result := strings.Compare(a.Node, b.Node); result != 0 {
		return result
	}
	return strings.Compare(a.Key, b.Key)
}

func (g *Gatherer) run(ctx context.Context, req Request, cmd gatherCommand, accept func([]Row)) ([]string, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !g.begin(g.outgoing) {
		return nil, nil, centrifuge.ErrorTooManyRequests
	}
	defer g.finish(g.outgoing)

	ctx, cancel := context.WithTimeout(ctx, cmd.timeout())
	defer cancel()
	stop := context.AfterFunc(g.stopCtx, cancel)
	defer stop()
	cmd.Deadline, _ = ctx.Deadline()
	match, err := validateGatherCommand(cmd, req.LabelFilter)
	if err != nil {
		return nil, nil, err
	}
	if req.LabelFilter != nil {
		if proto.Size(req.LabelFilter) > maxGatherWireRequest {
			return nil, nil, centrifuge.ErrorBadRequest
		}
		cmd.LabelFilter, err = proto.Marshal(req.LabelFilter)
		if err != nil {
			return nil, nil, centrifuge.ErrorBadRequest
		}
	}
	data, err := json.Marshal(cmd)
	if err != nil || len(data) > maxGatherWireRequest {
		return nil, nil, centrifuge.ErrorBadRequest
	}

	info, err := g.node.Info()
	if err != nil {
		return nil, nil, err
	}
	if len(info.Nodes) > maxGatherNodes {
		return nil, nil, centrifuge.ErrorTooManyRequests
	}
	known := make([]string, 0, len(info.Nodes))
	for _, peer := range info.Nodes {
		known = append(known, peer.UID)
	}
	slices.Sort(known)
	responded := g.collect(ctx, known, cmd, data, match, accept)
	if errors.Is(ctx.Err(), context.Canceled) {
		return known, responded, context.Canceled
	}
	if len(responded) == 0 {
		return known, responded, ErrNoNodes
	}
	return known, responded, nil
}

func (g *Gatherer) collect(ctx context.Context, known []string, cmd gatherCommand, data []byte, match func(map[string]string) bool, accept func([]Row)) []string {
	responded := make([]string, 0, len(known))
	var mu sync.Mutex
	contribute := func(peer string, rows []Row) {
		mu.Lock()
		defer mu.Unlock()
		responded = append(responded, peer)
		if accept != nil {
			accept(rows)
		}
	}

	// Target the frozen membership from Info so new arrivals cannot use up
	// reply capacity and missing nodes cannot discard completed responses.
	// Divide the remote workers by stride to bound in-flight replies.
	var workers sync.WaitGroup
	workerCount := min(gatherConcurrency, len(known))
	for offset := range workerCount {
		workers.Go(func() {
			for i := offset; i < len(known) && ctx.Err() == nil; i += workerCount {
				peer := known[i]
				if peer == g.node.ID() {
					continue
				}
				rows, err := g.collectPeer(ctx, peer, cmd.Live, data)
				if err == nil {
					contribute(peer, rows)
				}
			}
		})
	}
	if slices.Contains(known, g.node.ID()) && g.begin(g.incoming) {
		rows, err := g.collectLocal(ctx, cmd, match)
		g.finish(g.incoming)
		if err == nil {
			contribute(g.node.ID(), rows)
		}
	}
	workers.Wait()
	slices.Sort(responded)
	return responded
}

func (g *Gatherer) collectPeer(ctx context.Context, peer string, page *Page, data []byte) ([]Row, error) {
	if !g.begin(g.dispatch) {
		return nil, centrifuge.ErrorTooManyRequests
	}
	type result struct {
		rows []Row
		err  error
	}
	done := make(chan result, 1)
	// Controller.PublishControl has no request context. Release the caller
	// at the deadline while keeping the dispatch slot until publish returns.
	go func() {
		defer g.finish(g.dispatch)
		rows, err := g.queryPeer(ctx, peer, page, data)
		done <- result{rows: rows, err: err}
	}()
	select {
	case reply := <-done:
		return reply.rows, reply.err
	case <-ctx.Done():
		select {
		case reply := <-done:
			return reply.rows, reply.err
		default:
			return nil, ctx.Err()
		}
	}
}

func (g *Gatherer) queryPeer(ctx context.Context, peer string, page *Page, data []byte) ([]Row, error) {
	replies, err := g.node.Survey(ctx, gatherOperation, data, peer)
	reply, ok := replies[peer]
	// Survey may receive a successful reply before reporting the deadline.
	if !ok {
		if err != nil {
			return nil, err
		}
		return nil, ErrNoNodes
	}
	if reply.Code != 0 {
		return nil, fmt.Errorf("inspection survey failed with code %d", reply.Code)
	}
	if page == nil {
		return nil, nil
	}
	if len(reply.Data) > maxLiveWireReply {
		return nil, centrifuge.ErrorTooManyRequests
	}
	var rows []Row
	if err := json.Unmarshal(reply.Data, &rows); err != nil || len(rows) > page.Limit {
		return nil, errors.New("invalid inspection survey reply")
	}
	previous := ""
	for _, row := range rows {
		if row.Node != peer || row.Key <= previous || !afterInspectionCursor(row.Node, row.Key, *page) {
			return nil, errors.New("invalid inspection survey row")
		}
		if _, err := inspectionRowSize(row); err != nil {
			return nil, err
		}
		previous = row.Key
	}
	return rows, nil
}

func (g *Gatherer) serve(_ *centrifuge.Node, data []byte, reply centrifuge.SurveyCallback) {
	if !g.begin(g.incoming) {
		// Publishing even a busy reply can block the controller. Let the
		// initiator's deadline account for a missing contribution.
		return
	}
	go func() {
		defer g.finish(g.incoming)
		reply(g.respond(data))
	}()
}

func (g *Gatherer) respond(data []byte) centrifuge.SurveyReply {
	cmd, filter, err := decodeGatherCommand(data)
	if err != nil {
		return centrifuge.SurveyReply{Code: survey.InvalidRequest}
	}
	if cmd.Live != nil && !g.liveEnabled {
		return centrifuge.SurveyReply{Code: survey.MethodNotFound}
	}
	match, err := validateGatherCommand(cmd, filter)
	if err != nil {
		return centrifuge.SurveyReply{Code: survey.InvalidRequest}
	}
	ctx, cancel := context.WithTimeout(g.stopCtx, min(time.Until(cmd.Deadline), cmd.timeout()))
	defer cancel()
	rows, err := g.collectLocal(ctx, cmd, match)
	if err != nil {
		return centrifuge.SurveyReply{Code: survey.InternalError}
	}
	if cmd.Live == nil {
		return centrifuge.SurveyReply{}
	}
	body, err := json.Marshal(rows)
	if err != nil || len(body) > maxLiveWireReply {
		return centrifuge.SurveyReply{Code: survey.InternalError}
	}
	return centrifuge.SurveyReply{Data: body}
}

func decodeGatherCommand(data []byte) (gatherCommand, *apiproto.FilterNode, error) {
	var cmd gatherCommand
	if len(data) > maxGatherWireRequest || json.Unmarshal(data, &cmd) != nil {
		return gatherCommand{}, nil, centrifuge.ErrorBadRequest
	}
	var filter *apiproto.FilterNode
	if len(cmd.LabelFilter) > 0 {
		filter = &apiproto.FilterNode{}
		if (proto.UnmarshalOptions{RecursionLimit: 80}).Unmarshal(cmd.LabelFilter, filter) != nil {
			return gatherCommand{}, nil, centrifuge.ErrorBadRequest
		}
	}
	return cmd, filter, nil
}

func validateGatherCommand(cmd gatherCommand, filter *apiproto.FilterNode) (func(map[string]string) bool, error) {
	if cmd.Kind != Connections && cmd.Kind != Channels || cmd.Deadline.IsZero() {
		return nil, centrifuge.ErrorBadRequest
	}
	if cmd.User != nil && (cmd.Kind != Connections || len(*cmd.User) > 16<<10 || cmd.Live != nil) {
		return nil, centrifuge.ErrorBadRequest
	}
	if cmd.Live != nil {
		page := *cmd.Live
		if cmd.Kind != Connections || page.Limit < 1 || page.Limit > maxLiveLimit ||
			(page.AfterNode == "") != (page.AfterKey == "") {
			return nil, centrifuge.ErrorBadRequest
		}
	} else if cmd.SnapshotID == "" || cmd.CreatedAt.IsZero() || !cmd.ExpiresAt.After(cmd.CreatedAt) {
		return nil, centrifuge.ErrorBadRequest
	}
	_, match, err := labels.CompileFilter(filter)
	if err != nil {
		return nil, centrifuge.ErrorBadRequest
	}
	return match, nil
}

func afterInspectionCursor(node, key string, page Page) bool {
	return node > page.AfterNode || (node == page.AfterNode && key > page.AfterKey)
}
