package imap

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func partClient(t *testing.T, sent *string, reply func(command string) string) *Client {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { closeQuietly(client); closeQuietly(server) })
	go func() {
		line, err := bufio.NewReader(server).ReadString('\n')
		if err != nil {
			return
		}
		*sent = line
		if _, err = fmt.Fprint(server, reply(line)); err != nil {
			return
		}
	}()
	c := &Client{raw: client, conn: client, reader: bufio.NewReader(client), stop: func() bool { return true }, command: 5 * time.Second}
	t.Cleanup(c.Close)
	return c
}

func partReply(header, body string) string {
	return fmt.Sprintf("* 1 FETCH (UID 7 BODY[2.MIME]<0> {%d}\r\n%s BODY[2]<0> {%d}\r\n%s)\r\nT1 OK FETCH completed\r\n",
		len(header), header, len(body), body)
}

func TestFetchPartReturnsTheHeaderAndTheBodyWithoutMarkingAnything(t *testing.T) {
	var sent string
	c := partClient(t, &sent, func(string) string {
		return partReply("Content-Type: text/csv\r\n\r\n", "a;b\r\n")
	})
	section, found, err := c.FetchPart(7, "2", 64)
	if err != nil || !found || section.Missing || section.Truncated {
		t.Fatalf("FetchPart() = %+v, %t, %v, want the part found and whole", section, found, err)
	}
	if section.Header != "Content-Type: text/csv\r\n\r\n" || section.Body != "a;b\r\n" {
		t.Fatalf("FetchPart() = header %q body %q, want the header and the body of part 2", section.Header, section.Body)
	}
	if !strings.Contains(sent, "BODY.PEEK[2.MIME]") || !strings.Contains(sent, "BODY.PEEK[2]<0.65") || strings.Contains(sent, "BODY[2]") {
		t.Fatalf("command = %q, want PEEK sections of part 2 with a bound", sent)
	}
}

func TestFetchPartCutsTheBodyAtTheLimit(t *testing.T) {
	c := partClient(t, new(string), func(string) string {
		return partReply("Content-Type: text/plain\r\n\r\n", "01234")
	})
	section, found, err := c.FetchPart(7, "2", 4)
	if err != nil || !found {
		t.Fatalf("FetchPart() = %v, %t, want the part found", err, found)
	}
	if section.Body != "0123" || !section.Truncated {
		t.Fatalf("FetchPart() body %q truncated %t, want %q truncated", section.Body, section.Truncated, "0123")
	}
}

func TestFetchPartKeepsALiteralLargerThanTheDefaultBound(t *testing.T) {
	body := strings.Repeat("z", literalKeep+1024)
	c := partClient(t, new(string), func(string) string {
		return partReply("Content-Type: application/octet-stream\r\n\r\n", body)
	})
	section, found, err := c.FetchPart(7, "2", len(body)+1)
	if err != nil || !found {
		t.Fatalf("FetchPart() = %v, %t, want the part found", err, found)
	}
	if len(section.Body) != len(body) || section.Truncated {
		t.Fatalf("FetchPart() kept %d bytes truncated %t, want the whole %d bytes", len(section.Body), section.Truncated, len(body))
	}
}

func TestFetchPartReportsAPartTheServerDoesNotSend(t *testing.T) {
	c := partClient(t, new(string), func(string) string {
		return "* 1 FETCH (UID 7 FLAGS (\\Seen))\r\nT1 OK FETCH completed\r\n"
	})
	section, found, err := c.FetchPart(7, "2", 64)
	if err != nil || !found || !section.Missing {
		t.Fatalf("FetchPart() = %+v, %t, %v, want the message found and the part missing", section, found, err)
	}
}

func TestFetchPartReportsAMessageTheServerNoLongerHolds(t *testing.T) {
	c := partClient(t, new(string), func(string) string {
		return "T1 OK FETCH completed\r\n"
	})
	_, found, err := c.FetchPart(7, "2", 64)
	if err != nil || found {
		t.Fatalf("FetchPart() of a gone message = found %t, %v, want not found and no error", found, err)
	}
}

func TestFetchPartRefusesAPartNumberThatIsNotOne(t *testing.T) {
	for _, part := range []string{"", "2)", "2 BODY[]", "a", "1..2", "1.", ".1"} {
		c := &Client{}
		if _, _, err := c.FetchPart(7, part, 64); !errors.Is(err, ErrMalformed) {
			t.Errorf("FetchPart(%q) = %v, want ErrMalformed before anything is sent", part, err)
		}
	}
}

func TestFetchPartTakesTheMessageHeaderWhenItsOnlyPartHasNone(t *testing.T) {
	header := "Content-Type: application/pdf\r\nContent-Transfer-Encoding: base64\r\n\r\n"
	c := partClient(t, new(string), func(string) string {
		return fmt.Sprintf("* 1 FETCH (UID 7 BODY[HEADER]<0> {%d}\r\n%s BODY[1.MIME]<0> NIL BODY[1]<0> {4}\r\nQUJD)\r\nT1 OK FETCH completed\r\n", len(header), header)
	})
	section, found, err := c.FetchPart(7, "1", 64)
	if err != nil || !found || section.Header != header || section.Body != "QUJD" {
		t.Fatalf("FetchPart() = %+v, %t, %v, want the header of the message", section, found, err)
	}
}

func TestFetchPartReportsANilBodyAsAMissingPart(t *testing.T) {
	c := partClient(t, new(string), func(string) string {
		return "* 1 FETCH (UID 7 BODY[2.MIME]<0> NIL BODY[2]<0> NIL)\r\nT1 OK FETCH completed\r\n"
	})
	section, found, err := c.FetchPart(7, "2", 64)
	if err != nil || !found || !section.Missing {
		t.Fatalf("FetchPart() = %+v, %t, %v, want the part missing, not the word NIL as its content", section, found, err)
	}
}

func TestFetchPartKeepsNoMoreThanTheLimitOfALiteralTheServerDidNotCut(t *testing.T) {
	limit := literalKeep + 10
	c := partClient(t, new(string), func(string) string {
		return partReply("Content-Type: text/plain\r\n\r\n", strings.Repeat("z", limit+4096))
	})
	section, found, err := c.FetchPart(7, "2", limit)
	if err != nil || !found || !section.Truncated || len(section.Body) != limit {
		t.Fatalf("FetchPart() kept %d bytes, truncated %t, %v, want %d bytes and a cut", len(section.Body), section.Truncated, err, limit)
	}
}
