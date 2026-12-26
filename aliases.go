package mail

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	aliasesFile          = "aliases.json"
	pathSendAs           = "/settings/sendAs"
	operationAliases     = "aliases"
	verificationAccepted = "accepted"
	keyAliasesEmpty      = "mail.aliases.empty"
	keyAliasPrimary      = "mail.alias.primary"
	keyAliasDefault      = "mail.alias.default"
	keyAliasUnverified   = "mail.alias.unverified"
)

type sendAsEntry struct {
	Address      string `json:"sendAsEmail"`
	DisplayName  string `json:"displayName"`
	Primary      bool   `json:"isPrimary"`
	Default      bool   `json:"isDefault"`
	Verification string `json:"verificationStatus"`
}

type sendAsAnswer struct {
	SendAs []sendAsEntry `json:"sendAs"`
}

// Alias is a sender address the mailbox may write from: its own address or a send-as alias.
type Alias struct {
	Address      string `json:"address"`
	DisplayName  string `json:"display_name,omitempty"`
	Primary      bool   `json:"primary"`
	Default      bool   `json:"default"`
	Verification string `json:"verification,omitempty"`
}

func (c gmailClient) sendAs(ctx context.Context) ([]sendAsEntry, error) {
	var answer sendAsAnswer
	if err := c.get(ctx, pathSendAs, nil, &answer); err != nil {
		return nil, err
	}
	return answer.SendAs, nil
}

func aliasesOf(entries []sendAsEntry) []Alias {
	aliases := make([]Alias, 0, len(entries))
	for _, entry := range entries {
		if entry.Address != "" {
			aliases = append(aliases, Alias(entry))
		}
	}
	return aliases
}

func (a Alias) verified() bool {
	return a.Primary || a.Verification == verificationAccepted
}

func (a Alias) header() string {
	if a.DisplayName == "" {
		return a.Address
	}
	named := mail.Address{Name: a.DisplayName, Address: a.Address}
	return named.String()
}

func (s *gmailSync) refreshAliases(ctx context.Context) error {
	return refreshAliasesWith(ctx, s.client, s.library)
}

func refreshAliasesWith(ctx context.Context, client gmailClient, lib *library) error {
	entries, err := client.sendAs(ctx)
	if err != nil {
		return err
	}
	return lib.writeJSON(aliasesFile, aliasesOf(entries))
}

func (a *account) knownAliases() ([]Alias, error) {
	var aliases []Alias
	_, err := a.draftStore().readJSON(aliasesFile, &aliases)
	if errors.Is(err, errCorrupt) {
		return nil, ErrUnreadableAliases
	}
	return aliases, err
}

func (a *account) visibleAliases() ([]Alias, error) {
	known, err := a.knownAliases()
	if err != nil {
		return nil, err
	}
	kept := make([]Alias, 0, len(known))
	for _, alias := range known {
		if !a.exclusions.Excludes(alias.Address) {
			kept = append(kept, alias)
		}
	}
	return kept, nil
}

func (a *account) verifiedAliases() ([]Alias, error) {
	visible, err := a.visibleAliases()
	if err != nil {
		return nil, err
	}
	verified := make([]Alias, 0, len(visible))
	for _, alias := range visible {
		if alias.verified() {
			verified = append(verified, alias)
		}
	}
	return verified, nil
}

func (a *account) verifiedAlias(address string) (Alias, bool, error) {
	verified, err := a.verifiedAliases()
	if err != nil {
		return Alias{}, false, err
	}
	for _, alias := range verified {
		if strings.EqualFold(alias.Address, address) {
			return alias, true, nil
		}
	}
	return Alias{}, false, nil
}

func (a *account) selfAddresses() ([]string, error) {
	return a.provider.selfAddresses(a)
}

func (g gmailProvider) selfAddresses(acct *account) ([]string, error) {
	own, err := g.ownAddress(acct)
	if err != nil {
		return nil, err
	}
	known, err := acct.knownAliases()
	if err != nil {
		return nil, err
	}
	addresses := make([]string, 0, len(known)+1)
	if own != "" {
		addresses = append(addresses, own)
	}
	for _, alias := range known {
		addresses = append(addresses, alias.Address)
	}
	return addresses, nil
}

func (a *account) isOwn(address string) (bool, error) {
	own, err := a.ownAddress()
	if err != nil {
		return false, err
	}
	return own != "" && strings.EqualFold(address, own), nil
}

func (a *account) chooseSender(requested string) (string, error) {
	address, err := mail.ParseAddress(requested)
	if err != nil {
		return "", ErrUnknownSender
	}
	pick, err := a.senderFor(address.Address)
	if err != nil {
		return "", err
	}
	if !pick.found {
		return "", ErrUnknownSender
	}
	return pick.from, nil
}

func (a *account) defaultSender() (string, error) {
	verified, err := a.verifiedAliases()
	if err != nil {
		return "", err
	}
	for _, alias := range verified {
		if alias.Default {
			return alias.header(), nil
		}
	}
	return a.ownAddress()
}

type senderPick struct {
	from  string
	found bool
}

func (a *account) replySender(message mailbox.Message) (senderPick, error) {
	for _, list := range []string{message.From, message.To, message.Cc, message.Bcc} {
		received, parseErr := mail.ParseAddressList(list)
		if parseErr != nil {
			continue
		}
		for _, address := range received {
			pick, err := a.senderFor(address.Address)
			if err != nil || pick.found {
				return pick, err
			}
		}
	}
	return senderPick{}, nil
}

func (a *account) senderFor(address string) (senderPick, error) {
	alias, verified, err := a.verifiedAlias(address)
	if err != nil {
		return senderPick{}, err
	}
	if verified {
		return senderPick{from: alias.header(), found: true}, nil
	}
	own, err := a.isOwn(address)
	if err != nil || !own {
		return senderPick{}, err
	}
	return senderPick{from: address, found: true}, nil
}

func (a *account) senderVerified(from string) (bool, error) {
	address, parsed := senderAddress(from)
	if !parsed {
		return false, nil
	}
	pick, err := a.senderFor(address)
	return pick.found, err
}

func (a *account) sentFromOwn(draft Draft) (bool, error) {
	address, parsed := senderAddress(draft.From)
	if !parsed {
		return false, nil
	}
	return a.isOwn(address)
}

func senderAddress(from string) (string, bool) {
	address, err := mail.ParseAddress(from)
	if err != nil {
		return "", false
	}
	return address.Address, true
}

func aliasList(_ context.Context, box *account, _ contracts.OperationCall) (contracts.OperationOutput, error) {
	found, err := box.visibleAliases()
	if err != nil {
		return contracts.OperationOutput{}, err
	}
	if found == nil {
		found = []Alias{}
	}
	return contracts.OperationOutput{Data: found}, nil
}

func aliasesText(view contracts.TextView) (string, error) {
	var found []Alias
	if err := json.Unmarshal(view.Data, &found); err != nil {
		return "", err
	}
	if len(found) == 0 {
		return view.Text(keyAliasesEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(found))
	for _, alias := range found {
		line := alias.Address
		if alias.DisplayName != "" {
			line += "  " + alias.DisplayName
		}
		if alias.Primary {
			line += "  " + view.Text(keyAliasPrimary, nil)
		}
		if alias.Default {
			line += "  " + view.Text(keyAliasDefault, nil)
		}
		if !alias.verified() {
			line += "  " + view.Text(keyAliasUnverified, nil)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func aliasOperation() contracts.Operation[*account] {
	return contracts.NewOperation(contracts.OperationSpec{
		Name: operationAliases, Help: "mail.op.aliases", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []contracts.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, aliasList).WithText(aliasesText)
}
