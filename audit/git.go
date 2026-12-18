package main

import (
	"bytes"
	"os/exec"
	"strings"
)

// ResolveGitCommit returns the full HEAD Git commit hash for the repository
// containing dir, or "unknown" if dir is not inside a Git repository.
func ResolveGitCommit(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "HEAD")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "unknown"
	}
	hash := strings.TrimSpace(out.String())
	if hash == "" {
		return "unknown"
	}
	return hash
}
