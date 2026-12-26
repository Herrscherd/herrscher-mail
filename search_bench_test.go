package mail

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const benchmarkBodyWords = 1450

func benchmarkWords() []string {
	return strings.Fields("votre facture de mars est prête montant dû euros réunion budget trimestre équipe projet validé avec relecture contrat signé photos voici livraison colis adresse client compte service commande remboursement dossier rapport annuel chiffres attendus")
}

func benchmarkBody(index int) string {
	words := benchmarkWords()
	body := make([]string, 0, benchmarkBodyWords)
	for word := range benchmarkBodyWords {
		body = append(body, words[(index*7+word*13)%len(words)])
	}
	return strings.Join(body, " ")
}

func populateBenchmarkStore(b *testing.B, lib *library, count int) {
	b.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for index := range count {
		message := mailbox.Message{
			ID: fmt.Sprintf("m%05d", index), Subject: fmt.Sprintf("Sujet %d", index),
			From: fmt.Sprintf("Client %d <client%d@shop.example>", index%400, index%400), To: "me@example.test",
			Date: start.Add(time.Duration(index) * time.Minute), LabelIDs: []string{"INBOX"},
			Unread: index%9 == 0, Body: benchmarkBody(index),
		}
		if index%25 == 0 {
			message.Attachments = []mailbox.Attachment{{Name: "contrat-signé.pdf", Type: "application/pdf"}}
		}
		if err := lib.put(message); err != nil {
			b.Fatal(err)
		}
	}
	if err := lib.flush(); err != nil {
		b.Fatal(err)
	}
}

func benchmarkPlainReads(b *testing.B, lib *library) {
	b.Helper()
	for range b.N {
		entries := lib.list()
		for index := range entries {
			if _, err := lib.load(entries[index].ID); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func benchmarkSearch(b *testing.B, instance *contracts.ConnectorInstance, config contracts.ConnectorConfig, query string) {
	b.Helper()
	for range b.N {
		if _, err := instance.Run(context.Background(), operationSearch, contracts.OperationCall{
			Target: config.Instance, Values: map[string]string{paramQuery: query, paramLimit: "50"},
		}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchOverFiveThousandMessages(b *testing.B) {
	fake := newFakeGmail()
	connector, config := mailboxConfigExcluding(b, fake, "")
	instance, err := connector.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err = instance.Close(); err != nil {
			b.Error(err)
		}
	})
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		b.Fatal(err)
	}
	populateBenchmarkStore(b, lib, 5000)
	b.Run("plain reads", func(b *testing.B) { benchmarkPlainReads(b, lib) })
	b.Run("search with enough matches", func(b *testing.B) { benchmarkSearch(b, instance, config, "budget validé") })
	b.Run("search reading every message", func(b *testing.B) { benchmarkSearch(b, instance, config, "budget introuvable") })
}

func BenchmarkFoldOfANonLatinBody(b *testing.B) {
	body := strings.Repeat("Счёт за март готов ", 5000)
	for range b.N {
		newFoldTable().text(body)
	}
}

func BenchmarkExcerptOfARepetitiveBody(b *testing.B) {
	body := mailbox.Message{Body: strings.Repeat("a", 2<<20)}.Bounded().Body
	terms := []string{strings.Repeat("a", maxQueryBytes-1) + "b"}
	folds := newFoldTable()
	for range b.N {
		folds.excerpt(body, terms)
	}
}
