package mail

import (
	"context"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
	"github.com/Herrscherd/herrscher-mail/mailapi"
)

const gmailGroupSyntax = "{|}"

type metadataSearch struct {
	api     string
	http    *http.Client
	backoff time.Duration
}

func newMetadataSearch(api string, client *http.Client, backoff time.Duration) metadataSearch {
	return metadataSearch{api: api, http: client, backoff: backoff}
}

type boundSearch struct {
	search  metadataSearch
	config  contracts.ConnectorConfig
	secrets contracts.ConnectorSecrets
}

func (s metadataSearch) bind(config contracts.ConnectorConfig, secrets contracts.ConnectorSecrets) boundSearch {
	return boundSearch{search: s, config: config, secrets: secrets}
}

func (s metadataSearch) peer(_ context.Context, config contracts.ConnectorConfig, secrets contracts.ConnectorSecrets) (any, error) {
	if config.Kind == kindIMAP {
		return nil, ErrIMAPSearch
	}
	return s.bind(config, secrets), nil
}

func (b boundSearch) SearchMailMetadata(ctx context.Context, query mailapi.MailSearchQuery) ([]mailapi.MailMetadata, error) {
	if err := query.Validate(); err != nil {
		return nil, err
	}
	criteria, err := gmailCriteria(query)
	if err != nil {
		return nil, err
	}
	excluded, err := parseExclusions(b.config.Settings.Get(settingExclude))
	if err != nil {
		return nil, err
	}
	secret, err := b.secrets.Secret(ctx, contracts.ConnectorAccessToken)
	if err != nil {
		return nil, err
	}
	client := gmailClient{base: b.search.api, http: b.search.http, token: secret.Reveal(), backoff: b.search.backoff}
	identifiers, err := client.searchIDs(ctx, criteria, query.Limit)
	if err != nil {
		return nil, err
	}
	found := make([]mailapi.MailMetadata, 0, len(identifiers))
	for _, identifier := range identifiers {
		raw, err := client.metadata(ctx, identifier)
		if err != nil {
			return nil, err
		}
		if excluded.excludes(raw.addresses()...) {
			continue
		}
		found = append(found, raw.metadataResult())
	}
	return found, nil
}

func gmailCriteria(query mailapi.MailSearchQuery) (string, error) {
	exchanged := make([]string, 0, len(query.Participants))
	for _, participant := range query.Participants {
		address, err := mail.ParseAddress(participant)
		if err != nil || address.Address != participant || strings.ContainsAny(participant, gmailGroupSyntax) {
			return "", ErrSearchParticipant
		}
		exchanged = append(exchanged, fmt.Sprintf("from:%s to:%s cc:%s", participant, participant, participant))
	}
	return strings.Join([]string{
		fmt.Sprintf("after:%d", query.From.Unix()),
		fmt.Sprintf("before:%d", query.To.Unix()),
		"subject:\"" + strings.ReplaceAll(query.Subject, `"`, "") + "\"",
		"{" + strings.Join(exchanged, " ") + "}",
	}, " "), nil
}

func (c gmailClient) searchIDs(ctx context.Context, criteria string, limit int) ([]string, error) {
	var ids []string
	pageToken := ""
	for len(ids) < limit {
		query := url.Values{"q": {criteria}, paramMaxResults: {strconv.Itoa(min(limit-len(ids), pageSize))}}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		var page idPage
		if err := c.get(ctx, "/messages", query, &page); err != nil {
			return nil, err
		}
		for _, entry := range page.Messages {
			ids = append(ids, entry.ID)
		}
		if page.NextPageToken == "" {
			break
		}
		pageToken = page.NextPageToken
	}
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

func (m rawMessage) metadataResult() mailapi.MailMetadata {
	return mailapi.MailMetadata{
		ID:         m.ID,
		Subject:    mimetext.DecodeText(m.headerValue(mimetext.HeaderSubject)),
		From:       firstAddress(m.headerValue(mimetext.HeaderFrom)),
		Recipients: recipientAddresses(m.headerValue(mimetext.HeaderTo), m.headerValue(mimetext.HeaderCc)),
		Date:       m.date(),
	}
}

func firstAddress(header string) string {
	addresses, err := mail.ParseAddressList(header)
	if err != nil || len(addresses) == 0 {
		return ""
	}
	return addresses[0].Address
}

func recipientAddresses(headers ...string) []string {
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
