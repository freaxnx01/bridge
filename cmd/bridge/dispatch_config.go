package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/freaxnx01/bridge/internal/dispatch"
)

// envMaxAttempts overrides limits.max_attempts, for a fleet whose pipeline
// runs with a MAX_ATTEMPTS other than agent-workflow's default.
const envMaxAttempts = "BRIDGE_DISPATCH_MAX_ATTEMPTS"

// envPipelineBots names the logins whose run reports count as attempts — the
// same list the merge card trusts.
const envPipelineBots = "BRIDGE_PIPELINE_BOTS"

// loadDispatchConfig is the single place the dispatcher's config is read:
// the file over the defaults, then the environment over the file.
func loadDispatchConfig() (dispatch.Config, error) {
	cfg, err := dispatch.LoadConfig(dispatchConfigPath())
	if err != nil {
		return cfg, err
	}
	return applyDispatchEnv(cfg, os.Getenv)
}

// applyDispatchEnv applies the dispatcher's environment overrides. A value
// that is set but not a non-negative integer is an error, never ignored.
func applyDispatchEnv(cfg dispatch.Config, getenv func(string) string) (dispatch.Config, error) {
	cfg.PipelineBots = pipelineBots(getenv(envPipelineBots))
	raw := strings.TrimSpace(getenv(envMaxAttempts))
	if raw == "" {
		return cfg, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return cfg, fmt.Errorf("%s=%q: want a non-negative integer", envMaxAttempts, raw)
	}
	cfg.Limits.MaxAttempts = n
	return cfg, nil
}
