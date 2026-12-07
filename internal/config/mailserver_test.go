package config_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu-email/internal/config"
)

// An IMAP/SMTP account must use the firm's admin-set server: the same host (trimmed,
// any case), on a port the manifest's network entries list, and the setting's own port
// when it names one. LAN addresses and host:port values are accepted.
func TestAccountHostMustMatchTheAdminSetting(t *testing.T) {
	imap := func(v string) config.MailServer { return config.Settings{IMAPHost: v}.IMAPServer() }
	smtp := func(v string) config.MailServer { return config.Settings{SMTPHost: v}.SMTPServer() }
	for _, c := range []struct {
		name string
		srv  config.MailServer
		host string
		port int
		ok   bool
		want string // part of the error
	}{
		{"LAN IP", imap("192.168.1.10"), "192.168.1.10", 993, true, ""},
		{"LAN IP on 143", imap("192.168.1.10"), " 192.168.1.10 ", 143, true, ""},
		{"case and spaces", imap(" Mail.Firm.Example "), "mail.firm.example", 993, true, ""},
		{"host:port", imap("192.168.1.10:993"), "192.168.1.10", 993, true, ""},
		{"host:port other port", imap("192.168.1.10:993"), "192.168.1.10", 143, false, "names port 993"},
		{"IPv6 ULA with port", smtp("[fd00::25]:587"), "fd00::25", 587, true, ""},
		{"SMTP 465", smtp("mail.firm.example"), "mail.firm.example", 465, true, ""},
		{"SMTP 25", smtp("mail.firm.example"), "mail.firm.example", 25, true, ""},
		{"other host", imap("192.168.1.10"), "imap.gmail.com", 993, false, `is not the firm's IMAP server "192.168.1.10"`},
		{"other LAN host", smtp("192.168.1.10"), "192.168.1.11", 587, false, "smtp_host"},
		{"port not listed", imap("192.168.1.10"), "192.168.1.10", 2993, false, "993, 143"},
		{"SMTP port not listed", smtp("mail.firm.example"), "mail.firm.example", 2525, false, "587, 465, 25"},
		{"empty IMAP setting", imap(""), "192.168.1.10", 993, false, "IMAP server setting (imap_host)"},
		{"empty SMTP setting", smtp("  "), "192.168.1.10", 587, false, "SMTP server setting (smtp_host)"},
		{"setting with a URL", imap("imaps://mail.firm.example"), "mail.firm.example", 993, false, "server name or address"},
		{"setting with a port the manifest lacks", imap("mail.firm.example:2993"), "mail.firm.example", 2993, false, "names port 2993"},
	} {
		err := c.srv.Check(c.host, c.port)
		if c.ok != (err == nil) {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %q lacks %q", c.name, err, c.want)
		}
	}
	if err := imap("").Check("x", 993); !errors.Is(err, config.ErrServerNotSet) {
		t.Errorf("empty setting: %v is not ErrServerNotSet", err)
	}
}

// An account that names no port or security takes the setting's port, else the usual
// one, and the security that port speaks.
func TestAccountDefaultsComeFromTheSetting(t *testing.T) {
	for _, c := range []struct {
		srv  config.MailServer
		port int
		sec  string
		host string
	}{
		{config.Settings{IMAPHost: "192.168.1.10"}.IMAPServer(), 993, "tls", "192.168.1.10"},
		{config.Settings{IMAPHost: "192.168.1.10:143"}.IMAPServer(), 143, "starttls", "192.168.1.10"},
		{config.Settings{SMTPHost: "mail.firm.example"}.SMTPServer(), 587, "starttls", "mail.firm.example"},
		{config.Settings{SMTPHost: "mail.firm.example:465"}.SMTPServer(), 465, "tls", "mail.firm.example"},
	} {
		host, _, err := c.srv.Server()
		if err != nil || host != c.host {
			t.Errorf("%s: host %q %v", c.srv.Value, host, err)
		}
		if p := c.srv.DefaultPort(); p != c.port {
			t.Errorf("%s: port %d, want %d", c.srv.Value, p, c.port)
		}
		if s := c.srv.DefaultSecurity(c.srv.DefaultPort()); s != c.sec {
			t.Errorf("%s: security %s, want %s", c.srv.Value, s, c.sec)
		}
	}
}

// The new settings come from the core like every other; their manifest default is
// empty, which opens nothing.
func TestParseReadsTheMailServers(t *testing.T) {
	s, err := config.Parse(map[string]string{"microsoft_tenant": "organizations", "poll_minutes": "5", "backfill_days": "1",
		"court_ai_pick": "true", "summary_interval_minutes": "60", "sending_disabled": "false",
		"imap_host": " 192.168.1.10 ", "smtp_host": "mail.firm.example:587"})
	if err != nil {
		t.Fatal(err)
	}
	if s.IMAPHost != "192.168.1.10" || s.SMTPHost != "mail.firm.example:587" {
		t.Fatalf("%+v", s)
	}
}
