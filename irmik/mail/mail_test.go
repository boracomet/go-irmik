package mail

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"strings"
	"testing"
	"time"
)

func TestMemorySender(t *testing.T) {
	m := &Memory{}
	err := m.Send(context.Background(), Message{
		From:    "a@example.com",
		To:      []string{"b@example.com"},
		Subject: "Hi",
		Body:    "hello",
	})
	if err != nil || len(m.Messages) != 1 {
		t.Fatalf("err=%v n=%d", err, len(m.Messages))
	}
}

func TestBuildMessageHTML(t *testing.T) {
	raw, err := buildMessage("a@x.com", Message{
		To:      []string{"b@x.com"},
		Subject: "Sub\nject",
		Body:    "plain",
		HTML:    "<b>hi</b>",
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "\nject") && strings.Contains(s, "Subject: Sub\n") {
		t.Fatal("newline in subject not sanitized")
	}
	if !strings.Contains(s, "multipart/alternative") || !strings.Contains(s, "<b>hi</b>") {
		t.Fatalf("bad mime: %s", s)
	}
}

func TestBuildMessageParsesBack(t *testing.T) {
	body := "Merhaba dünya\n" + strings.Repeat("uzun satır ", 200)
	raw, err := buildMessage("Ayşe <ayse@example.com>", Message{
		To:      []string{"b@example.com", `"Doe, John" <john@example.com>`},
		Subject: "Siparişiniz hazır",
		Body:    body,
		HTML:    "<p>hazır</p>",
		Headers: map[string]string{"reply-to": "x@example.com\r\nBcc: evil@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line of %d bytes; SMTP allows 998", len(line))
		}
	}
	m, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); err != nil || got != "Siparişiniz hazır" {
		t.Errorf("subject = %q, %v", got, err)
	}
	if to, err := m.Header.AddressList("To"); err != nil || len(to) != 2 {
		t.Errorf("to = %v, %v", to, err)
	}
	if m.Header.Get("Bcc") != "" {
		t.Error("a header value added another header")
	}
	if _, err := m.Header.Date(); err != nil {
		t.Errorf("date: %v", err)
	}
	if m.Header.Get("Message-Id") == "" {
		t.Error("no Message-ID")
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	part, err := multipart.NewReader(m.Body, params["boundary"]).NextPart() // decodes quoted-printable
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(part)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(got), "\r\n", "\n") != body {
		t.Errorf("body changed: %.60q", got)
	}
}

func TestBuildMessageRejectsBadAddress(t *testing.T) {
	for _, to := range []string{"", "nobody", "a@x.com\r\nBcc: b@x.com"} {
		if _, err := buildMessage("a@x.com", Message{To: []string{to}}); err == nil {
			t.Errorf("accepted recipient %q", to)
		}
	}
}

// A server that accepts the connection and then says nothing must not hold the
// caller longer than its context allows.
func TestSMTPSendHonoursContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	s := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "a@x.com"})
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := s.Send(ctx, Message{To: []string{"b@x.com"}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Send took %v", d)
	}
}
