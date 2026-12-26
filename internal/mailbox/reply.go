package mailbox

import (
	"net/mail"
	"slices"
	"strings"
)

const replySubjectPrefix = "re:"

// InReplyTo returns the message reference a reply cites, empty when the message has none.
func InReplyTo(message Message) string {
	inReplyTo := strings.TrimSpace(message.MessageID)
	if !IsMessageReference(inReplyTo) {
		return ""
	}
	return inReplyTo
}

// ReplyReferences returns the reference chain a reply carries: those of the message, then the message itself.
func ReplyReferences(message Message) string {
	chain := IdentifiersIn(message.References)
	if inReplyTo := InReplyTo(message); inReplyTo != "" {
		chain = append(chain, inReplyTo)
	}
	return strings.Join(chain, " ")
}

// ReplyTarget returns the addresses a reply to the message goes to, without the addresses of the operator.
func ReplyTarget(message Message, selves []string) string {
	target := replyRecipient(message)
	if !slices.ContainsFunc(AddressesIn(target), Ownership(selves).Has) {
		return target
	}
	kept, err := withoutAddresses(target, selves)
	if err != nil {
		return target
	}
	if kept != "" {
		return kept
	}
	recipients, err := withoutAddresses(message.To, selves)
	if err != nil {
		return ""
	}
	return recipients
}

// ReplyCopies returns the addresses a reply to all copies in cc: the recipients of the message, minus the operator and the addresses already addressed.
func ReplyCopies(message Message, to string, selves []string) (string, error) {
	return withoutAddresses(JoinAddresses(message.To, message.Cc), append(slices.Clone(selves), AddressesIn(to)...))
}

// ReplySubject returns the subject of a reply: the subject of the message under a single Re: prefix.
func ReplySubject(subject string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), replySubjectPrefix) {
		return subject
	}
	return "Re: " + subject
}

// JoinAddresses joins the non-empty parts of an address list with commas.
func JoinAddresses(parts ...string) string {
	var kept []string
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, ", ")
}

func withoutAddresses(list string, selves []string) (string, error) {
	if strings.TrimSpace(list) == "" {
		return "", nil
	}
	addresses, err := mail.ParseAddressList(list)
	if err != nil {
		return "", &RefusalError{Reason: ReasonCopyUnparsable}
	}
	var kept []string
	dropped := slices.Clone(selves)
	for _, address := range addresses {
		if Ownership(dropped).Has(address.Address) {
			continue
		}
		dropped = append(dropped, address.Address)
		kept = append(kept, address.String())
	}
	return strings.Join(kept, ", "), nil
}

func replyRecipient(message Message) string {
	if message.ReplyTo != "" {
		return message.ReplyTo
	}
	return message.From
}
