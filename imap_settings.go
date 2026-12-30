package mail

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/mail"
	"strconv"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
)

const (
	kindIMAP            = "imap"
	settingHost         = "host"
	settingPort         = "port"
	settingSecurity     = "security"
	settingUser         = "user"
	settingAddress      = "address"
	settingAliases      = "aliases"
	settingFingerprint  = "fingerprint"
	settingPassword     = "password"
	securityTLS         = "tls"
	securitySTARTTLS    = "starttls"
	defaultTLSPort      = "993"
	defaultSTARTTLSPort = "143"
)

type imapSettings struct {
	host     string
	port     string
	security string
	user     string
	address  string
	aliases  []string
	pinned   bool
	pin      [sha256.Size]byte
	exclude  string
	timeouts imap.Timeouts
}

func (s imapSettings) config() imap.Config {
	config := imap.Config{Host: s.host, Port: s.port, ImplicitTLS: s.security == securityTLS, Timeouts: s.timeouts}
	if s.pinned {
		config.Pin = &s.pin
	}
	return config
}

func parseIMAPSettings(config contracts.PluginConfig) (imapSettings, error) {
	settings := imapSettings{
		host:     strings.TrimSpace(config.Get(settingHost)),
		security: strings.ToLower(strings.TrimSpace(config.Get(settingSecurity))),
		user:     strings.TrimSpace(config.Get(settingUser)),
		address:  strings.TrimSpace(config.Get(settingAddress)),
		exclude:  config.Get(settingExclude),
		timeouts: imap.DefaultTimeouts(),
	}
	if settings.security == "" {
		settings.security = securityTLS
	}
	if settings.security != securityTLS && settings.security != securitySTARTTLS {
		return imapSettings{}, ErrIMAPInsecure
	}
	if !plainToken(settings.host) || !plainToken(settings.user) {
		return imapSettings{}, ErrIMAPSetting
	}
	if !imap.ASCIIOnly(settings.user) {
		return imapSettings{}, ErrIMAPNonASCII
	}
	if settings.address == "" {
		settings.address = settings.user
	}
	if !isMailAddress(settings.address) {
		return imapSettings{}, ErrIMAPAddress
	}
	aliases, err := parseAliases(config.Get(settingAliases))
	if err != nil {
		return imapSettings{}, err
	}
	settings.aliases = aliases
	port, err := imapPort(config.Get(settingPort), settings.security)
	if err != nil {
		return imapSettings{}, err
	}
	settings.port = port
	if raw := strings.TrimSpace(config.Get(settingFingerprint)); raw != "" {
		pin, err := parseFingerprint(raw)
		if err != nil {
			return imapSettings{}, err
		}
		settings.pinned = true
		settings.pin = pin
	}
	return settings, nil
}

func imapPort(raw, security string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if security == securitySTARTTLS {
			return defaultSTARTTLSPort, nil
		}
		return defaultTLSPort, nil
	}
	number, err := strconv.Atoi(raw)
	if err != nil || number < 1 || number > 65535 {
		return "", ErrIMAPSetting
	}
	return strconv.Itoa(number), nil
}

func parseFingerprint(raw string) ([sha256.Size]byte, error) {
	var pin [sha256.Size]byte
	clean := strings.ReplaceAll(strings.ToLower(raw), ":", "")
	decoded, err := hex.DecodeString(clean)
	if err != nil || len(decoded) != sha256.Size {
		return pin, ErrIMAPFingerprint
	}
	copy(pin[:], decoded)
	return pin, nil
}

func parseAliases(raw string) ([]string, error) {
	var aliases []string
	for _, field := range strings.Split(raw, ",") {
		address := strings.TrimSpace(field)
		if address == "" {
			continue
		}
		if !isMailAddress(address) {
			return nil, fmt.Errorf("%q: %w", address, ErrIMAPAliases)
		}
		aliases = append(aliases, address)
	}
	return aliases, nil
}

func isMailAddress(text string) bool {
	parsed, err := mail.ParseAddress(text)
	return err == nil && parsed.Address == text
}

func plainToken(text string) bool {
	return text != "" && !strings.ContainsAny(text, " \t\r\n\x00")
}

func imapKind() connector.Kind {
	return connector.Kind{
		Name: kindIMAP, Help: "mail.kind.imap", SignIn: connector.SignInKeys,
		Settings: []connector.Setting{
			{Key: settingHost, Help: "mail.setting.imap_host", Required: true},
			{Key: settingPort, Help: "mail.setting.imap_port"},
			{Key: settingSecurity, Help: "mail.setting.imap_security"},
			{Key: settingUser, Help: "mail.setting.imap_user", Required: true},
			{Key: settingAddress, Help: "mail.setting.imap_address"},
			{Key: settingAliases, Help: "mail.setting.imap_aliases"},
			{Key: settingFingerprint, Help: "mail.setting.imap_fingerprint"},
			{Key: settingExclude, Help: "mail.setting.exclude"},
			{Key: settingFollowup, Help: "mail.setting.followup"},
			{Key: settingCalendar, Help: "mail.setting.calendar"},
			{Key: settingPassword, Help: "mail.setting.imap_password", Required: true, Secret: true},
		},
	}
}
