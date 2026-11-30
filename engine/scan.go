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

func geminiRoot() string {
	home, _ := os.UserHomeDir()
	if dir := os.Getenv("GEMINI_CLI_HOME"); dir != "" {
		home = expandHome(dir)
	}
	if os.Getenv("SANDBOX") == "sandbox-exec" {
		return filepath.Join(home, ".cache", ".gemini", "tmp")
	}
	return filepath.Join(home, ".gemini", "tmp")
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
	case "gemini":
		return geminiRoot(), nil
	default:
		return "", fmt.Errorf("unknown tool: %s", tool)
	}
}

func walkGeminiTraceSessions(root string, visit func(string, os.FileInfo)) error {
	projects, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		chats := filepath.Join(root, project.Name(), "chats")
		entries, _ := os.ReadDir(chats)
		sessions := make(map[string]os.FileInfo)
		for _, entry := range entries {
			name := entry.Name()
			ext := filepath.Ext(name)
			if !entry.Type().IsRegular() || !strings.HasPrefix(name, "session-") || (ext != ".json" && ext != ".jsonl") {
				continue
			}
			if info, err := entry.Info(); err == nil && info.Size() != 0 {
				sessions[name] = info
			}
		}
		for _, entry := range entries {
			name := entry.Name()
			// A resumed legacy session leaves its original .json beside the .jsonl.
			if info := sessions[name]; info != nil && (filepath.Ext(name) != ".json" || sessions[name+"l"] == nil) {
				visit(filepath.Join(chats, name), info)
			}
		}
	}
	return nil
}
