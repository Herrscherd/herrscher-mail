package mailbox

import (
	"bytes"
	"mime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxGroupNameBytes is the longest name of a group.
const MaxGroupNameBytes = 64

// MaxGroups is the number of groups a box holds.
const MaxGroups = 50

// MaxGroupMembers is the number of messages the groups of a box hold.
const MaxGroupMembers = 5000

// MaxDeposits is the number of PDF files a box keeps track of.
const MaxDeposits = 500

// MaxDepositName is the longest name of a PDF deposited on a drive, in bytes, before its unique suffix.
const MaxDepositName = 120

// LocalKind is the kind of a rule action that writes only on this machine, or that deposits a PDF.
type LocalKind string

// The kinds of local actions.
const (
	LocalProject LocalKind = "project"
	LocalGroup   LocalKind = "group"
	LocalPDF     LocalKind = "file-pdf"
)

// LocalAction is one action of a rule that does not change the labels: its kind, and its name for a project or a group.
type LocalAction struct {
	Kind LocalKind
	Name string
}

// LocalWork is a local action of a matched rule, with the rule that asked for it.
type LocalWork struct {
	Rule   string
	Action LocalAction
}

// ParseLocalAction reads a rule action token that is a local action, and reports false for any other token.
func ParseLocalAction(token string) (LocalAction, bool) {
	if token == string(LocalPDF) {
		return LocalAction{Kind: LocalPDF}, true
	}
	kind, name, found := strings.Cut(token, ruleSeparator)
	if !found {
		return LocalAction{}, false
	}
	switch LocalKind(kind) {
	case LocalProject, LocalGroup:
		return LocalAction{Kind: LocalKind(kind), Name: name}, true
	case LocalPDF:
	}
	return LocalAction{}, false
}

// Valid reports whether the local action names a project or a group the box can hold.
func (a LocalAction) Valid() bool {
	switch a.Kind {
	case LocalPDF:
		return true
	case LocalProject:
		return CleanName(a.Name, MaxLinkTargetBytes)
	case LocalGroup:
		return CleanName(a.Name, MaxGroupNameBytes)
	}
	return false
}

// CleanName reports whether a name is not empty, has no edge space, is at most limit bytes, and holds no control or invisible character.
func CleanName(name string, limit int) bool {
	if name == "" || len(name) > limit || strings.TrimSpace(name) != name || !utf8.ValidString(name) {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

// IsPDFType reports whether a declared media type is application/pdf, whatever its parameters.
func IsPDFType(raw string) bool {
	kind, _, err := mime.ParseMediaType(raw)
	return err == nil && kind == "application/pdf"
}

// IsPDFContent reports whether the content begins with the PDF signature.
func IsPDFContent(data []byte) bool {
	return bytes.HasPrefix(data, []byte("%PDF-"))
}

// PDFDepositName returns the name a PDF takes on a drive before its unique suffix: the attachment name without any character
// that a drive refuses, cut to MaxDepositName bytes, and ending in .pdf.
func PDFDepositName(name string) string {
	clean := strings.Map(func(character rune) rune {
		if character == '/' || character == '\\' || character == '"' || unicode.IsControl(character) || unicode.Is(unicode.Cf, character) {
			return '_'
		}
		return character
	}, name)
	stem := strings.TrimSpace(clean)
	if strings.HasSuffix(strings.ToLower(stem), ".pdf") {
		stem = stem[:len(stem)-len(".pdf")]
	}
	stem = strings.Trim(truncateName(stem, MaxDepositName-len(".pdf")), " .")
	if stem == "" {
		stem = "attachment"
	}
	return stem + ".pdf"
}

func truncateName(name string, limit int) string {
	if len(name) <= limit {
		return name
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(name[cut]) {
		cut--
	}
	return name[:cut]
}

// Member is a message filed in a group: its group, the message, a snapshot of what a listing shows, and the domains it had,
// which an exclusion is checked against once the message has left the store.
type Member struct {
	Group      string    `json:"group"`
	Message    string    `json:"message"`
	From       string    `json:"from"`
	Subject    string    `json:"subject"`
	Date       time.Time `json:"date"`
	Unread     bool      `json:"unread"`
	Domains    []string  `json:"domains"`
	DomainsCut bool      `json:"domains_cut"`
}

// MemberSet holds the members of the groups of a box, in the order they were filed.
type MemberSet []Member

// HasRoom reports whether the box can hold the group: it is known, or the box holds fewer groups than its bound.
func (s MemberSet) HasRoom(group string) bool {
	names := make(map[string]struct{}, MaxGroups)
	for index := range s {
		names[s[index].Group] = struct{}{}
	}
	_, known := names[group]
	return known || len(names) < MaxGroups
}

// File returns the set with the member added; past the bound of the box, the member filed first leaves.
func (s MemberSet) File(member Member) MemberSet {
	filed := append(slices.Clone(s), member)
	return filed[max(len(filed)-MaxGroupMembers, 0):]
}

// Newest returns the members from the most recent date to the oldest.
func (s MemberSet) Newest() MemberSet {
	newest := slices.Clone(s)
	slices.SortStableFunc(newest, func(a, b Member) int { return b.Date.Compare(a.Date) })
	return newest
}

// Find returns the index of the member of a group for a message, or -1.
func (s MemberSet) Find(group, message string) int {
	return slices.IndexFunc(s, func(member Member) bool { return member.Group == group && member.Message == message })
}

// Keep returns the members that keep selects, in their order.
func (s MemberSet) Keep(keep func(Member) bool) MemberSet {
	return slices.DeleteFunc(slices.Clone(s), func(member Member) bool { return !keep(member) })
}

// ExcludedBy reports whether an exclusion covers the message of the member, even one that has left the store.
func (m Member) ExcludedBy(exclusions Exclusions) bool {
	return exclusions.excludesAny(m.Domains, m.DomainsCut)
}

// DepositStage says how far a PDF of a message has got on its way to the drive.
type DepositStage string

// The stages of a PDF to deposit. A deposit started and not finished has an outcome that is unknown and is never replayed.
const (
	DepositWaiting    DepositStage = "waiting"
	DepositDepositing DepositStage = "depositing"
	DepositDeposited  DepositStage = "deposited"
	DepositDone       DepositStage = "done"
	DepositUnknown    DepositStage = "unknown"
	DepositUnreadable DepositStage = "unreadable"
)

// Deposit is the record of one PDF of a message: its part, its name in the message, the name and reference it took on the
// drive, and the domains of the message, which an exclusion is checked against once the message has left the store.
type Deposit struct {
	Message    string       `json:"message"`
	Part       string       `json:"part"`
	Name       string       `json:"name"`
	Size       int64        `json:"size"`
	Stage      DepositStage `json:"stage"`
	Deposit    string       `json:"deposit,omitempty"`
	Ref        string       `json:"ref,omitempty"`
	Domains    []string     `json:"domains"`
	DomainsCut bool         `json:"domains_cut"`
}

// DepositSet holds the PDF records of a box, in the order they were added.
type DepositSet []Deposit

// Find returns the index of the record of a part of a message, or -1.
func (s DepositSet) Find(message, part string) int {
	return slices.IndexFunc(s, func(deposit Deposit) bool { return deposit.Message == message && deposit.Part == part })
}

// Keep returns the records that keep selects, in their order.
func (s DepositSet) Keep(keep func(Deposit) bool) DepositSet {
	return slices.DeleteFunc(slices.Clone(s), func(deposit Deposit) bool { return !keep(deposit) })
}

// Room returns the set with room for one more record, and reports false when every record still waits: the oldest settled one leaves.
func (s DepositSet) Room() (DepositSet, bool) {
	if len(s) < MaxDeposits {
		return s, true
	}
	index := slices.IndexFunc(s, func(deposit Deposit) bool { return !deposit.pending() })
	if index < 0 {
		return s, false
	}
	return slices.Delete(slices.Clone(s), index, index+1), true
}

// Postpone returns the set with the record of a part moved behind the others, so that one failure does not hold the rest.
func (s DepositSet) Postpone(message, part string) DepositSet {
	index := s.Find(message, part)
	if index < 0 {
		return s
	}
	record := s[index]
	return append(slices.Delete(slices.Clone(s), index, index+1), record)
}

func (d Deposit) pending() bool {
	return d.Stage == DepositWaiting || d.Stage == DepositDepositing || d.Stage == DepositDeposited
}

// Due returns the indexes of the waiting records, oldest first, that fit in a pass of at most files records and bytes bytes:
// the first record always fits, so a pass makes progress.
func (s DepositSet) Due(files int, budget int64) []int {
	var due []int
	var used int64
	for index := range s {
		if s[index].Stage != DepositWaiting {
			continue
		}
		if len(due) >= files || (len(due) > 0 && used+s[index].Size > budget) {
			break
		}
		used += s[index].Size
		due = append(due, index)
	}
	return due
}

// Protected returns the messages whose PDF records are not settled yet: eviction keeps them.
func (s DepositSet) Protected() []string {
	var ids []string
	for index := range s {
		if s[index].pending() {
			ids = append(ids, s[index].Message)
		}
	}
	return ids
}

// ExcludedBy reports whether an exclusion covers the message of the record, even one that has left the store.
func (d Deposit) ExcludedBy(exclusions Exclusions) bool {
	return exclusions.excludesAny(d.Domains, d.DomainsCut)
}
