// Copyright 2026 The Cedrazeka Authors. See NOTICE.

package apiproto

import "encoding/json"

// EncodeBroadcast writes the common no-history success response in one allocation.
func (e *JSONResponseEncoder) EncodeBroadcast(response *BroadcastResponse) ([]byte, error) {
	responses := response.GetResult().GetResponses()
	if response.GetError() != nil || len(responses) == 0 {
		return json.Marshal(response)
	}
	for _, item := range responses {
		result := item.GetResult()
		if item.GetError() != nil || result == nil || result.Offset != 0 || result.Epoch != "" {
			return json.Marshal(response)
		}
	}

	const prefix = `{"result":{"responses":[`
	const item = `{"result":{}},`
	const suffix = `]}}`
	data := make([]byte, 0, len(prefix)+len(responses)*len(item)-1+len(suffix))
	data = append(data, prefix...)
	for range responses {
		data = append(data, item...)
	}
	return append(data[:len(data)-1], suffix...), nil
}
