package gateway

import "errors"

var (
	// errNoLocal means the local engine is not configured or is at its session
	// limit; another source may still serve the session.
	errNoLocal = errors.New("no local engine slot")
	// errNoCompute means no source could serve the session right now.
	errNoCompute = errors.New("no compute available")
	// errSessionClosed means the session was torn down.
	errSessionClosed = errors.New("session closed")
	// errProviderNotFound means the node id matches no inbound provider.
	errProviderNotFound = errors.New("provider not found")
)
