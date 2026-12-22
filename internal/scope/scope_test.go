package scope

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestAllows_Table(t *testing.T) {
	s := Scope{
		Exclude: []string{"github:freaxnx01/*"},
		Include: []string{"github:freaxnx01/bridge", "github:freaxnx01/ai-instructions"},
	}
	tests := []struct {
		name               string
		forge, owner, repo string
		want               bool
	}{
		{"included beats excluded", "github", "freaxnx01", "bridge", true},
		{"excluded by glob", "github", "freaxnx01", "StringKing", false},
		{"other owner untouched", "github", "acme", "x", true},
		{"forge prefix matters", "forgejo", "freaxnx01", "StringKing", true},
		{"azure devops untouched", "azdo", "org", "proj", true},
		{"case-insensitive", "github", "FreaxNX01", "Bridge", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := s.Allows(tt.forge, tt.owner, tt.repo); got != tt.want {
				t.Fatalf("Allows(%s:%s/%s) = %v, want %v", tt.forge, tt.owner, tt.repo, got, tt.want)
			}
		})
	}
}

func TestAllows_ZeroScope_AllowsAll(t *testing.T) {
	if !(Scope{}).Allows("github", "freaxnx01", "x") {
		t.Fatal("zero scope must allow everything")
	}
}

func TestAllows_GlobDoesNotCrossSlash(t *testing.T) {
	s := Scope{Exclude: []string{"github:*"}}
	if !s.Allows("github", "freaxnx01", "bridge") {
		t.Fatal("github:* must not match an owner/name key")
	}
}

func TestParse_Errors(t *testing.T) {
	for name, in := range map[string]string{
		"bad json":        `{`,
		"bad pattern":     `{"scope":{"exclude":["github:["]}}`,
		"no forge prefix": `{"scope":{"exclude":["freaxnx01/*"]}}`,
		"empty forge":     `{"scope":{"include":[":freaxnx01/*"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(in)); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestParse_NoForgePrefix_ReportsErrNoForgePrefix(t *testing.T) {
	_, err := Parse([]byte(`{"scope":{"exclude":["freaxnx01/*"]}}`))
	if !errors.Is(err, ErrNoForgePrefix) {
		t.Fatalf("err = %v, want ErrNoForgePrefix", err)
	}
}

func TestParse_NoScopeKey_AllowsAll(t *testing.T) {
	s, err := Parse([]byte(`{"groups":{}}`))
	if err != nil || s.Active() {
		t.Fatalf("got %+v, %v; want inactive, nil", s, err)
	}
}

func TestParse_LowerCasesPatterns(t *testing.T) {
	s, err := Parse([]byte(`{"scope":{"exclude":["GitHub:FreaxNX01/*"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Exclude[0] != "github:freaxnx01/*" {
		t.Fatalf("exclude = %q, want lower-cased", s.Exclude[0])
	}
}

func TestLoad_MissingFile_NoScope(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "repos.json"))
	if err != nil || s.Active() {
		t.Fatalf("got %+v, %v", s, err)
	}
}

func TestLoad_GoodFile_ReturnsScope(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	writeFile(t, p, `{"scope":{"exclude":["github:o/*"],"include":["github:o/keep"]}}`)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Active() || s.Allows("github", "o", "drop") || !s.Allows("github", "o", "keep") {
		t.Fatalf("got %+v", s)
	}
}

func TestReloader_Malformed_KeepsLastGoodAndWarnsOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	var logBuf bytes.Buffer
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(&logBuf, nil))}
	writeFile(t, p, `{"scope":{"exclude":["github:o/*"]}}`)
	if _, err := r.Current(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p, `{`)
	s1, err1 := r.Current()
	s2, err2 := r.Current()
	if err1 == nil || err2 == nil {
		t.Fatal("malformed file must report an error")
	}
	if s1.Allows("github", "o", "x") || s2.Allows("github", "o", "x") {
		t.Fatal("must keep the last good scope")
	}
	if n := strings.Count(logBuf.String(), "level=WARN"); n != 1 {
		t.Fatalf("want 1 warning for an unchanged error, got %d", n)
	}
}

func TestReloader_Recovers_LogsInfoAndUsesNewScope(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	var logBuf bytes.Buffer
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(&logBuf, nil))}
	writeFile(t, p, `{`)
	if _, err := r.Current(); err == nil {
		t.Fatal("want an error for a malformed file")
	}
	writeFile(t, p, `{"scope":{"exclude":["github:o/*"]}}`)
	s, err := r.Current()
	if err != nil {
		t.Fatal(err)
	}
	if s.Allows("github", "o", "x") {
		t.Fatal("the repaired scope must apply")
	}
	if !strings.Contains(logBuf.String(), "level=INFO") {
		t.Fatalf("want an info line on recovery, got %q", logBuf.String())
	}
}

func TestReloader_MalformedAtStart_FailsOpen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	writeFile(t, p, `{`)
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := r.Current()
	if err == nil || s.Active() {
		t.Fatalf("want inactive scope plus error, got %+v, %v", s, err)
	}
}

func TestReloader_Current_EditedFile_AppliesOnTheNextCall(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, _ := r.Current()
	if !s.Allows("github", "o", "x") {
		t.Fatal("a missing file must allow everything")
	}
	writeFile(t, p, `{"scope":{"exclude":["github:o/*"]}}`)

	s, _ = r.Current()

	if s.Allows("github", "o", "x") {
		t.Fatal("an edited file must apply on the next call")
	}
}

func TestParse_IncludeWithoutExclude_ReportsErrIncludeWithoutExclude(t *testing.T) {
	_, err := Parse([]byte(`{"scope":{"include":["github:freaxnx01/bridge"]}}`))
	if !errors.Is(err, ErrIncludeWithoutExclude) {
		t.Fatalf("err = %v, want ErrIncludeWithoutExclude", err)
	}
}

func TestParse_EmptyScopeBlock_NoError(t *testing.T) {
	s, err := Parse([]byte(`{"scope":{"include":[]}}`))
	if err != nil || s.Active() {
		t.Fatalf("got %+v, %v; want inactive, nil", s, err)
	}
}

func TestReloader_IncludeOnly_FailsOpenWithError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	writeFile(t, p, `{"scope":{"include":["github:o/keep"]}}`)
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := r.Current()
	if !errors.Is(err, ErrIncludeWithoutExclude) || s.Active() {
		t.Fatalf("want inactive scope plus ErrIncludeWithoutExclude, got %+v, %v", s, err)
	}
}

func TestReloader_Current_OverlappingCallers_KeepNewestAsLastGood(t *testing.T) {
	oldScope := Scope{Exclude: []string{"github:old/*"}}
	newScope := Scope{Exclude: []string{"github:new/*"}}
	aInLoad, releaseA := make(chan struct{}), make(chan struct{})
	calls := 0
	var callsMu sync.Mutex
	r := &Reloader{Path: "unused", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r.load = func(string) (Scope, error) {
		callsMu.Lock()
		calls++
		n := calls
		callsMu.Unlock()
		switch n {
		case 1: // A read the file before the edit, then stalls.
			close(aInLoad)
			select {
			case <-releaseA:
			case <-time.After(200 * time.Millisecond):
			}
			return oldScope, nil
		case 2: // B reads the edited file.
			return newScope, nil
		default: // The file breaks: the last good scope must be B's.
			return Scope{}, errors.New("broken")
		}
	}

	aDone := make(chan struct{})
	go func() { defer close(aDone); _, _ = r.Current() }()
	<-aInLoad
	bDone := make(chan struct{})
	go func() { defer close(bDone); _, _ = r.Current() }()
	select {
	case <-bDone: // B overtook A: only possible while Load runs unlocked.
		close(releaseA)
	case <-aDone:
	}
	<-aDone
	<-bDone

	s, _ := r.Current()
	if s.Allows("github", "new", "x") {
		t.Fatalf("last good = %+v, want the newer read %+v", s, newScope)
	}
}

func TestReloader_Current_ConcurrentCallers_WarnOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "repos.json")
	writeFile(t, p, `{`)
	var logBuf bytes.Buffer
	r := &Reloader{Path: p, Log: slog.New(slog.NewTextHandler(&logBuf, nil))}

	// The start gate lines the callers up so they overlap; run under -race,
	// it also checks the reloader's state is only touched under its lock.
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _ = r.Current()
		}()
	}
	close(start)
	wg.Wait()

	if n := strings.Count(logBuf.String(), "level=WARN"); n != 1 {
		t.Fatalf("want 1 warning across concurrent callers, got %d", n)
	}
}
