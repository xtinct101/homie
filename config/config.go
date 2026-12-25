// Package config holds the settings Homie gives Codex and Claude Code. The
// installer copies them; this package also brings an install up to date when
// only Homie itself was updated.
package config

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

//go:embed claude-settings.json
var claudeSettings []byte

//go:embed codex-config.toml
var codexConfig []byte

//go:embed codex-homie.rules
var codexRules []byte

// files are the installed settings, with the checksums of the versions Homie
// shipped before. When you change one of the files, add the checksum of the
// version you replace.
var files = []struct {
	path string
	now  []byte
	old  []string
}{
	{".claude/settings.json", claudeSettings, []string{"cb10b52c99d9b0f5db472630a57660a008987f832db87f10dfb5b961e0f1c0e8"}},
	{".codex/config.toml", codexConfig, []string{"b5e826f9521d3aa87b3b95b2db71053c028fcacc9311b03a0ed01085d5957647"}},
	{".codex/rules/homie.rules", codexRules, []string{"698993efa4fbb6596bd11c530f28f81e5863d1b62582ef68d3f754f1c22aa920"}},
}

// Refresh replaces the settings an earlier Homie installed in home. It
// returns the files that someone changed by hand, which it leaves alone.
func Refresh(home string) (edited []string, err error) {
	for _, f := range files {
		path := filepath.Join(home, f.path)
		b, rerr := os.ReadFile(path)
		if errors.Is(rerr, os.ErrNotExist) {
			continue // not a Homie install
		}
		if rerr != nil {
			err = errors.Join(err, rerr)
			continue
		}
		sum := sha256.Sum256(b)
		switch {
		case string(b) == string(f.now):
		case slices.Contains(f.old, hex.EncodeToString(sum[:])):
			tmp := path + ".new"
			werr := os.WriteFile(tmp, f.now, 0o644)
			if werr == nil {
				werr = os.Rename(tmp, path)
			}
			err = errors.Join(err, werr)
		default:
			edited = append(edited, path)
		}
	}
	return edited, err
}
