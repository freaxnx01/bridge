package usage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// subagentDir is the directory name Claude Code writes a session's subagent
// transcripts into, below the session's own directory.
const subagentDir = "subagents"

// usageMarker is the cheapest possible pre-filter: a transcript line without it
// cannot be an assistant turn with token counts, and skipping the unmarshal
// matters across the ~300 MB of transcripts a fortnight leaves on a busy host.
var usageMarker = []byte(`"usage"`)

// Entry is one deduplicated assistant turn with everything the weekly usage
// report breaks down by. It is deliberately separate from Turn: Turn feeds the
// dispatch budget rung, whose measurement must not change.
type Entry struct {
	At         time.Time
	Model      string
	Tokens     Tokens
	SessionID  string
	Cwd        string
	ProjectDir string // first path segment below the transcript root
	Subagent   bool   // a "subagents" path segment, or isSidechain
	MessageID  string
	RequestID  string
}

// Context is how much the model had in front of it on this turn: fresh input
// plus everything read from or written to the cache.
func (e Entry) Context() int { return e.Tokens.Input + e.Tokens.CacheRead + e.Tokens.CacheWrite }

// statsRow is the shape the stats scanner needs out of a transcript line.
type statsRow struct {
	Type        string    `json:"type"`
	Timestamp   time.Time `json:"timestamp"`
	RequestID   string    `json:"requestId"`
	SessionID   string    `json:"sessionId"`
	Cwd         string    `json:"cwd"`
	IsSidechain bool      `json:"isSidechain"`
	Message     struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// cachedFile is one transcript file's parsed entries, plus the stat fields that
// say whether they are still current.
type cachedFile struct {
	size    int64
	mtime   time.Time
	entries []Entry
}

// Scanner reads Claude Code transcripts for the weekly usage report. It keeps a
// per-file cache across calls, because the cockpit's Stats area is reloaded far
// more often than the transcripts change.
//
// The zero value is usable once Root is set.
type Scanner struct {
	Root string

	mu    sync.Mutex
	files map[string]cachedFile
}

// Scan returns every turn at or after since, deduplicated on
// (message.id, requestId) across all files.
//
// Claude Code writes one row per content block of an assistant message, each
// repeating the same message.usage, so counting rows roughly doubles the cost.
// A row missing both ids cannot be matched against anything and is kept.
//
// A missing root is the fresh-install case: no entries, no error. A corrupt
// line is skipped rather than fatal.
func (s *Scanner) Scan(ctx context.Context, since time.Time) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]cachedFile{}
	}

	seenFiles := map[string]bool{}
	var out []Entry
	seenTurns := map[[2]string]bool{}
	err := filepath.WalkDir(s.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil // raced with a delete; nothing to read
		}
		// A file not written inside the window cannot hold a row inside it, so
		// it is neither opened nor kept in the cache.
		if info.ModTime().Before(since) {
			return nil
		}
		seenFiles[path] = true
		entries, err := s.entriesFor(path, info)
		if err != nil {
			return fmt.Errorf("scan transcript %s: %w", path, err)
		}
		out = appendFresh(out, entries, since, seenTurns)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.evictUnseen(seenFiles)
	return out, nil
}

// entriesFor serves a file from the cache, re-parsing it only when its size or
// mtime moved.
func (s *Scanner) entriesFor(path string, info fs.FileInfo) ([]Entry, error) {
	if c, ok := s.files[path]; ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
		return c.entries, nil
	}
	entries, err := parseStatsFile(path, s.Root)
	if err != nil {
		return nil, err
	}
	s.files[path] = cachedFile{size: info.Size(), mtime: info.ModTime(), entries: entries}
	return entries, nil
}

// evictUnseen drops cache keys for files this walk did not reach, so a deleted
// or aged-out transcript does not pin memory for the life of the process.
func (s *Scanner) evictUnseen(seen map[string]bool) {
	for path := range s.files {
		if !seen[path] {
			delete(s.files, path)
		}
	}
}

// appendFresh adds the entries inside the window that no earlier file already
// contributed. The cache holds a whole file, so the window filter runs here
// rather than at parse time.
func appendFresh(out, entries []Entry, since time.Time, seen map[[2]string]bool) []Entry {
	for _, e := range entries {
		if e.At.Before(since) {
			continue
		}
		if e.MessageID != "" || e.RequestID != "" {
			key := [2]string{e.MessageID, e.RequestID}
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		out = append(out, e)
	}
	return out
}

// parseStatsFile reads every priced-able assistant turn out of one transcript.
func parseStatsFile(path, root string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }() // best-effort close of a read-only file

	projectDir, subagent := locate(path, root)
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), usageMarker) {
			continue
		}
		var r statsRow
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			continue // a corrupt line is skipped, never fatal
		}
		if r.Type != "assistant" || r.Message.Usage == nil || r.Timestamp.IsZero() {
			continue
		}
		out = append(out, Entry{
			At:    r.Timestamp,
			Model: r.Message.Model,
			Tokens: Tokens{
				Input:      r.Message.Usage.InputTokens,
				Output:     r.Message.Usage.OutputTokens,
				CacheRead:  r.Message.Usage.CacheReadInputTokens,
				CacheWrite: r.Message.Usage.CacheCreationInputTokens,
			},
			SessionID:  r.SessionID,
			Cwd:        r.Cwd,
			ProjectDir: projectDir,
			Subagent:   r.IsSidechain || subagent,
			MessageID:  r.Message.ID,
			RequestID:  r.RequestID,
		})
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, nil
}

// locate reads a transcript's path: the project directory Claude Code mangled
// out of the cwd, and whether the file is a subagent transcript.
func locate(path, root string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	subagent := false
	for _, p := range parts[:len(parts)-1] {
		if p == subagentDir {
			subagent = true
		}
	}
	return parts[0], subagent
}
