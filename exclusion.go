package mail

import (
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/idna"
)

var domainToken = regexp.MustCompile(`@([^\s<>,;"()]+)`)

type exclusions []string

func parseExclusions(raw string) (exclusions, error) {
	var domains exclusions
	for _, field := range strings.Split(raw, ",") {
		domain := asciiDomain(strings.ToLower(strings.TrimSpace(field)))
		if domain == "" {
			continue
		}
		if !validDomain(domain) {
			return nil, fmt.Errorf("%q: %w", domain, ErrBadExclusion)
		}
		domains = append(domains, domain)
	}
	return domains, nil
}

func validDomain(domain string) bool {
	for _, label := range strings.Split(domain, ".") {
		if label == "" || strings.ContainsAny(label, "@/\\ \t") {
			return false
		}
	}
	return strings.Contains(domain, ".")
}

func (e exclusions) excludes(headers ...string) bool {
	for _, header := range headers {
		for _, domain := range domainsOf(header) {
			if e.matches(domain) {
				return true
			}
		}
	}
	return false
}

func (e exclusions) excludesMessage(message Message) bool {
	if len(e) == 0 {
		return false
	}
	return message.DomainsCut || slices.ContainsFunc(message.Domains, e.matches)
}

func (e exclusions) keep(messages []Message) []Message {
	kept := make([]Message, 0, len(messages))
	for index := range messages {
		if !e.excludesMessage(messages[index]) {
			kept = append(kept, messages[index])
		}
	}
	return kept
}

func (e exclusions) matches(domain string) bool {
	for _, excluded := range e {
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
		domains = append(domains, domainOf(address.Address))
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

func domainOf(address string) string {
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
