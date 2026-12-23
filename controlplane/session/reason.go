package session

import "errors"

// Reasons name what made an operation fail, for clients to put into words.
// A configuration that the engine rejected has its check category instead
// (see EngineCheckError), with the position it reported: "proxy[2]".
const (
	ReasonPortInUse      = "port-in-use"
	ReasonEngineMissing  = "engine-missing"
	ReasonEngineNotReady = "engine-not-ready"
	ReasonCheckTimeout   = "check-timeout"
	ReasonSelectionLost  = "selection-lost"
	ReasonLANAddress     = "lan-address"
	ReasonPlanRejected   = "plan-rejected"
)

type reasonedError struct {
	error
	reason string
}

func (e reasonedError) Unwrap() error { return e.error }

// Because marks err with the reason clients are told.
func Because(reason string, err error) error { return reasonedError{err, reason} }

// ReasonOf is the reason err carries; empty for none.
func ReasonOf(err error) string {
	var check *EngineCheckError
	if errors.As(err, &check) {
		return check.Category
	}
	var reasoned reasonedError
	errors.As(err, &reasoned)
	return reasoned.reason
}
