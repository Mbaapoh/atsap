//go:build e2e

package e2e_test

import "os"

// dbURL is the database the rig app serves. It defaults to the scratch
// atsapbx_test (testguard forbids a live URL in a test file); a rig e2e run
// sets E2E_DATABASE_URL to the rig database its app uses.
var dbURL = func() string {
	if u := os.Getenv("E2E_DATABASE_URL"); u != "" {
		return u
	}
	return defaultDBURL
}()
