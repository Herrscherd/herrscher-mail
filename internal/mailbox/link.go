package mailbox

import (
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"
)

// LinkStage says how far the drive has got with one file sent as a link.
type LinkStage string

// The stages of a linked file. A deposit or a share that is marked but not finished has an outcome that is unknown.
const (
	LinkWaiting    LinkStage = "waiting"
	LinkDepositing LinkStage = "depositing"
	LinkDeposited  LinkStage = "deposited"
	LinkSharing    LinkStage = "sharing"
	LinkShared     LinkStage = "shared"
)

// LinkRecord is what the outbox keeps about one file sent as a link: the name it takes on the drive, the reference the drive gave it, the link and the addresses given access.
type LinkRecord struct {
	Name    string    `json:"name"`
	Stage   LinkStage `json:"stage"`
	Deposit string    `json:"deposit,omitempty"`
	Ref     string    `json:"ref,omitempty"`
	Link    string    `json:"link,omitempty"`
	Grants  []string  `json:"grants,omitempty"`
	Asked   []string  `json:"asked,omitempty"`
}

// LinkAction is the next drive work a waiting message needs before it leaves.
type LinkAction int

// The actions: deposit the file at Index, share it at Index, or nothing left to do.
const (
	LinkDeposit LinkAction = iota
	LinkShare
	LinkReady
	LinkUnsettled
)

// LinkGrant names the addresses that have read access to one file of the drive, so they can be taken back.
type LinkGrant struct {
	Ref       string
	File      string
	Addresses []string
}

// LinkLine is one line of the links added to the end of a sent body.
type LinkLine struct {
	Name string
	Link string
}

const linkSeparator = " : "

// LinkRecordsOf returns the records of the attachments sent as links, in the order of the draft, all waiting.
func LinkRecordsOf(draft Draft) []LinkRecord {
	var records []LinkRecord
	for _, item := range draft.Attachments {
		if item.Link {
			records = append(records, LinkRecord{Name: item.Name, Stage: LinkWaiting})
		}
	}
	return records
}

// LinkTurn is the next drive step of a message and the index of the link it concerns.
type LinkTurn struct {
	Action LinkAction
	Index  int
}

// NextLink says what the drive work of a waiting message is at its first unfinished link: a deposit or a share, or
// nothing left to do. A link whose deposit or share was started and not finished is unsettled: its outcome is unknown
// and it is never replayed.
func (o Outgoing) NextLink() LinkTurn {
	for index := range o.Links {
		link := &o.Links[index]
		if link.Stage == LinkDepositing || link.Stage == LinkSharing {
			return LinkTurn{Action: LinkUnsettled, Index: index}
		}
	}
	for index := range o.Links {
		link := &o.Links[index]
		switch link.Stage {
		case LinkWaiting:
			return LinkTurn{Action: LinkDeposit, Index: index}
		case LinkDeposited:
			return LinkTurn{Action: LinkShare, Index: index}
		case LinkDepositing, LinkSharing, LinkShared:
		}
	}
	return LinkTurn{Action: LinkReady, Index: -1}
}

// StaleOutcome says what a waiting message found in the sending state means: an outcome that is uncertain when every drive step
// finished before the last send, and a return to the draft otherwise, since no mail left.
type StaleOutcome int

// The outcomes of a stale sending message.
const (
	StaleUncertain StaleOutcome = iota
	StaleReturned
)

// StaleOutcome decides what a message found in the sending state means.
func (o Outgoing) StaleOutcome() StaleOutcome {
	if next := o.NextLink(); next.Action == LinkReady {
		return StaleUncertain
	}
	return StaleReturned
}

// OpenLinkName returns the name the file of the first link not shared takes on the drive, or its local name before a deposit.
func (o Outgoing) OpenLinkName() string {
	for index := range o.Links {
		link := &o.Links[index]
		if link.Stage != LinkShared {
			if link.Deposit != "" {
				return link.Deposit
			}
			return link.Name
		}
	}
	return ""
}

// StartDeposit returns the message with the link at index marked as being deposited under the name deposit.
func (o Outgoing) StartDeposit(index int, deposit string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage, link.Deposit = LinkDepositing, deposit
		return link
	})
}

// ResetLink returns the message with the link at index waiting again, when its deposit never reached the drive.
func (o Outgoing) ResetLink(index int) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage, link.Deposit = LinkWaiting, ""
		return link
	})
}

// ResetShare returns the message with the link at index deposited again, when its share never reached the drive.
func (o Outgoing) ResetShare(index int) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage, link.Asked = LinkDeposited, nil
		return link
	})
}

// FinishDeposit returns the message with the link at index deposited, under the reference the drive gave it.
func (o Outgoing) FinishDeposit(index int, ref string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage, link.Ref = LinkDeposited, ref
		return link
	})
}

// StartShare returns the message with the link at index marked as being shared with the asked addresses.
func (o Outgoing) StartShare(index int, asked []string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage, link.Asked = LinkSharing, slices.Clone(asked)
		return link
	})
}

// NoteGrants returns the message with the addresses the drive granted before a share was refused, so they can be taken back.
func (o Outgoing) NoteGrants(index int, grants []string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Grants, link.Asked = slices.Clone(grants), nil
		return link
	})
}

// FinishShare returns the message with the link at index shared: the link, and the addresses given access, are kept.
func (o Outgoing) FinishShare(index int, link string, grants []string) Outgoing {
	return o.withLink(index, func(record LinkRecord) LinkRecord {
		record.Stage, record.Link, record.Grants, record.Asked = LinkShared, link, slices.Clone(grants), nil
		return record
	})
}

// WithoutGrants returns the message with the addresses taken back from the link at index; the others keep their access.
func (o Outgoing) WithoutGrants(index int, taken []string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Grants = slices.DeleteFunc(slices.Clone(link.Grants), func(address string) bool {
			return slices.Contains(taken, address)
		})
		link.Asked = slices.DeleteFunc(slices.Clone(link.Asked), func(address string) bool {
			return slices.Contains(taken, address)
		})
		return link
	})
}

// Revocations returns, for each link that may give access, the reference of the file and the addresses to take back: the
// granted ones, and the asked ones while a share has an unknown outcome. A link whose deposit has no reference has none.
func (o Outgoing) Revocations() []LinkGrant {
	var grants []LinkGrant
	for index := range o.Links {
		link := &o.Links[index]
		addresses := slices.Clone(link.Grants)
		if link.Stage == LinkSharing {
			addresses = appendMissing(addresses, link.Asked)
		}
		if len(addresses) > 0 && link.Ref != "" {
			grants = append(grants, LinkGrant{Ref: link.Ref, File: link.Deposit, Addresses: addresses})
		}
	}
	return grants
}

func appendMissing(list, items []string) []string {
	for _, item := range items {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

// HeldAddresses returns the addresses that may still hold access to a file of the message, in order and without repeats.
func (o Outgoing) HeldAddresses() []string {
	var held []string
	for _, grant := range o.Revocations() {
		held = appendMissing(held, grant.Addresses)
	}
	return held
}

// HasLinks reports whether the message sends at least one file as a link.
func (o Outgoing) HasLinks() bool {
	return len(o.Links) > 0
}

// LinkLines returns the line of each shared link of the message, in order.
func (o Outgoing) LinkLines() []LinkLine {
	var lines []LinkLine
	for index := range o.Links {
		link := &o.Links[index]
		if link.Stage == LinkShared && link.Link != "" {
			lines = append(lines, LinkLine{Name: link.Name, Link: link.Link})
		}
	}
	return lines
}

// AppendLinks returns the body with one line per link added at its end, as name : link. The draft body is never changed.
func AppendLinks(body string, lines []LinkLine) string {
	if len(lines) == 0 {
		return body
	}
	block := make([]string, 0, len(lines))
	for _, line := range lines {
		block = append(block, line.Name+linkSeparator+line.Link)
	}
	joined := strings.Join(block, "\n")
	switch {
	case body == "":
		return joined
	case strings.HasSuffix(body, "\n\n"):
		return body + joined
	case strings.HasSuffix(body, "\n"):
		return body + "\n" + joined
	default:
		return body + "\n\n" + joined
	}
}

// DepositName returns the name a linked file takes on the drive: its name with the suffix before its extension, so a new
// try never meets the file of an earlier one.
func DepositName(name, suffix string) string {
	extension := path.Ext(name)
	return strings.TrimSuffix(name, extension) + "-" + suffix + extension
}

// ParseLink checks a link the drive gave back before it enters a body: https, and one line of printable text.
func ParseLink(raw string) (string, error) {
	if !strings.HasPrefix(raw, "https://") || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", &RefusalError{Reason: ReasonBadLink}
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", &RefusalError{Reason: ReasonBadLink}
	}
	return raw, nil
}

func (o Outgoing) withLink(index int, change func(LinkRecord) LinkRecord) Outgoing {
	links := slices.Clone(o.Links)
	if index >= 0 && index < len(links) {
		links[index] = change(links[index])
	}
	o.Links = links
	return o
}
