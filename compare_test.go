package mail

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type testFile struct {
	part      string
	name      string
	mediaType string
	charset   string
	data      []byte
}

func (f *fakeGmail) addWithFiles(id, from string, when time.Time, files ...testFile) {
	raw := gmailMessage(id, from, "Devis", "corps du message", []string{"INBOX"}, when)
	raw.ThreadID = "tA"
	for _, file := range files {
		attachment := "att-" + id + "-" + file.part
		headers := []header{{Name: "Content-Type", Value: file.mediaType}}
		if file.charset != "" {
			headers[0].Value += "; charset=" + file.charset
		}
		raw.Payload.Parts = append(raw.Payload.Parts, messagePart{
			PartID: file.part, MimeType: file.mediaType, Filename: file.name, Headers: headers,
			Body: partBody{AttachmentID: attachment, Size: int64(len(file.data))},
		})
		f.attachments[id+"/"+attachment] = file.data
	}
	f.add(raw)
}

func textFile(name, text string) testFile {
	return testFile{part: "1", name: name, mediaType: "text/plain", charset: "utf-8", data: []byte(text)}
}

func comparedMailbox(t *testing.T, fake *fakeGmail) (*connector.Instance, connector.Config) {
	t.Helper()
	instance, conn, config := builtMailbox(t, fake)
	if err := conn.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	return instance, config
}

func runCompare(t *testing.T, instance *connector.Instance, config connector.Config, id, part string) (comparison, error) {
	t.Helper()
	output, err := instance.Run(context.Background(), operationCompare, connector.OperationCall{
		Target: config.Instance, Values: map[string]string{paramID: id, paramPart: part},
	})
	if err != nil {
		return comparison{}, err
	}
	return decoded[comparison](t, output.Data), nil
}

func threadedThree(t *testing.T) (*fakeGmail, *connector.Instance, connector.Config) {
	t.Helper()
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "Ana <ana@shop.example>", when.Add(-2*time.Hour), textFile("devis_v1.txt", "ligne 1\nligne 2\n"))
	fake.addWithFiles("cb", "Ana <ana@shop.example>", when.Add(-time.Hour), textFile("devis_v2.txt", "ligne 1\nligne 2 modifiée\nligne 3\n"))
	instance, config := comparedMailbox(t, fake)
	return fake, instance, config
}

func TestCompareShowsTheDiffWithTheVersionOfTheSameThread(t *testing.T) {
	fake, instance, config := threadedThree(t)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Previous == nil || got.Previous.ID != "ca" || got.Previous.Name != "devis_v1.txt" {
		t.Fatalf("previous version = %+v, want the message ca with devis_v1.txt", got.Previous)
	}
	if got.Identical || !got.Read || got.TooLong {
		t.Fatalf("comparison = identical %t read %t too long %t, want a readable difference", got.Identical, got.Read, got.TooLong)
	}
	if want := "- ligne 2\n+ ligne 2 modifiée\n+ ligne 3"; got.Diff != want {
		t.Fatalf("diff = %q, want %q", got.Diff, want)
	}
	for _, path := range fake.paths {
		if strings.Contains(path, "batchModify") || strings.HasSuffix(path, "/send") {
			t.Fatalf("compare sent %q, want reads only", path)
		}
	}
}

func TestCompareNeverChoosesOrNamesAnExcludedMessage(t *testing.T) {
	_, instance, config := threadedThree(t)
	lib, err := openLibrary(filepath.Join(config.Dir, config.Instance.String()))
	if err != nil {
		t.Fatal(err)
	}
	excluded := mailbox.Message{
		ID: "cx", From: "Ana <ana@bank.example>", Thread: "tA", Date: syncWhen().Add(-90 * time.Minute),
		Attachments: []mailbox.Attachment{{Part: "1", Name: "devis_v3.txt", Type: "text/plain", Size: 4}},
	}
	if err = lib.Put(excluded.Bounded()); err != nil {
		t.Fatal(err)
	}
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Previous == nil || got.Previous.ID != "ca" {
		t.Fatalf("previous version = %+v, want ca, never the excluded cx", got.Previous)
	}
	if _, err := runCompare(t, instance, config, "cx", ""); !errors.Is(err, ErrNoMessage) {
		t.Fatalf("compare of an excluded message = %v, want ErrNoMessage", err)
	}
}

func TestCompareWithoutAnEarlierVersionIsAnAnswerNotAnError(t *testing.T) {
	_, instance, config := threadedThree(t)
	got, err := runCompare(t, instance, config, "ca", "")
	if err != nil {
		t.Fatalf("compare of the first version = %v, want an answer", err)
	}
	if got.Previous != nil || got.Identical || got.Diff != "" {
		t.Fatalf("comparison = %+v, want no previous version and no difference", got)
	}
}

func TestCompareSaysWhenTheBytesAreIdentical(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), textFile("plan.txt", "même\n"))
	fake.addWithFiles("cb", "ana@shop.example", when, textFile("plan_v2.txt", "même\n"))
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Identical || got.Diff != "" || got.Previous == nil {
		t.Fatalf("comparison = %+v, want identical bytes and no diff", got)
	}
}

func TestCompareComparesOnlyTheBytesOfAnUnreadableType(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), testFile{part: "1", name: "scan.pdf", mediaType: "application/pdf", data: []byte("%PDF-1 a")})
	fake.addWithFiles("cb", "ana@shop.example", when, testFile{part: "1", name: "scan_v2.pdf", mediaType: "application/pdf", data: []byte("%PDF-1 b")})
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Read || got.Identical || got.Diff != "" || got.Previous == nil {
		t.Fatalf("comparison = %+v, want the sizes and a difference, no read and no diff", got)
	}
}

func docxBytes(t *testing.T, paragraphs ...string) []byte {
	t.Helper()
	var body strings.Builder
	for _, paragraph := range paragraphs {
		fmt.Fprintf(&body, `<w:p><w:r><w:t>%s</w:t></w:r></w:p>`, paragraph)
	}
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	entry, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body.String() + `</w:body></w:document>`
	if _, err := entry.Write([]byte(document)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestCompareReadsTheParagraphsOfAWordDocument(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	word := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), testFile{part: "1", name: "contrat.docx", mediaType: word, data: docxBytes(t, "Article 1", "Durée : un an")})
	fake.addWithFiles("cb", "ana@shop.example", when, testFile{part: "1", name: "contrat_v2.docx", mediaType: word, data: docxBytes(t, "Article 1", "Durée : deux ans")})
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Read || got.Diff != "- Durée : un an\n+ Durée : deux ans" {
		t.Fatalf("comparison = read %t diff %q, want the changed paragraph", got.Read, got.Diff)
	}
}

func TestCompareReadsAFileByItsNameWhenItsDeclaredTypeSaysNothing(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), testFile{part: "1", name: "prix.csv", mediaType: "application/octet-stream", data: []byte("a;1\n")})
	fake.addWithFiles("cb", "ana@shop.example", when, testFile{part: "1", name: "prix_v2.CSV", mediaType: "application/vnd.ms-excel", data: []byte("a;2\n")})
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Read || got.Diff != "- a;1\n+ a;2" {
		t.Fatalf("comparison = read %t diff %q, want the changed line", got.Read, got.Diff)
	}
}

func TestCompareReadsTheAttachmentThatIsTheWholeGmailMessage(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	for id, text := range map[string]string{"ca": "un\n", "cb": "deux\n"} {
		raw := gmailMessage(id, "ana@shop.example", "Scan", "", []string{"INBOX"}, when.Add(time.Duration(len(text))*time.Hour))
		raw.Payload.PartID, raw.Payload.MimeType, raw.Payload.Filename, raw.Payload.Parts = "", "text/plain", "scan.txt", nil
		raw.Payload.Body = partBody{AttachmentID: "att", Size: int64(len(text))}
		fake.attachments[id+"/att"] = []byte(text)
		fake.add(raw)
	}
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil || got.Diff != "- un\n+ deux" {
		t.Fatalf("comparison = %+v, %v, want the diff of the two files", got, err)
	}
}

func TestCompareSaysWhenOnlyTheFormattingChanged(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), testFile{part: "1", name: "a.docx", mediaType: docxMediaType, data: docxBytes(t, "Durée")})
	fake.addWithFiles("cb", "ana@shop.example", when, testFile{part: "1", name: "a_v2.docx", mediaType: docxMediaType, data: docxBytes(t, "Du</w:t><w:t>rée")})
	instance, config := comparedMailbox(t, fake)
	output, err := instance.Run(context.Background(), operationCompare, connector.OperationCall{Target: config.Instance, Values: map[string]string{paramID: "cb"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded[comparison](t, output.Data); got.Identical || !got.Read || got.Diff != "" {
		t.Fatalf("comparison = %+v, want different bytes and no changed line", got)
	}
	raw, err := json.Marshal(output.Data)
	if err != nil {
		t.Fatal(err)
	}
	text, err := compareText(connector.TextView{Data: raw, Text: func(key string, _ map[string]any) string { return key }})
	if err != nil || !strings.HasSuffix(text, keyCompareSameText) {
		t.Fatalf("text = %q, %v, want it to say that the text is the same", text, err)
	}
}

func TestCompareSaysWhenTheContentHasTooManyLines(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	long := strings.Repeat("x\n", 2001)
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), textFile("a.txt", long))
	fake.addWithFiles("cb", "ana@shop.example", when, textFile("a_v2.txt", long+"y\n"))
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.TooLong || got.Diff != "" {
		t.Fatalf("comparison = too long %t diff of %d bytes, want too long and no diff", got.TooLong, len(got.Diff))
	}
}

func TestCompareCutsTheDiffAtSixtyFourKibibytesAndSaysSo(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	before := strings.Repeat(strings.Repeat("a", 60)+"\n", 1500)
	after := strings.Repeat(strings.Repeat("b", 60)+"\n", 1500)
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), textFile("a.txt", before))
	fake.addWithFiles("cb", "ana@shop.example", when, textFile("a_v2.txt", after))
	instance, config := comparedMailbox(t, fake)
	got, err := runCompare(t, instance, config, "cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.DiffCut || len(got.Diff) > compareDiffBytes {
		t.Fatalf("diff cut %t with %d bytes, want a cut diff of at most %d bytes", got.DiffCut, len(got.Diff), compareDiffBytes)
	}
}

func TestCompareRefusesAnAttachmentAboveTheLimitBeforeDownloadingIt(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), textFile("a.txt", "un\n"))
	fake.addWithFiles("cb", "ana@shop.example", when, textFile("a_v2.txt", "deux\n"))
	raw := fake.messages["cb"]
	raw.Payload.Parts[1].Body.Size = mailbox.MaxAttachmentBytes + 1
	fake.messages["cb"] = raw
	instance, config := comparedMailbox(t, fake)
	if _, err := runCompare(t, instance, config, "cb", ""); !isAttachmentTooLarge(err) {
		t.Fatalf("compare above the limit = %v, want a too large refusal", err)
	}
	for _, path := range fake.paths {
		if strings.Contains(path, "/attachments/") {
			t.Fatalf("compare downloaded %q above the limit, want a refusal before any download", path)
		}
	}
}

func isAttachmentTooLarge(err error) bool {
	return errors.Is(err, ErrAttachmentTooLarge)
}

func TestCompareReportsAMessageGoneFromGmail(t *testing.T) {
	fake, instance, config := threadedThree(t)
	fake.remove("cb")
	if _, err := runCompare(t, instance, config, "cb", ""); !errors.Is(err, ErrMessageGone) {
		t.Fatalf("compare of a message gone from Gmail = %v, want ErrMessageGone", err)
	}
}

func TestCompareReportsAnAttachmentGoneFromGmail(t *testing.T) {
	fake, instance, config := threadedThree(t)
	delete(fake.attachments, "cb/att-cb-1")
	if _, err := runCompare(t, instance, config, "cb", ""); !errors.Is(err, ErrAttachmentGone) {
		t.Fatalf("compare of an attachment gone from Gmail = %v, want ErrAttachmentGone", err)
	}
}

func TestCompareAsksForThePartWhenThereAreSeveralAttachments(t *testing.T) {
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), textFile("a.txt", "un\n"))
	fake.addWithFiles("cb", "ana@shop.example", when,
		testFile{part: "1", name: "Plan.txt", mediaType: "text/plain", data: []byte("deux\n")},
		testFile{part: "2", name: "notes.txt", mediaType: "text/plain", data: []byte("trois\n")})
	instance, config := comparedMailbox(t, fake)
	if _, err := runCompare(t, instance, config, "cb", ""); !errors.Is(err, ErrPartNeeded) {
		t.Fatalf("compare without a part of two attachments = %v, want ErrPartNeeded", err)
	}
	got, err := runCompare(t, instance, config, "cb", "plan.TXT")
	if err != nil {
		t.Fatal(err)
	}
	if got.Current.Name != "Plan.txt" || got.Previous != nil {
		t.Fatalf("compare by file name = %+v, want Plan.txt compared with no earlier version named plan", got)
	}
}

func TestChooseAttachmentNamesTheAttachmentByPartOrFileName(t *testing.T) {
	one := []mailbox.Attachment{{Part: "1", Name: "plan.txt"}}
	two := []mailbox.Attachment{{Part: "1", Name: "Plan.txt"}, {Part: "2", Name: "notes.txt"}}
	twins := []mailbox.Attachment{{Part: "1", Name: "plan.txt"}, {Part: "2", Name: "PLAN.TXT"}}
	cases := []struct {
		name        string
		attachments []mailbox.Attachment
		wanted      string
		want        string
		err         error
	}{
		{"one attachment without a part", one, "", "1", nil},
		{"no attachment", nil, "", "", ErrNoAttachmentCompare},
		{"several attachments without a part", two, "", "", ErrPartNeeded},
		{"by part identifier", two, "2", "2", nil},
		{"by file name in any case", two, "NOTES.txt", "2", nil},
		{"unknown name", two, "budget.txt", "", ErrNoAttachmentCompare},
		{"file name held twice", twins, "plan.txt", "", ErrPartNeeded},
		{"part identifier wins over a name", []mailbox.Attachment{{Part: "1", Name: "2"}, {Part: "2", Name: "x.txt"}}, "2", "2", nil},
	}
	for _, tc := range cases {
		got, err := chooseAttachment(mailbox.Message{Attachments: tc.attachments}, tc.wanted)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: chooseAttachment() error = %v, want %v", tc.name, err, tc.err)
			continue
		}
		if err == nil && got.Part != tc.want {
			t.Errorf("%s: chooseAttachment() = part %q, want %q", tc.name, got.Part, tc.want)
		}
	}
}
