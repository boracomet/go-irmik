// Package mail defines a small email Sender interface with a net/smtp implementation.
//
// Opt-in: import only when sending mail. No SMTP client is started by irmik.New.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Message is a simple outbound email.
type Message struct {
	From    string
	To      []string
	Subject string
	// Body is plain text by default.
	Body string
	// HTML, when set, is sent as multipart/alternative alongside Body.
	HTML string
	// Headers are extra RFC 5322 headers (e.g. "Reply-To").
	Headers map[string]string
}

// Sender sends email.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// SMTPConfig configures net/smtp delivery.
type SMTPConfig struct {
	Host     string // e.g. smtp.example.com
	Port     int    // default 587
	Username string
	Password string
	// From is the default envelope/from when Message.From is empty.
	From string
	// InsecureSkipAuth sends without AUTH (local relay / MailHog).
	InsecureSkipAuth bool
}

// SMTP is a Sender backed by net/smtp.
type SMTP struct {
	cfg SMTPConfig
}

// NewSMTP returns an SMTP sender.
func NewSMTP(cfg SMTPConfig) *SMTP {
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	return &SMTP{cfg: cfg}
}

// Send delivers msg via SMTP. ctx bounds the whole delivery; without a deadline
// it may take up to a minute. The connection is upgraded with STARTTLS when the
// server offers it, and credentials are never sent over an unencrypted one
// except to localhost.
func (s *SMTP) Send(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if msg.From == "" {
		msg.From = s.cfg.From
	}
	from, to, err := envelope(msg)
	if err != nil {
		return err
	}
	raw, err := buildMessage(msg.From, msg)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)))
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// net/smtp knows no context: closing the connection ends a blocked call.
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	if err := s.deliver(conn, from, to, raw); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("mail: %w", err)
	}
	return nil
}

const sendTimeout = time.Minute

func (s *SMTP) deliver(conn net.Conn, from string, to []string, raw []byte) error {
	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if !s.cfg.InsecureSkipAuth && s.cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// envelope returns the bare addresses for MAIL FROM and RCPT TO. The message
// may write them with a name: "Ayşe <ayse@example.com>".
func envelope(msg Message) (from string, to []string, err error) {
	if len(msg.To) == 0 {
		return "", nil, errors.New("mail: no recipients")
	}
	if msg.From == "" {
		return "", nil, errors.New("mail: from address required")
	}
	addr, err := mail.ParseAddress(msg.From)
	if err != nil {
		return "", nil, fmt.Errorf("mail: from %q: %w", msg.From, err)
	}
	for _, rcpt := range msg.To {
		a, err := mail.ParseAddress(rcpt)
		if err != nil {
			return "", nil, fmt.Errorf("mail: to %q: %w", rcpt, err)
		}
		to = append(to, a.Address)
	}
	return addr.Address, to, nil
}

func buildMessage(from string, msg Message) ([]byte, error) {
	msg.From = from
	sender, _, err := envelope(msg)
	if err != nil {
		return nil, err
	}
	// Address.String quotes and encodes the names, so no input can add a header.
	fromAddr, _ := mail.ParseAddress(from) // envelope accepted it
	rcpts := make([]string, len(msg.To))
	for i, to := range msg.To {
		a, _ := mail.ParseAddress(to)
		rcpts[i] = a.String()
	}

	extra := make(map[string]string, len(msg.Headers))
	for k, v := range msg.Headers {
		extra[textproto.CanonicalMIMEHeaderKey(k)] = v
	}
	var b bytes.Buffer
	header := func(name, value string) {
		delete(extra, name)
		fmt.Fprintf(&b, "%s: %s\r\n", name, value)
	}
	generated := func(name, value string) {
		if v, ok := extra[name]; ok {
			value = sanitizeHeader(v)
		}
		header(name, value)
	}
	header("From", fromAddr.String())
	header("To", strings.Join(rcpts, ",\r\n\t"))
	header("Subject", mime.QEncoding.Encode("utf-8", sanitizeHeader(msg.Subject)))
	generated("Date", time.Now().Format(time.RFC1123Z))
	_, domain, _ := strings.Cut(sender, "@")
	generated("Message-Id", "<"+rand.Text()+"@"+domain+">")
	header("Mime-Version", "1.0")
	delete(extra, "Content-Type")
	delete(extra, "Content-Transfer-Encoding")
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		if !validHeaderName(k) {
			return nil, fmt.Errorf("mail: invalid header name %q", k)
		}
		header(k, mime.QEncoding.Encode("utf-8", sanitizeHeader(extra[k])))
	}

	if msg.HTML == "" {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		if err := writeQuoted(&b, msg.Body); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
	w := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=%s\r\n\r\n", w.Boundary())
	for _, part := range []struct{ typ, body string }{{"text/plain", msg.Body}, {"text/html", msg.HTML}} {
		pw, err := w.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.typ + "; charset=UTF-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		if err := writeQuoted(pw, part.body); err != nil {
			return nil, err
		}
	}
	err = w.Close()
	return b.Bytes(), err
}

// writeQuoted keeps lines under the 998 bytes SMTP allows.
func writeQuoted(w io.Writer, body string) error {
	qp := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(qp, body); err != nil {
		return err
	}
	return qp.Close()
}

func validHeaderName(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' || r == ':' })
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

// Memory is an in-process Sender for tests. Read Messages only when no Send is
// running, or use Sent.
type Memory struct {
	mu       sync.Mutex
	Messages []Message
}

// Send appends msg to Messages.
func (m *Memory) Send(ctx context.Context, msg Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Messages = append(m.Messages, msg)
	return nil
}

// Sent returns a copy of the messages sent so far.
func (m *Memory) Sent() []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.Messages)
}
