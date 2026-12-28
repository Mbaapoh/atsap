package main

import (
	"testing"

	"atsap-api/internal/config"
)

// The reconcile command used to build its projector without the SIP
// domain, so --fix cleared from_domain on every extension.
func TestProjectorConfig_CarriesTheSIPDomain(t *testing.T) {
	got := projectorConfig(config.Config{SIPPublicHost: "atsap.uat.mbaapoh.com", SIPRealm: "asterisk"})
	if got.Domain != "atsap.uat.mbaapoh.com" {
		t.Fatalf("Domain = %q, want the public SIP host", got.Domain)
	}
	if got.Realm != "asterisk" {
		t.Fatalf("Realm = %q, want asterisk", got.Realm)
	}
	if d := projectorConfig(config.Config{}).Domain; d != "localhost" {
		t.Fatalf("Domain with no public host = %q, want localhost", d)
	}
}
