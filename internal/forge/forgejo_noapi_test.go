package forge

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// countingTransport counts every request that reaches the network layer and
// never lets one through, so a leak shows up as a count rather than as traffic.
type countingTransport struct{ n *int }

func (c countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	*c.n++
	return nil, errors.New("blocked by test")
}

// Regression for #204: without a base URL the client used to fall back to
// codeberg.org and send the self-hosted token there. Now every verb refuses
// before a request is built.
func TestForgejoClient_EmptyBaseURL_SendsNothing(t *testing.T) {
	var sent int
	old := http.DefaultTransport
	http.DefaultTransport = countingTransport{&sent}
	t.Cleanup(func() { http.DefaultTransport = old })

	ctx := context.Background()
	c := NewForgejoClient("tok", "")
	desc := "d"
	calls := map[string]func() error{
		"GET":        func() error { _, err := c.ListRepos(ctx, "o"); return err },
		"POST":       func() error { _, err := c.CreateRepo(ctx, "r", true); return err },
		"PATCH":      func() error { _, err := c.UpdateRepo(ctx, "o", "r", &desc, nil, nil); return err },
		"PUT topics": func() error { _, err := c.SetTopics(ctx, "o", "r", []string{"a"}); return err },
		"PUT file":   func() error { _, err := c.PutFile(ctx, "o", "r", "f", []byte("x"), "m", ""); return err },
		"GET file":   func() error { _, _, _, err := c.GetFile(ctx, "o", "r", "f"); return err },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, ErrNoForgejoAPI) {
			t.Errorf("%s: err = %v, want ErrNoForgejoAPI", name, err)
		}
	}
	if sent != 0 {
		t.Errorf("sent %d requests, want 0", sent)
	}
}
