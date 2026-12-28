package main

import (
	"atsap-api/internal/config"
	pbxasterisk "atsap-api/internal/pbx/acl/asterisk"
)

// projectorConfig is the one place the extension projector's settings
// come from, shared by the server and the `pbx reconcile` command so the
// two can never project different rows. The realm MUST match the
// engine's: the credential digest is computed over it (LLD-03 §7.3).
func projectorConfig(cfg config.Config) pbxasterisk.Config {
	domain := cfg.SIPPublicHost
	if domain == "" {
		domain = "localhost"
	}
	return pbxasterisk.Config{
		Realm:           cfg.SIPRealm,
		SIPTransport:    cfg.SIPTransport,
		WebRTCTransport: cfg.SIPWebRTCTransport,
		Domain:          domain,
	}
}
