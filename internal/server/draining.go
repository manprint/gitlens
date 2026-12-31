package server

import "context"

type drainingKey struct{}

// WithDraining returns ctx carrying draining, a context that ends when the
// server starts to stop. The requests keep running then: only a handler that
// waits for something to happen, as the agents' command poll does, asks for it.
func WithDraining(ctx, draining context.Context) context.Context {
	return context.WithValue(ctx, drainingKey{}, draining)
}

// untilDraining returns ctx, ended also when the server starts to stop. The
// caller calls the returned function when it no longer waits.
func untilDraining(ctx context.Context) (context.Context, context.CancelFunc) {
	draining, ok := ctx.Value(drainingKey{}).(context.Context)
	if !ok {
		return context.WithCancel(ctx)
	}
	out, cancel := context.WithCancel(ctx)
	release := context.AfterFunc(draining, cancel)
	return out, func() {
		release()
		cancel()
	}
}
