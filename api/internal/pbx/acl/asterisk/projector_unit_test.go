package asterisk

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// Unit coverage for the pure parts of the projection: the engine values
// derived from a device type and the tenant variable. The database
// projection is covered by the integration tier.

func TestMediaFor(t *testing.T) {
	browser := mediaFor(domain.DeviceWebRTC)
	assert.Equal(t, "ulaw,alaw", browser.allow)
	assert.Equal(t, "yes", browser.webrtc)
	assert.Equal(t, "dtls", browser.mediaEncryption)
	assert.Equal(t, "yes", browser.dtlsAutoGenerate)
	assert.Equal(t, "yes", browser.ice)
	assert.Equal(t, "yes", browser.avpf)
	assert.Equal(t, "yes", browser.rtcpMux)
	// A vanished browser leg is ended by the engine (softphone-call-presence
	// D3, OQ-1): 30 s with no media, 300 s while on hold.
	assert.Equal(t, 30, browser.rtpTimeout)
	assert.Equal(t, 300, browser.rtpTimeoutHold)
	assert.Equal(t, "rfc4733", browser.dtmfMode)

	phone := mediaFor(domain.DeviceSIP)
	assert.Equal(t, "ulaw,alaw", phone.allow)
	assert.Nil(t, phone.webrtc)
	assert.Nil(t, phone.mediaEncryption)
	assert.Nil(t, phone.rtpTimeout, "a SIP endpoint keeps the engine default (no media timeout)")
	assert.Nil(t, phone.rtpTimeoutHold)
	assert.Nil(t, phone.dtmfMode, "a SIP endpoint keeps the engine default DTMF mode")
}

// prod-readiness 1.4b: a device behind its own NAT gets two-way audio
// only when the engine answers to the packet's source rather than the
// private Contact/SDP address. The same for desk phones and browsers:
// webrtc=yes implies none of these.
func TestNATFor(t *testing.T) {
	n := natSettings()
	assert.Equal(t, "yes", n.rtpSymmetric)
	assert.Equal(t, "yes", n.rewriteContact)
	assert.Equal(t, "yes", n.forceRport)
	assert.Equal(t, "no", n.directMedia)
}

func TestTransportFor(t *testing.T) {
	p := &Projector{cfg: Config{SIPTransport: "transport-udp", WebRTCTransport: "transport-ws"}}
	assert.Equal(t, "transport-ws", p.transportFor(domain.DeviceWebRTC))
	assert.Equal(t, "transport-udp", p.transportFor(domain.DeviceSIP))
}

func TestSetVarFor(t *testing.T) {
	id := shareddomain.NewTenantID()
	assert.Equal(t, "ATSA_TENANT_ID="+id.String(), setVarFor(id))
}

func TestContactFor(t *testing.T) {
	assert.Equal(t, "sip:sip.example.test:5060", contactFor(domain.Trunk{Host: "sip.example.test", Port: 5060}))
	assert.Equal(t, "sip:[2001:db8::1]:5061", contactFor(domain.Trunk{Host: "2001:db8::1", Port: 5061}))
	assert.True(t, isIPv6("2001:db8::1"))
	assert.False(t, isIPv6("sip.example.test"))
}

func TestIntDrifts(t *testing.T) {
	thirty, five := 30, 5
	cases := []struct {
		name  string
		want  any
		got   *int
		drift bool
	}{
		{"set and equal", 30, &thirty, false},
		{"set and different", 30, &five, true},
		{"set but NULL", 30, nil, true},
		{"NULL wanted, NULL", nil, nil, false},
		{"NULL wanted, set", nil, &thirty, true},
	}
	for _, c := range cases {
		if got := intDrifts(c.want, c.got); got != c.drift {
			t.Errorf("%s: intDrifts = %v, want %v", c.name, got, c.drift)
		}
	}
}

func TestEndpointDrift(t *testing.T) {
	p := &Projector{cfg: Config{
		Realm: "atsa", Domain: "pbx.test",
		SIPTransport: "transport-udp", WebRTCTransport: "transport-ws",
	}}
	tenant := shareddomain.NewTenantID()
	ext := func(dt domain.DeviceType) domain.Extension {
		return domain.Extension{
			ID: shareddomain.NewExtensionID(), TenantID: tenant,
			SecretDigest: "digest", DeviceType: dt,
			MailboxID: uuid.New(),
		}
	}
	s := func(v string) *string { return &v }
	n := func(v int) *int { return &v }
	good := func(e domain.Extension) projectedRow {
		id := domain.EndpointIdentifier(e.ID)
		m := mediaFor(e.DeviceType)
		r := projectedRow{
			transport: p.transportFor(e.DeviceType), aors: id, auth: id,
			dialplanContext: stasisContext, allow: m.allow,
			authType: "md5", username: id, digest: "digest", realm: "atsa",
			setVar: s(setVarFor(tenant)), maxContacts: maxContacts,
			fromDomain:                      s("pbx.test"),
			rtpSymmetric:                    s("yes"),
			rewriteContact:                  s("yes"),
			forceRport:                      s("yes"),
			directMedia:                     s("no"),
			mailboxes:                       s(domain.MailboxMWIName(e.MailboxID)),
			aorMailboxes:                    s(domain.MailboxMWIName(e.MailboxID)),
			mwiSubscribeReplacesUnsolicited: s("yes"),
		}
		str := func(v any) *string {
			if x, ok := v.(string); ok {
				return &x
			}
			return nil
		}
		r.webrtc, r.mediaEncryption, r.dtlsAuto = str(m.webrtc), str(m.mediaEncryption), str(m.dtlsAutoGenerate)
		r.ice, r.avpf, r.rtcpMux = str(m.ice), str(m.avpf), str(m.rtcpMux)
		r.dtmfMode = str(m.dtmfMode)
		if v, ok := m.rtpTimeout.(int); ok {
			r.rtpTimeout = n(v)
		}
		if v, ok := m.rtpTimeoutHold.(int); ok {
			r.rtpTimeoutHold = n(v)
		}
		return r
	}

	web, sip := ext(domain.DeviceWebRTC), ext(domain.DeviceSIP)
	assert.Empty(t, p.endpointDrift(web, good(web)))
	assert.Empty(t, p.endpointDrift(sip, good(sip)))

	cases := []struct {
		name   string
		e      domain.Extension
		mutate func(*projectedRow)
		want   []string
	}{
		{"transport", web, func(r *projectedRow) { r.transport = "transport-udp" }, []string{"transport"}},
		{"allow", web, func(r *projectedRow) { r.allow = "g722" }, []string{"allow"}},
		{"webrtc", web, func(r *projectedRow) { r.webrtc = nil }, []string{"webrtc"}},
		{"media_encryption", web, func(r *projectedRow) { r.mediaEncryption = s("sdes") }, []string{"media_encryption"}},
		{"rtp_timeout", web, func(r *projectedRow) { r.rtpTimeout = n(31) }, []string{"rtp_timeout"}},
		{"rtp_timeout_hold", web, func(r *projectedRow) { r.rtpTimeoutHold = n(1) }, []string{"rtp_timeout_hold"}},
		{"dtmf_mode", web, func(r *projectedRow) { r.dtmfMode = nil }, []string{"dtmf_mode"}},
		{"dtmf_mode wrong", web, func(r *projectedRow) { r.dtmfMode = s("inband") }, []string{"dtmf_mode"}},
		{"sip with dtmf_mode", sip, func(r *projectedRow) { r.dtmfMode = s("rfc4733") }, []string{"dtmf_mode"}},
		{"max_contacts", web, func(r *projectedRow) { r.maxContacts = 5 }, []string{"max_contacts"}},
		{"md5_cred", web, func(r *projectedRow) { r.digest = "other" }, []string{"md5_cred"}},
		{"web null timeouts", web, func(r *projectedRow) { r.rtpTimeout, r.rtpTimeoutHold = nil, nil }, []string{"rtp_timeout", "rtp_timeout_hold"}},
		// prod-readiness 1.4b: NAT traversal on every endpoint, both types.
		{"sip rtp_symmetric NULL", sip, func(r *projectedRow) { r.rtpSymmetric = nil }, []string{"rtp_symmetric"}},
		{"web rewrite_contact no", web, func(r *projectedRow) { r.rewriteContact = s("no") }, []string{"rewrite_contact"}},
		{"sip force_rport NULL", sip, func(r *projectedRow) { r.forceRport = nil }, []string{"force_rport"}},
		{"web direct_media yes", web, func(r *projectedRow) { r.directMedia = s("yes") }, []string{"direct_media"}},
		{"sip NAT all NULL", sip, func(r *projectedRow) {
			r.rtpSymmetric, r.rewriteContact, r.forceRport, r.directMedia = nil, nil, nil, nil
		}, []string{"direct_media", "rtp_symmetric", "rewrite_contact", "force_rport"}},
		{"sip with timeouts", sip, func(r *projectedRow) { r.rtpTimeout, r.rtpTimeoutHold = n(30), n(300) }, []string{"rtp_timeout", "rtp_timeout_hold"}},
		// pbx-voicemail 4.3 (SPIKE-V2): MWI mailboxes on both endpoint and AOR plus subscribe flag.
		{"sip mailboxes NULL", sip, func(r *projectedRow) { r.mailboxes = nil }, []string{"mailboxes"}},
		{"web aor_mailboxes wrong", web, func(r *projectedRow) { r.aorMailboxes = s("vm_other") }, []string{"aor_mailboxes"}},
		{"sip mwi_subscribe_replaces_unsolicited NULL", sip, func(r *projectedRow) { r.mwiSubscribeReplacesUnsolicited = nil }, []string{"mwi_subscribe_replaces_unsolicited"}},
		{"sip all MWI fields drifted", sip, func(r *projectedRow) {
			r.mailboxes, r.aorMailboxes, r.mwiSubscribeReplacesUnsolicited = nil, nil, s("no")
		}, []string{"mailboxes", "aor_mailboxes", "mwi_subscribe_replaces_unsolicited"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := good(c.e)
			c.mutate(&r)
			assert.Equal(t, c.want, p.endpointDrift(c.e, r))
		})
	}
}
