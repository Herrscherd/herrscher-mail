package mailbox

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// AlertCode names a warning raised about a draft before it leaves.
type AlertCode string

// Warnings a draft can raise.
const (
	AlertNoRecipient       AlertCode = "no_recipient"
	AlertEmptySubject      AlertCode = "empty_subject"
	AlertAttachmentMissing AlertCode = "attachment_missing"
	AlertExternalRecipient AlertCode = "external_recipient"
	AlertPrivateRepository AlertCode = "private_repository"
	AlertUnverifiedRepo    AlertCode = "unverified_repository"
	AlertLinkAccess        AlertCode = "link_access"
	alertOwnUnknown        AlertCode = "own_address_unknown"
)

// Alert is a warning about a draft, with the repository or the addresses it concerns.
type Alert struct {
	Code      AlertCode `json:"code"`
	Repo      string    `json:"repo,omitempty"`
	Addresses string    `json:"addresses,omitempty"`
}

const (
	textQuotePrefix = ">"
	textSignature   = "--"
)

func knownAlertCodes() []AlertCode {
	return []AlertCode{
		AlertNoRecipient, AlertEmptySubject, AlertAttachmentMissing, AlertExternalRecipient,
		AlertPrivateRepository, AlertUnverifiedRepo, AlertLinkAccess, alertOwnUnknown,
	}
}

// ParseAlertCode returns the alert code of a text, and false when it names none.
func ParseAlertCode(text string) (AlertCode, bool) {
	code := AlertCode(text)
	return code, slices.Contains(knownAlertCodes(), code)
}

// Unaccepted returns each code raised by the alerts that the accepted codes do not cover, in order.
func Unaccepted(alerts []Alert, accepted []AlertCode) []AlertCode {
	var pending []AlertCode
	for _, item := range alerts {
		if !slices.Contains(accepted, item.Code) && !slices.Contains(pending, item.Code) {
			pending = append(pending, item.Code)
		}
	}
	return pending
}

// DraftAlerts returns the warnings a draft raises without asking a forge, given the address of the box.
func DraftAlerts(draft Draft, own string) []Alert {
	alerts := []Alert{}
	if !draft.hasRecipient() {
		alerts = append(alerts, Alert{Code: AlertNoRecipient})
	}
	if strings.TrimSpace(draft.Subject) == "" {
		alerts = append(alerts, Alert{Code: AlertEmptySubject})
	}
	if announcesAttachment(draft.Body) && len(draft.Attachments) == 0 {
		alerts = append(alerts, Alert{Code: AlertAttachmentMissing})
	}
	alerts = append(alerts, linkAlerts(draft)...)
	return append(alerts, externalAlerts(draft, own)...)
}

func linkAlerts(draft Draft) []Alert {
	if !draft.HasLink() {
		return nil
	}
	addresses := JoinAddresses(draft.To, draft.Cc)
	if strings.TrimSpace(addresses) == "" {
		return nil
	}
	return []Alert{{Code: AlertLinkAccess, Addresses: addresses}}
}

func (d *Draft) hasRecipient() bool {
	return slices.ContainsFunc([]string{d.To, d.Cc, d.Bcc}, func(header string) bool {
		return strings.TrimSpace(header) != ""
	})
}

func externalAlerts(draft Draft, own string) []Alert {
	recipients := slices.Concat(AddressesIn(draft.To), AddressesIn(draft.Cc), AddressesIn(draft.Bcc))
	if len(recipients) == 0 {
		return nil
	}
	if own == "" {
		return []Alert{{Code: alertOwnUnknown}}
	}
	ownDomain := DomainOf(own)
	senderDomain := ownDomain
	if draft.From != "" {
		senderDomain = DomainOf(draft.From)
	}
	var outside []string
	for _, address := range recipients {
		domain := DomainOf(address)
		external := domain != ownDomain || domain != senderDomain
		if external && !slices.ContainsFunc(outside, func(known string) bool { return strings.EqualFold(known, address) }) {
			outside = append(outside, address)
		}
	}
	if len(outside) == 0 {
		return nil
	}
	return []Alert{{Code: AlertExternalRecipient, Addresses: strings.Join(outside, ", ")}}
}

func announcesAttachment(body string) bool {
	for _, line := range strings.Split(norm.NFC.String(body), "\n") {
		if strings.TrimRight(line, " \r") == textSignature {
			break
		}
		if strings.HasPrefix(strings.TrimSpace(line), textQuotePrefix) {
			continue
		}
		if announces(strings.ToLower(line), attachmentAnnouncements()) {
			return true
		}
	}
	return false
}

func attachmentAnnouncements() []string {
	return []string{
		"pièce jointe", "pièces jointes", "ci-joint", "ci-jointe", "joint", "jointe", "joints", "jointes",
		"en pj", "attaché", "attachée", "attachés", "attachées", "attached", "attachment", "attachments", "enclosed",
	}
}

func announces(text string, phrases []string) bool {
	for _, phrase := range phrases {
		for start := 0; start < len(text); {
			found := strings.Index(text[start:], phrase)
			if found < 0 {
				break
			}
			begin := start + found
			if wholeWord(text, begin, begin+len(phrase)) {
				return true
			}
			start = begin + 1
		}
	}
	return false
}

func wholeWord(text string, begin, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:begin])
	after, _ := utf8.DecodeRuneInString(text[end:])
	return !isWordRune(before) && !isWordRune(after)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func unquotedLines(body string) string {
	var kept []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), textQuotePrefix) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}
