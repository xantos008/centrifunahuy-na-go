// Modified by the Cedrazeka authors, 2026. See NOTICE.

package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/adminaudit"
	"github.com/xantos008/centrifunahuy-na-go/internal/api"
	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"
	"github.com/xantos008/centrifunahuy-na-go/internal/middleware"
	"github.com/xantos008/centrifunahuy-na-go/internal/reverseproxy"
	"github.com/xantos008/centrifunahuy-na-go/internal/tools"

	"github.com/centrifugal/centrifuge"
	"github.com/gorilla/securecookie"
	"github.com/rs/zerolog/log"
)

type Config = configtypes.Admin

// Handler handles admin web UI endpoints.
type Handler struct {
	mux          *http.ServeMux
	authenticate func(*http.Request) identity
	audit        auditor
	config       configtypes.Admin
}

// NewHandler creates new Handler. It returns an error when the admin web reverse
// proxy can not be created.
func NewHandler(n *centrifuge.Node, apiExecutor *api.Executor, c Config) (*Handler, error) {
	return NewHandlerWithAudit(n, apiExecutor, c, nil)
}

// NewHandlerWithAudit binds the application's shared durable store to the admin ingress.
func NewHandlerWithAudit(n *centrifuge.Node, apiExecutor *api.Executor, c Config, store adminaudit.Store) (*Handler, error) {
	if c.Audit.PostgreSQL.Enabled && (!c.Audit.Log.Enabled || store == nil) {
		return nil, errors.New("admin audit requires a process log and PostgreSQL store")
	}
	if c.OIDC.Enabled {
		return newOIDCHandler(n, apiExecutor, c, http.DefaultClient, store)
	}
	return newHandler(n, apiExecutor, c, func(r *http.Request) identity { return legacyIdentity(c, r) }, store)
}

func newHandler(n *centrifuge.Node, apiExecutor *api.Executor, c Config, authenticate func(*http.Request) identity, store adminaudit.Store) (*Handler, error) {
	h := &Handler{config: c, authenticate: authenticate, audit: auditor{enabled: c.Audit.Log.Enabled}}
	if c.Audit.PostgreSQL.Enabled {
		h.audit.store = store
	}
	mux := http.NewServeMux()
	prefix := strings.TrimRight(h.config.HandlerPrefix, "/")
	mux.Handle(prefix+"/admin/init", http.HandlerFunc(h.initHandler))
	// Throttle repeated failed password attempts per client IP to slow brute-force
	// of admin.password. Only failures count and each IP is tracked independently,
	// so a valid login is never throttled - including while another source attacks.
	//
	// This is best-effort, in-process protection only. The admin auth endpoint is
	// intended to be reachable by trusted operators, and Centrifugo recommends
	// restricting access to it at the infrastructure level (firewall rules, a
	// private network, an authenticating reverse proxy, etc.). The throttle here
	// raises the bar for brute-force but is not a substitute for that: the primary
	// protection of the admin endpoint must be done at the infrastructure level.
	authThrottle := middleware.NewAuthThrottle(10, time.Minute, nil)
	mux.Handle(prefix+"/admin/auth", middleware.Post(h.passwordAudit(authThrottle.Middleware(http.HandlerFunc(h.authHandler)))))
	commands := api.NewHandler(n, apiExecutor, api.Config{})
	mux.Handle(prefix+"/admin/api", middleware.Post(h.commandHandler(commands)))

	if c.Audit.PostgreSQL.Enabled {
		mux.Handle(prefix+"/admin/x/v1/audit/export", middleware.Method(http.MethodGet, http.HandlerFunc(h.exportAudit)))
	}

	webPrefix := prefix + "/"
	if c.WebProxyAddress != "" {
		log.Info().Str("address", c.WebProxyAddress).Msg("using admin web reverse proxy")
		proxy, err := reverseproxy.New(c.WebProxyAddress)
		if err != nil {
			return nil, err
		}
		mux.HandleFunc(webPrefix, reverseproxy.ProxyRequestHandler(proxy))
	} else if c.WebPath != "" {
		mux.Handle(webPrefix, http.StripPrefix(webPrefix, http.FileServer(http.Dir(c.WebPath))))
	} else {
		// The upstream embedded web UI is not shipped (ADR-0016, ADR-0022).
		mux.HandleFunc(webPrefix, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "admin web UI is not bundled: set admin.web_path or admin.web_proxy_address", http.StatusNotFound)
		})
	}
	h.mux = mux
	return h, nil
}

func (s *Handler) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(rw, r)
}

// initHandler allows to get admin web interface settings.
func (s *Handler) initHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{
		"insecure": s.config.Insecure,
		"edition":  "oss",
	}

	if s.config.OIDC.Enabled {
		w.Header().Set("Cache-Control", "no-store")
		resp["oidc"] = oidcLoginSettings(s.config.OIDC)
	}
	resp["authenticated"] = s.authenticate(r).authenticated()
	_ = json.NewEncoder(w).Encode(resp)
}

// authHandler allows to get admin web interface token.
func (s *Handler) authHandler(w http.ResponseWriter, r *http.Request) {
	if s.config.OIDC.Enabled {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024*1024) // 1MB limit.
	formPassword := r.FormValue("password")

	password := s.config.Password
	secret := s.config.Secret

	if password == "" || secret == "" {
		log.Error().Msg("admin_password and admin_secret must be set in configuration")
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	if tools.SecureCompareString(formPassword, password) {
		w.Header().Set("Content-Type", "application/json")
		token, err := generateSecureAdminToken(secret)
		if err != nil {
			log.Error().Msgf("error generating admin token: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		resp := map[string]string{
			"token": token,
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}
	http.Error(w, "Bad Request", http.StatusBadRequest)
}

const (
	// AdminTokenKey is a key for admin authorization token.
	secureAdminTokenKey = "token"
	// AdminTokenValue is a value for secure admin authorization token.
	secureAdminTokenValue = "authorized"
)

// generateSecureAdminToken generates admin authentication token.
func generateSecureAdminToken(secret string) (string, error) {
	s := securecookie.New([]byte(secret), nil)
	return s.Encode(secureAdminTokenKey, secureAdminTokenValue)
}

// checkSecureAdminToken checks admin connection token which Centrifugo returns after admin login.
func checkSecureAdminToken(secret string, token string) bool {
	s := securecookie.New([]byte(secret), nil)
	var val string
	err := s.Decode(secureAdminTokenKey, token, &val)
	if err != nil {
		return false
	}
	if val != secureAdminTokenValue {
		return false
	}
	return true
}
