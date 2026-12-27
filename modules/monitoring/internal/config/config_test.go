package config

import "testing"

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestDefaultsKeepListenerLoopbackOnly(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if cfg.Host != "127.0.0.1" || cfg.Port != 3002 {
		t.Fatalf("unexpected listener: %s:%d", cfg.Host, cfg.Port)
	}
	if cfg.MailMode != "log" {
		t.Fatalf("unexpected mail mode: %s", cfg.MailMode)
	}
	if cfg.CookieSecure {
		t.Fatal("default http URL must not set Secure")
	}
	if cfg.DBPath != "/data/app.db" || cfg.SnapshotDir != "/data/snapshots" {
		t.Fatalf("unexpected data paths: %s %s", cfg.DBPath, cfg.SnapshotDir)
	}
	if cfg.KumaURL != "http://127.0.0.1:3001" || cfg.KumaUsername != "api" {
		t.Fatalf("unexpected kuma defaults: %s %s", cfg.KumaURL, cfg.KumaUsername)
	}
}

func TestHTTPSPublicURLSetsSecureCookie(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"MONITORING_PUBLIC_URL": "https://status.example/",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.CookieSecure {
		t.Fatal("https public URL should set Secure")
	}
	if cfg.PublicURL.String() != "https://status.example" {
		t.Fatalf("trailing slash was not trimmed: %s", cfg.PublicURL)
	}
}

func TestBootstrapEmailsAreSplit(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"MONITORING_BOOTSTRAP_ADMIN_EMAILS": "a@example.com, b@example.com ,",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.BootstrapAdminEmails) != 2 || cfg.BootstrapAdminEmails[0] != "a@example.com" ||
		cfg.BootstrapAdminEmails[1] != "b@example.com" {
		t.Fatalf("unexpected bootstrap list: %#v", cfg.BootstrapAdminEmails)
	}
}

func TestInvalidSettingsFailAtStartup(t *testing.T) {
	cases := []map[string]string{
		{"MONITORING_MAIL_MODE": "smtp"},
		{"MONITORING_MAIL_MODE": "smpt"},
		{"MONITORING_PUBLIC_URL": "not a URL"},
		{"MONITORING_PUBLIC_URL": "ftp://status.example"},
		{"MONITORING_PORT": "70000"},
		{"MONITORING_PORT": "nope"},
		{"MONITORING_SESSION_DAYS": "0"},
		{"MONITORING_KUMA_URL": "not a URL"},
		{"MONITORING_KUMA_URL": "ftp://kuma.example"},
		{"MONITORING_BACKUPS_URL": "not a URL"},
		{"MONITORING_BACKUPS_URL": "ftp://backup.example"},
	}

	for _, values := range cases {
		if _, err := Load(env(values)); err == nil {
			t.Fatalf("expected an error for %#v", values)
		}
	}
}
