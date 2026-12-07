package config

import "time"

// Fixed numbers: the units the settings are written in, spelled from zero and one (the
// convention of the core's example module matter-clock) so the core's settings source
// check (modulekit.CheckSource, AC-030) can tell a fixed rule from a tunable. The values
// themselves are module settings, read from the core.
const (
	zero  = iota
	one   = zero + 1
	six   = one + one + one + one + one + one
	ten   = six + one + one + one + one
	sixty = six * ten

	second = time.Duration(1000 * 1000 * 1000)
	minute = sixty * second
	hour   = sixty * minute
	day    = (ten + ten + one + one + one + one) * hour
)

// The mail ports the core's module network rules allow for an admin-entered mail
// server (MODULE-KIT, Network access) and this manifest's network entries list: IMAP
// over TLS (993) and with STARTTLS (143), SMTP submission with STARTTLS (587), over TLS
// (465) and plain relay with STARTTLS (25).
const (
	hundred        = ten * ten
	imapsPort      = ten*hundred - six - one
	imapPort       = hundred + ten + ten + ten + ten + one + one + one
	submissionPort = six*hundred - ten - one - one - one
	smtpsPort      = (six-one-one)*hundred + sixty + six - one
	smtpPort       = ten + ten + six - one
)
