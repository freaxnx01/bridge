package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/api"
	"github.com/freaxnx01/bridge/internal/capture"
	"github.com/freaxnx01/bridge/internal/core"
)

func TestResolveCaptureTarget(t *testing.T) {
	repos := []core.Repo{
		{Owner: "freaxnx01", Name: "bridge", Forge: "github"},
		{Owner: "freaxnx01", Name: "agent-os", Forge: "github"},
	}
	// ideas-lab literal
	tg, err := resolveCaptureTarget("ideas-lab", "freaxnx01/ideas-lab", repos)
	if err != nil || !tg.IdeasLab || tg.Owner != "freaxnx01" || tg.Repo != "ideas-lab" {
		t.Fatalf("ideas-lab: %+v err=%v", tg, err)
	}
	// repo by bare name
	tg, err = resolveCaptureTarget("bridge", "", repos)
	if err != nil || tg.IdeasLab || tg.Owner != "freaxnx01" || tg.Repo != "bridge" {
		t.Fatalf("bridge: %+v err=%v", tg, err)
	}
	// explicit owner/name
	tg, err = resolveCaptureTarget("freaxnx01/agent-os", "", repos)
	if err != nil || tg.Owner != "freaxnx01" || tg.Repo != "agent-os" {
		t.Fatalf("owner/name: %+v err=%v", tg, err)
	}
	// unknown
	if _, err := resolveCaptureTarget("nope", "", repos); err == nil {
		t.Errorf("unknown repo should error")
	}
	// ideas-lab requested but unconfigured
	if _, err := resolveCaptureTarget("ideas-lab", "", repos); err == nil {
		t.Errorf("ideas-lab without BRIDGE_IDEAS_LAB_REPO should error")
	}
}

func TestResolveIdeaDestination(t *testing.T) {
	repos := []core.Repo{
		{Owner: "freaxnx01", Name: "bridge", Forge: "github", Alias: "br"},
		{Owner: "freax", Name: "homelab", Forge: "forgejo", Alias: "hl"},
	}
	cases := []struct {
		name       string
		p          api.IdeaParams
		wantTarget capture.Target
		wantForge  string
	}{
		{"forgejo alias", api.IdeaParams{Alias: "hl"}, capture.Target{Owner: "freax", Repo: "homelab"}, "forgejo"},
		{"github alias", api.IdeaParams{Alias: "br"}, capture.Target{Owner: "freaxnx01", Repo: "bridge"}, "github"},
		{"target bare name", api.IdeaParams{Target: "bridge"}, capture.Target{Owner: "freaxnx01", Repo: "bridge"}, "github"},
		{"ideas-lab", api.IdeaParams{Target: "ideas-lab"}, capture.Target{IdeasLab: true, Owner: "freaxnx01", Repo: "ideas-lab"}, "github"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tgt, forgeName, err := resolveIdeaDestination(tc.p, "freaxnx01/ideas-lab", repos)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if tgt != tc.wantTarget || forgeName != tc.wantForge {
				t.Errorf("got (%+v, %q), want (%+v, %q)", tgt, forgeName, tc.wantTarget, tc.wantForge)
			}
		})
	}
	t.Run("unknown alias", func(t *testing.T) {
		if _, _, err := resolveIdeaDestination(api.IdeaParams{Alias: "nope"}, "", repos); !errors.Is(err, core.ErrAliasNotFound) {
			t.Errorf("err = %v, want ErrAliasNotFound", err)
		}
	})
}

func TestCaptureClientFor_NoTokens_NamesTheRightForge(t *testing.T) {
	prev := baseFlag
	baseFlag = nil
	t.Cleanup(func() { baseFlag = prev })
	t.Setenv("BRIDGE_BASE", t.TempDir()) // empty root: no .envrc, no tokens
	cases := []struct{ forgeName, purpose, want, notWant string }{
		{"forgejo", "idea capture", "no forgejo token", "github"},
		{"github", "idea capture", "no github token", "forgejo"},
		{"azdo", "idea capture", `forge "azdo" is not supported for idea capture`, ""},
		{"azdo", "issue capture", `forge "azdo" is not supported for issue capture`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.forgeName+"/"+tc.purpose, func(t *testing.T) {
			_, err := captureClientFor(tc.forgeName, "freax", tc.purpose)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Errorf("err = %v, must not mention %q", err, tc.notWant)
			}
		})
	}
}

func TestResolveIssueTarget(t *testing.T) {
	repos := []core.Repo{
		{Owner: "freaxnx01", Name: "bridge", Forge: "github"},
		{Owner: "freaxnx01", Name: "agent-os", Forge: "github"},
		{Owner: "freax", Name: "notes", Forge: "forgejo"},
	}
	// bare name, github
	got, err := resolveIssueTarget("bridge", repos)
	if err != nil || got.Owner != "freaxnx01" || got.Repo != "bridge" || got.Forge != "github" {
		t.Fatalf("bridge: %+v err=%v", got, err)
	}
	// bare name, forgejo
	got, err = resolveIssueTarget("notes", repos)
	if err != nil || got.Forge != "forgejo" || got.Owner != "freax" {
		t.Fatalf("notes: %+v err=%v", got, err)
	}
	// explicit owner/name with forge derived from match
	got, err = resolveIssueTarget("freaxnx01/agent-os", repos)
	if err != nil || got.Forge != "github" || got.Repo != "agent-os" {
		t.Fatalf("owner/name: %+v err=%v", got, err)
	}
	// explicit owner/name with no match in discovered repos -> error (we need the forge)
	if _, err := resolveIssueTarget("someone/unknown", repos); err == nil {
		t.Errorf("unknown owner/name should error (forge unknown)")
	}
	// ideas-lab not valid for issues
	if _, err := resolveIssueTarget("ideas-lab", repos); err == nil {
		t.Errorf("ideas-lab target is for ideas only")
	}
	// unknown bare name
	if _, err := resolveIssueTarget("nope", repos); err == nil {
		t.Errorf("unknown repo should error")
	}
}
