package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fullRow is a transcript row carrying everything the stats scanner reads,
// unlike transcript_test.go's row, which carries only what the budget rung needs.
func fullRow(ts, model, msgID, reqID, session, cwd string, sidechain bool, in, out, cr, cw int) string {
	b, err := json.Marshal(map[string]any{
		"type": "assistant", "timestamp": ts, "requestId": reqID, "sessionId": session,
		"cwd": cwd, "isSidechain": sidechain,
		"message": map[string]any{"id": msgID, "model": model, "usage": map[string]int{
			"input_tokens": in, "output_tokens": out,
			"cache_read_input_tokens": cr, "cache_creation_input_tokens": cw}},
	})
	if err != nil {
		panic(err)
	}
	return string(b) + "\n"
}

func TestScannerScan_DuplicateBlocksAcrossFiles_CountedOnce(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339)
	r := fullRow(ts, "claude-opus-5-5", "msg_1", "req_1", "s1", "/h/repo", false, 1, 2, 3, 4)
	writeTranscript(t, filepath.Join(root, "p1"), "s1.jsonl", r+r+"{corrupt\n", now)
	writeTranscript(t, filepath.Join(root, "p1"), "s1-fork.jsonl", r, now)
	s := &Scanner{Root: root}
	got, err := s.Scan(context.Background(), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want 1 deduplicated entry, got %d", len(got))
	}
	if got[0].ProjectDir != "p1" || got[0].SessionID != "s1" || got[0].Cwd != "/h/repo" || got[0].Context() != 1+3+4 {
		t.Fatalf("fields: %+v", got[0])
	}
}

func TestScannerScan_SubagentPathOrSidechain_MarkedSubagent(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339)
	writeTranscript(t, filepath.Join(root, "p1", "s1", "subagents"), "agent-a.jsonl",
		fullRow(ts, "claude-opus-5-5", "m1", "r1", "s1", "/h/repo", false, 1, 1, 1, 1), now)
	writeTranscript(t, filepath.Join(root, "p1"), "s1.jsonl",
		fullRow(ts, "claude-opus-5-5", "m2", "r2", "s1", "/h/repo", true, 1, 1, 1, 1)+
			fullRow(ts, "claude-opus-5-5", "m3", "r3", "s1", "/h/repo", false, 1, 1, 1, 1), now)
	got, err := (&Scanner{Root: root}).Scan(context.Background(), now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sub := map[string]bool{}
	for _, e := range got {
		sub[e.MessageID] = e.Subagent
		if e.ProjectDir != "p1" {
			t.Errorf("%s: ProjectDir %q, want p1", e.MessageID, e.ProjectDir)
		}
	}
	if !sub["m1"] || !sub["m2"] || sub["m3"] {
		t.Fatalf("subagent flags: %v", sub)
	}
}

func TestScannerScan_MissingRoot_ReturnsEmpty(t *testing.T) {
	got, err := (&Scanner{Root: filepath.Join(t.TempDir(), "nope")}).Scan(context.Background(), time.Now().Add(-time.Hour))
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestScannerScan_OldRowsAndOldFiles_Skipped(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	since := now.Add(-24 * time.Hour)
	writeTranscript(t, filepath.Join(root, "p"), "old.jsonl",
		fullRow(now.Add(-48*time.Hour).Format(time.RFC3339), "m", "a", "a", "s", "/c", false, 1, 1, 1, 1), now.Add(-48*time.Hour))
	writeTranscript(t, filepath.Join(root, "p"), "mixed.jsonl",
		fullRow(now.Add(-48*time.Hour).Format(time.RFC3339), "m", "b", "b", "s", "/c", false, 1, 1, 1, 1)+
			fullRow(now.Add(-time.Hour).Format(time.RFC3339), "m", "c", "c", "s", "/c", false, 1, 1, 1, 1), now)
	got, err := (&Scanner{Root: root}).Scan(context.Background(), since)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MessageID != "c" {
		t.Fatalf("got %+v", got)
	}
}

func TestScannerScan_UnchangedFile_NotReparsed_AppendedFile_Reparsed(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	ts := now.Add(-time.Hour).Format(time.RFC3339)
	path := writeTranscript(t, filepath.Join(root, "p"), "s.jsonl",
		fullRow(ts, "m", "a", "a", "s", "/c", false, 1, 1, 1, 1), now.Add(-time.Minute))
	s := &Scanner{Root: root}
	since := now.Add(-24 * time.Hour)
	if got, err := s.Scan(context.Background(), since); err != nil || len(got) != 1 {
		t.Fatalf("first scan: %d, %v", len(got), err)
	}
	// Corrupt the cached entry in place: an unchanged file must be served from cache.
	s.files[path] = cachedFile{size: s.files[path].size, mtime: s.files[path].mtime, entries: nil}
	if got, err := s.Scan(context.Background(), since); err != nil || len(got) != 0 {
		t.Fatalf("unchanged file was re-parsed: %d, %v", len(got), err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(fullRow(ts, "m", "b", "b", "s", "/c", false, 1, 1, 1, 1)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Scan(context.Background(), since); err != nil || len(got) != 2 {
		t.Fatalf("appended file not re-parsed: %d, %v", len(got), err)
	}
}

func TestScannerScan_RowsWithoutIDs_AreEachCounted(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	r := row(now.Add(-time.Hour).Format(time.RFC3339), "claude-opus-4-7", 1, 2, 3, 4) + "\n"
	writeTranscript(t, filepath.Join(root, "proj"), "a.jsonl", r+r, now)

	turns, err := (&Scanner{Root: root}).Scan(context.Background(), now.Add(-5*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Errorf("rows with neither id cannot be matched and are kept: want 2 turns, got %d", len(turns))
	}
}
