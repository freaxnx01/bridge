package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/spf13/cobra"

	"github.com/freaxnx01/bridge/internal/core"
	"github.com/freaxnx01/bridge/internal/forge"
	"github.com/freaxnx01/bridge/internal/remote"
)

var repoNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func validRepoName(s string) bool {
	return s != ".." && s != "." && repoNameRe.MatchString(s)
}

// cloneFn is a seam so tests can stub the actual git clone.
var cloneFn = func(sshURL, target string) error {
	c := exec.Command("git", "clone", sshURL, target)
	// clone progress on stderr, keep stdout clean for --json
	c.Stdout = os.Stderr
	c.Stderr = os.Stderr
	return c.Run()
}

const githubOwner = "freaxnx01"

func init() {
	rootCmd.AddCommand(newCreateCmd())
}

func newCreateCmd() *cobra.Command {
	var forgeName string
	var public, asJSON bool
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a new repo (Forgejo or GitHub) and clone it locally",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCreate(cmd, args[0], forgeName, public, asJSON)
		},
	}
	cmd.Flags().StringVar(&forgeName, "forge", "forgejo", "forge: forgejo|github")
	cmd.Flags().BoolVar(&public, "public", false, "create a public repo (default private)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// forgejoTargetDir resolves the per-user git-forgejo directory and the env
// values bridge needs to talk to the Forgejo instance. Both FORGEJO_TOKEN and
// BRIDGE_FORGEJO_API are loaded from the directory's .envrc (via direnv) and
// fall back to the process env when direnv has nothing to say. This lets a
// self-hosted user keep both `export FORGEJO_TOKEN=…` and
// `export BRIDGE_FORGEJO_API=https://git.example.com` next to each other in
// the same .envrc instead of having to set the API URL globally.
func forgejoTargetDir() (dir, token, api string, err error) {
	for _, root := range reposRoots() {
		d := filepath.Join(root, "git-forgejo")
		if dirExists(d) {
			env := remote.EnvFromDirenv(d, []string{"FORGEJO_TOKEN", "BRIDGE_FORGEJO_API"})
			tok := env["FORGEJO_TOKEN"]
			if tok == "" {
				tok = os.Getenv("FORGEJO_TOKEN")
			}
			a := env["BRIDGE_FORGEJO_API"]
			if a == "" {
				a = os.Getenv("BRIDGE_FORGEJO_API")
			}
			return d, tok, a, nil
		}
	}
	return "", "", "", fmt.Errorf("no git-forgejo dir under repos roots")
}

func githubTargetDir(vis string) (dir, token string, err error) {
	for _, root := range reposRoots() {
		d := filepath.Join(root, "github", githubOwner, vis)
		if dirExists(d) {
			env := remote.EnvFromDirenv(d, []string{"GH_TOKEN", "GITHUB_TOKEN"})
			tok := env["GH_TOKEN"]
			if tok == "" {
				tok = env["GITHUB_TOKEN"]
			}
			// direnv strips some env vars (e.g. GH_TOKEN) for security when
			// no .envrc exports them; fall back to the process env so tests
			// using t.Setenv and integration setups without direnv still work.
			if tok == "" {
				tok = os.Getenv("GH_TOKEN")
			}
			if tok == "" {
				tok = os.Getenv("GITHUB_TOKEN")
			}
			return d, tok, nil
		}
	}
	return "", "", fmt.Errorf("no github/%s/%s dir under repos roots", githubOwner, vis)
}

// createAndClone validates the name, creates the repo on the forge, clones it,
// and returns the resulting local repo plus the forge ref. Shared by the
// `bridge create` CLI and nav's Ctrl+N CreateRepo callback.
func createAndClone(ctx context.Context, name, forgeName string, private bool) (core.Repo, forge.RepoRef, error) {
	if !validRepoName(name) {
		return core.Repo{}, forge.RepoRef{}, fmt.Errorf("invalid repo name %q (allowed: A-Za-z0-9._-)", name)
	}
	vis := "private"
	if !private {
		vis = "public"
	}
	var ref forge.RepoRef
	var targetDir string
	switch forgeName {
	case "forgejo":
		dir, tok, api, err := forgejoTargetDir()
		if err != nil {
			return core.Repo{}, forge.RepoRef{}, err
		}
		if tok == "" {
			return core.Repo{}, forge.RepoRef{}, fmt.Errorf("no Forgejo token (check %s/.envrc)", dir)
		}
		if api == "" {
			return core.Repo{}, forge.RepoRef{}, fmt.Errorf("no Forgejo API URL: set BRIDGE_FORGEJO_API (e.g. in %s/.envrc)", dir)
		}
		ref, err = forge.NewForgejoClient(tok, api).CreateRepo(ctx, name, private)
		if err != nil {
			return core.Repo{}, forge.RepoRef{}, createErr(err, name)
		}
		targetDir = filepath.Join(dir, name)
	case "github":
		dir, tok, err := githubTargetDir(vis)
		if err != nil {
			return core.Repo{}, forge.RepoRef{}, err
		}
		if tok == "" {
			return core.Repo{}, forge.RepoRef{}, fmt.Errorf("no GitHub token (check %s/.envrc)", dir)
		}
		ref, err = forge.NewGithubClient(tok, os.Getenv("BRIDGE_GITHUB_API")).CreateRepo(ctx, name, private)
		if err != nil {
			return core.Repo{}, forge.RepoRef{}, createErr(err, name)
		}
		targetDir = filepath.Join(dir, name)
	default:
		return core.Repo{}, forge.RepoRef{}, fmt.Errorf("unknown forge %q (use forgejo or github)", forgeName)
	}
	if err := cloneFn(ref.SSHURL, targetDir); err != nil {
		return core.Repo{}, forge.RepoRef{}, fmt.Errorf("created %s but clone failed: %w\nclone manually: git clone %s %s",
			ref.HTMLURL, err, ref.SSHURL, targetDir)
	}
	recordClonedRepoMeta(targetDir, ref)
	return core.Repo{
		Name: ref.Name, Path: targetDir, Forge: forgeName, Owner: ref.Owner,
		Visibility: vis, DefaultBranch: ref.DefaultBranch, RemoteURL: ref.SSHURL,
	}, ref, nil
}

// recordClonedRepoMeta upserts a freshly cloned repo's metadata into
// repo-meta.json so keyword search finds it before the next full refresh.
// Best-effort: the clone already succeeded, and a missed write only delays
// keyword search until `bridge list -r --refresh`, so the error is reported
// on stderr rather than returned.
func recordClonedRepoMeta(repoPath string, ref forge.RepoRef) {
	metaPath := filepath.Join(cacheRoot(), "repo-meta.json")
	if err := remote.UpsertRepoMeta(metaPath, reposRoots(), repoPath, ref, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "bridge: warning: repo-meta.json not updated: %v\n", err)
	}
}

func runCreate(cmd *cobra.Command, name, forgeName string, public, asJSON bool) error {
	repo, ref, err := createAndClone(cmd.Context(), name, forgeName, !public)
	if err != nil {
		return err
	}
	if asJSON {
		return emitJSON(cmd.OutOrStdout(), map[string]any{
			"name": repo.Name, "full_name": repo.Owner + "/" + repo.Name,
			"forge": forgeName, "private": !public, "path": repo.Path, "html_url": ref.HTMLURL,
		})
	}
	fmt.Fprintf(cmd.OutOrStdout(), "created %s/%s (%s, %s) -> %s\n",
		repo.Owner, repo.Name, repo.Visibility, forgeName, repo.Path)
	return nil
}

func createErr(err error, name string) error {
	if errors.Is(err, forge.ErrRepoExists) {
		return fmt.Errorf("repo %q already exists", name)
	}
	return err
}
