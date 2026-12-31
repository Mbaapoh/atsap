package domain

// TenantTakesNewCalls reports whether a tenant in status may take a new
// arriving call: only an ACTIVE one ("Suspension SHALL block new calls",
// self-signup-google design D7). A suspended, deleted or unknown ("")
// tenant's DID is refused at call setup; calls already up are untouched.
func TenantTakesNewCalls(status string) bool {
	return status == "ACTIVE"
}
