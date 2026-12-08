// Package match holds the section 8.3 rules: which matter, if any, one message files to.
// The rules are pure functions over the message, the account and the core's matchMail
// answer (CC-3), so they test with injected answers; the one outside call, the model
// pick for court notices, comes in as a function.
package match

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
)

// Outcomes.
const (
	File  = "file"
	Queue = "queue"
	Inbox = "inbox" // personal mail with no contact: stays in the owner's inbox
)

// How values, as filings.how stores them.
const (
	HowToken     = "auto_token"
	HowThread    = "auto_thread"
	HowAddress   = "auto_address"
	HowCourt     = "auto_court"
	HowCourtName = "auto_court_name"
	HowCourtAI   = "auto_court_ai"
)

// Reason codes for a message that files nowhere.
const (
	NoExternalAddress   = "no_external_address"
	NoContact           = "no_contact"
	MultipleContacts    = "multiple_contacts"
	NoOpenMatter        = "no_open_matter"
	MultipleOpenMatters = "multiple_open_matters"
	TokenMultiple       = "token_multiple_matters"
	TokenNoMatter       = "token_no_matter"
	PartyMismatch       = "case_number_matched_but_party_name_mismatch"
	MultipleCaseMatches = "multiple_case_matches"
	NoCaseNumber        = "no_case_number"
	NoCourtMatch        = "no_court_match"
	MultipleNameMatches = "multiple_name_matches"
	AINone              = "ai_none"
	AINotCandidate      = "ai_pick_not_candidate"
	AIFailed            = "ai_pick_failed"
)

// Input is what the rules know about one message.
type Input struct {
	Role           string // personal, filing, court
	PlusAddressing bool
	AccountAddress string
	FirmDomains    []string
	From, To, Cc   []string
	DeliveredTo    []string
	Subject, Text  string
	// ThreadMatters are the matters of filed messages this one replies to or references.
	ThreadMatters []string
	AIDeclined    bool
}

// Config is the module settings the rules read.
type Config struct {
	Patterns []*regexp.Regexp
	AIPick   bool // court_ai_pick and the ai:use grant
}

// Candidate is one saved suggestion.
type Candidate struct {
	MatterID string
	Via      string
	Rank     int
}

// Decision is the rules' answer.
type Decision struct {
	Outcome    string
	MatterID   string
	How        string
	Reason     string
	Candidates []Candidate
	AIAsked    bool
	AIDeclined bool // the model said none this time
	// Contacts maps each external address to its contact id, when exactly one holds it.
	Contacts map[string]string
}

// Picker runs the court_notice_pick AI task through the core with input (its system and
// prompt) and answers the model's reply text, which ParsePick reads.
type Picker func(ctx context.Context, input map[string]any) (string, error)

// pickSystem is Unified's sol-matcher instruction, word for word.
const pickSystem = "You file Missouri court e-filing notices for a small law firm. Pick the firm matter this notice " +
	"belongs to, from the candidates only. The firm's client may be either party. Match on the case " +
	"number, the parties, the kind of case and whether the matter is open. If no candidate clearly " +
	`fits, answer none. Answer JSON only: {"matter": "<internal number from the list>" | "none", ` +
	`"why": "<15 words max>"}`

// PickInput is the court_notice_pick input: Unified's sol-matcher system and user
// prompts over the notice and the surname candidates. The core sends system and prompt
// to the model as they are.
func PickInput(subject, text string, numbers []string, cands []coreapi.MatchMatter) map[string]any {
	cn := "none in notice"
	if len(numbers) > 0 {
		cn = strings.Join(numbers, ", ")
	}
	var list []string
	for i, m := range cands {
		var cl []string
		for _, c := range m.Clients {
			cl = append(cl, strings.TrimSpace(c.GivenName+" "+c.FamilyName))
		}
		cases := m.CaseNumber
		if cases == "" {
			cases = "none recorded"
		}
		list = append(list, fmt.Sprintf("%d. %s | %s | client %s | case numbers: %s | %s | %s",
			i+one, m.Number, m.Name, strings.Join(cl, ", "), cases, m.PracticeArea, m.Status))
	}
	prompt := "Notice subject: " + subject + "\nCase number: " + cn + "\n\nNotice text:\n" + cut(text, aiTextMax) +
		"\n\nCandidate matters:\n" + strings.Join(list, "\n")
	return map[string]any{"system": pickSystem, "prompt": prompt}
}

// ParsePick reads the model's reply: the candidate whose number it names, none for
// "none" (or no matter), and ok false for a reply that is not the asked-for JSON. A
// number outside the candidates comes back as other.
func ParsePick(reply string, cands []coreapi.MatchMatter) (matterID string, none, other, ok bool) {
	reply = strings.TrimSpace(reply)
	if i, j := strings.IndexByte(reply, '{'), strings.LastIndexByte(reply, '}'); i >= zero && j > i {
		reply = reply[i : j+one]
	}
	var out struct {
		Matter string `json:"matter"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		return "", false, false, false
	}
	n := strings.TrimSpace(out.Matter)
	if n == "" || strings.EqualFold(n, "none") {
		return "", true, false, true
	}
	for _, m := range cands {
		if m.Number == n {
			return m.ID, false, false, true
		}
	}
	return "", false, true, true
}

// ParsePatterns reads the semicolon-separated case_number_patterns setting. Invalid
// patterns are skipped; an empty setting uses the default.
func ParsePatterns(s string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, p := range strings.Split(s, ";") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if re, err := regexp.Compile(p); err == nil {
			out = append(out, re)
		}
	}
	return out
}

// Direction is court for a court account, outbound when every From address is a firm
// address, inbound otherwise.
func Direction(in Input) string {
	if in.Role == "court" {
		return "court"
	}
	if len(in.From) == 0 {
		return "inbound"
	}
	for _, a := range in.From {
		if !IsFirm(a, in.FirmDomains) {
			return "inbound"
		}
	}
	return "outbound"
}

// IsFirm reports whether addr is at one of the firm's domains.
func IsFirm(addr string, domains []string) bool {
	at := strings.LastIndexByte(addr, '@')
	if at < zero {
		return false
	}
	d := strings.ToLower(addr[at+1:])
	for _, f := range domains {
		if strings.EqualFold(strings.TrimSpace(f), d) {
			return true
		}
	}
	return false
}

// External lists the message's non-firm addresses, From first, without repeats.
func External(in Input) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{in.From, in.To, in.Cc} {
		for _, a := range l {
			a = strings.ToLower(strings.TrimSpace(a))
			if a == "" || seen[a] || IsFirm(a, in.FirmDomains) {
				continue
			}
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// PlusToken finds the token in filing+TOKEN@ on the account's own address, looking at
// Delivered-To first and then To and Cc.
func PlusToken(in Input) string {
	if in.Role != "filing" || !in.PlusAddressing {
		return ""
	}
	at := strings.LastIndexByte(in.AccountAddress, '@')
	if at < zero {
		return ""
	}
	local, domain := strings.ToLower(in.AccountAddress[:at]), strings.ToLower(in.AccountAddress[at+1:])
	for _, l := range [][]string{in.DeliveredTo, in.To, in.Cc} {
		for _, a := range l {
			a = strings.ToLower(a)
			i := strings.LastIndexByte(a, '@')
			if i < zero || a[i+one:] != domain || !strings.HasPrefix(a[:i], local+"+") {
				continue
			}
			if t := a[len(local)+1 : i]; t != "" {
				return t
			}
		}
	}
	return ""
}

// CaseNumbers finds the court case numbers in a notice: the first pattern that finds
// any wins, so the trial pattern goes first and the appellate one is a fallback. The full
// number is kept, never with its count suffix stripped.
func CaseNumbers(text string, patterns []*regexp.Regexp) []string {
	for _, re := range patterns {
		var out []string
		seen := map[string]bool{}
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			n := m[0]
			if len(m) > one && m[one] != "" {
				n = m[one]
			}
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

var stop = map[string]bool{"the": true, "and": true, "for": true, "of": true, "in": true, "on": true, "to": true, "by": true, "re": true, "fw": true,
	"fwd": true, "court": true, "county": true, "circuit": true, "case": true, "notice": true, "filed": true, "filing": true, "behalf": true,
	"state": true, "plaintiff": true, "defendant": true, "petitioner": true, "respondent": true, "et": true, "al": true, "vs": true, "v": true,
	"electronic": true, "service": true, "missouri": true, "district": true, "appeals": true, "order": true, "motion": true, "judge": true}

// NameTokens lists capitalized words from the notice's subject and opening text, the
// surnames the core checks against clients (at most 50).
func NameTokens(subject, text string) []string {
	if len(text) > nameTextMax {
		text = text[:nameTextMax]
	}
	seen := map[string]bool{}
	var out []string
	for _, w := range strings.FieldsFunc(subject+"\n"+text, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' }) {
		w = strings.Trim(w, "'")
		r := []rune(w)
		if len(r) < two || !unicode.IsUpper(r[zero]) {
			continue
		}
		l := strings.ToLower(w)
		if stop[l] || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
		if len(out) == matchEntriesMax {
			break
		}
	}
	return out
}

// Request builds the matchMail body for a message.
func Request(in Input, cfg Config) coreapi.MatchRequest {
	r := coreapi.MatchRequest{Addresses: External(in), KnownMatterIDs: in.ThreadMatters}
	if in.Role == "court" {
		r.Addresses = nil
		r.CaseNumbers = CaseNumbers(in.Subject+"\n"+in.Text, cfg.Patterns)
		r.NameTokens = NameTokens(in.Subject, in.Text)
	}
	if t := PlusToken(in); t != "" {
		r.MatterNumbers = []string{t}
		r.CaseNumbers = append(r.CaseNumbers, strings.ToUpper(t))
		r.NameTokens = append(r.NameTokens, t)
	}
	return r
}

func live(status string) bool { return status == "open" || status == "on_hold" }

type cands struct {
	list []Candidate
	seen map[string]bool
}

func (c *cands) add(id, via string) {
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	if c.seen[id] {
		return
	}
	c.seen[id] = true
	c.list = append(c.list, Candidate{MatterID: id, Via: via, Rank: len(c.list)})
}

func queue(reason string, c cands) Decision {
	return Decision{Outcome: Queue, Reason: reason, Candidates: c.list}
}

func file(id, how, via string) Decision {
	return Decision{Outcome: File, MatterID: id, How: how, Candidates: []Candidate{{MatterID: id, Via: via}}}
}

// Decide applies the section 8.3 order after the duplicate check, which the caller
// makes against its own filings: plus token, thread, court, address.
func Decide(ctx context.Context, in Input, cfg Config, ans coreapi.MatchAnswer, pick Picker) (Decision, error) {
	var c cands

	// 2. Plus token: number or case number, any status; else client last name, one live matter.
	tokenReason := ""
	if t := PlusToken(in); t != "" {
		var byNumber, byName []coreapi.MatchMatter
		for _, m := range ans.Matters {
			// The core names one reason per matter, its strongest, so a matter whose
			// client also sent the mail comes back as address: check the number and
			// the surname here instead of the reason.
			if strings.EqualFold(m.Number, t) || (m.CaseNumber != "" && strings.EqualFold(m.CaseNumber, t)) {
				byNumber = append(byNumber, m)
			} else if live(m.Status) && clientSurname(m, t) {
				byName = append(byName, m)
			}
		}
		switch {
		case len(byNumber) == one:
			return file(byNumber[0].ID, HowToken, "token"), nil
		case len(byNumber) > one:
			for _, m := range byNumber {
				c.add(m.ID, "token")
			}
			return queue(TokenMultiple, c), nil
		case len(byName) == one:
			return file(byName[0].ID, HowToken, "token"), nil
		case len(byName) > one:
			for _, m := range byName {
				c.add(m.ID, "token")
			}
			return queue(TokenMultiple, c), nil
		}
		tokenReason = TokenNoMatter
	}

	// 3. Thread: a filed message's matter the core returns as known, open or on hold.
	if len(in.ThreadMatters) > 0 {
		var hits []coreapi.MatchMatter
		for _, m := range ans.Matters {
			if contains(in.ThreadMatters, m.ID) && live(m.Status) {
				hits = append(hits, m)
			}
		}
		if len(hits) == one {
			return file(hits[0].ID, HowThread, "thread"), nil
		}
		for _, m := range hits {
			c.add(m.ID, "thread")
		}
	}

	// 4. Court notices.
	if in.Role == "court" {
		return court(ctx, in, cfg, ans, pick, c)
	}

	// 5. Address.
	d := address(in, ans, c)
	if d.Outcome == Queue && tokenReason != "" && (d.Reason == NoContact || d.Reason == NoExternalAddress) {
		d.Reason = tokenReason
	}
	return d, nil
}

func address(in Input, ans coreapi.MatchAnswer, c cands) Decision {
	ext := External(in)
	personal := in.Role == "personal"
	if len(ext) == 0 {
		if personal {
			return Decision{Outcome: Inbox, Reason: NoExternalAddress, Candidates: c.list}
		}
		return queue(NoExternalAddress, c)
	}
	contactIDs := map[string]bool{}
	byAddr := map[string]string{}
	for _, a := range ext {
		cs := ans.ContactsByAddress[a]
		for _, ct := range cs {
			contactIDs[ct.ContactID] = true
		}
		if len(cs) == one {
			byAddr[a] = cs[0].ContactID
		}
	}
	switch {
	case len(contactIDs) == 0:
		if personal {
			return Decision{Outcome: Inbox, Reason: NoContact, Candidates: c.list}
		}
		d := queue(NoContact, c)
		return d
	case len(contactIDs) > one:
		d := queue(MultipleContacts, c)
		d.Contacts = byAddr
		return d
	}
	var open []coreapi.MatchMatter
	for _, m := range ans.Matters {
		if m.HasVia("address") && live(m.Status) {
			open = append(open, m)
		}
	}
	for _, m := range open {
		c.add(m.ID, "address")
	}
	var d Decision
	switch len(open) {
	case zero:
		d = queue(NoOpenMatter, c)
	case one:
		d = file(open[0].ID, HowAddress, "address")
	default:
		d = queue(MultipleOpenMatters, c)
	}
	d.Contacts = byAddr
	return d
}

func court(ctx context.Context, in Input, cfg Config, ans coreapi.MatchAnswer, pick Picker, c cands) (Decision, error) {
	caption := in.Subject + "\n" + in.Text
	numbers := CaseNumbers(caption, cfg.Patterns)

	// Case number: exact on the field, or written in the name with a boundary that
	// excludes a following hyphen; any status; the party text must name the client.
	var byNumber []coreapi.MatchMatter
	for _, m := range ans.Matters {
		for _, n := range numbers {
			if (m.CaseNumber != "" && m.CaseNumber == n) || InName(m.Name, n) {
				byNumber = append(byNumber, m)
				break
			}
		}
	}
	if len(byNumber) > 0 {
		var ok []coreapi.MatchMatter
		for _, m := range byNumber {
			c.add(m.ID, viaNumber(m, numbers))
			if corroborated(m, caption) {
				ok = append(ok, m)
			}
		}
		switch len(ok) {
		case one:
			d := file(ok[0].ID, HowCourt, viaNumber(ok[0], numbers))
			return d, nil
		case zero:
			return queue(PartyMismatch, c), nil
		default:
			return queue(MultipleCaseMatches, c), nil
		}
	}

	// Client first and last name in the caption, exactly one matter.
	var byName, surname []coreapi.MatchMatter
	tokens := NameTokens(in.Subject, in.Text)
	for _, m := range ans.Matters {
		if !m.HasVia("client_name") && !clientSurnameIn(m, tokens) {
			continue
		}
		surname = append(surname, m)
		if fullName(m, caption) {
			byName = append(byName, m)
		}
	}
	if len(byName) == one {
		return file(byName[0].ID, HowCourtName, "client_name"), nil
	}
	for _, m := range surname {
		c.add(m.ID, "client_name")
	}

	// The model picks among surname candidates, once per message.
	if len(surname) > 0 && cfg.AIPick && !in.AIDeclined && pick != nil {
		sort.Slice(surname, func(i, j int) bool { return surname[i].ID < surname[j].ID })
		reply, err := pick(ctx, PickInput(in.Subject, in.Text, numbers, surname))
		if err != nil {
			return queue(AIFailed, c), nil
		}
		id, none, other, ok := ParsePick(reply, surname)
		switch {
		case !ok:
			return queue(AIFailed, c), nil
		case none:
			d := queue(AINone, c)
			d.AIAsked, d.AIDeclined = true, true
			return d, nil
		case other:
			d := queue(AINotCandidate, c)
			d.AIAsked = true
			return d, nil
		}
		d := file(id, HowCourtAI, "ai")
		d.AIAsked = true
		return d, nil
	}
	switch {
	case len(byName) > one:
		return queue(MultipleNameMatches, c), nil
	case len(numbers) == 0 && len(surname) == 0:
		return queue(NoCaseNumber, c), nil
	case in.AIDeclined && len(surname) > 0:
		return queue(AINone, c), nil
	}
	return queue(NoCourtMatch, c), nil
}

func viaNumber(m coreapi.MatchMatter, numbers []string) string {
	for _, n := range numbers {
		if m.CaseNumber == n {
			return "case_number"
		}
	}
	return "case_number_in_name"
}

// InName reports cn written in a matter name on a boundary that excludes a following
// hyphen, so 26AB-CV00123 is not found in "Doe 26AB-CV00123-01".
func InName(name, cn string) bool {
	if cn == "" {
		return false
	}
	n, k := strings.ToUpper(name), strings.ToUpper(cn)
	for i := 0; i < len(n); {
		j := strings.Index(n[i:], k)
		if j < zero {
			return false
		}
		s, e := i+j, i+j+len(k)
		if (s == zero || !alnum(n[s-one])) && (e == len(n) || (!alnum(n[e]) && n[e] != '-')) {
			return true
		}
		i = s + 1
	}
	return false
}

func alnum(b byte) bool { return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' }

// words lower-cases text into letter runs.
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' })
}

func hasWord(text, w string) bool {
	w = strings.ToLower(w)
	for _, x := range words(text) {
		if x == w {
			return true
		}
	}
	return false
}

func clientSurname(m coreapi.MatchMatter, token string) bool {
	for _, c := range m.Clients {
		if strings.EqualFold(c.FamilyName, token) {
			return true
		}
	}
	return false
}

// clientSurnameIn: a client's last name is one of the caption's name tokens.
func clientSurnameIn(m coreapi.MatchMatter, tokens []string) bool {
	for _, t := range tokens {
		if clientSurname(m, t) {
			return true
		}
	}
	return false
}

// corroborated: the party text contains a client's last name.
func corroborated(m coreapi.MatchMatter, caption string) bool {
	for _, c := range m.Clients {
		if c.FamilyName != "" && hasWord(caption, c.FamilyName) {
			return true
		}
	}
	return false
}

// fullName: a client's first and last name appear together in the caption, as
// "Given Family" or "Family, Given".
func fullName(m coreapi.MatchMatter, caption string) bool {
	w := words(caption)
	for _, c := range m.Clients {
		g, f := strings.ToLower(c.GivenName), strings.ToLower(c.FamilyName)
		if g == "" || f == "" {
			continue
		}
		for i := 0; i+1 < len(w); i++ {
			if (w[i] == g && w[i+1] == f) || (w[i] == f && w[i+1] == g) {
				return true
			}
		}
	}
	return false
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
