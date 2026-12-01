// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwks"
)

func TestAPIBearerAuth(t *testing.T) {
	const key = "fixture-key"
	for _, tc := range []struct {
		name          string
		key           string
		authorization []string
		xAPIKey       string
		query         string
		verifyToken   string
		status        int
	}{
		{name: "bearer", authorization: []string{"bEaReR valid-fixture"}, verifyToken: "valid-fixture", status: http.StatusNoContent},
		{name: "API key header", key: key, xAPIKey: key, status: http.StatusNoContent},
		{name: "API key authorization", key: key, authorization: []string{"apikey " + key}, status: http.StatusNoContent},
		{name: "API key query", key: key, query: "?api_key=" + key, status: http.StatusNoContent},
		{name: "invalid bearer with API key header", key: key, authorization: []string{"Bearer invalid-fixture"}, xAPIKey: key, verifyToken: "invalid-fixture", status: http.StatusUnauthorized},
		{name: "invalid bearer after API key authorization", key: key, authorization: []string{"apikey " + key, "Bearer invalid-fixture"}, verifyToken: "invalid-fixture", status: http.StatusUnauthorized},
		{name: "unavailable with API key", key: key, authorization: []string{"Bearer unavailable-fixture"}, xAPIKey: key, verifyToken: "unavailable-fixture", status: http.StatusServiceUnavailable},
		{name: "empty bearer with API key query", key: key, authorization: []string{"Bearer"}, query: "?api_key=" + key, status: http.StatusUnauthorized},
		{name: "malformed bearer with API key", key: key, authorization: []string{"Bearer=valid-fixture"}, xAPIKey: key, status: http.StatusUnauthorized},
		{name: "ambiguous bearer with API key", key: key, authorization: []string{"Bearer valid-fixture", "Bearer valid-fixture"}, xAPIKey: key, status: http.StatusUnauthorized},
		{name: "empty key", query: "?api_key=", status: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/info"+tc.query, nil)
			for _, auth := range tc.authorization {
				req.Header.Add("Authorization", auth)
			}
			if tc.xAPIKey != "" {
				req.Header.Set("X-API-Key", tc.xAPIKey)
			}
			var verified string
			verify := func(ctx context.Context, token string) error {
				require.Equal(t, req.Context(), ctx)
				verified = token
				switch token {
				case "valid-fixture":
					return nil
				case "unavailable-fixture":
					return fmt.Errorf("fixture detail: %w", jwks.ErrUnavailable)
				default:
					return errors.New("fixture detail")
				}
			}
			h := NewAPIBearerAuth(tc.key, verify).Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			response := httptest.NewRecorder()
			h.ServeHTTP(response, req)
			require.Equal(t, tc.status, response.Code)
			require.Equal(t, tc.verifyToken, verified)
			require.Empty(t, response.Body.String())
		})
	}
}
