package mailbox

import (
	"net/mail"
	"slices"
	"strings"
)

// Ownership lists the addresses that belong to the box.
type Ownership []string

// IsSent reports whether a message is in the sent folder.
func IsSent(message Message) bool {
	return message.HasID(SentLabel)
}

// Has reports whether an address belongs to the box, ignoring case.
func (o Ownership) Has(address string) bool {
	return slices.ContainsFunc(o, func(own string) bool { return strings.EqualFold(own, address) })
}

// SentByBox reports whether a message comes from one of the box's addresses.
func (o Ownership) SentByBox(message Message) bool {
	from, ok := SenderAddress(message.From)
	return ok && o.Has(from)
}

// SentToOthers reports whether the box sent a dated message to someone outside it.
func (o Ownership) SentToOthers(message Message) bool {
	if message.Date.IsZero() || !IsSent(message) || !o.SentByBox(message) {
		return false
	}
	return slices.ContainsFunc(recipientsOf(message), func(address string) bool { return !o.Has(address) })
}

func recipientsOf(message Message) []string {
	return slices.Concat(AddressesIn(message.To), AddressesIn(message.Cc), AddressesIn(message.Bcc))
}

// SenderAddress returns the bare address of a From header.
func SenderAddress(from string) (string, bool) {
	address, err := mail.ParseAddress(from)
	if err != nil {
		return "", false
	}
	return address.Address, true
}

// AddressesIn returns the bare addresses of an address list, or none when it is malformed.
func AddressesIn(list string) []string {
	parsed, err := mail.ParseAddressList(list)
	if err != nil {
		return nil
	}
	addresses := make([]string, 0, len(parsed))
	for _, address := range parsed {
		addresses = append(addresses, address.Address)
	}
	return addresses
}
