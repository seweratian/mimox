package capture

// Schema describes one platform's proxy settings as named fields, so the
// same receipt, ownership and repair logic serves every platform.
type Schema struct {
	// Fields in write order; restores run in reverse, so the switch that
	// turns the proxy on is written last and restored first.
	Fields []string
	// Desired is what MimoX writes for its loopback mixed port.
	Desired func(port int) Snapshot
	// State reads on/off/unknown and the endpoint traffic goes to.
	State func(Snapshot) (observed, target string)
	// Precheck, when set, refuses to take over settings MimoX could not
	// put back, such as an authenticated proxy whose password it never sees.
	Precheck func(Snapshot) error
}

// WindowsSchema is the current user's WinINet Internet Settings.
var WindowsSchema = Schema{
	Fields:  Fields,
	Desired: desired,
	State:   func(s Snapshot) (string, string) { return observed(s), currentProxyTarget(s) },
}
