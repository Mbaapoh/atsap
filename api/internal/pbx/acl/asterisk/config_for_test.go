package asterisk

import "testing"

func TestConfigFor_CarriesTheSIPDomain(t *testing.T) {
	got := ConfigFor("asterisk", "transport-udp", "transport-wss", "atsap.uat.mbaapoh.com")
	if got.Domain != "atsap.uat.mbaapoh.com" || got.Realm != "asterisk" ||
		got.SIPTransport != "transport-udp" || got.WebRTCTransport != "transport-wss" {
		t.Fatalf("ConfigFor = %+v", got)
	}
	if d := ConfigFor("asterisk", "", "", "").Domain; d != "localhost" {
		t.Fatalf("Domain with no public host = %q, want localhost", d)
	}
}
