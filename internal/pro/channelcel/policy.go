// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package channelcel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
)

const (
	maxExpressionBytes = 4096
	maxMetadataBytes   = 64 << 10
	maxCost            = 10_000
	maxDuration        = 10 * time.Millisecond
)

var environment = sync.OnceValues(func() (*cel.Env, error) {
	stringMap := cel.MapType(cel.StringType, cel.StringType)
	return cel.NewEnv(
		cel.Variable("user", cel.StringType), cel.Variable("channel", cel.StringType),
		cel.Variable("subscribed", cel.BoolType), cel.Variable("vars", stringMap),
		cel.Variable("labels", stringMap), cel.Variable("meta", cel.MapType(cel.StringType, cel.DynType)),
		cel.CrossTypeNumericComparisons(true),
	)
})

// Program is an immutable compiled permission expression shared by a namespace.
type Program struct{ policy cel.Program }

func Compile(expression string) (*Program, error) {
	return compile(expression, environment)
}

// CompileConnection builds a listing predicate in its own variable environment.
func CompileConnection(expression string) (*Program, error) {
	return compile(expression, connectionEnvironment)
}

var connectionEnvironment = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(cel.Variable("user", cel.StringType),
		cel.Variable("labels", cel.MapType(cel.StringType, cel.StringType)),
		cel.Variable("meta", cel.MapType(cel.StringType, cel.DynType)),
		cel.CrossTypeNumericComparisons(true))
})

func compile(expression string, environment func() (*cel.Env, error)) (*Program, error) {
	if expression == "" {
		return nil, nil
	}
	if len(expression) > maxExpressionBytes {
		return nil, fmt.Errorf("CEL expression exceeds %d bytes", maxExpressionBytes)
	}
	env, err := environment()
	if err != nil {
		return nil, err
	}
	ast, issues := env.Compile(expression)
	if err := issues.Err(); err != nil {
		return nil, err
	}
	output := ast.OutputType()
	if !output.IsExactType(cel.BoolType) && !output.IsExactType(cel.DynType) {
		return nil, errors.New("CEL permission expression must return a boolean")
	}
	p, err := env.Program(ast, cel.CostLimit(maxCost), cel.InterruptCheckFrequency(1))
	if err != nil {
		return nil, err
	}
	return &Program{p}, nil
}

func (p *Program) Allows(parent context.Context, user, channel string, subscribed bool, raw []byte, vars, labels map[string]string) bool {
	return p.evaluate(parent, raw, map[string]any{
		"user": user, "labels": labels, "channel": channel, "subscribed": subscribed, "vars": vars,
	})
}

func (p *Program) MatchesConnection(parent context.Context, user string, labels map[string]string, raw []byte) bool {
	return p.evaluate(parent, raw, map[string]any{"user": user, "labels": labels})
}

func (p *Program) evaluate(parent context.Context, raw []byte, activation map[string]any) bool {
	if p == nil || parent.Err() != nil || len(raw) > maxMetadataBytes {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, maxDuration)
	defer cancel()
	deadline, _ := ctx.Deadline()
	meta := map[string]any{}
	if len(raw) > 0 {
		var ok bool
		meta, ok = decodeObject(raw)
		if !ok {
			return false
		}
	}
	activation["meta"] = meta
	result, _, err := p.policy.ContextEval(ctx, activation)
	return err == nil && result == types.True && ctx.Err() == nil && time.Now().Before(deadline)
}

func decodeObject(raw []byte) (map[string]any, bool) {
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil || object == nil {
		return nil, false
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, false
	}
	_, ok := normalizeNumbers(object, 0)
	return object, ok
}

// Preserve integer precision in permission comparisons, including identifiers
// above 2^53. The decoded object is private to this operation.
func normalizeNumbers(value any, depth int) (any, bool) {
	if depth > 64 {
		return nil, false
	}
	switch v := value.(type) {
	case map[string]any:
		for k, child := range v {
			n, ok := normalizeNumbers(child, depth+1)
			if !ok {
				return nil, false
			}
			v[k] = n
		}
	case []any:
		for i, child := range v {
			n, ok := normalizeNumbers(child, depth+1)
			if !ok {
				return nil, false
			}
			v[i] = n
		}
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			n, err := v.Float64()
			return n, err == nil
		}
		if n, err := v.Int64(); err == nil {
			return n, true
		}
		n, err := strconv.ParseUint(string(v), 10, 64)
		return n, err == nil
	}
	return value, true
}
