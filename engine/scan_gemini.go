package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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

func scanGemini(root string, since time.Time) ([]string, error) {
	projects, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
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
			info := sessions[name]
			if info == nil || info.ModTime().Before(since) {
				continue
			}
			// Resuming a legacy session leaves its original .json beside the .jsonl.
			if filepath.Ext(name) == ".json" && sessions[name+"l"] != nil {
				continue
			}
			paths = append(paths, filepath.Join(chats, name))
		}
	}
	return paths, nil
}
