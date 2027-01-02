package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The <NAME>_FILE convention (prod-readiness D14.5, task 2.0c): OpenBao's
// Agent renders each secret to a file and the app reads NAME from
// NAME_FILE. These tests pin the contract tasks 2.4 and 2.6 build on.

// writeSecret writes content to a fresh file and returns its path.
func writeSecret(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, []byte(content), 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

const fileSecret = "s3cr3t-from-the-agent-file-0123456789"

// requireNoSecret fails if err's message carries any of the values.
func requireNoSecret(t *testing.T, err error, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(err.Error(), v) {
			t.Errorf("error %q leaks a secret value", err.Error())
		}
	}
}

func TestLoad_FileWinsForAnyVariable(t *testing.T) {
	setRequired(t)
	t.Setenv("ARI_PASSWORD", "")
	t.Setenv("ARI_PASSWORD_FILE", writeSecret(t, fileSecret+"\n"))
	t.Setenv("ATSAPBX_SMTP_PASSWORD_FILE", writeSecret(t, "smtp-pass"))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if cfg.ARIPassword != fileSecret {
		t.Errorf("ARIPassword = %q, want the file content without its newline", cfg.ARIPassword)
	}
	if cfg.SMTPPassword != "smtp-pass" {
		t.Errorf("SMTPPassword = %q, want %q (no newline to trim)", cfg.SMTPPassword, "smtp-pass")
	}
}

func TestLoad_FileTrimsOnlyOneTrailingNewline(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"lf":            {"value\n", "value"},
		"crlf":          {"value\r\n", "value"},
		"two newlines":  {"value\n\n", "value\n"},
		"inner spaces":  {"  value  \n", "  value  "},
		"no newline":    {"value", "value"},
		"leading blank": {"\nvalue", "\nvalue"},
	} {
		t.Run(name, func(t *testing.T) {
			setRequired(t)
			t.Setenv("ATSAPBX_LICENSE_TOKEN_FILE", writeSecret(t, tc.content))
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() returned error: %v", err)
			}
			if cfg.LicenseToken != tc.want {
				t.Errorf("LicenseToken = %q, want %q", cfg.LicenseToken, tc.want)
			}
		})
	}
}

func TestLoad_BothSetIsRefused(t *testing.T) {
	setRequired(t) // ARI_PASSWORD=ari-secret
	t.Setenv("ARI_PASSWORD_FILE", writeSecret(t, fileSecret))

	_, err := Load()
	requireErrorContains(t, err, "ARI_PASSWORD and ARI_PASSWORD_FILE are both set")
	requireNoSecret(t, err, "ari-secret", fileSecret)
}

func TestLoad_EmptyPlainValueWithFileIsNotBoth(t *testing.T) {
	// Compose passes `${X:-}` as an empty variable; empty is unset.
	setRequired(t)
	t.Setenv("ARI_PASSWORD", "")
	t.Setenv("ARI_PASSWORD_FILE", writeSecret(t, fileSecret))
	if _, err := Load(); err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
}

func TestLoad_MissingFileNamesTheVariableNotTheContent(t *testing.T) {
	setRequired(t)
	t.Setenv("ATSAPBX_JWT_KEY", "")
	missing := filepath.Join(t.TempDir(), "absent")
	t.Setenv("ATSAPBX_JWT_KEY_FILE", missing)

	_, err := Load()
	requireErrorContains(t, err, "ATSAPBX_JWT_KEY_FILE")
	requireErrorContains(t, err, missing)
	// The file error, not the "is required" it would otherwise cause.
	if strings.Contains(err.Error(), "is required") {
		t.Errorf("error %q hides the file error behind 'is required'", err)
	}
}

func TestLoad_UnreadableFileIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a 0000 file")
	}
	setRequired(t)
	t.Setenv("AMI_PASSWORD", "")
	path := writeSecret(t, fileSecret)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMI_PASSWORD_FILE", path)

	_, err := Load()
	requireErrorContains(t, err, "AMI_PASSWORD_FILE")
	requireNoSecret(t, err, fileSecret)
}

func TestLoad_DirectoryOrOversizedFileIsRefused(t *testing.T) {
	setRequired(t)
	t.Setenv("ATSAPBX_SMTP_PASSWORD_FILE", t.TempDir())
	_, err := Load()
	requireErrorContains(t, err, "ATSAPBX_SMTP_PASSWORD_FILE")

	big := strings.Repeat("x", maxSecretFileBytes+1)
	t.Setenv("ATSAPBX_SMTP_PASSWORD_FILE", writeSecret(t, big))
	_, err = Load()
	requireErrorContains(t, err, "larger than")
	requireNoSecret(t, err, "xxxx")
}

func TestLoad_EmptyFileIsUnset(t *testing.T) {
	setRequired(t)
	t.Setenv("ARI_PASSWORD", "")
	t.Setenv("ARI_PASSWORD_FILE", writeSecret(t, "\n"))
	_, err := Load()
	requireErrorContains(t, err, "ARI_PASSWORD is required")
}

func TestLoad_DatabasePasswordFilesComposeTheURLs(t *testing.T) {
	setRequired(t)
	appFile := writeSecret(t, "app/p@ss:word\n")
	workerFile := writeSecret(t, "worker-pass\n")
	t.Setenv("DATABASE_URL", "postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable")
	t.Setenv("DATABASE_WORKER_URL", "postgres://atsap_outbox_worker@postgres:5432/atsapbx?sslmode=disable")
	t.Setenv("DATABASE_PASSWORD_FILE", appFile)
	t.Setenv("DATABASE_WORKER_PASSWORD_FILE", workerFile)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	// The password is percent-encoded into the URL's user info.
	if want := "postgres://atsapbx_app:app%2Fp%40ss%3Aword@postgres:5432/atsapbx?sslmode=disable"; cfg.DatabaseURL != want {
		t.Errorf("DatabaseURL = %q, want %q", cfg.DatabaseURL, want)
	}
	if want := "postgres://atsap_outbox_worker:worker-pass@postgres:5432/atsapbx?sslmode=disable"; cfg.DatabaseWorkerURL != want {
		t.Errorf("DatabaseWorkerURL = %q, want %q", cfg.DatabaseWorkerURL, want)
	}
	if cfg.DatabasePasswordFile != appFile || cfg.DatabaseWorkerPasswordFile != workerFile {
		t.Errorf("password file paths not kept: %q, %q", cfg.DatabasePasswordFile, cfg.DatabaseWorkerPasswordFile)
	}
}

func TestLoad_DatabasePasswordFileRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		url, content, wantErr string
		missing               bool
	}{
		"url already has a password": {
			url: "postgres://atsapbx_app:pw@postgres/atsapbx", content: fileSecret,
			wantErr: "DATABASE_URL holds a password and DATABASE_PASSWORD_FILE is set",
		},
		"keyword dsn": {
			url: "host=postgres user=atsapbx_app dbname=atsapbx", content: fileSecret,
			wantErr: "DATABASE_URL must be a postgres:// URL with a user",
		},
		"no user": {
			url: "postgres://postgres/atsapbx", content: fileSecret,
			wantErr: "DATABASE_URL must be a postgres:// URL with a user",
		},
		"empty file": {
			url: "postgres://atsapbx_app@postgres/atsapbx", content: "\n",
			wantErr: "DATABASE_PASSWORD_FILE names an empty file",
		},
		"missing file": {
			url: "postgres://atsapbx_app@postgres/atsapbx", missing: true,
			wantErr: "DATABASE_PASSWORD_FILE",
		},
	} {
		t.Run(name, func(t *testing.T) {
			setRequired(t)
			t.Setenv("DATABASE_URL", tc.url)
			path := filepath.Join(t.TempDir(), "absent")
			if !tc.missing {
				path = writeSecret(t, tc.content)
			}
			t.Setenv("DATABASE_PASSWORD_FILE", path)

			_, err := Load()
			requireErrorContains(t, err, tc.wantErr)
			requireNoSecret(t, err, fileSecret, ":pw@")
		})
	}
}

func TestLoad_WorkerPasswordFileRefusesAURLWithAPassword(t *testing.T) {
	setRequired(t) // DATABASE_WORKER_URL carries "pw"
	t.Setenv("DATABASE_WORKER_PASSWORD_FILE", writeSecret(t, fileSecret))
	_, err := Load()
	requireErrorContains(t, err, "DATABASE_WORKER_URL holds a password and DATABASE_WORKER_PASSWORD_FILE is set")
	requireNoSecret(t, err, fileSecret, ":pw@")
}

func TestLoad_FileRefusalReturnsNoPartialConfig(t *testing.T) {
	setRequired(t)
	t.Setenv("ATSAPBX_SMTP_PASSWORD_FILE", filepath.Join(t.TempDir(), "absent"))
	cfg, err := Load()
	if err == nil {
		t.Fatal("Load() expected an error")
	}
	if cfg.ARIPassword != "" || cfg.JWTPrivateKeyHex != "" {
		t.Error("Load() returned secrets alongside a refusal")
	}
}

// The Google client secret is re-read on use (fix/identity-mail-secret-gaps):
// with GOOGLE_OIDC_CLIENT_SECRET_FILE set, Load records the path and does
// not need the file to exist yet, since the Agent may render it after the
// app starts.
func TestLoad_GoogleSecretFileIsReloadableAndMayAppearLater(t *testing.T) {
	setRequired(t)
	missing := filepath.Join(t.TempDir(), "google_oidc_client_secret")
	t.Setenv("GOOGLE_OIDC_CLIENT_SECRET_FILE", missing)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() with a not-yet-rendered secret file returned error: %v", err)
	}
	if cfg.GoogleOIDCClientSecretFile != missing {
		t.Errorf("GoogleOIDCClientSecretFile = %q, want %q", cfg.GoogleOIDCClientSecretFile, missing)
	}
	if cfg.GoogleOIDCClientSecret != "" {
		t.Errorf("GoogleOIDCClientSecret = %q, want empty: the client reads the file", cfg.GoogleOIDCClientSecret)
	}
}

func TestLoad_GoogleSecretPlainAndFileBothSetIsRefused(t *testing.T) {
	setRequired(t)
	t.Setenv("GOOGLE_OIDC_CLIENT_SECRET", fileSecret)
	t.Setenv("GOOGLE_OIDC_CLIENT_SECRET_FILE", writeSecret(t, "other"))
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "GOOGLE_OIDC_CLIENT_SECRET and GOOGLE_OIDC_CLIENT_SECRET_FILE are both set") {
		t.Fatalf("Load() error = %v, want both-set refusal", err)
	}
	requireNoSecret(t, err, fileSecret, "other")
}

func TestLoad_GoogleSecretPlainValueStillWorks(t *testing.T) {
	setRequired(t)
	t.Setenv("GOOGLE_OIDC_CLIENT_SECRET", "plain-google-secret")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() returned error: %v", err)
	}
	if cfg.GoogleOIDCClientSecret != "plain-google-secret" || cfg.GoogleOIDCClientSecretFile != "" {
		t.Errorf("secret = %q, file = %q; want the plain value and no file", cfg.GoogleOIDCClientSecret, cfg.GoogleOIDCClientSecretFile)
	}
}
