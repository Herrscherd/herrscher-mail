package gmail

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const secretToken = "ya29.token-value-never-printed"

func TestTheClientNeverPrintsItsToken(t *testing.T) {
	client := New("https://gmail.example.test", http.DefaultClient, secretToken, time.Millisecond)
	holders := map[string]any{
		"the client":                     client,
		"the client value":               *client,
		"a value holding the client":     struct{ held *Client }{client},
		"a value holding a client value": struct{ held Client }{*client},
	}
	for name, holder := range holders {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			got := fmt.Sprintf(verb, holder)
			if strings.Contains(got, secretToken) || strings.Contains(got, hex.EncodeToString([]byte(secretToken))) {
				t.Errorf("%s of %s prints the token: %q", verb, name, got)
			}
		}
	}
}

func TestAnErrorNeverCarriesTheToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		if _, err := fmt.Fprint(w, "refused for "+secretToken); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, server.Client(), secretToken, time.Millisecond)
	err := client.BatchModify(context.Background(), ModifyRequest{IDs: []string{"0a1"}})
	if err == nil {
		t.Fatal("a refused write returned no error")
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), secretToken) {
		t.Errorf("the error carries the token: %v", err)
	}
}

func TestABudgetBoundsACopyAndLeavesTheOriginalUnlimited(t *testing.T) {
	original := New("https://gmail.example.test", http.DefaultClient, secretToken, time.Millisecond)
	bounded := original.WithBudget(2)
	if !bounded.Covers(2) || bounded.Covers(3) {
		t.Errorf("a budget of 2 covers 2 = %t, covers 3 = %t, want true and false", bounded.Covers(2), bounded.Covers(3))
	}
	if !original.Covers(1 << 20) {
		t.Error("the original client is bounded by a copy's budget")
	}
}
