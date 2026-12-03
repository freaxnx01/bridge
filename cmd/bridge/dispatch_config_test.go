package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestApplyDispatchEnv_Unset_KeepsConfig(t *testing.T) {
	cfg, err := applyDispatchEnv(dispatch.DefaultConfig(), envOf(nil))
	if err != nil || cfg.Limits.MaxAttempts != 2 {
		t.Errorf("got (%d, %v), want (2, nil)", cfg.Limits.MaxAttempts, err)
	}
}

func TestApplyDispatchEnv_Set_Overrides(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want int
	}{{"3", 3}, {"0", 0}, {" 4 ", 4}} {
		cfg, err := applyDispatchEnv(dispatch.DefaultConfig(),
			envOf(map[string]string{"BRIDGE_DISPATCH_MAX_ATTEMPTS": tc.val}))
		if err != nil || cfg.Limits.MaxAttempts != tc.want {
			t.Errorf("%q: got (%d, %v), want (%d, nil)", tc.val, cfg.Limits.MaxAttempts, err, tc.want)
		}
	}
}

func TestApplyDispatchEnv_Invalid_Errors(t *testing.T) {
	for _, val := range []string{"two", "-1", "1.5"} {
		_, err := applyDispatchEnv(dispatch.DefaultConfig(),
			envOf(map[string]string{"BRIDGE_DISPATCH_MAX_ATTEMPTS": val}))
		if err == nil || !strings.Contains(err.Error(), "BRIDGE_DISPATCH_MAX_ATTEMPTS") {
			t.Errorf("%q: err = %v, want one naming the variable", val, err)
		}
	}
}

func TestApplyDispatchEnv_PipelineBots(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want []string
	}{
		{"a[bot], b[bot]", []string{"a[bot]", "b[bot]"}},
		{"", []string{"github-actions[bot]"}},
	} {
		cfg, err := applyDispatchEnv(dispatch.DefaultConfig(),
			envOf(map[string]string{"BRIDGE_PIPELINE_BOTS": tc.val}))
		if err != nil || !slices.Equal(cfg.PipelineBots, tc.want) {
			t.Errorf("%q: got (%v, %v), want (%v, nil)", tc.val, cfg.PipelineBots, err, tc.want)
		}
	}
}

func TestLoadDispatchConfig_EnvOverridesFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BRIDGE_DISPATCH_MAX_ATTEMPTS", "5")
	cfg, err := loadDispatchConfig()
	if err != nil || cfg.Limits.MaxAttempts != 5 {
		t.Errorf("got (%d, %v), want (5, nil)", cfg.Limits.MaxAttempts, err)
	}
}
