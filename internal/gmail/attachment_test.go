package gmail

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const attachedMessage = `{"id":"m1","payload":{"mimeType":"multipart/mixed","partId":"","parts":[
	{"partId":"0","mimeType":"text/plain","body":{"size":4,"data":"aGk"}},
	{"partId":"1","mimeType":"text/csv","filename":"ventes.csv",
		"headers":[{"name":"Content-Type","value":"text/csv; charset=\"iso-8859-1\""}],
		"body":{"attachmentId":"att-1","size":%d}}
]}}`

type attachmentServer struct {
	message     string
	content     string
	attachments atomic.Int32
	server      *httptest.Server
}

func newAttachmentServer(t *testing.T, size int, content string, status int) *attachmentServer {
	t.Helper()
	fake := &attachmentServer{message: strings.Replace(attachedMessage, "%d", strconv.Itoa(size), 1), content: content}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/messages/m1" && status != 0:
			w.WriteHeader(status)
		case r.URL.Path == "/messages/m1":
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(fake.message)); err != nil {
				t.Error(err)
			}
		case r.URL.Path == "/messages/m1/attachments/att-1":
			fake.attachments.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"size":` + strconv.Itoa(len(fake.content)) + `,"data":"` + fake.content + `"}`)); err != nil {
				t.Error(err)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func encodedData(text string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(text))
}

func TestAttachmentReadsTheContentByItsPartIdentifier(t *testing.T) {
	const body = "ville;total\nParis;12\n"
	fake := newAttachmentServer(t, len(body), encodedData(body), 0)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	got, err := client.Attachment(context.Background(), "m1", "1", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Data) != body || got.Type != "text/csv" || got.Charset != "iso-8859-1" {
		t.Fatalf("Attachment() = type %q charset %q data %q, want the csv with its charset", got.Type, got.Charset, got.Data)
	}
	if fake.attachments.Load() != 1 {
		t.Fatalf("attachment downloads = %d, want 1", fake.attachments.Load())
	}
}

func TestAttachmentRefusesAPartMissingFromTheMessage(t *testing.T) {
	fake := newAttachmentServer(t, 3, encodedData("abc"), 0)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	if _, err := client.Attachment(context.Background(), "m1", "7", 1<<20); !errors.Is(err, ErrNoPart) {
		t.Fatalf("Attachment() of an absent part = %v, want ErrNoPart", err)
	}
}

func TestAttachmentRefusesADeclaredSizeAboveTheLimitBeforeDownloading(t *testing.T) {
	fake := newAttachmentServer(t, 2000, encodedData("abc"), 0)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	_, err := client.Attachment(context.Background(), "m1", "1", 1000)
	var tooLarge AttachmentTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Size != 2000 || tooLarge.Limit != 1000 {
		t.Fatalf("Attachment() above the limit = %v, want an AttachmentTooLargeError of 2000 over 1000", err)
	}
	if fake.attachments.Load() != 0 {
		t.Fatalf("attachment downloads = %d, want none before the refusal", fake.attachments.Load())
	}
}

func TestAttachmentRefusesAnAnswerLargerThanTheLimit(t *testing.T) {
	content := strings.Repeat("a", 3000)
	fake := newAttachmentServer(t, 10, encodedData(content), 0)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	_, err := client.Attachment(context.Background(), "m1", "1", 1000)
	var tooLarge AttachmentTooLargeError
	if !errors.As(err, &tooLarge) && !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("Attachment() with a content above the limit = %v, want a too large refusal", err)
	}
}

func TestAttachmentReportsAMessageGoneFromGmail(t *testing.T) {
	fake := newAttachmentServer(t, 3, encodedData("abc"), http.StatusNotFound)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	_, err := client.Attachment(context.Background(), "m1", "1", 1<<20)
	var failure StatusError
	if !errors.As(err, &failure) || failure.Code != http.StatusNotFound {
		t.Fatalf("Attachment() of a gone message = %v, want a StatusError 404", err)
	}
}

func TestAttachmentRefusesAContentThatIsNotBase64(t *testing.T) {
	fake := newAttachmentServer(t, 3, "!!!!", 0)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	if _, err := client.Attachment(context.Background(), "m1", "1", 1<<20); !errors.Is(err, ErrUnreadableAnswer) {
		t.Fatalf("Attachment() with broken base64 = %v, want ErrUnreadableAnswer", err)
	}
}

func TestAttachmentRefusesContentLargerThanItsDeclaredSize(t *testing.T) {
	content := strings.Repeat("a", 1500)
	fake := newAttachmentServer(t, 10, encodedData(content), 0)
	client := New(fake.server.URL, fake.server.Client(), "token", time.Millisecond)
	_, err := client.Attachment(context.Background(), "m1", "1", 1000)
	if _, refused := errors.AsType[AttachmentTooLargeError](err); !refused {
		t.Fatalf("Attachment() with 1500 bytes under a declared 10 = %v, want an AttachmentTooLargeError", err)
	}
}

func TestAttachmentReportsAMissingAttachmentAsGone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/attachments/att-1") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(strings.Replace(attachedMessage, "%d", "3", 1))); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, server.Client(), "token", time.Millisecond)
	_, err := client.Attachment(context.Background(), "m1", "1", 1<<20)
	if !errors.Is(err, ErrNoPart) {
		t.Fatalf("Attachment() with the attachment gone = %v, want ErrNoPart", err)
	}
}
