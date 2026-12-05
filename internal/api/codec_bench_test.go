// Modified by the Cedrazeka authors, 2026. See NOTICE.

package api

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xantos008/centrifunahuy-na-go/internal/apiproto"
	"github.com/xantos008/centrifunahuy-na-go/internal/jwtverify"
	"github.com/xantos008/centrifunahuy-na-go/internal/proxyproto"
)

type codecBenchmarkResponse struct {
	header http.Header
}

func (w codecBenchmarkResponse) Header() http.Header          { return w.header }
func (codecBenchmarkResponse) WriteHeader(int)                {}
func (codecBenchmarkResponse) Write(data []byte) (int, error) { return io.Discard.Write(data) }

func BenchmarkJSONCodecs(b *testing.B) {
	raw := []byte(`{"message":"` + strings.Repeat("data", 60) + `","text":"<>&\u2028"}`)
	payload := append(append([]byte(`{"channel":"events","data":`), raw...), '}')
	envelope := append(append([]byte(`{"method":"publish","payload":`), payload...), '}')
	claims := append(append([]byte(`{"sub":"user","exp":2147385600,"channels":["events"],"info":`), raw...), '}')
	proxyRequest := &proxyproto.RPCRequest{Method: "echo", Data: raw}
	proxyReply := append(append([]byte(`{"result":{"data":`), raw...), '}', '}')
	legacyReply := &LegacyReply{Id: 1, Result: raw}

	var apiHandler Handler
	w := codecBenchmarkResponse{header: make(http.Header)}
	history := &apiproto.HistoryResponse{Result: &apiproto.HistoryResult{Epoch: "generation"}}
	for i := range 100 {
		history.Result.Publications = append(history.Result.Publications, &apiproto.Publication{Offset: uint64(i + 1), Data: raw})
	}
	legacyEncoder := NewJSONReplyEncoder()

	run := func(b *testing.B, f func() error) {
		b.Helper()
		b.ReportAllocs()
		times := make([]time.Duration, 0, 16384)
		var step uint64
		for b.Loop() {
			if step%128 == 0 && len(times) < cap(times) {
				started := time.Now()
				if err := f(); err != nil {
					b.Fatal(err)
				}
				times = append(times, time.Since(started))
			} else if err := f(); err != nil {
				b.Fatal(err)
			}
			step++
		}
		slices.Sort(times)
		b.ReportMetric(float64(times[(len(times)-1)*99/100].Nanoseconds()), "p99-ns")
	}
	b.Run("APIHistory100", func(b *testing.B) {
		run(b, func() error {
			return apiHandler.writeHistoryJSON(w, history)
		})
	})
	b.Run("APIPublishDecode", func(b *testing.B) {
		run(b, func() error {
			_, err := requestDecoder.DecodePublish(payload)
			return err
		})
	})
	b.Run("LegacyReply16", func(b *testing.B) {
		run(b, func() error {
			legacyEncoder.Reset()
			for range 16 {
				if err := legacyEncoder.Encode(legacyReply); err != nil {
					return err
				}
			}
			if len(legacyEncoder.Finish()) == 0 {
				b.Fatal("encoded an empty reply")
			}
			return nil
		})
	})
	b.Run("ProxyRPC", func(b *testing.B) {
		var encoder proxyproto.JSONEncoder
		var decoder proxyproto.JSONDecoder
		run(b, func() error {
			if _, err := encoder.EncodeRPCRequest(proxyRequest); err != nil {
				return err
			}
			_, err := decoder.DecodeRPCResponse(proxyReply)
			return err
		})
	})
	b.Run("ConsumerCommandDecode", func(b *testing.B) {
		run(b, func() error {
			var command MethodWithRequestPayload
			if err := json.Unmarshal(envelope, &command); err != nil {
				return err
			}
			_, err := requestDecoder.DecodePublish(command.Payload)
			return err
		})
	})
	b.Run("JWTConnectClaimsDecode", func(b *testing.B) {
		var decoder jwtverify.Decoder
		run(b, func() error {
			_, err := decoder.DecodeConnectClaims(claims)
			return err
		})
	})
}
