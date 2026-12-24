package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// fakeOwnerTokens is the .envrc lookup remote.GitHubToken stands for: alice
// carries the same token dispatch.env does, bob a different one, carol none.
func fakeOwnerTokens(_ []string, owner string) (string, bool) {
	switch owner {
	case "alice":
		return "tok-env", true
	case "bob":
		return "tok-bob", true
	}
	return "", false
}

func TestDispatchClients_ForOwner(t *testing.T) {
	cases := []struct {
		name, envToken, owner string
		wantClient, wantNew   bool
	}{
		{"sameTokenAsEnv", "tok-env", "alice", true, false},
		{"differentToken", "tok-env", "bob", true, true},
		{"envFallback", "tok-env", "carol", true, false},
		{"noTokenAnywhere", "", "carol", false, false},
		{"lookupOnlyNoEnv", "", "bob", true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := newDispatchClients(nil, c.envToken, "https://example.invalid", fakeOwnerTokens).forOwner(c.owner)
			if (got.gh != nil) != c.wantClient || got.newOwner != c.wantNew {
				t.Errorf("forOwner(%s) = client:%v new:%v, want client:%v new:%v",
					c.owner, got.gh != nil, got.newOwner, c.wantClient, c.wantNew)
			}
		})
	}
}

func TestDispatchClients_ForOwner_LooksUpOncePerOwner(t *testing.T) {
	calls := 0
	d := newDispatchClients(nil, "", "", func(_ []string, _ string) (string, bool) {
		calls++
		return "", false
	})
	d.forOwner("bob")
	d.forOwner("bob")
	if calls != 1 {
		t.Errorf("lookup calls = %d, want 1", calls)
	}
}

func TestDispatchClients_ForOwner_SendsOwnersToken(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	d := newDispatchClients(nil, "tok-env", srv.URL, fakeOwnerTokens)
	ctx := context.Background()
	for _, owner := range []string{"alice", "bob"} {
		c := d.forOwner(owner)
		if c.gh == nil {
			t.Fatalf("no client for %s", owner)
		}
		if _, err := c.gh.ListOpenIssues(ctx, owner, "x"); err != nil {
			t.Fatalf("ListOpenIssues(%s): %v", owner, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if got := seen["/repos/alice/x/issues"]; got != "Bearer tok-env" {
		t.Errorf("alice read with %q, want the env token", got)
	}
	if got := seen["/repos/bob/x/issues"]; got != "Bearer tok-bob" {
		t.Errorf("bob read with %q, want its own token", got)
	}
}
