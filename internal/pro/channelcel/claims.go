// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package channelcel

import (
	"context"
	"encoding/json/jsontext"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
)

var claimsEnvironment = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(cel.Variable("claims", cel.MapType(cel.StringType, cel.DynType)),
		cel.CrossTypeNumericComparisons(true))
})

// CompileClaims compiles a boolean expression whose only input is the token claims object.
func CompileClaims(expression string) (*Program, error) {
	return compile(expression, claimsEnvironment)
}

// ClaimsEvaluation shares the decoded input, deadline and cost budget across rules
// for a single authorization decision. It is local to the evaluating request.
type ClaimsEvaluation struct {
	ctx        context.Context
	deadline   time.Time
	activation map[string]any
	remaining  uint64
}

// NewClaimsEvaluation prepares the verified token's claims for evaluation. The
// caller must call cancel when finished. A nil evaluation indicates invalid input.
func NewClaimsEvaluation(parent context.Context, raw []byte) (*ClaimsEvaluation, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, maxDuration)
	if ctx.Err() != nil || len(raw) > maxMetadataBytes || !jsontext.Value(raw).IsValid() {
		return nil, cancel
	}
	object, ok := decodeObject(raw)
	if !ok {
		return nil, cancel
	}
	deadline, _ := ctx.Deadline()
	return &ClaimsEvaluation{ctx: ctx, deadline: deadline, activation: map[string]any{"claims": object}, remaining: maxCost}, cancel
}

// Match returns the boolean result and whether evaluation succeeded. The caller
// must deny access on failure even if another expression matched earlier.
func (e *ClaimsEvaluation) Match(p *Program) (matched, ok bool) {
	if e == nil || p == nil || e.remaining == 0 || !e.active() {
		return false, false
	}
	result, details, err := p.policy.ContextEval(e.ctx, e.activation)
	if err != nil || (result != types.True && result != types.False) || !e.active() {
		return false, false
	}
	// Charge every expression, including constants, against the shared budget.
	// CEL also limits each evaluation independently, including the final rule
	// whose observed cost might exceed the remaining shared budget.
	cost := details.ActualCost()
	if cost == nil || *cost >= e.remaining {
		return false, false
	}
	e.remaining -= *cost + 1
	return result == types.True, true
}

func (e *ClaimsEvaluation) active() bool {
	return e.ctx.Err() == nil && time.Now().Before(e.deadline)
}
