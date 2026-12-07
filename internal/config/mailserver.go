package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ErrServerNotSet is an IMAP or SMTP server setting the admin has left empty; the
// error Server and Check return for it says which setting to fill in.
var ErrServerNotSet = errors.New("config: the firm's mail server setting is empty")

type notSet struct{ msg string }

func (e notSet) Error() string        { return e.msg }
func (e notSet) Is(target error) bool { return target == ErrServerNotSet }

// MailServer is the firm's admin-set IMAP or SMTP server (the imap_host or smtp_host
// setting). The core's proxy lets the module reach only that host, on the ports the
// manifest's network entries list, so every IMAP/SMTP account uses it.
type MailServer struct {
	Kind  string // IMAP or SMTP
	Key   string // the setting's key
	Label string // the setting's label on the admin page
	Value string // the saved value, trimmed: host or host:port
	Ports []int  // the ports the manifest's network entries allow, the default first
}

// IMAPServer is the firm's IMAP server from the imap_host setting.
func (s Settings) IMAPServer() MailServer {
	return MailServer{Kind: "IMAP", Key: "imap_host", Label: "IMAP server", Value: s.IMAPHost, Ports: []int{imapsPort, imapPort}}
}

// SMTPServer is the firm's SMTP server from the smtp_host setting.
func (s Settings) SMTPServer() MailServer {
	return MailServer{Kind: "SMTP", Key: "smtp_host", Label: "SMTP server", Value: s.SMTPHost, Ports: []int{submissionPort, smtpsPort, smtpPort}}
}

func (m MailServer) setting() string {
	return "the " + m.Label + " setting (" + m.Key + ") on Admin > Modules and marketplace > Email > Settings"
}

func (m MailServer) allowed(port int) bool {
	for _, p := range m.Ports {
		if p == port {
			return true
		}
	}
	return false
}

func (m MailServer) portList() string {
	var out []string
	for _, p := range m.Ports {
		out = append(out, strconv.Itoa(p))
	}
	return strings.Join(out, ", ")
}

// Server is the setting's host and the port it names (zero when it names none). It
// reads the value as the core's proxy does: a DNS name or IP address, optionally with
// one of the allowed ports as host:port or [IPv6]:port.
func (m MailServer) Server() (host string, port int, err error) {
	v := strings.TrimSpace(m.Value)
	if v == "" {
		return "", zero, notSet{"the firm's " + m.Kind + " server isn't set. An admin needs to fill in " + m.setting()}
	}
	bad := fmt.Errorf("the %s setting (%s) must be a server name or address, optionally with :port, such as mail.firm.com or 192.168.1.10:%d; it is %q",
		m.Label, m.Key, m.Ports[zero], v)
	if strings.Contains(v, "://") || strings.ContainsAny(v, " /\\\t") {
		return "", zero, bad
	}
	if h, p, splitErr := net.SplitHostPort(v); splitErr == nil {
		n, err := strconv.Atoi(p)
		if err != nil || h == "" {
			return "", zero, bad
		}
		if !m.allowed(n) {
			return "", zero, fmt.Errorf("the %s setting (%s) names port %d; the firm's mail server can only be reached on port %s", m.Label, m.Key, n, m.portList())
		}
		return h, n, nil
	}
	if strings.HasPrefix(v, "[") || strings.HasSuffix(v, "]") {
		// The core's proxy compares a bracketed address with no port as written,
		// brackets and all, so it would never match the address the module connects
		// to; JoinHostPort would also bracket it twice.
		return "", zero, fmt.Errorf("the %s setting (%s) is %q. Write an IPv6 address without brackets, such as fd00::25, or with its port, such as [fd00::25]:%d",
			m.Label, m.Key, v, m.Ports[zero])
	}
	return v, zero, nil
}

// DefaultPort is the port an account uses when it names none: the setting's own, or
// the usual one (993 for IMAP, 587 for SMTP).
func (m MailServer) DefaultPort() int {
	if _, p, err := m.Server(); err == nil && p != zero {
		return p
	}
	return m.Ports[zero]
}

// DefaultSecurity is the security an account on port uses when it names none: STARTTLS
// for IMAP on 143, TLS from the start for SMTP on 465, else this module's usual
// choice (TLS for IMAP, STARTTLS for SMTP).
func (m MailServer) DefaultSecurity(port int) string {
	if m.Kind == "IMAP" {
		if port == imapPort {
			return "starttls"
		}
		return "tls"
	}
	if port == smtpsPort {
		return "tls"
	}
	return "starttls"
}

// Check refuses an account host and port the core's proxy would refuse: the host must
// be the setting's (trimmed, any case) and the port one the manifest allows, and the
// setting's own port when it names one.
func (m MailServer) Check(host string, port int) error {
	want, wantPort, err := m.Server()
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(host), want) {
		return fmt.Errorf("this account's %s server %q is not the firm's %s server %q. Use %q, or have an admin change %s",
			m.Kind, strings.TrimSpace(host), m.Kind, want, want, m.setting())
	}
	if !m.allowed(port) {
		return fmt.Errorf("the %s port %d isn't allowed; the firm's %s server can only be reached on port %s", m.Kind, port, m.Kind, m.portList())
	}
	if wantPort != zero && port != wantPort {
		return fmt.Errorf("the %s setting (%s) names port %d, but this account uses port %d. Use port %d, or have an admin change %s",
			m.Label, m.Key, wantPort, port, wantPort, m.setting())
	}
	return nil
}
