package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/mail"
	"sort"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"
)

const (
	settingIMAPHost = "imap_host"
	settingIMAPUser = "imap_user"
	imapInbox       = "INBOX"
)

var errIMAPSettings = errors.New("an IMAP account needs an imap_host and an imap_user")

type dialer func(ctx context.Context, address string) (net.Conn, error)

type imapSearch struct {
	dial dialer
}

// NewIMAPSearcher returns the IMAP metadata search, dialling its server over TLS.
func NewIMAPSearcher() contracts.MailMetadataSearcher {
	return imapSearch{dial: tlsDialer}
}

func tlsDialer(ctx context.Context, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	conn := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, errors.Join(err, raw.Close())
	}
	return conn, nil
}

func (s imapSearch) SearchMailMetadata(ctx context.Context, config contracts.ConnectorConfig, secrets contracts.ConnectorSecrets, query contracts.MailSearchQuery) ([]contracts.MailMetadata, error) {
	if err := query.Validate(); err != nil {
		return nil, err
	}
	criteria, err := imapCriteria(query)
	if err != nil {
		return nil, err
	}
	host := config.Settings.Get(settingIMAPHost)
	user := config.Settings.Get(settingIMAPUser)
	if host == "" || user == "" {
		return nil, errIMAPSettings
	}
	excluded, err := parseExclusions(config.Settings.Get(settingExclude))
	if err != nil {
		return nil, err
	}
	secret, err := secrets.Secret(ctx, contracts.ConnectorAccessToken)
	if err != nil {
		return nil, err
	}
	conn, err := s.dial(ctx, host)
	if err != nil {
		return nil, err
	}
	if err = conn.SetDeadline(imapDeadline(ctx)); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	client := imapclient.New(conn, nil)
	found, err := searchInbox(client, user, secret.Reveal(), criteria, query, excluded)
	return found, errors.Join(err, client.Close())
}

func imapDeadline(ctx context.Context) time.Time {
	deadline := time.Now().Add(httpTimeout)
	if contextDeadline, ok := ctx.Deadline(); ok && contextDeadline.Before(deadline) {
		return contextDeadline
	}
	return deadline
}

func searchInbox(client *imapclient.Client, user, token string, criteria *imap.SearchCriteria, query contracts.MailSearchQuery, excluded exclusions) ([]contracts.MailMetadata, error) {
	if err := client.WaitGreeting(); err != nil {
		return nil, err
	}
	if err := client.Authenticate(sasl.NewOAuthBearerClient(&sasl.OAuthBearerOptions{Username: user, Token: token})); err != nil {
		return nil, err
	}
	if _, err := client.Select(imapInbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return nil, err
	}
	found, err := client.Search(criteria, nil).Wait()
	if err != nil {
		return nil, err
	}
	newest := newestNumbers(found.All, query.Limit)
	if len(newest) == 0 {
		return []contracts.MailMetadata{}, nil
	}
	return fetchHeaders(client, newest, query, excluded)
}

func imapCriteria(query contracts.MailSearchQuery) (*imap.SearchCriteria, error) {
	if len(query.Participants) == 0 {
		return nil, ErrSearchParticipant
	}
	criteria := &imap.SearchCriteria{
		Since:  query.From,
		Before: query.To,
		Header: []imap.SearchCriteriaHeaderField{{Key: "Subject", Value: query.Subject}},
	}
	for _, participant := range query.Participants {
		address, err := mail.ParseAddress(participant)
		if err != nil || address.Address != participant {
			return nil, ErrSearchParticipant
		}
		criteria.Or = append(criteria.Or, [2]imap.SearchCriteria{
			{Header: []imap.SearchCriteriaHeaderField{{Key: "From", Value: participant}}},
			{Or: [][2]imap.SearchCriteria{{
				{Header: []imap.SearchCriteriaHeaderField{{Key: "To", Value: participant}}},
				{Header: []imap.SearchCriteriaHeaderField{{Key: "Cc", Value: participant}}},
			}}},
		})
	}
	return criteria, nil
}

func newestNumbers(all imap.NumSet, limit int) []uint32 {
	set, ok := all.(imap.SeqSet)
	if !ok {
		return nil
	}
	numbers, _ := set.Nums()
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] > numbers[j] })
	if len(numbers) > limit {
		numbers = numbers[:limit]
	}
	return numbers
}

func headerFieldNames() []string {
	return []string{"SUBJECT", "FROM", "TO", "CC", "DATE", "MESSAGE-ID", "REFERENCES", "IN-REPLY-TO"}
}

func fetchHeaders(client *imapclient.Client, numbers []uint32, query contracts.MailSearchQuery, excluded exclusions) ([]contracts.MailMetadata, error) {
	var set imap.SeqSet
	set.AddNum(numbers...)
	options := &imap.FetchOptions{
		BodySection: []*imap.FetchItemBodySection{{
			Specifier:    imap.PartSpecifierHeader,
			HeaderFields: headerFieldNames(),
			Peek:         true,
		}},
	}
	buffers, err := client.Fetch(set, options).Collect()
	if err != nil {
		return nil, err
	}
	found := make([]contracts.MailMetadata, 0, len(buffers))
	for _, buffer := range buffers {
		if len(buffer.BodySection) == 0 {
			continue
		}
		metadata, ok, err := headerMetadata(buffer.BodySection[0].Bytes)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if query.Thread != "" && metadata.Thread != query.Thread {
			continue
		}
		if excluded.excludes(append(append([]string{}, metadata.Recipients...), metadata.From)...) {
			continue
		}
		found = append(found, metadata)
	}
	return found, nil
}

func headerMetadata(raw []byte) (contracts.MailMetadata, bool, error) {
	message, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return contracts.MailMetadata{}, false, err
	}
	identifier := message.Header.Get("Message-Id")
	if identifier == "" {
		return contracts.MailMetadata{}, false, nil
	}
	return contracts.MailMetadata{
		ID:         identifier,
		Thread:     threadOf(message.Header),
		Subject:    message.Header.Get("Subject"),
		From:       firstAddressOf(message.Header.Get("From")),
		Recipients: recipientsOf(message.Header.Get("To"), message.Header.Get("Cc")),
		Date:       parsedDate(message.Header),
	}, true, nil
}

func parsedDate(header mail.Header) time.Time {
	date, err := mail.ParseDate(header.Get("Date"))
	if err != nil {
		return time.Time{}
	}
	return date
}

func threadOf(header mail.Header) string {
	if root := firstMessageID(header.Get("References")); root != "" {
		return root
	}
	if parent := firstMessageID(header.Get("In-Reply-To")); parent != "" {
		return parent
	}
	return bareMessageID(header.Get("Message-Id"))
}

func bareMessageID(identifier string) string {
	return strings.Trim(strings.TrimSpace(identifier), "<>")
}

func firstMessageID(header string) string {
	fields := strings.Fields(header)
	if len(fields) == 0 {
		return ""
	}
	return bareMessageID(fields[0])
}

func firstAddressOf(header string) string {
	addresses, err := mail.ParseAddressList(header)
	if err != nil || len(addresses) == 0 {
		return ""
	}
	return addresses[0].Address
}

func recipientsOf(headers ...string) []string {
	var recipients []string
	for _, header := range headers {
		addresses, err := mail.ParseAddressList(header)
		if err != nil {
			continue
		}
		for _, address := range addresses {
			recipients = append(recipients, address.Address)
		}
	}
	return recipients
}
