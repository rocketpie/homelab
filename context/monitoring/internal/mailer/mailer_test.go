package mailer

import (
	"strings"
	"testing"
)

func TestSMTPURLParsingAndDefaults(t *testing.T) {
	mailer, err := newSMTP("smtp://user:secret@relay.example", "monitoring@example.com", "https://status.example")
	if err != nil {
		t.Fatalf("parse smtp URL: %v", err)
	}
	if mailer.scheme != "smtp" || mailer.addr != "relay.example:587" {
		t.Fatalf("unexpected transport: %+v", mailer)
	}
	if mailer.user != "user" || mailer.password != "secret" {
		t.Fatalf("credentials not parsed: %+v", mailer)
	}

	implicit, err := newSMTP("smtps://relay.example", "monitoring@example.com", "https://status.example")
	if err != nil {
		t.Fatalf("parse smtps URL: %v", err)
	}
	if implicit.addr != "relay.example:465" {
		t.Fatalf("implicit TLS default port: %s", implicit.addr)
	}

	named, err := newSMTP("smtps://relay.example", "Homelab Monitoring <monitoring@example.com>", "https://status.example")
	if err != nil {
		t.Fatalf("parse named from: %v", err)
	}
	if named.envelopeFrom != "monitoring@example.com" {
		t.Fatalf("envelope sender should be the bare address: %s", named.envelopeFrom)
	}
	if named.from != `"Homelab Monitoring" <monitoring@example.com>` {
		t.Fatalf("unexpected header sender: %s", named.from)
	}
}

func TestSMTPURLRejectsUnsupportedTransports(t *testing.T) {
	for _, raw := range []string{"http://relay.example", "smtp://", "smtp://relay.example:notaport"} {
		if _, err := newSMTP(raw, "monitoring@example.com", "https://status.example"); err == nil {
			t.Fatalf("expected an error for %q", raw)
		}
	}
	if _, err := newSMTP("smtps://relay.example", "not an address", "https://status.example"); err == nil {
		t.Fatal("expected an error for an invalid sender")
	}
}

func TestBuildMessageUsesCRLFAndEndsWithBlankLine(t *testing.T) {
	message := buildMessage("monitoring@example.com", []string{"a@example.com", "b@example.com"},
		"Subject", "line one\nline two")
	if !strings.HasSuffix(message, "\r\n") {
		t.Fatal("message does not end with CRLF")
	}
	if strings.Contains(strings.ReplaceAll(message, "\r\n", ""), "\n") {
		t.Fatal("message contains a bare newline")
	}
	if !strings.Contains(message, "To: a@example.com, b@example.com\r\n") {
		t.Fatalf("unexpected recipients: %s", message)
	}
}
