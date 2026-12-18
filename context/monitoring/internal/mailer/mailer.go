package mailer

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab/rackview/internal/config"
)

// Mailer delivers the two messages the auth flow needs. Implementations must
// not log raw codes outside log mode.
type Mailer interface {
	SendLoginCode(ctx context.Context, to, loginID, code string, expiresMinutes int) error
	NotifyRegistration(ctx context.Context, email string, admins []string) error
}

func New(cfg config.Config, logger *slog.Logger) (Mailer, error) {
	publicURL := strings.TrimRight(cfg.PublicURL.String(), "/")

	if cfg.MailMode == "smtp" {
		return newSMTP(cfg.SMTPURL, cfg.MailFrom, publicURL)
	}
	return &logMailer{
		logger:    logger,
		publicURL: publicURL,
		file:      cfg.MailLogFile,
	}, nil
}

// logMailer is the development and first-boot transport. Nobody can sign in
// unless they can read the process log or the optional file, so it is safe for
// a smoke test but must not be the production path.
type logMailer struct {
	logger    *slog.Logger
	publicURL string
	file      string
	mu        sync.Mutex
}

func (m *logMailer) SendLoginCode(_ context.Context, to, loginID, code string, expiresMinutes int) error {
	link := fmt.Sprintf("%s/auth/confirm?c=%s", m.publicURL, url.QueryEscape(code))
	body := strings.Join([]string{
		"Someone asked to sign in to the homelab monitoring page with this address.",
		"",
		fmt.Sprintf("Login ID: %s", loginID),
		"",
		"Open this link to confirm the sign-in request:",
		link,
		"",
		fmt.Sprintf("The link expires in %d minutes and works once.", expiresMinutes),
		"If you did not ask to sign in, ignore this message.",
	}, "\n")
	return m.deliver([]string{to}, "Sign in to homelab monitoring", body)
}

func (m *logMailer) NotifyRegistration(_ context.Context, email string, admins []string) error {
	if len(admins) == 0 {
		return nil
	}
	body := strings.Join([]string{
		fmt.Sprintf("%s asked for access to the monitoring page.", email),
		"",
		fmt.Sprintf("Approve or reject the request at %s/settings", m.publicURL),
		"Approval only adds the address to the allowlist; it does not sign anyone in.",
	}, "\n")
	return m.deliver(admins, "Monitoring access request", body)
}

func (m *logMailer) deliver(to []string, subject, body string) error {
	recipients := strings.Join(to, ", ")
	m.logger.Info("mail message", "to", recipients, "subject", subject, "body", body)

	if m.file == "" {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	file, err := os.OpenFile(m.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open mail log: %w", err)
	}
	defer file.Close()
	_ = file.Chmod(0o600)

	_, err = fmt.Fprintf(file, "%s [mail:log] to=%s subject=%s\n%s\n",
		time.Now().UTC().Format(time.RFC3339), recipients, subject, body)
	return err
}

type smtpMailer struct {
	scheme       string
	addr         string
	host         string
	user         string
	password     string
	from         string
	envelopeFrom string
	publicURL    string
}

func newSMTP(rawURL, from, publicURL string) (*smtpMailer, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse MONITORING_SMTP_URL: %w", err)
	}
	if parsed.Scheme != "smtp" && parsed.Scheme != "smtps" {
		return nil, fmt.Errorf("MONITORING_SMTP_URL must use smtp or smtps")
	}

	host := parsed.Hostname()
	if host == "" {
		return nil, fmt.Errorf("MONITORING_SMTP_URL is missing a host")
	}

	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "smtps" {
			port = "465"
		} else {
			port = "587"
		}
	}
	if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
		return nil, fmt.Errorf("MONITORING_SMTP_URL has an invalid port")
	}

	headerFrom := from
	envelopeFrom := from
	if fromAddress, parseErr := mail.ParseAddress(from); parseErr != nil {
		return nil, fmt.Errorf("parse MONITORING_MAIL_FROM: %w", parseErr)
	} else {
		headerFrom = fromAddress.String()
		envelopeFrom = fromAddress.Address
	}

	mailer := &smtpMailer{
		scheme:       parsed.Scheme,
		addr:         net.JoinHostPort(host, port),
		host:         host,
		from:         headerFrom,
		envelopeFrom: envelopeFrom,
		publicURL:    publicURL,
	}
	if parsed.User != nil {
		mailer.user = parsed.User.Username()
		mailer.password, _ = parsed.User.Password()
	}
	return mailer, nil
}

func (m *smtpMailer) SendLoginCode(ctx context.Context, to, loginID, code string, expiresMinutes int) error {
	link := fmt.Sprintf("%s/auth/confirm?c=%s", m.publicURL, url.QueryEscape(code))
	body := strings.Join([]string{
		"Someone asked to sign in to the homelab monitoring page with this address.",
		"",
		fmt.Sprintf("Login ID: %s", loginID),
		"",
		"Open this link to confirm the sign-in request:",
		link,
		"",
		fmt.Sprintf("The link expires in %d minutes and works once.", expiresMinutes),
		"If you did not ask to sign in, ignore this message.",
	}, "\n")
	return m.send(ctx, []string{to}, "Sign in to homelab monitoring", body)
}

func (m *smtpMailer) NotifyRegistration(ctx context.Context, email string, admins []string) error {
	if len(admins) == 0 {
		return nil
	}
	body := strings.Join([]string{
		fmt.Sprintf("%s asked for access to the monitoring page.", email),
		"",
		fmt.Sprintf("Approve or reject the request at %s/settings", m.publicURL),
		"Approval only adds the address to the allowlist; it does not sign anyone in.",
	}, "\n")
	return m.send(ctx, admins, "Monitoring access request", body)
}

func (m *smtpMailer) send(ctx context.Context, to []string, subject, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsConfig := &tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12}

	var (
		conn net.Conn
		err  error
	)
	if m.scheme == "smtps" {
		conn, err = tls.DialWithDialer(dialer, "tcp", m.addr, tlsConfig)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", m.addr)
	}
	if err != nil {
		return fmt.Errorf("connect to smtp relay: %w", err)
	}
	defer conn.Close()

	// Applies to the STARTTLS-wrapped connection as well; the deadline lives on
	// the underlying socket.
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	client, err := smtp.NewClient(conn, m.host)
	if err != nil {
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer client.Close()

	if m.scheme == "smtp" {
		startTLS := false
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsConfig); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
			startTLS = true
		}
		// A live sign-in link must not cross a network in clear text. Only a
		// local relay may skip STARTTLS.
		if !startTLS && !isLoopbackHost(m.host) {
			return fmt.Errorf("smtp relay does not offer STARTTLS")
		}
	}

	if m.user != "" {
		auth := smtp.PlainAuth("", m.user, m.password, m.host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := client.Mail(m.envelopeFrom); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	for _, recipient := range to {
		if err := client.Rcpt(recipient); err != nil {
			return fmt.Errorf("smtp RCPT TO: %w", err)
		}
	}

	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := writer.Write([]byte(buildMessage(m.from, to, subject, body))); err != nil {
		writer.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("smtp finish message: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("smtp quit: %w", err)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func buildMessage(from string, to []string, subject, body string) string {
	var message strings.Builder
	message.WriteString("From: " + from + "\r\n")
	message.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	message.WriteString("Subject: " + subject + "\r\n")
	message.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	message.WriteString("MIME-Version: 1.0\r\n")
	message.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	message.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	message.WriteString("\r\n")

	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	message.WriteString(strings.ReplaceAll(normalized, "\n", "\r\n"))
	message.WriteString("\r\n")
	return message.String()
}
