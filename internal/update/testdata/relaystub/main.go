package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/orzlee/displayKvm/internal/buildinfo"
	"github.com/orzlee/displayKvm/internal/update"
)

type runRecord struct {
	Version   string   `json:"version"`
	Role      string   `json:"role"`
	Args      []string `json:"args"`
	ReexecEnv string   `json:"reexec_env"`
}

func main() {
	if handled, code := update.RunRelayFromArgs(os.Args[1:], update.RelayRuntimeOptions{}); handled {
		os.Exit(code)
	}
	stateDir := os.Getenv("STUB_STATE_DIR")
	role := os.Getenv("STUB_ROLE")
	if role == "" {
		role = update.RoleDaemon
	}
	update.MaybeCommitOnColdStart(role, os.Args[1:], update.ColdStartOptions{
		StateDir:       stateDir,
		CurrentVersion: buildinfo.Version,
	})
	marker := os.Getenv("STUB_MARKER_FILE")
	if marker != "" {
		rec := runRecord{
			Version:   buildinfo.Version,
			Role:      role,
			Args:      os.Args[1:],
			ReexecEnv: os.Getenv(update.EnvUpdateReexec),
		}
		raw, _ := json.Marshal(rec)
		_ = os.MkdirAll(filepath.Dir(marker), 0o755)
		_ = os.WriteFile(marker, raw, 0o644)
	}
}
