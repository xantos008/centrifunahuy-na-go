// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package admin

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/xantos008/centrifunahuy-na-go/internal/analytics"
)

const (
	analyticsCSVLimit = 4 << 20
	analyticsCSVRows  = 5_000
)

func writeAnalyticsCSV(w http.ResponseWriter, result analytics.Result) string {
	body, truncated, err := encodeAnalyticsCSV(result.Events)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return "error"
	}
	truncated = truncated || result.Truncated
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="analytics-flight-recorder.csv"`)
	w.Header().Set("X-Analytics-Partial", strconv.FormatBool(result.Partial))
	w.Header().Set("X-Analytics-Truncated", strconv.FormatBool(truncated))
	if _, err := w.Write(body); err != nil {
		return "error"
	}
	return analyticsAuditResult(result.Partial, truncated)
}

// Buffer one encoded row at a time so truncation always ends at a row boundary.
func encodeAnalyticsCSV(events []analytics.Event) ([]byte, bool, error) {
	var body, row bytes.Buffer
	encoder := csv.NewWriter(&row)
	if err := encoder.Write([]string{"time", "client", "user", "channel", "op", "method", "namespace", "node", "error", "disconnect", "duration_ns"}); err != nil {
		return nil, false, err
	}
	encoder.Flush()
	if err := encoder.Error(); err != nil {
		return nil, false, err
	}
	body.Write(row.Bytes())
	for _, e := range events[:min(len(events), analyticsCSVRows)] {
		rawBytes := len(e.Client) + len(e.User) + len(e.Channel) + len(e.Op) + len(e.Method) + len(e.Namespace) + len(e.Node)
		if rawBytes > analyticsCSVLimit-body.Len() {
			return body.Bytes(), true, nil
		}
		row.Reset()
		err := encoder.Write([]string{
			e.Time.UTC().Format(time.RFC3339Nano),
			analyticsCSVCell(e.Client), analyticsCSVCell(e.User), analyticsCSVCell(e.Channel),
			analyticsCSVCell(e.Op), analyticsCSVCell(e.Method), analyticsCSVCell(e.Namespace), analyticsCSVCell(e.Node),
			strconv.FormatUint(uint64(e.Error), 10), strconv.FormatUint(uint64(e.Disconnect), 10), strconv.FormatUint(e.Duration, 10),
		})
		if err != nil {
			return nil, false, err
		}
		encoder.Flush()
		if err = encoder.Error(); err != nil {
			return nil, false, err
		}
		if row.Len() > analyticsCSVLimit-body.Len() {
			return body.Bytes(), true, nil
		}
		body.Write(row.Bytes())
	}
	return body.Bytes(), len(events) > analyticsCSVRows, nil
}

func analyticsCSVCell(value string) string {
	trimmed := strings.TrimLeftFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	first, _ := utf8.DecodeRuneInString(value)
	significant, _ := utf8.DecodeRuneInString(trimmed)
	if strings.ContainsRune("\t\r\n", first) || strings.ContainsRune("=+-@＝＋－＠", significant) {
		return "'" + value
	}
	return value
}
