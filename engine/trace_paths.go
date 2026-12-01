package engine

import (
	"net/url"
	"path"
	"strings"
)

// Trace paths come from the transcript and may use another OS's syntax.
func traceRelativePath(cwd, file string) string {
	cwdVolume, dir := tracePathVolume(cwd)
	fileVolume, name := tracePathVolume(file)
	if !strings.EqualFold(cwdVolume, fileVolume) || !path.IsAbs(dir) || !path.IsAbs(name) {
		return file
	}
	dir, name = path.Clean(dir), path.Clean(name)
	equal := func(a, b string) bool { return a == b }
	if cwdVolume != "" {
		equal = strings.EqualFold
	}
	if equal(dir, name) {
		return "."
	}

	relative := strings.TrimPrefix(name, "/")
	if dir != "/" {
		for _, part := range strings.Split(strings.TrimPrefix(dir, "/"), "/") {
			head, tail, ok := strings.Cut(relative, "/")
			if !ok || !equal(part, head) {
				return file
			}
			relative = tail
		}
	}
	if cwdVolume != "" && strings.Contains(file, `\`) {
		return strings.ReplaceAll(relative, "/", `\`)
	}
	return relative
}

func tracePathVolume(name string) (volume, rest string) {
	if len(name) >= 3 && name[1] == ':' && (name[2] == '/' || name[2] == '\\') {
		drive := name[0]
		if (drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z') {
			return name[:2], strings.ReplaceAll(name[2:], `\`, "/")
		}
	}
	if strings.HasPrefix(name, `\\`) || strings.HasPrefix(name, "//") {
		normalized := strings.ReplaceAll(name, `\`, "/")
		host, tail, _ := strings.Cut(normalized[2:], "/")
		share, rest, _ := strings.Cut(tail, "/")
		if host != "" && share != "" {
			return "//" + host + "/" + share, "/" + rest
		}
	}
	return "", name
}

// Recent Codex runtime records store the working directory as a file URL.
func traceRuntimeCwd(value string) string {
	if !strings.HasPrefix(value, "file:") {
		return value
	}
	u, err := url.Parse(value)
	if err != nil {
		return ""
	}
	if u.Host != "" && u.Host != "localhost" {
		return "//" + u.Host + u.Path
	}
	if len(u.Path) >= 4 && u.Path[2] == ':' {
		return u.Path[1:]
	}
	return u.Path
}
