package dispatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadHostBilling_Content_Table(t *testing.T) {
	team := HostBilling{Label: "billing:team", Opposite: "billing:personal"}
	personal := HostBilling{Label: "billing:personal", Opposite: "billing:team"}
	tests := []struct {
		name, body string
		want       HostBilling
		wantErr    string // substring, "" = no error
	}{
		{"team", "billing=team\n", team, ""},
		{"personal without newline", "billing=personal", personal, ""},
		{"spaces around key and value", "  billing =  team  \n", team, ""},
		{"CRLF", "# host\r\nbilling=team\r\n", team, ""},
		{"last line wins", "billing=team\nbilling=personal\n", personal, ""},
		{"empty file", "", HostBilling{}, ""},
		{"no billing key", "# billing=team\n\nnot a pair\nother=x\n", HostBilling{}, ""},
		{"empty value", "billing=\n", HostBilling{}, `billing must be team or personal, got ""`},
		{"later empty value wins", "billing=team\nbilling=\n", HostBilling{}, `got ""`},
		{"wrong case", "billing=Team\n", HostBilling{}, `billing must be team or personal, got "Team"`},
		{"trailing comment is part of the value", "billing=team # x\n", HostBilling{}, `got "team # x"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "host.conf")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadHostBilling(path)
			if got != tc.want {
				t.Errorf("got %+v want %+v", got, tc.want)
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), path) {
				t.Errorf("error %v must name %q and the file", err, tc.wantErr)
			}
		})
	}
}

func TestReadHostBilling_MissingFile_NoSetting(t *testing.T) {
	got, err := ReadHostBilling(filepath.Join(t.TempDir(), "absent"))
	if err != nil || got != (HostBilling{}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestReadHostBilling_Directory_Errors(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadHostBilling(dir); err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("want an error naming %s, got %v", dir, err)
	}
}

func TestApplyBillingLabel_AddsThenRemovesOpposite(t *testing.T) {
	f := &fakeSwapper{}
	b := HostBilling{Label: "billing:team", Opposite: "billing:personal"}
	if err := ApplyBillingLabel(context.Background(), f, "freaxnx01", "bridge", 41, b); err != nil {
		t.Fatal(err)
	}
	if want := []string{"add [billing:team]", "remove billing:personal"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %v want %v", f.calls, want)
	}
	if f.owner != "freaxnx01" || f.repo != "bridge" || f.number != 41 {
		t.Errorf("target = %s/%s#%d", f.owner, f.repo, f.number)
	}
}

func TestApplyBillingLabel_NoSetting_NoCalls(t *testing.T) {
	f := &fakeSwapper{}
	if err := ApplyBillingLabel(context.Background(), f, "o", "r", 1, HostBilling{}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestApplyBillingLabel_CallFails_StopsAndWraps(t *testing.T) {
	boom := errors.New("boom")
	for failAt := 1; failAt <= 2; failAt++ {
		f := &fakeSwapper{failAt: failAt, err: boom}
		err := ApplyBillingLabel(context.Background(), f, "o", "r", 1,
			HostBilling{Label: "billing:team", Opposite: "billing:personal"})
		if !errors.Is(err, boom) || len(f.calls) != failAt {
			t.Errorf("failAt %d: err=%v calls=%v", failAt, err, f.calls)
		}
	}
}
