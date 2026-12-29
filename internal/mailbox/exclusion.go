package mailbox

import (
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/idna"
)

var domainToken = regexp.MustCompile(`@([^\s<>,;"()]+)`)

// BadDomainError reports an excluded domain that is not a dotted domain name.
type BadDomainError struct {
	Domain string
}

func (e BadDomainError) Error() string {
	return fmt.Sprintf("%q is not a dotted domain name", e.Domain)
}

// Exclusions is the set of domains the operator excludes from the mailbox.
type Exclusions struct {
	domains []string
}

// ParseExclusions reads the comma separated domains of the exclusion setting.
func ParseExclusions(raw string) (Exclusions, error) {
	var excluded Exclusions
	for _, field := range strings.Split(raw, ",") {
		domain := asciiDomain(strings.ToLower(strings.TrimSpace(field)))
		if domain == "" {
			continue
		}
		if !validDomain(domain) {
			return Exclusions{}, BadDomainError{Domain: domain}
		}
		excluded.domains = append(excluded.domains, domain)
	}
	return excluded, nil
}

func validDomain(domain string) bool {
	for _, label := range strings.Split(domain, ".") {
		if label == "" || strings.ContainsAny(label, "@/\\ \t") {
			return false
		}
	}
	return strings.Contains(domain, ".")
}

// Empty reports whether no domain is excluded.
func (e Exclusions) Empty() bool {
	return len(e.domains) == 0
}

// Excludes reports whether an address in one of the headers belongs to an excluded domain.
func (e Exclusions) Excludes(headers ...string) bool {
	for _, header := range headers {
		for _, domain := range domainsOf(header) {
			if e.matches(domain) {
				return true
			}
		}
	}
	return false
}

// ExcludesMessage reports whether a stored message is excluded, including when its domain list was cut.
func (e Exclusions) ExcludesMessage(message Message) bool {
	return e.excludesAny(message.Domains, message.DomainsCut)
}

func (e Exclusions) excludesAny(domains []string, cut bool) bool {
	return !e.Empty() && (cut || slices.ContainsFunc(domains, e.matches))
}

// Keep returns the messages that no exclusion removes, in their order.
func (e Exclusions) Keep(messages []Message) []Message {
	kept := make([]Message, 0, len(messages))
	for index := range messages {
		if !e.ExcludesMessage(messages[index]) {
			kept = append(kept, messages[index])
		}
	}
	return kept
}

func (e Exclusions) matches(domain string) bool {
	for _, excluded := range e.domains {
		if domain == excluded || strings.HasSuffix(domain, "."+excluded) {
			return true
		}
	}
	return false
}

func domainsOf(header string) []string {
	addresses, err := mail.ParseAddressList(header)
	if err != nil {
		return domainsInText(header)
	}
	domains := make([]string, 0, len(addresses))
	for _, address := range addresses {
		domains = append(domains, DomainOf(address.Address))
	}
	return domains
}

func domainsInText(header string) []string {
	var domains []string
	for _, match := range domainToken.FindAllStringSubmatch(header, -1) {
		domains = append(domains, asciiDomain(strings.ToLower(strings.Trim(match[1], "."))))
	}
	return domains
}

// DomainOf returns the lower case ASCII domain of an address.
func DomainOf(address string) string {
	separator := strings.LastIndex(address, "@")
	if separator < 0 {
		return asciiDomain(strings.ToLower(strings.Trim(address, " <>")))
	}
	return asciiDomain(strings.ToLower(strings.Trim(address[separator+1:], " <>")))
}

func asciiDomain(domain string) string {
	ascii, err := idna.Lookup.ToASCII(domain)
	if err != nil {
		return domain
	}
	return ascii
}
