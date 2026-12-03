// Modified by the Cedrazeka authors, 2026. See NOTICE.

package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/xantos008/centrifunahuy-na-go/internal/configtypes"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Spans still buffered when tracing shuts down are exported, and the globals
// set by Setup are reset.
func TestShutdownTracingExportsAndResetsGlobals(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", server.URL)

	stop, err := Setup(context.Background(), configtypes.OpenTelemetry{Enabled: true}, "node-1", nil)
	require.NoError(t, err)
	require.IsType(t, &trace.TracerProvider{}, otel.GetTracerProvider())

	_, span := otel.Tracer("test").Start(context.Background(), "span")
	span.End()
	require.Zero(t, requests.Load()) // Batched, not exported yet.

	require.NoError(t, stop(context.Background()))
	require.Positive(t, requests.Load())
	require.IsType(t, noop.TracerProvider{}, otel.GetTracerProvider())
	require.Empty(t, otel.GetTextMapPropagator().Fields())
}
