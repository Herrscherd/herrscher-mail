package mail

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
)

var domainToken = regexp.MustCompile(`@([^\s<>,;"()]+)`)

// ErrBadExclusion reports an excluded domain that is not a dotted domain name.
var ErrBadExclusion = errors.New("an excluded domain is a dotted domain name, such as bank.example")

type exclusions []string

func parseExclusions(raw string) (exclusions, error) {
	var domains exclusions
	for _, field := range strings.Split(raw, ",") {
		domain := strings.ToLower(strings.TrimSpace(field))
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
	return e.excludes(message.From, message.To, message.Cc)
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
		domains = append(domains, strings.ToLower(strings.Trim(match[1], ".")))
	}
	return domains
}

func domainOf(address string) string {
	separator := strings.LastIndex(address, "@")
	if separator < 0 {
		return strings.ToLower(strings.Trim(address, " <>"))
	}
	return strings.ToLower(strings.Trim(address[separator+1:], " <>"))
}
