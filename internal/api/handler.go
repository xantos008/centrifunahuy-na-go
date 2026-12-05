// Modified by the Cedrazeka authors, 2026. See NOTICE.

package api

import (
	"encoding/json"
	"net/http"

	. "github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/brand"

	"github.com/centrifugal/centrifuge"
	"github.com/rs/zerolog/log"
)

// Config configures Handler.
type Config struct {
	UseOpenTelemetry      bool
	UseTransportErrorMode bool
}

// Handler is responsible for processing API commands over HTTP.
type Handler struct {
	mux    *http.ServeMux
	node   *centrifuge.Node
	config Config
	api    *Executor
}

var requestDecoder = NewJSONRequestDecoder()
var responseEncoder = NewJSONResponseEncoder()

// NewHandler creates new Handler.
func NewHandler(n *centrifuge.Node, apiExecutor *Executor, c Config) *Handler {
	m := new(http.ServeMux)
	h := &Handler{
		mux:    m,
		node:   n,
		config: c,
		api:    apiExecutor,
	}
	return h
}

func (s *Handler) Routes() map[string]http.HandlerFunc {
	routes := map[string]http.HandlerFunc{
		"/batch":               s.handleBatch,
		"/publish":             s.handlePublish,
		"/broadcast":           s.handleBroadcast,
		"/subscribe":           s.handleSubscribe,
		"/unsubscribe":         s.handleUnsubscribe,
		"/disconnect":          s.handleDisconnect,
		"/presence":            s.handlePresence,
		"/presence_stats":      s.handlePresenceStats,
		"/history":             s.handleHistory,
		"/history_remove":      s.handleHistoryRemove,
		"/info":                s.handleInfo,
		"/rpc":                 s.handleRPC,
		"/refresh":             s.handleRefresh,
		"/channels":            s.handleChannels,
		"/map_publish":         s.handleMapPublish,
		"/map_remove":          s.handleMapRemove,
		"/map_read_state":      s.handleMapReadState,
		"/map_read_stream":     s.handleMapReadStream,
		"/map_stats":           s.handleMapStats,
		"/map_clear":           s.handleMapClear,
		"/shared_poll_publish": s.handleSharedPollPublish,
	}
	if s.api.connectionsEnabled() {
		routes["/connections"] = s.handleConnections
	}
	if s.api.userStatusStore != nil {
		routes["/update_user_status"] = s.handleUpdateUserStatus
		routes["/get_user_status"] = s.handleGetUserStatus
		routes["/delete_user_status"] = s.handleDeleteUserStatus
	}
	if s.api.blockUserEnabled() {
		routes["/block_user"] = s.handleBlockUser
		routes["/unblock_user"] = s.handleUnblockUser
	}
	if s.api.revokeTokenEnabled() {
		routes["/revoke_token"] = s.handleRevokeToken
	}
	if s.api.invalidateUserTokensEnabled() {
		routes["/invalidate_user_tokens"] = s.handleInvalidateUserTokens
	}
	return routes
}

func (s *Handler) handleReadDataError(r *http.Request, w http.ResponseWriter, err error) {
	log.Error().Err(err).Str("path", r.URL.Path).Msg("error reading API request body")
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}

func (s *Handler) handleUnmarshalError(r *http.Request, w http.ResponseWriter, err error) {
	log.Error().Err(err).Str("path", r.URL.Path).Msg("error decoding API request body")
	http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
}

func (s *Handler) handleMarshalError(r *http.Request, w http.ResponseWriter, err error) {
	log.Error().Err(err).Str("path", r.URL.Path).Msg("error encoding API response")
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}

func (s *Handler) writeJson(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// writeHistoryJSON writes the encoder's buffer directly to w. Encoder.Encode
// calls Write only after successful marshaling, so malformed raw publications
// can still return the handler's usual error response.
func (s *Handler) writeHistoryJSON(w http.ResponseWriter, response *HistoryResponse) error {
	return json.NewEncoder(historyJSONWriter{w}).Encode(response)
}

type historyJSONWriter struct{ http.ResponseWriter }

func (w historyJSONWriter) Write(data []byte) (int, error) {
	w.Header().Set("Content-Type", "application/json")
	// Encoder.Encode appends a newline that isn't part of the HTTP API format.
	_, _ = w.ResponseWriter.Write(data[:len(data)-1])
	return len(data), nil
}

func (s *Handler) writeJsonCustomStatus(w http.ResponseWriter, statusCode int, data []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_, _ = w.Write(data)
}

func (s *Handler) useTransportErrorMode(r *http.Request) bool {
	return s.config.UseTransportErrorMode || r.Header.Get(brand.Header("Error-Mode")) == "transport"
}
