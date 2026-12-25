package mail

import (
	"net/mail"
	"testing"
)

func TestDecodeTextReadsQAndBWordsInEveryKnownCharset(t *testing.T) {
	cases := map[string]string{
		"=?UTF-8?Q?Dupont=2C_Jean?=":                "Dupont, Jean",
		"=?UTF-8?B?RmFjdHVyZQ==?=":                  "Facture",
		"=?ISO-8859-1?Q?Fran=E7ois?=":               "François",
		"=?UTF-8?Q?Jean?= =?UTF-8?Q?_Dupont?=":      "Jean Dupont",
		"Re: =?UTF-8?Q?Caf=C3=A9?= du matin":        "Re: Café du matin",
		"sans mot encodé":                           "sans mot encodé",
		"=?UTF-8?Q?a?=\t=?UTF-8?B?Yg==?=":           "ab",
		"=?UTF-8?q?x_y?=":                           "x y",
		"=?UTF-8?Q?=FF?=":                           "=?UTF-8?Q?=FF?=",
		"=?UTF-8?B?!!!?= reste":                     "=?UTF-8?B?!!!?= reste",
		"=?ISO-2022-JP?B?GyRCJWYlOSVIGyhC?=":        "ユスト",
		"=?windows-1252?Q?Prix_=80_=85_l=92offre?=": "Prix € … l’offre",
		"=?US-ASCII?Q?caf=E9?=":                     "café",
		"=?us-ascii?Q?facture?=":                    "facture",
		"=?ISO-8859-1?Q?l=92offre?=":                "l’offre",
		"=?UTF-8*fr?Q?caf=C3=A9?=":                  "café",
		"=?windows-1252?Q?a=81b?=":                  "=?windows-1252?Q?a=81b?=",
		"=?Shift_JIS?B?g4aDWINn?= =?UTF-8?Q?!?=":    "ユスト!",
		"=?EUC-KR?Q?a=FF?=":                         "=?EUC-KR?Q?a=FF?=",
		"=?ISO-2022-KR?Q?abc?=":                     "=?ISO-2022-KR?Q?abc?=",
		"=?X-UNKNOWN?Q?a=E9b?=":                     "=?X-UNKNOWN?Q?a=E9b?=",
		"=?X-UNKNOWN?Q?a=E9b?= =?UTF-8?Q?c?=":       "=?X-UNKNOWN?Q?a=E9b?= =?UTF-8?Q?c?=",
		"=?UTF-8?Q?a=0Ab?=":                         "=?UTF-8?Q?a=0Ab?=",
		"=?UTF-8?Q?a=0Db?= =?UTF-8?Q?c?=":           "=?UTF-8?Q?a=0Db?= =?UTF-8?Q?c?=",
		"=?UTF-8?Q?=C2=85?=":                        "=?UTF-8?Q?=C2=85?=",
		"a=?b?c":                                    "a=?b?c",
		"=?UTF-8?Q?Dupont=2C_Jean?= <x@ex.test>":    "Dupont, Jean <x@ex.test>",
		"=?UTF-8?B?YWLD?= =?UTF-8?B?qWNk?=":         "abécd",
		"=?UTF-8?B?YWLD?= =?UTF-8?B?qWNk?= fin":     "abécd fin",
		"=?UTF-8?B?YWLD?= =?UTF-8?Q?=A9cd?=":        "abécd",
		"=?UTF-8?B?YWLD?=  =?UTF-8?B?!!!?= x":       "=?UTF-8?B?YWLD?=  =?UTF-8?B?!!!?= x",
		"=?UTF-8?B?YWLD?= =?UTF-8?Q?=FF?=":          "=?UTF-8?B?YWLD?= =?UTF-8?Q?=FF?=",
		"=?UTF-8?Q?a=0Ab?= =?UTF-8?Q?c?=":           "=?UTF-8?Q?a=0Ab?= =?UTF-8?Q?c?=",
	}
	for input, want := range cases {
		if got := decodeText(input); got != want {
			t.Errorf("decodeText(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDisplayAddressesQuotesDecodedNamesAndKeepsAddressesExact(t *testing.T) {
	cases := map[string]string{
		"=?UTF-8?Q?Dupont=2C_Jean?= <jean@shop.example>":    `"Dupont, Jean" <jean@shop.example>`,
		`"\" <x@bank.example>" <a@shop.example>`:            `"\" <x@bank.example>" <a@shop.example>`,
		"<a@shop.example>":                                  "a@shop.example",
		"Ada Lovelace <ada@shop.example>, bob@work.test":    "Ada Lovelace <ada@shop.example>, bob@work.test",
		"=?UTF-8?Q?a=0Ab?= <x@ex.test>":                     `"=?UTF-8?Q?a=0Ab?=" <x@ex.test>`,
		"\"a\u0085b\" <x@ex.test>":                          "x@ex.test",
		"\"Long\tNom\" <x@ex.test>":                         "Long Nom <x@ex.test>",
		"=?UTF-8?B?YWLD?= =?UTF-8?B?qWNk?= fin <x@ex.test>": "abécd fin <x@ex.test>",
		"=?UTF-8?B?YWLD?= =?X-UNKNOWN?B?GyRC?= <x@ex.test>": `"=?UTF-8?B?YWLD?= =?X-UNKNOWN?B?GyRC?=" <x@ex.test>`,
		"=?UTF-8?B?YWLD?= =?UTF-8?B?!!!?= fin <x@ex.test>":  `"=?UTF-8?B?YWLD?= =?UTF-8?B?!!!?= fin" <x@ex.test>`,
		"=?UTF-8?Q?=80?= <x@ex.test>":                       `"=?UTF-8?Q?=80?=" <x@ex.test>`,
		"=?UTF-8?Q?=3D=3FUTF-8=3FQ=3Fx=3F=3D?= <x@ex.test>": `"=?UTF-8?Q?x?=" <x@ex.test>`,
		`"=?UTF-8?Q?Dupont=2C_Jean?=" <x@ex.test>`:          `"Dupont, Jean" <x@ex.test>`,
		`x@ex.test (=?UTF-8?Q?Ren=C3=A9e?=)`:                "Renée <x@ex.test>",
		`"a  b" <x@ex.test>`:                                `"a  b" <x@ex.test>`,
		`" a" <x@ex.test>`:                                  `" a" <x@ex.test>`,
		"=?x@ex.test":                                       "=?x@ex.test",
		"\ufdd0UTF-8?Q?a?= <x@ex.test>":                     "\ufdd0UTF-8?Q?a?= <x@ex.test>",
		"=?ISO-2022-JP?B?GyRCJWYlOSVIGyhC?= <x@ex.test>":    "ユスト <x@ex.test>",
		"=?windows-1252?Q?L=92offre=2C_SA?= <x@ex.test>":    `"L’offre, SA" <x@ex.test>`,
		"=?X-UNKNOWN?Q?a=E9b?= <x@ex.test>":                 `"=?X-UNKNOWN?Q?a=E9b?=" <x@ex.test>`,
		`"x@shop.example, y"@bank.example`:                  `"x@shop.example, y"@bank.example`,
		`"a b"@bank.example`:                                `"a b"@bank.example`,
		`Jean <"a b"@bank.example>`:                         `Jean <"a b"@bank.example>`,
		`"x@shop.example, y"@bank.example, bob@work.test`:   `"x@shop.example, y"@bank.example, bob@work.test`,
		"": "",
	}
	for input, want := range cases {
		if got := displayAddresses(input); got != want {
			t.Errorf("displayAddresses(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDisplayAddressesParsesBackToTheSameAddresses(t *testing.T) {
	headers := []string{
		"=?UTF-8?Q?Dupont=2C_Jean?= <jean@shop.example>",
		`"a\"b\\c; d" <jean@shop.example>`,
		`"a\"b\\c d" <jean@shop.example>, =?UTF-8?Q?Ren=C3=A9e?= <r@ex.test>`,
		`"x@shop.example, y"@bank.example`,
		`"a b"@bank.example`,
		`Jean <"x@shop.example, y"@bank.example>, bob@work.test`,
	}
	for _, header := range headers {
		shown := displayAddresses(header)
		want, err := mail.ParseAddressList(header)
		if err != nil {
			t.Fatal(err)
		}
		got, err := mail.ParseAddressList(shown)
		if err != nil {
			t.Fatalf("displayed %q does not parse: %v", shown, err)
		}
		if len(got) != len(want) {
			t.Fatalf("displayed %q holds %d addresses, want %d", shown, len(got), len(want))
		}
		for index := range want {
			if got[index].Address != want[index].Address || got[index].Name != want[index].Name {
				t.Errorf("displayed %q: address %d = %+v, want %+v", shown, index, got[index], want[index])
			}
		}
	}
}

func TestAttachmentNamesAreDecodedAndKeepTheirExtension(t *testing.T) {
	raw := rawMessage{Payload: messagePart{MimeType: "multipart/mixed", Parts: []messagePart{
		{PartID: "1", MimeType: "application/pdf", Filename: "=?UTF-8?Q?facture_=C3=A9t=C3=A9.pdf?="},
	}}}
	message := newMessage(raw)
	if len(message.Attachments) != 1 || message.Attachments[0].Name != "facture été.pdf" {
		t.Fatalf("attachments = %+v, want the decoded name", message.Attachments)
	}
}

func TestTheSearchMetadataSubjectIsDecodedAndItsAddressesAreNot(t *testing.T) {
	raw := rawMessage{Payload: messagePart{Headers: []header{
		{Name: "Subject", Value: "=?UTF-8?Q?Facture_=C3=A9t=C3=A9?="},
		{Name: "From", Value: "=?UTF-8?Q?Dupont=2C_Jean?= <jean@shop.example>"},
	}}}
	metadata := raw.metadataResult()
	if metadata.Subject != "Facture été" {
		t.Errorf("subject = %q, want the decoded subject", metadata.Subject)
	}
	if metadata.From != "jean@shop.example" {
		t.Errorf("from = %q, want the bare address", metadata.From)
	}
}
