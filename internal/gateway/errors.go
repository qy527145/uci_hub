package gateway

import "errors"

var (
	// errCapacity means every backend is at its session limit.
	errCapacity = errors.New("gateway: no backend capacity")
	// errSessionClosed means the session was torn down.
	errSessionClosed = errors.New("gateway: session closed")
)
