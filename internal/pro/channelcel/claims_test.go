// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

package channelcel

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestClaimsEvaluationCancellation(t *testing.T) {
	program, err := CompileClaims("true")
	require.NoError(t, err)

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		evaluation, finish := NewClaimsEvaluation(ctx, []byte(`{}`))
		defer finish()
		matched, ok := evaluation.Match(program)
		require.True(t, matched)
		require.True(t, ok)
		cancel()
		matched, ok = evaluation.Match(program)
		require.False(t, matched)
		require.False(t, ok)
	})

	synctest.Test(t, func(t *testing.T) {
		ctx := delayedDeadlineContext{t.Context()}
		evaluation, finish := NewClaimsEvaluation(ctx, []byte(`{}`))
		defer finish()
		matched, ok := evaluation.Match(program)
		require.False(t, matched)
		require.False(t, ok)
		require.NoError(t, ctx.Err())
	})
}
