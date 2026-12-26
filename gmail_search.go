package mail

import (
	"context"
	"fmt"
	"net/http"
	"net/mail"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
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
	client := newRemote(b.search.api, b.search.http, secret.Reveal(), b.search.backoff)
	identifiers, err := client.SearchIDs(ctx, criteria, query.Limit)
	if err != nil {
		return nil, err
	}
	found := make([]mailapi.MailMetadata, 0, len(identifiers))
	for _, identifier := range identifiers {
		metadata, err := client.Metadata(ctx, identifier)
		if err != nil {
			return nil, err
		}
		if excluded.Excludes(metadata.Addresses()...) {
			continue
		}
		found = append(found, metadataResult(metadata.Message()))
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

func metadataResult(message mailbox.Message) mailapi.MailMetadata {
	return mailapi.MailMetadata{
		ID:         message.ID,
		Subject:    mimetext.DecodeText(message.Subject),
		From:       firstAddress(message.From),
		Recipients: slices.Concat(mailbox.AddressesIn(message.To), mailbox.AddressesIn(message.Cc)),
		Date:       message.Date,
	}
}

func firstAddress(header string) string {
	addresses, err := mail.ParseAddressList(header)
	if err != nil || len(addresses) == 0 {
		return ""
	}
	return addresses[0].Address
}
