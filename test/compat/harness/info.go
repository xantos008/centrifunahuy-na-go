// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package harness

import (
	"encoding/json"
	"math"
)

// ossInfoShape validates Cedrazeka's optional process sample and compares
// the inherited node fields against the OSS reference.
func (s *Session) ossInfoShape(reply json.RawMessage) json.RawMessage {
	s.T.Helper()
	if s.Target.Name == "sut" {
		var envelope, result map[string]json.RawMessage
		var nodes []map[string]json.RawMessage
		s.decodeInfo(reply, &envelope)
		s.decodeInfo(envelope["result"], &result)
		s.decodeInfo(result["nodes"], &nodes)
		for _, node := range nodes {
			if process, ok := node["process"]; ok {
				s.checkProcessSample(process)
				delete(node, "process")
			}
		}
		result["nodes"] = s.encodeInfo(nodes)
		envelope["result"] = s.encodeInfo(result)
		reply = s.encodeInfo(envelope)
	}
	return shape(omit(reply, []string{"metrics", "uptime"}))
}

func (s *Session) checkProcessSample(sample json.RawMessage) {
	s.T.Helper()
	var fields map[string]json.RawMessage
	s.decodeInfo(sample, &fields)
	var rss *int64
	s.decodeInfo(fields["rss"], &rss)
	if rss == nil || *rss <= 0 {
		s.T.Fatalf("info: expected positive integer RSS in bytes: %s", sample)
	}
	delete(fields, "rss")
	if value, ok := fields["cpu"]; ok {
		var cpu *float64
		s.decodeInfo(value, &cpu)
		if cpu == nil || *cpu < 0 || math.IsNaN(*cpu) || math.IsInf(*cpu, 0) {
			s.T.Fatalf("info: expected finite nonnegative CPU percentage: %s", sample)
		}
		delete(fields, "cpu")
	}
	if len(fields) > 0 {
		s.T.Fatalf("info: unexpected process fields: %s", sample)
	}
}

func (s *Session) decodeInfo(raw json.RawMessage, value any) {
	s.T.Helper()
	if err := json.Unmarshal(raw, value); err != nil {
		s.T.Fatalf("info: decode %s: %v", raw, err)
	}
}

func (s *Session) encodeInfo(value any) json.RawMessage {
	s.T.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		s.T.Fatal(err)
	}
	return raw
}
