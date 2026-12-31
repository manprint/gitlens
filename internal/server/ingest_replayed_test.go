package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/manprint/pglens/internal/wire"
)

func TestReplayed_BufferedEnvelopeIsThePast(t *testing.T) {
	sent := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	require.False(t, replayed(wire.Envelope{SentAt: sent, TransmittedAt: sent.Add(20 * time.Second)}))
	require.True(t, replayed(wire.Envelope{SentAt: sent, TransmittedAt: sent.Add(5 * time.Minute)}))
	require.False(t, replayed(wire.Envelope{SentAt: sent}), "an agent that does not send the header is taken as live")
}

func TestCheckInterval_BoundsWhatTheAgentClaims(t *testing.T) {
	inst := wire.Instance{CheckIntervals: map[string]int{"wal": 1800, "io": 1 << 40, "slru": -5}}
	require.Equal(t, 30*time.Minute, checkInterval(inst, "wal"))
	require.Equal(t, 24*time.Hour, checkInterval(inst, "io"))
	require.Zero(t, checkInterval(inst, "slru"))
	require.Zero(t, checkInterval(inst, "unknown"))
}

func TestTruncatedResult(t *testing.T) {
	env := wire.Envelope{Instances: []wire.Instance{{Results: []wire.Result{{Check: "wal"}, {Check: "table_stats", Truncated: true}}}}}
	require.True(t, truncatedResult(env))
	env.Instances[0].Results[1].Truncated = false
	require.False(t, truncatedResult(env))
}
