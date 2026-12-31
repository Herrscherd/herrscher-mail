package mail

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	emojiJoiner  = '\u200d'
	emojiVariant = '\ufe0f'
)

var (
	shortIssue = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#(\d+)$`)
	repoName   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

func normalizeTarget(kind, raw string) (string, error) {
	if !isLinkType(kind) {
		return "", ErrBadLinkType
	}
	if len(raw) > mailbox.MaxLinkTargetBytes {
		return "", ErrLinkTooLarge
	}
	switch kind {
	case linkSession:
		return sessionTarget(raw)
	case linkIssue:
		return issueTarget(raw)
	case linkEvent:
		return eventTarget(raw)
	case linkDrive:
		return driveTarget(raw)
	default:
		return projectTarget(raw)
	}
}

func isLinkType(kind string) bool {
	return slices.Contains([]string{linkSession, linkIssue, linkEvent, linkDrive, linkProject}, kind)
}

func isBlank(r rune) bool {
	return unicode.IsSpace(r) || isHidden(r)
}

func isHidden(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

func sessionTarget(raw string) (string, error) {
	if raw == "" || strings.ContainsFunc(raw, isBlank) {
		return "", ErrBadSessionLink
	}
	return raw, nil
}

func issueTarget(raw string) (string, error) {
	if strings.HasPrefix(raw, "https://") {
		return issueAddress(raw)
	}
	match := shortIssue.FindStringSubmatch(raw)
	if match == nil {
		return "", ErrBadIssueLink
	}
	number, ok := canonicalNumber(match[3])
	if !ok {
		return "", ErrBadIssueLink
	}
	return match[1] + "/" + match[2] + "#" + number, nil
}

func issueAddress(raw string) (string, error) {
	address, err := url.Parse(raw)
	if err != nil || strings.ContainsFunc(raw, isBlank) || address.Host == "" || address.User != nil || address.RawQuery != "" || address.Fragment != "" {
		return "", ErrBadIssueLink
	}
	segments := strings.Split(strings.Trim(address.Path, "/"), "/")
	last := len(segments) - 1
	if last < 2 || (segments[last-1] != "issues" && segments[last-1] != "pull") {
		return "", ErrBadIssueLink
	}
	number, ok := canonicalNumber(segments[last])
	if !ok {
		return "", ErrBadIssueLink
	}
	if !strings.EqualFold(address.Host, "github.com") {
		return raw, nil
	}
	if last != 3 || !repoName.MatchString(segments[0]) || !repoName.MatchString(segments[1]) {
		return "", ErrBadIssueLink
	}
	return segments[0] + "/" + segments[1] + "#" + number, nil
}

func canonicalNumber(digits string) (string, bool) {
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", false
	}
	number, err := strconv.Atoi(digits)
	if err != nil || number == 0 {
		return "", false
	}
	return strconv.Itoa(number), true
}

func eventTarget(raw string) (string, error) {
	name, identifier, found := strings.Cut(raw, ":")
	connection, ok := connectionName(name)
	if !found || !ok || identifier == "" || strings.ContainsFunc(identifier, isBlank) {
		return "", ErrBadEventLink
	}
	return connection + ":" + identifier, nil
}

func driveTarget(raw string) (string, error) {
	name, folder, found := strings.Cut(raw, ":")
	connection, ok := connectionName(name)
	if !found || !ok || strings.ContainsFunc(folder, isHidden) || strings.HasPrefix(folder, "/") || slices.Contains(strings.Split(folder, "/"), "..") {
		return "", ErrBadDriveLink
	}
	clean := path.Clean(folder)
	if clean == "." {
		return "", ErrBadDriveLink
	}
	return connection + ":" + clean, nil
}

func hidesText(name string) bool {
	runes := []rune(name)
	for index, character := range runes {
		joins := character == emojiJoiner && index > 0 && index+1 < len(runes) && endsEmoji(runes[index-1]) && unicode.Is(unicode.So, runes[index+1])
		if isHidden(character) && !joins {
			return true
		}
	}
	return false
}

func endsEmoji(character rune) bool {
	return character == emojiVariant || unicode.In(character, unicode.So, unicode.Sk)
}

func connectionName(raw string) (string, bool) {
	name, err := contracts.ParseConnectorName(raw)
	if err != nil {
		return "", false
	}
	return name.String(), true
}

func projectTarget(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || hidesText(name) {
		return "", ErrBadProjectLink
	}
	return name, nil
}
