package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUntilDraining(t *testing.T) {
	ended := func(ctx context.Context) bool {
		select {
		case <-ctx.Done():
			return true
		case <-time.After(5 * time.Second):
			return false
		}
	}
	draining, drain := context.WithCancel(context.Background())
	request, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	ctx := WithDraining(request, draining)

	wait, end := untilDraining(ctx)
	defer end()
	require.NoError(t, wait.Err())
	drain()
	require.True(t, ended(wait), "a wait must end when the server starts to stop")
	require.NoError(t, ctx.Err(), "the request itself goes on")

	// A request with no notice, as in a test or another server, follows its own context.
	wait, end = untilDraining(request)
	defer end()
	require.NoError(t, wait.Err())
	cancelRequest()
	require.True(t, ended(wait))
}
