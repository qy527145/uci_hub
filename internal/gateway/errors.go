package gateway

import "errors"

var (
	// errCapacity means every backend is at its session limit.
	errCapacity = errors.New("gateway: no backend capacity")
	// errSessionClosed means the session was torn down.
	errSessionClosed = errors.New("gateway: session closed")
	// errBackendNotFound means the address matches no configured backend.
	errBackendNotFound = errors.New("gateway: backend not found")
	// errBackendUnhealthy means the last probe did not succeed.
	errBackendUnhealthy = errors.New("gateway: backend unhealthy")
)

// probeError carries a probe failure message back to the admin API.
type probeError struct{ reason string }

func (e *probeError) Error() string { return "gateway: backend probe failed: " + e.reason }
