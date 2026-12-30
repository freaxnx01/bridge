package main

import (
	"fmt"
	"io"

	"github.com/freaxnx01/bridge/internal/herdr"
	"github.com/freaxnx01/bridge/internal/launcher"
)

// herdrSelected reports whether Herdr should host launches.
//
// Precedence, highest first: an explicit BRIDGE_LAUNCHER value, then
// HERDR_ENV=1 autodetection (Herdr sets it in every managed pane), then the
// tmux/Windows-Terminal default. getenv is injected so the choice is testable
// without mutating the process environment, and warn receives a notice when
// BRIDGE_LAUNCHER holds an unrecognized value — a typo there would otherwise
// route the user's explicit choice to autodetection with no diagnostic at all.
//
// There is deliberately no fallback from Herdr to tmux: inside Herdr, spawning
// tmux is the very thing the Herdr backend exists to avoid, so a Herdr failure
// surfaces as an error rather than as a silent tmux session.
//
// It lives apart from selectBackend because the shell path (#274) needs the
// decision without the backend value: it checks this before the $TMUX-aware
// tmux code in preflight, which has no launcher.Backend equivalent.
func herdrSelected(getenv func(string) string, warn io.Writer) bool {
	switch v := getenv("BRIDGE_LAUNCHER"); v {
	case "":
		// Nothing chosen: fall through to autodetection.
	case "tmux":
		return false
	case "herdr":
		return true
	default:
		fmt.Fprintf(warn, "bridge: ignoring BRIDGE_LAUNCHER=%q (expected \"tmux\" or \"herdr\")\n", v)
	}
	return getenv("HERDR_ENV") == "1"
}

// selectBackend resolves the session backend nav launches into, per the
// precedence herdrSelected documents.
func selectBackend(getenv func(string) string, warn io.Writer) launcher.Backend {
	if herdrSelected(getenv, warn) {
		return herdr.New()
	}
	return launcher.NewBackend()
}
