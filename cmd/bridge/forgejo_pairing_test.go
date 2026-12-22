package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/freaxnx01/bridge/internal/forge"
)

// pairRecorder records every request that reaches the network layer and never
// lets one through.
type pairRecorder struct{ urls *[]string }

func (r pairRecorder) RoundTrip(q *http.Request) (*http.Response, error) {
	*r.urls = append(*r.urls, q.URL.String())
	return nil, errors.New("blocked by test")
}

// Regression for #204: a token resolves from the git-forgejo .envrc but
// BRIDGE_FORGEJO_API is absent everywhere. Every command path must report the
// missing base instead of sending the token to a fallback host.
func TestForgejoCallers_NoAPIBase_SendNothing(t *testing.T) {
	if _, err := exec.LookPath("direnv"); err != nil {
		t.Skip("direnv not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "git-forgejo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".envrc"), []byte("export FORGEJO_TOKEN=envrc-tok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "cfg"))
	if out, err := exec.Command("direnv", "allow", dir).CombinedOutput(); err != nil {
		t.Fatalf("direnv allow: %v: %s", err, out)
	}
	t.Setenv("BRIDGE_REPOS_ROOT", root)
	t.Setenv("BRIDGE_BASE", "")
	t.Setenv("BRIDGE_FORGEJO_API", "")
	t.Setenv("FORGEJO_TOKEN", "")

	var sent []string
	old := http.DefaultTransport
	http.DefaultTransport = pairRecorder{&sent}
	t.Cleanup(func() { http.DefaultTransport = old })
	ctx := context.Background()

	if _, err := issueCreatorFor("forgejo", "freax"); !errors.Is(err, forge.ErrNoForgejoAPI) {
		t.Errorf("issueCreatorFor err = %v, want ErrNoForgejoAPI", err)
	}
	c := clientForMCP([]string{root})("forgejo", "freax")
	if c == nil {
		t.Fatal("want a client that reports the missing base, got nil")
	}
	if _, err := c.ListOpenIssues(ctx, "freax", "r"); !errors.Is(err, forge.ErrNoForgejoAPI) {
		t.Errorf("mcp err = %v, want ErrNoForgejoAPI", err)
	}
	t.Setenv("FORGEJO_TOKEN", "env-tok")
	if _, err := clientFor("forgejo").ListOpenIssues(ctx, "freax", "r"); !errors.Is(err, forge.ErrNoForgejoAPI) {
		t.Errorf("clientFor err = %v, want ErrNoForgejoAPI", err)
	}
	if len(sent) != 0 {
		t.Errorf("sent requests: %v", sent)
	}
}
