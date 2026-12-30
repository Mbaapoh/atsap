//go:build integration

package postgres

// TenantCapLock exposes the advisory-lock key to the external test
// package, so a test can hold the lock and observe that provisioning
// waits for it.
const TenantCapLock = tenantCapLock

// SetTrialFaultHook makes CreateTrialTenant fail right after its
// principal insert, so a test can prove the transaction leaves nothing.
func SetTrialFaultHook(fn func() error) func() {
	trialFaultHook = fn
	return func() { trialFaultHook = nil }
}
