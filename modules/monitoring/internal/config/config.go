package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	DefaultPort      = 3002
	DefaultPublicURL = "http://127.0.0.1:3002"
)

// Config is the full environment contract. Secrets never live in the database
// or the repository, only in the appliance environment file.
type Config struct {
	Host string
	Port int

	PublicURL  *url.URL
	TrustProxy bool

	DataDir     string
	DBPath      string
	SnapshotDir string
	BackupsURL  string

	KumaURL      string
	KumaAPIKey   string
	KumaUsername string

	CookieName   string
	CookieSecure bool

	SessionDays    int
	PendingMinutes int
	ConfirmMinutes int

	MailMode    string
	SMTPURL     string
	MailFrom    string
	MailLogFile string

	BootstrapAdminEmails []string
}

// Load validates the environment before any listener or database is opened.
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	publicURL := strings.TrimRight(valueOr(getenv, "MONITORING_PUBLIC_URL", DefaultPublicURL), "/")
	parsedURL, err := url.Parse(publicURL)
	if err != nil || parsedURL.Scheme == "" || parsedURL.Host == "" {
		return Config{}, fmt.Errorf("MONITORING_PUBLIC_URL must be an absolute URL")
	}
	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return Config{}, fmt.Errorf("MONITORING_PUBLIC_URL must use http or https")
	}

	port, err := positiveInt(getenv("MONITORING_PORT"), DefaultPort)
	if err != nil || port > 65535 {
		return Config{}, fmt.Errorf("MONITORING_PORT must be a valid TCP port")
	}

	mailMode := valueOr(getenv, "MONITORING_MAIL_MODE", "log")
	if mailMode != "log" && mailMode != "smtp" {
		return Config{}, fmt.Errorf("MONITORING_MAIL_MODE must be log or smtp")
	}
	smtpURL := getenv("MONITORING_SMTP_URL")
	if mailMode == "smtp" && smtpURL == "" {
		return Config{}, fmt.Errorf("MONITORING_MAIL_MODE=smtp requires MONITORING_SMTP_URL")
	}

	dataDir := valueOr(getenv, "MONITORING_DATA_DIR", "/data")

	kumaURL := valueOr(getenv, "MONITORING_KUMA_URL", "http://127.0.0.1:3001")
	parsedKumaURL, err := url.Parse(kumaURL)
	if err != nil || parsedKumaURL.Scheme == "" || parsedKumaURL.Host == "" {
		return Config{}, fmt.Errorf("MONITORING_KUMA_URL must be an absolute URL")
	}
	if parsedKumaURL.Scheme != "http" && parsedKumaURL.Scheme != "https" {
		return Config{}, fmt.Errorf("MONITORING_KUMA_URL must use http or https")
	}

	backupsURL := strings.TrimSpace(getenv("MONITORING_BACKUPS_URL"))
	if backupsURL != "" {
		parsedBackupsURL, err := url.Parse(backupsURL)
		if err != nil || parsedBackupsURL.Scheme == "" || parsedBackupsURL.Host == "" {
			return Config{}, fmt.Errorf("MONITORING_BACKUPS_URL must be an absolute URL")
		}
		if parsedBackupsURL.Scheme != "http" && parsedBackupsURL.Scheme != "https" {
			return Config{}, fmt.Errorf("MONITORING_BACKUPS_URL must use http or https")
		}
	}

	sessionDays, err := positiveInt(getenv("MONITORING_SESSION_DAYS"), 30)
	if err != nil {
		return Config{}, fmt.Errorf("MONITORING_SESSION_DAYS must be a positive integer")
	}
	pendingMinutes, err := positiveInt(getenv("MONITORING_PENDING_MINUTES"), 60)
	if err != nil {
		return Config{}, fmt.Errorf("MONITORING_PENDING_MINUTES must be a positive integer")
	}
	confirmMinutes, err := positiveInt(getenv("MONITORING_CONFIRM_MINUTES"), 15)
	if err != nil {
		return Config{}, fmt.Errorf("MONITORING_CONFIRM_MINUTES must be a positive integer")
	}

	return Config{
		Host:         valueOr(getenv, "MONITORING_HOST", "127.0.0.1"),
		Port:         port,
		PublicURL:    parsedURL,
		TrustProxy:   isTrue(getenv("MONITORING_TRUST_PROXY")),
		DataDir:      dataDir,
		DBPath:       valueOr(getenv, "MONITORING_DB_PATH", dataDir+"/app.db"),
		SnapshotDir:  valueOr(getenv, "MONITORING_SNAPSHOT_DIR", dataDir+"/snapshots"),
		BackupsURL:   backupsURL,
		KumaURL:      strings.TrimRight(kumaURL, "/"),
		KumaAPIKey:   getenv("MONITORING_KUMA_API_KEY"),
		KumaUsername: valueOr(getenv, "MONITORING_KUMA_USERNAME", "api"),
		CookieName:   "monitoring_session",
		CookieSecure: parsedURL.Scheme == "https",
		SessionDays:  sessionDays,

		PendingMinutes: pendingMinutes,
		ConfirmMinutes: confirmMinutes,
		MailMode:       mailMode,
		SMTPURL:        smtpURL,
		MailFrom:       valueOr(getenv, "MONITORING_MAIL_FROM", "monitoring@localhost"),
		MailLogFile:    getenv("MONITORING_MAIL_LOG_FILE"),
		BootstrapAdminEmails: splitList(
			getenv("MONITORING_BOOTSTRAP_ADMIN_EMAILS"),
		),
	}, nil
}

func valueOr(getenv func(string) string, name, fallback string) string {
	if value := getenv(name); value != "" {
		return value
	}
	return fallback
}

func positiveInt(value string, fallback int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("not a positive integer")
	}
	return parsed, nil
}

func isTrue(value string) bool {
	switch strings.ToLower(value) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func splitList(value string) []string {
	var result []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}
