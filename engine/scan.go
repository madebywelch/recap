package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func claudeRoot() string {
	return filepath.Join(os.Getenv("HOME"), ".claude", "projects")
}

func codexRoot() string {
	return filepath.Join(os.Getenv("HOME"), ".codex", "sessions")
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(os.Getenv("HOME"), p[1:])
	}
	return p
}

func toolRoot(tool string) (string, error) {
	switch tool {
	case "claude":
		return claudeRoot(), nil
	case "codex":
		return codexRoot(), nil
	default:
		return "", fmt.Errorf("unknown tool: %s", tool)
	}
}
