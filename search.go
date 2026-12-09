package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/mailapi"
)

// ErrSearchParticipant reports a mail search naming a correspondent that is not an address, or naming none.
var ErrSearchParticipant = errors.New("a mail search names one or more participants, each an email address")

type metadataSearch struct {
	api  string
	http *http.Client
}

func newMetadataSearch(api string, client *http.Client) metadataSearch {
	return metadataSearch{api: api, http: client}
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
	client := gmailClient{base: b.search.api, http: b.search.http, token: secret.Reveal(), backoff: defaultBackoff}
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
		if query.Thread != "" && raw.ThreadID != query.Thread {
			continue
		}
		if excluded.excludes(raw.addresses()...) {
			continue
		}
		found = append(found, raw.metadataResult())
	}
	return found, nil
}

func gmailCriteria(query mailapi.MailSearchQuery) (string, error) {
	if len(query.Participants) == 0 {
		return "", ErrSearchParticipant
	}
	terms := []string{
		fmt.Sprintf("after:%d", query.From.Unix()),
		fmt.Sprintf("before:%d", query.To.Unix()),
		"subject:\"" + strings.ReplaceAll(query.Subject, `"`, "") + "\"",
	}
	for _, participant := range query.Participants {
		address, err := mail.ParseAddress(participant)
		if err != nil || address.Address != participant {
			return "", ErrSearchParticipant
		}
		terms = append(terms, fmt.Sprintf("{from:%s to:%s cc:%s}", participant, participant, participant))
	}
	return strings.Join(terms, " "), nil
}

func (c gmailClient) searchIDs(ctx context.Context, criteria string, limit int) ([]string, error) {
	var ids []string
	pageToken := ""
	for len(ids) < limit {
		query := url.Values{"q": {criteria}, "maxResults": {strconv.Itoa(min(limit-len(ids), pageSize))}}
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
		Thread:     m.ThreadID,
		Subject:    m.headerValue(headerSubject),
		From:       firstAddress(m.headerValue(headerFrom)),
		Recipients: recipientAddresses(m.headerValue(headerTo), m.headerValue(headerCc)),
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
