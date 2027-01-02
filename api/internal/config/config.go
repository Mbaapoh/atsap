// Package config loads runtime configuration from environment variables.
package config

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	pbxdomain "atsap-api/internal/pbx/domain"
)

// Config holds all runtime settings for the atsap-api process.
type Config struct {
	// HTTPAddr is where the app's own health/metrics/API server listens.
	HTTPAddr string
	// LogLevel is one of "debug", "info", "warn", "error" (internal/logging).
	LogLevel string

	// ARI connection settings (Asterisk REST Interface).
	ARIURL      string
	ARIUsername string
	ARIPassword string
	ARIAppName  string // Stasis application name the dialplan routes calls into.

	// AMI connection settings (Asterisk Manager Interface).
	AMIAddr     string
	AMIUsername string
	AMIPassword string

	// DatabaseURL is the app's own connection string (atsapbx_app role,
	// atsapbx database) — never the asterisk CDR/CEL database.
	DatabaseURL string
	// DatabaseWorkerURL is the outbox worker's connection string
	// (atsap_outbox_worker role — BYPASSRLS, scoped to outbox only;
	// docs/hld/03-domain-model.md §5). Deliberately a separate URL, not
	// derived from DatabaseURL: the two roles must never be
	// interchangeable, and deriving one from the other by string
	// manipulation invites exactly that mistake.
	DatabaseWorkerURL string
	// DatabasePasswordFile and DatabaseWorkerPasswordFile are the paths
	// of DATABASE_PASSWORD_FILE and DATABASE_WORKER_PASSWORD_FILE: when
	// set, the matching URL carries no password and Load composes it from
	// the file (prod-readiness D14.4). Kept so the pool can re-read a
	// rotated password for each new connection.
	DatabasePasswordFile       string
	DatabaseWorkerPasswordFile string
	// NATSURL is the JetStream connection string.
	NATSURL string
	// OpenBaoAgentSocket is OPENBAO_AGENT_SOCKET: the app's OpenBao Agent
	// API proxy (a Unix socket in the secrets volume). When set, /readyz
	// reports OpenBao's state as a degrading check (prod-readiness D14.8).
	OpenBaoAgentSocket string
	// JWTPrivateKeyHex is the hex-encoded 32-byte Ed25519 seed the token
	// issuer signs with (identity context). Required whenever the process
	// serves IdentityService or bootstraps. Never logged, never echoed.
	JWTPrivateKeyHex string
	// JWTPreviousKeysHex lists previous signing seeds (comma-separated
	// hex), accepted for validation only, so rotating JWTPrivateKeyHex
	// signs nobody out (D-66). Remove an entry once 15 minutes have passed
	// since rotation: no token signed with it can still be unexpired.
	JWTPreviousKeysHex string

	// ConsoleURL is the console's public base URL, which emailed reset and
	// invitation links point at (D-64), e.g. https://pbx.example.com.
	ConsoleURL string
	// GoogleOIDC configures the installation-wide "Sign in with Google"
	// client (D-67, D-83). With ClientID, Secret or RedirectURL empty,
	// Google is disabled; the secret belongs in the deployment's secret
	// store and is never logged.
	GoogleOIDCClientID     string
	GoogleOIDCClientSecret string
	GoogleOIDCRedirectURL  string
	GoogleOIDCIssuer       string
	// GoogleOIDCClientSecretFile is GOOGLE_OIDC_CLIENT_SECRET_FILE, the
	// secret rendered by OpenBao's Agent. It is not read at startup: the
	// Google client reads it on use, so a file rendered after the app
	// starts, or rotated, takes effect without a restart. With it set,
	// GoogleOIDCClientSecret is empty.
	GoogleOIDCClientSecretFile string
	// SMTPAddr (host:port), SMTPFrom, SMTPUser and SMTPPassword configure
	// outbound mail. With SMTPAddr empty, mail is not sent and a warning
	// is logged instead — administrator reset still works without mail.
	SMTPAddr     string
	SMTPFrom     string
	SMTPUser     string
	SMTPPassword string
	// SMTPInsecure permits a server without STARTTLS. Dev rig only.
	SMTPInsecure bool
	// CookieInsecure drops the Secure attribute from the session cookie,
	// for the plain-HTTP dev rig only. It is logged loudly when set.
	CookieInsecure bool
	// TrustedProxies lists proxy addresses or CIDRs whose X-Forwarded-For
	// is believed when resolving a caller's address for throttling.
	// Empty — the default — believes no one.
	TrustedProxies string

	// SIPRealm is the realm the media engine challenges with, and the
	// realm every extension credential digest is computed over
	// (MD5(username:realm:secret)). It MUST match the engine's own
	// configuration: a mismatch produces credentials that can never
	// authenticate, and the failure appears only at registration time,
	// far from the code that generated them.
	//
	// Changing it invalidates every stored credential, so it is a
	// migration rather than a config edit (LLD-03 §7.3).
	SIPRealm string

	// SIPTransport and SIPWebRTCTransport name transports defined in the
	// engine's configuration. WebRTC needs a WSS transport that lands
	// with the engine-config task; until then a WEBRTC extension projects
	// against a transport that does not exist.
	SIPTransport       string
	SIPWebRTCTransport string
	// SIPWebRTCURL is the browser's WebRTC signalling endpoint, e.g.
	// ws://localhost:8089/ws on the dev rig or wss://pbx.example.com/ws in
	// production. Empty disables the browser phone.
	SIPWebRTCURL string
	// TURN URLs, username and credential for browser media behind NAT
	// (D-84). Empty URLs mean host ICE only. The credential is handed to
	// signed-in tenant users so their browsers can allocate a relay.
	TURNURLs       []string
	TURNUsername   string
	TURNCredential string

	// SIPPublicHost, SIPPublicPort and SIPPublicTransport are the address
	// devices register to: the installation's public face, which only the
	// installer knows (NAT, DNS, port mapping). An empty host means not
	// configured, and the API says so rather than guessing
	// (pbx-sip-registrar-settings).
	SIPPublicHost      string
	SIPPublicPort      int
	SIPPublicTransport string

	// TrunkProbeInterval is how often every trunk's carrier is checked
	// with SIP OPTIONS (D-74); HLD T-6 sets the default to 10 s. Zero turns
	// the schedule off; a trunk is still checked when created or
	// re-addressed.
	TrunkProbeInterval time.Duration

	// CarrierAlertEmails are installation-level recipients of the BR-08
	// carrier-failure email (D-80), in addition to each tenant's active
	// tenant administrators. Comma-separated; empty is normal.
	CarrierAlertEmails []string

	// PlacementCallerTimeout is how long a click-to-call placement rings
	// the caller's extension before the call ends with caller_no_answer
	// (console-click-to-call D1). It is the ATSAPBX_PLACEMENT_CALLER_TIMEOUT
	// setting, default 30 s.
	PlacementCallerTimeout time.Duration

	// LicenseToken is a signed licence in the compact form
	// domain.SplitToken decodes, supplied so a compose stack, a Helm
	// chart or a CI job can activate an installation without a portal
	// round trip (D-52 §10.5, D-54).
	//
	// It carries a TOKEN, never a mode. There is deliberately no
	// "licensing off" or "dev licensing" setting: verification always
	// runs, and what differs between builds is which keys are trusted,
	// injected at build time and empty by default (D-54). A single
	// configuration value that disabled licensing would defeat D-11,
	// D-13, D-14 and D-53 at once, and would be the first thing found
	// and shared.
	//
	// Empty is normal: an installation with no token is in Setup —
	// administration works, there is no call path — until one is applied
	// here or through the console.
	LicenseToken string

	// LicensingConfirmer names the EntitlementConfirmer the scheduled
	// daily confirmation consults: LICENSING_CONFIRMER, default "local"
	// (licensing-daily-confirmation D3). Any other value fails Load, so a
	// typo never silently runs without confirmation.
	LicensingConfirmer string

	// RecordingLocalDir is the directory the local recording store
	// writes encrypted recordings under: ATSAPBX_RECORDING_LOCAL_DIR,
	// default /var/lib/atsapbx/recordings, the mount point of the
	// API-only atsapbx-recordings compose volume (pbx-voicemail design
	// D11). The engine never mounts it.
	RecordingLocalDir string

	// MediaSigningKeyHex is the hex-encoded 32+ byte secret sealing and
	// signing /media/rec/{token} playback URLs: ATSAPBX_MEDIA_SIGNING_KEY
	// (pbx-voicemail design D5, task 4.2).
	MediaSigningKeyHex string
}

// Load reads configuration from environment variables, applying sane
// defaults for local development. It returns an error if a required
// value is missing or malformed.
func Load() (Config, error) {
	env := &envReader{}
	cfg := Config{
		HTTPAddr:           env.get("HTTP_ADDR", ":8080"),
		LogLevel:           env.get("LOG_LEVEL", "info"),
		ARIURL:             env.get("ARI_URL", "http://asterisk:8088/ari"),
		ARIUsername:        env.get("ARI_USERNAME", "voipapp"),
		ARIPassword:        env.get("ARI_PASSWORD", ""),
		ARIAppName:         env.get("ARI_APP_NAME", "voip-app"),
		AMIAddr:            env.get("AMI_ADDR", "asterisk:5038"),
		AMIUsername:        env.get("AMI_USERNAME", "voipapp"),
		AMIPassword:        env.get("AMI_PASSWORD", ""),
		DatabaseURL:        env.get("DATABASE_URL", ""),
		DatabaseWorkerURL:  env.get("DATABASE_WORKER_URL", ""),
		NATSURL:            env.get("NATS_URL", ""),
		OpenBaoAgentSocket: env.get("OPENBAO_AGENT_SOCKET", ""),
		JWTPrivateKeyHex:   env.get("ATSAPBX_JWT_KEY", ""),
		// "asterisk" is PJSIP's own default realm, so the default here
		// matches an unconfigured engine rather than silently disagreeing
		// with one.
		SIPRealm:              env.get("SIP_REALM", "asterisk"),
		SIPTransport:          env.get("SIP_TRANSPORT", "transport-udp"),
		SIPWebRTCTransport:    env.get("SIP_WEBRTC_TRANSPORT", "transport-wss"),
		SIPWebRTCURL:          env.get("SIP_WEBRTC_URL", ""),
		TURNURLs:              splitList(env.get("TURN_URLS", "")),
		TURNUsername:          env.get("TURN_USERNAME", ""),
		TURNCredential:        env.get("TURN_CREDENTIAL", ""),
		SIPPublicHost:         env.get("SIP_PUBLIC_HOST", ""),
		SIPPublicTransport:    env.get("SIP_PUBLIC_TRANSPORT", "udp"),
		LicenseToken:          env.get("ATSAPBX_LICENSE_TOKEN", ""),
		JWTPreviousKeysHex:    env.get("ATSAPBX_JWT_PREVIOUS_KEYS", ""),
		ConsoleURL:            env.get("ATSAPBX_CONSOLE_URL", "http://localhost:8080"),
		GoogleOIDCClientID:    env.get("GOOGLE_OIDC_CLIENT_ID", ""),
		GoogleOIDCRedirectURL: env.get("GOOGLE_OIDC_REDIRECT_URL", ""),
		GoogleOIDCIssuer:      env.get("GOOGLE_OIDC_ISSUER", "https://accounts.google.com"),
		SMTPAddr:              env.get("ATSAPBX_SMTP_ADDR", ""),
		SMTPFrom:              env.get("ATSAPBX_SMTP_FROM", "AtsaPBX <no-reply@localhost>"),
		SMTPUser:              env.get("ATSAPBX_SMTP_USER", ""),
		SMTPPassword:          env.get("ATSAPBX_SMTP_PASSWORD", ""),
		SMTPInsecure:          env.get("ATSAPBX_SMTP_INSECURE", "") == "true",
		CookieInsecure:        env.get("ATSAPBX_COOKIE_INSECURE", "") == "true",
		TrustedProxies:        env.get("ATSAPBX_TRUSTED_PROXIES", ""),
		RecordingLocalDir:     env.get("ATSAPBX_RECORDING_LOCAL_DIR", "/var/lib/atsapbx/recordings"),
		MediaSigningKeyHex:    env.get("ATSAPBX_MEDIA_SIGNING_KEY", ""),
	}
	cfg.GoogleOIDCClientSecret, cfg.GoogleOIDCClientSecretFile = env.reloadable("GOOGLE_OIDC_CLIENT_SECRET")
	// A refused *_FILE variable is reported before any "is required", so
	// an operator sees the real cause (a missing Agent file), not its echo.
	if env.err != nil {
		return Config{}, env.err
	}
	if err := cfg.loadDatabasePasswords(); err != nil {
		return Config{}, err
	}

	if cfg.ARIPassword == "" {
		return cfg, fmt.Errorf("ARI_PASSWORD is required")
	}
	if cfg.AMIPassword == "" {
		return cfg, fmt.Errorf("AMI_PASSWORD is required")
	}
	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("DATABASE_URL is required")
	}
	if cfg.DatabaseWorkerURL == "" {
		return cfg, fmt.Errorf("DATABASE_WORKER_URL is required")
	}
	if cfg.NATSURL == "" {
		return cfg, fmt.Errorf("NATS_URL is required")
	}
	if cfg.JWTPrivateKeyHex == "" {
		return cfg, fmt.Errorf("ATSAPBX_JWT_KEY is required")
	}
	if cfg.MediaSigningKeyHex != "" {
		if _, err := cfg.MediaSigningKey(); err != nil {
			return cfg, err
		}
	}
	if err := cfg.loadSIPPublic(env); err != nil {
		return cfg, err
	}
	if cfg.SIPWebRTCURL != "" {
		u, err := url.Parse(cfg.SIPWebRTCURL)
		if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
			return cfg, fmt.Errorf("SIP_WEBRTC_URL must be a ws:// or wss:// URL with a host")
		}
	}
	interval, err := time.ParseDuration(env.get("ATSAPBX_TRUNK_PROBE_INTERVAL", "10s"))
	if err != nil || interval < 0 || (interval > 0 && interval < 5*time.Second) {
		return cfg, fmt.Errorf("ATSAPBX_TRUNK_PROBE_INTERVAL must be a duration of 5s or more, or 0 to turn scheduled checks off")
	}
	cfg.TrunkProbeInterval = interval

	callerTimeout, err := time.ParseDuration(env.get("ATSAPBX_PLACEMENT_CALLER_TIMEOUT", "30s"))
	if err != nil || callerTimeout <= 0 {
		return cfg, fmt.Errorf("ATSAPBX_PLACEMENT_CALLER_TIMEOUT must be a positive duration")
	}
	cfg.PlacementCallerTimeout = callerTimeout

	cfg.LicensingConfirmer = env.get("LICENSING_CONFIRMER", "local")
	if cfg.LicensingConfirmer != "local" {
		return cfg, fmt.Errorf("LICENSING_CONFIRMER %q is not supported; accepted values: local", cfg.LicensingConfirmer)
	}

	if raw := env.get("ATSAPBX_CARRIER_ALERT_EMAILS", ""); raw != "" {
		for _, address := range strings.Split(raw, ",") {
			if address = strings.TrimSpace(address); address != "" {
				cfg.CarrierAlertEmails = append(cfg.CarrierAlertEmails, address)
			}
		}
	}
	if env.err != nil {
		return Config{}, env.err
	}

	return cfg, nil
}

// loadDatabasePasswords composes DatabaseURL and DatabaseWorkerURL with the
// passwords read from DATABASE_PASSWORD_FILE and
// DATABASE_WORKER_PASSWORD_FILE when those are set (prod-readiness D14.4:
// OpenBao's Agent renders each role's current password to a file and the
// URLs carry none). The paths are kept on Config so the pool can re-read a
// rotated password for each new connection (task 2.6).
func (c *Config) loadDatabasePasswords() error {
	var err error
	c.DatabasePasswordFile = getEnv("DATABASE_PASSWORD_FILE", "")
	if c.DatabaseURL, err = withPasswordFile(c.DatabaseURL, "DATABASE_URL", c.DatabasePasswordFile, "DATABASE_PASSWORD_FILE"); err != nil {
		return err
	}
	c.DatabaseWorkerPasswordFile = getEnv("DATABASE_WORKER_PASSWORD_FILE", "")
	c.DatabaseWorkerURL, err = withPasswordFile(c.DatabaseWorkerURL, "DATABASE_WORKER_URL", c.DatabaseWorkerPasswordFile, "DATABASE_WORKER_PASSWORD_FILE")
	return err
}

// withPasswordFile returns dsn with the password read from path set on its
// user. An empty path leaves dsn as it is. The URL must be a postgres://
// URL with a user and no password of its own: two sources for one
// password are refused, as for every *_FILE variable. Errors name the
// variables, never the URL (it may hold a password) or the file content.
func withPasswordFile(dsn, dsnVar, path, fileVar string) (string, error) {
	if path == "" {
		return dsn, nil
	}
	if dsn == "" {
		// The "is required" check reports the missing URL.
		return dsn, nil
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil || u.User.Username() == "" {
		return "", fmt.Errorf("%s must be a postgres:// URL with a user when %s is set", dsnVar, fileVar)
	}
	if _, has := u.User.Password(); has {
		return "", fmt.Errorf("%s holds a password and %s is set: use one, not both", dsnVar, fileVar)
	}
	password, err := readSecretFile(fileVar, path)
	if err != nil {
		return "", err
	}
	if password == "" {
		return "", fmt.Errorf("%s names an empty file", fileVar)
	}
	u.User = url.UserPassword(u.User.Username(), password)
	return u.String(), nil
}

// maxSecretFileBytes bounds a *_FILE read: every secret is far smaller,
// and a wrong path (a log, a device) must not be read whole.
const maxSecretFileBytes = 64 << 10

// envReader reads configuration values with the <NAME>_FILE convention
// (prod-readiness D14.5): when NAME_FILE is set, NAME's value is the
// content of that file, minus one trailing newline. Setting both NAME and
// NAME_FILE is refused, so a stale plain value can never shadow, or be
// shadowed by, the file the secrets manager renders. An empty value is
// unset, as getEnv. The first refusal is kept in err and the reader
// returns the fallback from then on; Load checks err before using values.
type envReader struct {
	err error
}

func (r *envReader) get(key, fallback string) string {
	if r.err != nil {
		return fallback
	}
	fileVar := key + "_FILE"
	path := getEnv(fileVar, "")
	if path == "" {
		return getEnv(key, fallback)
	}
	if getEnv(key, "") != "" {
		r.err = fmt.Errorf("%s and %s are both set: use one, not both", key, fileVar)
		return fallback
	}
	v, err := readSecretFile(fileVar, path)
	if err != nil {
		r.err = err
		return fallback
	}
	if v == "" {
		return fallback
	}
	return v
}

// reloadable is get for a secret its consumer re-reads on use: with
// NAME_FILE set it returns the path and no value, and the file need not
// exist yet (the Agent may render it after the app starts). Setting both
// NAME and NAME_FILE is refused, as for get.
func (r *envReader) reloadable(key string) (value, path string) {
	if r.err != nil {
		return "", ""
	}
	fileVar := key + "_FILE"
	path = getEnv(fileVar, "")
	if path == "" {
		return getEnv(key, ""), ""
	}
	if getEnv(key, "") != "" {
		r.err = fmt.Errorf("%s and %s are both set: use one, not both", key, fileVar)
		return "", ""
	}
	return "", path
}

// readSecretFile reads a *_FILE value. The error names the variable and
// the path, never any of the file's content.
func readSecretFile(fileVar, path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the path is the operator's own *_FILE setting.
	if err != nil {
		return "", fmt.Errorf("%s: %w", fileVar, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxSecretFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("%s: cannot read %s", fileVar, path)
	}
	if len(b) > maxSecretFileBytes {
		return "", fmt.Errorf("%s: %s is larger than %d bytes", fileVar, path, maxSecretFileBytes)
	}
	s := strings.TrimSuffix(string(b), "\n")
	return strings.TrimSuffix(s, "\r"), nil
}

// loadSIPPublic reads and checks the public registrar settings. A bad
// value fails startup, where it is cheap to see, rather than at a phone.
func (c *Config) loadSIPPublic(env *envReader) error {
	port, err := strconv.Atoi(env.get("SIP_PUBLIC_PORT", "5060"))
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("SIP_PUBLIC_PORT must be a port number 1-65535")
	}
	c.SIPPublicPort = port
	switch c.SIPPublicTransport {
	case "udp", "tcp", "tls":
	default:
		return fmt.Errorf("SIP_PUBLIC_TRANSPORT must be udp, tcp or tls")
	}
	if c.SIPPublicHost != "" {
		// The same rule as trunk hosts: a hostname or an IP address, with
		// no scheme, port or user part (LLD-03 §10.5).
		if err := pbxdomain.ValidateHostSyntax(c.SIPPublicHost); err != nil {
			return fmt.Errorf("SIP_PUBLIC_HOST must be a hostname or an IP address, with no scheme or port")
		}
	}
	return nil
}

// splitList reads a comma-separated environment value, trimming blanks.
func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func getEnv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

// devMediaSigningKeyHex is the public development literal in .env.example.
// Refused outside dev (CookieInsecure=false) so staging/production can never
// accept tokens forged with the repository's example key (design D5).
const devMediaSigningKeyHex = "ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd"

// MediaSigningKey decodes ATSAPBX_MEDIA_SIGNING_KEY (hex, at least 32 bytes)
// used to seal and authenticate /media/rec/{token} URLs (pbx-voicemail D5).
func (c Config) MediaSigningKey() ([]byte, error) {
	trimmed := strings.TrimSpace(c.MediaSigningKeyHex)
	if trimmed == "" {
		return nil, fmt.Errorf("ATSAPBX_MEDIA_SIGNING_KEY is required")
	}
	if strings.EqualFold(trimmed, devMediaSigningKeyHex) && !c.CookieInsecure {
		return nil, fmt.Errorf("ATSAPBX_MEDIA_SIGNING_KEY must not use the development example key outside dev")
	}
	raw, err := hex.DecodeString(trimmed)
	if err != nil || len(raw) < 32 {
		return nil, fmt.Errorf("ATSAPBX_MEDIA_SIGNING_KEY must be hex-encoded and at least 32 bytes")
	}
	return raw, nil
}
