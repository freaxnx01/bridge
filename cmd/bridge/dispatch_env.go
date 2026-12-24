package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/freaxnx01/bridge/internal/remote"
)

// tickTokenVars are the variables the per-owner token lookup reads, so the
// ones whose value decides what a dispatch tick resolves.
var tickTokenVars = []string{"GH_TOKEN", "GITHUB_TOKEN"}

// dispatchEnvPath is the EnvironmentFile bridge-dispatch.service runs with,
// next to dispatch.json.
func dispatchEnvPath() string {
	return filepath.Join(filepath.Dir(dispatchConfigPath()), "dispatch.env")
}

// tickEnv is this process's environment with the token variables replaced by
// what the timer tick runs with: dispatch.env's values, absent when the file
// leaves them out. A missing file means no timer setup to mirror, so the
// process env stands as it is. The values never reach a log or an error.
func tickEnv() ([]string, error) {
	file, err := readEnvFile(dispatchEnvPath())
	if errors.Is(err, fs.ErrNotExist) {
		return os.Environ(), nil
	}
	if err != nil {
		return nil, err
	}
	env := make([]string, 0, len(os.Environ())+len(tickTokenVars))
	for _, kv := range os.Environ() {
		if !isTickTokenVar(kv) {
			env = append(env, kv)
		}
	}
	for _, key := range tickTokenVars {
		if val, ok := file[key]; ok {
			env = append(env, key+"="+val)
		}
	}
	return env, nil
}

func isTickTokenVar(kv string) bool {
	key, _, _ := strings.Cut(kv, "=")
	for _, v := range tickTokenVars {
		if key == v {
			return true
		}
	}
	return false
}

// readEnvFile reads a systemd EnvironmentFile: KEY=VALUE lines, blank lines
// and lines starting with # or ; skipped, one surrounding quote pair stripped,
// the last assignment of a key winning. Errors name the path only.
func readEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }() // best-effort close of a read-only file
	vars := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vars[strings.TrimSpace(key)] = unquote(strings.TrimSpace(val))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return vars, nil
}

func unquote(val string) string {
	if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
		return val[1 : len(val)-1]
	}
	return val
}

// previewTokenLookup builds the lookup the preview resolves owners with, run
// under the env it is handed.
type previewTokenLookup func(env []string) ownerTokenLookup

// previewDispatchClients builds the resolver the dispatch tick would build,
// from the cockpit's serve process: the same baseline token and the same env
// for the per-owner lookup. Judged against serve's own GH_TOKEN instead —
// usually unset — every owner with an .envrc token would read as new and its
// bare-listed repos would vanish from the preview while the tick dispatches
// them (#498).
func previewDispatchClients(lookupIn previewTokenLookup) (*dispatchClients, error) {
	env, err := tickEnv()
	if err != nil {
		return nil, err
	}
	return newDispatchClients(reposRoots(), lookupEnvVar(env, "GH_TOKEN"),
		os.Getenv("BRIDGE_GITHUB_API"), lookupIn(env)), nil
}

// lookupEnvVar returns key's value in env, the last assignment winning as it
// does for a child process; "" when absent.
func lookupEnvVar(env []string, key string) string {
	val := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val = v
		}
	}
	return val
}

// productionPreviewLookup is the real per-owner lookup under a given env.
func productionPreviewLookup(env []string) ownerTokenLookup { return remote.GitHubTokenIn(env) }
