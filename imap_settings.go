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
	"github.com/Herrscherd/herrscher-mail/internal/smtp"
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
	settingSMTPHost     = "smtp_host"
	settingSMTPPort     = "smtp_port"
	settingSMTPSecurity = "smtp_security"
	settingSMTPPin      = "smtp_fingerprint"
	securityTLS         = "tls"
	securitySTARTTLS    = "starttls"
	defaultTLSPort      = "993"
	defaultSTARTTLSPort = "143"
	defaultSMTPTLSPort  = "465"
	defaultSMTPPort     = "587"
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
	smtp     smtpSettings
}

type smtpSettings struct {
	configured bool
	host       string
	port       string
	implicit   bool
	pinned     bool
	pin        [sha256.Size]byte
}

func (s imapSettings) config() imap.Config {
	config := imap.Config{Host: s.host, Port: s.port, ImplicitTLS: s.security == securityTLS, Timeouts: s.timeouts}
	if s.pinned {
		config.Pin = &s.pin
	}
	return config
}

func (s imapSettings) smtpConfig() smtp.Config {
	config := smtp.Config{Host: s.smtp.host, Port: s.smtp.port, ImplicitTLS: s.smtp.implicit, Timeouts: smtp.DefaultTimeouts()}
	if s.smtp.pinned {
		config.Pin = &s.smtp.pin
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
		pin, fingerprintErr := parseFingerprint(raw, ErrIMAPFingerprint)
		if fingerprintErr != nil {
			return imapSettings{}, fingerprintErr
		}
		settings.pinned = true
		settings.pin = pin
	}
	smtpConfig, err := parseSMTPSettings(config)
	if err != nil {
		return imapSettings{}, err
	}
	settings.smtp = smtpConfig
	return settings, nil
}

func parseSMTPSettings(config contracts.PluginConfig) (smtpSettings, error) {
	host := strings.TrimSpace(config.Get(settingSMTPHost))
	if host == "" {
		if strings.TrimSpace(config.Get(settingSMTPPort)) != "" || strings.TrimSpace(config.Get(settingSMTPSecurity)) != "" || strings.TrimSpace(config.Get(settingSMTPPin)) != "" {
			return smtpSettings{}, ErrSMTPNoHost
		}
		return smtpSettings{}, nil
	}
	settings := smtpSettings{configured: true, host: host}
	security := strings.ToLower(strings.TrimSpace(config.Get(settingSMTPSecurity)))
	if security == "" {
		security = securitySTARTTLS
	}
	if security != securityTLS && security != securitySTARTTLS {
		return smtpSettings{}, ErrSMTPInsecure
	}
	if !plainToken(host) {
		return smtpSettings{}, ErrSMTPSetting
	}
	settings.implicit = security == securityTLS
	port, err := smtpPort(config.Get(settingSMTPPort), settings.implicit)
	if err != nil {
		return smtpSettings{}, err
	}
	settings.port = port
	if raw := strings.TrimSpace(config.Get(settingSMTPPin)); raw != "" {
		pin, err := parseFingerprint(raw, ErrSMTPFingerprint)
		if err != nil {
			return smtpSettings{}, err
		}
		settings.pinned = true
		settings.pin = pin
	}
	return settings, nil
}

func smtpPort(raw string, implicit bool) (string, error) {
	if strings.TrimSpace(raw) == "" {
		if implicit {
			return defaultSMTPTLSPort, nil
		}
		return defaultSMTPPort, nil
	}
	return parsePort(raw, ErrSMTPSetting)
}

func imapPort(raw, security string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		if security == securitySTARTTLS {
			return defaultSTARTTLSPort, nil
		}
		return defaultTLSPort, nil
	}
	return parsePort(raw, ErrIMAPSetting)
}

func parsePort(raw string, invalid error) (string, error) {
	number, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || number < 1 || number > 65535 {
		return "", invalid
	}
	return strconv.Itoa(number), nil
}

func parseFingerprint(raw string, invalid error) ([sha256.Size]byte, error) {
	var pin [sha256.Size]byte
	clean := strings.ReplaceAll(strings.ToLower(raw), ":", "")
	decoded, err := hex.DecodeString(clean)
	if err != nil || len(decoded) != sha256.Size {
		return pin, invalid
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
			{Key: settingSMTPHost, Help: "mail.setting.smtp_host"},
			{Key: settingSMTPPort, Help: "mail.setting.smtp_port"},
			{Key: settingSMTPSecurity, Help: "mail.setting.smtp_security"},
			{Key: settingSMTPPin, Help: "mail.setting.smtp_fingerprint"},
			{Key: settingCalendar, Help: "mail.setting.calendar"},
			{Key: settingDrive, Help: "mail.setting.drive"},
			{Key: settingPassword, Help: "mail.setting.imap_password", Required: true, Secret: true},
		},
	}
}
