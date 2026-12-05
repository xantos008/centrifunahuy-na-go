// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
)

const (
	maxFastHTTPResponseSize = 16 << 20
	// Allocate up front only for small responses. A backend can advertise a
	// large length and send little or no data before the request times out.
	maxFastHTTPPreallocation = 32 << 10
)

var errFastHTTPResponseTooLarge = errors.New("HTTP proxy response exceeds 16 MiB")

type proxyRequestBody struct {
	bytes.Reader
}

func (*proxyRequestBody) Close() error { return nil }

func (c *httpCaller) newFastRequest(ctx context.Context, endpoint string, data []byte) (*http.Request, error) {
	if endpoint != c.Endpoint || len(data) == 0 {
		return http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	}
	// WithContext shallow-copies the request. The parsed URL is immutable, and
	// the caller supplies the headers for each individual request.
	req := c.fastRequest.WithContext(ctx)
	req.Body = &proxyRequestBody{Reader: *bytes.NewReader(data)}
	req.ContentLength = int64(len(data))
	req.GetBody = func() (io.ReadCloser, error) {
		return &proxyRequestBody{Reader: *bytes.NewReader(data)}, nil
	}
	return req, nil
}

func readFastHTTPBody(resp *http.Response) ([]byte, error) {
	if resp.ContentLength > maxFastHTTPResponseSize {
		return nil, errFastHTTPResponseTooLarge
	}
	if resp.ContentLength >= 0 && resp.ContentLength <= maxFastHTTPPreallocation {
		data := make([]byte, int(resp.ContentLength))
		_, err := io.ReadFull(resp.Body, data)
		return data, err
	}

	// Unknown lengths include chunked bodies and responses that net/http
	// transparently decompresses. Enforce the limit on the bytes we decode.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFastHTTPResponseSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFastHTTPResponseSize {
		return nil, errFastHTTPResponseTooLarge
	}
	return data, nil
}
