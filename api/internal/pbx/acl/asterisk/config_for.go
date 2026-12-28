package asterisk

// ConfigFor builds the projector configuration from the installation's
// SIP settings. It is the one place the server and the `pbx reconcile`
// command take it from, so the two can never project different rows (the
// reconcile command once omitted the domain, so --fix cleared from_domain
// on every extension). An empty public host projects "localhost".
func ConfigFor(realm, sipTransport, webRTCTransport, publicHost string) Config {
	domain := publicHost
	if domain == "" {
		domain = "localhost"
	}
	return Config{
		Realm:           realm,
		SIPTransport:    sipTransport,
		WebRTCTransport: webRTCTransport,
		Domain:          domain,
	}
}
