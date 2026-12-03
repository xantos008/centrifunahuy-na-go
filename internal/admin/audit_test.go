// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"
	"github.com/xantos008/centrifunahuy-na-go/internal/config"
	"github.com/xantos008/centrifunahuy-na-go/internal/logging"
	"github.com/xantos008/centrifunahuy-na-go/internal/middleware"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
)

const (
	auditPublish     = `{"id":1,"method":"publish","params":{"channel":"audit-channel","data":{"text":"fixture-private-publication"}}}`
	auditReadHistory = `{"id":2,"method":"history","params":{"channel":"audit-channel","limit":-1}}`
	auditPayload     = "fixture-private-publication"
	auditCallerIP    = "198.51.100.11"
	auditExport      = "/admin/x/v1/audit/export"
)

type auditTestStore struct {
	events      []adminaudit.Event
	appendErr   error
	listErr     error
	filters     []adminaudit.Filter
	rows        []adminaudit.Row
	lastID      int64
	lastIDCalls int
}

func (s *auditTestStore) Append(_ context.Context, event adminaudit.Event) error {
	s.events = append(s.events, event)
	return s.appendErr
}

func (s *auditTestStore) List(_ context.Context, filter adminaudit.Filter) ([]adminaudit.Row, error) {
	s.filters = append(s.filters, filter)
	if s.listErr != nil {
		return nil, s.listErr
	}
	var rows []adminaudit.Row
	for _, row := range s.rows {
		if row.ID > filter.After && row.ID <= filter.Through {
			rows = append(rows, row)
			if len(rows) == filter.Limit {
				break
			}
		}
	}
	return rows, nil
}

func (s *auditTestStore) LastID(_ context.Context) (int64, error) {
	s.lastIDCalls++
	return s.lastID, nil
}

type processAuditRecord struct {
	Level       string          `json:"level"`
	Component   string          `json:"component"`
	Time        json.RawMessage `json:"time"`
	RequestID   string          `json:"request_id"`
	Action      string          `json:"action"`
	Actor       string          `json:"actor"`
	Auth        string          `json:"auth"`
	Role        string          `json:"role"`
	IP          string          `json:"ip"`
	Channel     string          `json:"channel"`
	Channels    []string        `json:"channels"`
	TargetCount int             `json:"target_count"`
	Result      string          `json:"result"`
}

func captureAuditProcessLog(t *testing.T, level string) func() string {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Log.File = filepath.Join(t.TempDir(), "server.log")
	cfg.Log.Level = level
	extra, err := os.Create(filepath.Join(t.TempDir(), "extra.log"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, extra.Close()) })
	_, closeLogging, err := logging.Setup(cfg, logging.Options{Writers: []io.Writer{extra}})
	require.NoError(t, err)
	t.Cleanup(closeLogging)
	return func() string {
		t.Helper()
		extraLog, err := os.ReadFile(extra.Name())
		require.NoError(t, err)
		processLog, err := os.ReadFile(cfg.Log.File)
		require.NoError(t, err)
		require.Equal(t, string(processLog), string(extraLog))
		return string(processLog)
	}
}

func readProcessAuditRecords(t *testing.T, processLog string) []processAuditRecord {
	t.Helper()
	var records []processAuditRecord
	decoder := json.NewDecoder(strings.NewReader(processLog))
	for decoder.More() {
		var record processAuditRecord
		require.NoError(t, decoder.Decode(&record))
		if record.Component == "admin_audit" {
			records = append(records, record)
		}
	}
	return records
}

func auditRequest(t *testing.T, handler http.Handler, method, path, authorization, body string) *http.Response {
	t.Helper()
	req := httptestAdminRequest(method, path, body)
	req.RemoteAddr = auditCallerIP + ":2345"
	req.Header.Set("Authorization", authorization)
	return performAdminRequest(t, handler, req)
}

func TestMountedProcessAudit(t *testing.T) {
	for _, tc := range []struct {
		name, level string
		enabled     bool
	}{
		{name: "info", level: "info", enabled: true},
		{name: "error", level: "error", enabled: true},
		{name: "none", level: "none", enabled: true},
		{name: "disabled", level: "info"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			processLog := captureAuditProcessLog(t, tc.level)
			log.Info().Msg("fixture ordinary info event")
			log.Error().Msg("fixture ordinary error event")
			node, executor := newAdminTestExecutor(t)
			cfg := Config{Password: "fixture-password-for-admin", Secret: "fixture-secret-for-admin"}
			cfg.Audit.Log.Enabled = tc.enabled
			handler, err := NewHandler(node, executor, cfg)
			require.NoError(t, err)
			token := postAdminPassword(t, handler, "/admin/auth", cfg.Password, http.StatusOK)
			postAdminPassword(t, handler, "/admin/auth", "fixture-wrong-password", http.StatusBadRequest)

			// A batch shares a request ID while each attempted write records its own outcome.
			const failingPublish = `{"id":3,"method":"publish","params":{"channel":"audit-missing:channel","data":{"text":"fixture-private-publication"}}}`
			req := httptestAdminRequest(http.MethodPost, "/admin/api", auditPublish+"\n"+auditReadHistory+"\n"+failingPublish)
			req.RemoteAddr = auditCallerIP + ":2345"
			req.Header.Set("Authorization", "token "+token)
			req.Header.Set("X-Request-ID", "fixture-client-controlled-id")
			resp := performAdminRequest(t, handler, req)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			decoder := json.NewDecoder(resp.Body)
			for _, id := range []int{1, 2, 3} {
				var reply api.LegacyReply
				require.NoError(t, decoder.Decode(&reply))
				require.EqualValues(t, id, reply.Id)
				if id == 3 {
					require.NotNil(t, reply.Error)
				} else {
					require.Nil(t, reply.Error)
				}
			}
			require.ErrorIs(t, decoder.Decode(&api.LegacyReply{}), io.EOF)
			requestID := resp.Header.Get("X-Request-ID")

			// The separate server API runs against the same executor without producing audit events.
			serverAPIKey := "fixture-server-api-key"
			serverAPI := api.NewHandler(node, executor, api.Config{})
			mux := http.NewServeMux()
			mux.Handle("POST /api", middleware.NewAPIKeyAuth(serverAPIKey).Middleware(serverAPI.OldRoute()))
			response := auditRequest(t, mux, http.MethodPost, "/api", "apikey "+serverAPIKey, auditPublish)
			require.Nil(t, decodeOIDCCommandReply(t, response).Error)
			publishViaGRPCServerAPI(t, node, executor, serverAPIKey)

			transcript := processLog()
			switch tc.level {
			case "info":
				require.Contains(t, transcript, "fixture ordinary info event")
				require.Contains(t, transcript, "fixture ordinary error event")
			case "error":
				require.NotContains(t, transcript, "fixture ordinary info event")
				require.Contains(t, transcript, "fixture ordinary error event")
			case "none":
				require.NotContains(t, transcript, "fixture ordinary info event")
				require.NotContains(t, transcript, "fixture ordinary error event")
			}
			for _, sensitive := range []string{token, cfg.Password, cfg.Secret, "fixture-wrong-password", serverAPIKey, auditPayload, "fixture-client-controlled-id"} {
				require.NotContains(t, transcript, sensitive)
			}
			records := readProcessAuditRecords(t, transcript)
			if !tc.enabled {
				require.Empty(t, records)
				return
			}
			require.Len(t, records, 4)
			require.Equal(t, "login", records[0].Action)
			require.Equal(t, "ok", records[0].Result)
			require.Equal(t, "admin", records[0].Role)
			require.Equal(t, "password", records[0].Auth)
			require.Equal(t, "admin", records[0].Actor)
			require.Equal(t, "login", records[1].Action)
			require.Equal(t, "denied", records[1].Result)
			require.Equal(t, "anonymous", records[1].Actor)
			require.Equal(t, "anonymous", records[1].Role)
			require.NotEmpty(t, requestID)
			require.NotEqual(t, "fixture-client-controlled-id", requestID)
			for _, record := range records[2:] {
				require.Equal(t, requestID, record.RequestID)
				require.Equal(t, "api.publish", record.Action)
				require.Equal(t, auditCallerIP, record.IP)
				require.Equal(t, "admin", record.Role)
			}
			require.Equal(t, "audit-channel", records[2].Channel)
			require.Equal(t, "ok", records[2].Result)
			require.Equal(t, "audit-missing:channel", records[3].Channel)
			require.Equal(t, "error", records[3].Result)
			require.NotEqual(t, records[0].RequestID, records[1].RequestID)
			require.NotEqual(t, records[1].RequestID, requestID)
			for _, record := range records {
				require.Equal(t, "info", record.Level)
				require.NotEmpty(t, record.Time)
				require.NotEmpty(t, record.RequestID)
			}
		})
	}
}

func publishViaGRPCServerAPI(t *testing.T, node *centrifuge.Node, executor *api.Executor, key string) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(api.GRPCKeyAuth(key))
	require.NoError(t, api.RegisterGRPCServerAPI(node, executor, server, api.GRPCAPIServiceConfig{}))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///audit-test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "apikey "+key)
	req := &apiproto.PublishRequest{Channel: "audit-channel", Data: []byte(`{"text":"fixture-private-publication"}`)}
	var reply apiproto.PublishResponse
	require.NoError(t, conn.Invoke(ctx, "/"+brand.APIService+"/Publish", req, &reply))
	require.Nil(t, reply.Error)
}

func TestMountedAuditStoreFailure(t *testing.T) {
	processLog := captureAuditProcessLog(t, "none")
	node, executor := newAdminTestExecutor(t)
	cfg := Config{Insecure: true}
	cfg.Audit.Log.Enabled = true
	cfg.Audit.PostgreSQL.Enabled = true
	const sensitive = "fixture-sensitive-postgres-error"
	store := &auditTestStore{appendErr: errors.New(sensitive)}
	handler, err := NewHandlerWithAudit(node, executor, cfg, store)
	require.NoError(t, err)

	resp := auditRequest(t, handler, http.MethodPost, "/admin/api", "", auditPublish)
	require.Nil(t, decodeOIDCCommandReply(t, resp).Error)
	history := requestAdmin(t, handler, "/admin/api", "", auditReadHistory, http.StatusOK)
	require.Nil(t, history.Error)
	var publications apiproto.HistoryResult
	require.NoError(t, json.Unmarshal(history.Result, &publications))
	require.Len(t, publications.Publications, 1)

	require.Len(t, store.events, 1)
	require.Equal(t, "api.publish", store.events[0].Action)
	require.Equal(t, "ok", store.events[0].Result)
	transcript := processLog()
	require.NotContains(t, transcript, sensitive)
	require.NotContains(t, transcript, auditPayload)
	require.Contains(t, transcript, `"component":"admin_audit_sink"`)
	records := readProcessAuditRecords(t, transcript)
	require.Len(t, records, 1)
	require.Equal(t, resp.Header.Get("X-Request-ID"), store.events[0].RequestID)
	require.Equal(t, store.events[0].RequestID, records[0].RequestID)
	require.Equal(t, "ok", records[0].Result)
}

func TestMountedAuditTargets(t *testing.T) {
	processLog := captureAuditProcessLog(t, "error")
	node, executor := newAdminTestExecutor(t)
	cfg := Config{Insecure: true}
	cfg.Audit.Log.Enabled = true
	handler, err := NewHandler(node, executor, cfg)
	require.NoError(t, err)

	channels := make([]string, 20)
	for i := range channels {
		channels[i] = fmt.Sprintf("audit-broadcast-%02d", i)
	}
	data, err := json.Marshal(channels)
	require.NoError(t, err)
	broadcast := fmt.Sprintf(`{"id":1,"method":"broadcast","params":{"channels":%s,"data":{"text":"fixture-private-publication"}}}`, data)
	require.Nil(t, requestAdmin(t, handler, "/admin/api", "", broadcast, http.StatusOK).Error)

	const rpc = `{"id":2,"method":"rpc","params":{"method":"fixture-rpc","channel":"fixture-unrelated-channel","user":"fixture-unrelated-user","client":"fixture-unrelated-client","data":{"text":"fixture-private-rpc-payload"}}}`
	requestAdmin(t, handler, "/admin/api", "", rpc, http.StatusOK)
	transcript := processLog()
	for _, sensitive := range []string{auditPayload, "fixture-private-rpc-payload", "fixture-unrelated-channel", "fixture-unrelated-user", "fixture-unrelated-client"} {
		require.NotContains(t, transcript, sensitive)
	}
	records := readProcessAuditRecords(t, transcript)
	require.Len(t, records, 2)
	require.Equal(t, "api.broadcast", records[0].Action)
	require.Equal(t, "ok", records[0].Result)
	require.Empty(t, records[0].Channel)
	require.Equal(t, channels[:16], records[0].Channels)
	require.Equal(t, len(channels), records[0].TargetCount)
	require.Equal(t, "api.rpc", records[1].Action)
	require.Empty(t, records[1].Channel)
	require.Empty(t, records[1].Channels)
	require.Zero(t, records[1].TargetCount)
}

func FuzzAuditIdentifier(f *testing.F) {
	require.Equal(f, "audit-канал", auditIdentifier("audit-канал", 256))
	f.Add("audit-channel")
	f.Add("line\nbreak\u0085control\u0000")
	f.Add(strings.Repeat("ж🌰", 200))
	f.Add("invalid\xff\xfe")
	f.Fuzz(func(t *testing.T, input string) {
		for _, maxBytes := range []int{256, 1024} {
			got := auditIdentifier(input, maxBytes)
			require.True(t, utf8.ValidString(got))
			require.LessOrEqual(t, len(got), maxBytes)
			require.Equal(t, -1, strings.IndexFunc(got, unicode.IsControl))
		}
	})
}

func FuzzAuditExportFilter(f *testing.F) {
	for _, q := range []string{"", "after=13&through=45&limit=2&actor=a", "limit=500&limit=501", "actor=%00", "action=%"} {
		f.Add(q)
	}
	f.Fuzz(func(t *testing.T, q string) {
		filter, through, err := auditFilter(q)
		if err != nil {
			return
		}
		require.Positive(t, filter.Limit)
		require.LessOrEqual(t, filter.Limit, adminaudit.MaxLimit)
		require.GreaterOrEqual(t, filter.After, int64(0))
		require.GreaterOrEqual(t, filter.Through, int64(0))
		if !through {
			require.Zero(t, filter.Through)
		}
		require.Equal(t, filter.Actor, auditIdentifier(filter.Actor, 1024))
		require.Equal(t, filter.Action, auditIdentifier(filter.Action, 128))
	})
}
