package main

import (
	"atsap-api/internal/config"
	pbxasterisk "atsap-api/internal/pbx/acl/asterisk"
)

// projectorConfig: the server and `pbx reconcile` share it (see
// pbxasterisk.ConfigFor). Tested in that package, not here: an untagged
// test in package main pulls the whole command into the unit coverage
// denominator (F4).
func projectorConfig(cfg config.Config) pbxasterisk.Config {
	return pbxasterisk.ConfigFor(cfg.SIPRealm, cfg.SIPTransport, cfg.SIPWebRTCTransport, cfg.SIPPublicHost)
}
