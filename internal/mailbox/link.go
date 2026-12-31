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

// NextLink says what the drive work of a waiting message is at its first unfinished link: a deposit or a share, or
// nothing left to do. A link whose deposit or share was started and not finished is unsettled: its outcome is unknown
// and it is never replayed.
func (o Outgoing) NextLink() (LinkAction, int) {
	for index, link := range o.Links {
		if link.Stage == LinkDepositing || link.Stage == LinkSharing {
			return LinkUnsettled, index
		}
	}
	for index, link := range o.Links {
		switch link.Stage {
		case LinkWaiting:
			return LinkDeposit, index
		case LinkDeposited:
			return LinkShare, index
		}
	}
	return LinkReady, -1
}

// StartDeposit returns the message with the link at index marked as being deposited under the name deposit.
func (o Outgoing) StartDeposit(index int, deposit string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage, link.Deposit = LinkDepositing, deposit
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

// StartShare returns the message with the link at index marked as being shared.
func (o Outgoing) StartShare(index int) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Stage = LinkSharing
		return link
	})
}

// FinishShare returns the message with the link at index shared: the link, and the addresses given access, are kept.
func (o Outgoing) FinishShare(index int, link string, grants []string) Outgoing {
	return o.withLink(index, func(record LinkRecord) LinkRecord {
		record.Stage, record.Link, record.Grants = LinkShared, link, slices.Clone(grants)
		return record
	})
}

// WithoutGrants returns the message with the addresses taken back from the link at index; the others keep their access.
func (o Outgoing) WithoutGrants(index int, taken []string) Outgoing {
	return o.withLink(index, func(link LinkRecord) LinkRecord {
		link.Grants = slices.DeleteFunc(slices.Clone(link.Grants), func(address string) bool {
			return slices.Contains(taken, address)
		})
		return link
	})
}

// Revocations returns, for each link that gave access, the reference of the file and the addresses holding it.
func (o Outgoing) Revocations() []LinkGrant {
	var grants []LinkGrant
	for _, link := range o.Links {
		if len(link.Grants) > 0 {
			grants = append(grants, LinkGrant{Ref: link.Ref, Addresses: slices.Clone(link.Grants)})
		}
	}
	return grants
}

// HeldAddresses returns the addresses that still hold access to a file of the message, in order and without repeats.
func (o Outgoing) HeldAddresses() []string {
	var held []string
	for _, link := range o.Links {
		for _, address := range link.Grants {
			if !slices.Contains(held, address) {
				held = append(held, address)
			}
		}
	}
	return held
}

// HasLinks reports whether the message sends at least one file as a link.
func (o Outgoing) HasLinks() bool {
	return len(o.Links) > 0
}

// LinkLines returns the line of each linked file of the message, once every link is shared.
func (o Outgoing) LinkLines() []LinkLine {
	var lines []LinkLine
	for _, link := range o.Links {
		lines = append(lines, LinkLine{Name: link.Name, Link: link.Link})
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
