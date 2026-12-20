// Command initagents links .claude/skills to ../.agents/skills offline.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const expectedLinkTarget = "../.agents/skills"

func main() {
	repositoryRoot, err := findRepositoryRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "initagents: %v\n", err)
		os.Exit(1)
	}
	changed, err := ensureClaudeSkillsLink(repositoryRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "initagents: %v\n", err)
		os.Exit(1)
	}
	if changed {
		fmt.Printf("Linked .claude/skills -> %s\n", expectedLinkTarget)
		return
	}
	fmt.Printf(".claude/skills already links to %s\n", expectedLinkTarget)
}

func findRepositoryRoot() (string, error) {
	workingDirectory, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	candidate := workingDirectory
	for range 8 {
		_, moduleError := os.Stat(filepath.Join(candidate, "go.mod"))
		skillsInfo, skillsError := os.Stat(filepath.Join(candidate, ".agents", "skills"))
		if moduleError == nil && skillsError == nil && skillsInfo.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			break
		}
		candidate = parent
	}
	return "", errors.New("repository root with go.mod and .agents/skills directory not found")
}

// ensureClaudeSkillsLink creates or refreshes .claude/skills -> ../.agents/skills.
// It refuses to overwrite an existing non-symlink file or directory.
func ensureClaudeSkillsLink(repositoryRoot string) (bool, error) {
	skillsDirectory := filepath.Join(repositoryRoot, ".agents", "skills")
	skillsInfo, err := os.Stat(skillsDirectory)
	if err != nil {
		return false, fmt.Errorf("check .agents/skills: %w", err)
	}
	if !skillsInfo.IsDir() {
		return false, fmt.Errorf("expected directory at %s", skillsDirectory)
	}

	claudeDirectory := filepath.Join(repositoryRoot, ".claude")
	if err := os.MkdirAll(claudeDirectory, 0o755); err != nil {
		return false, fmt.Errorf("create .claude directory: %w", err)
	}

	linkPath := filepath.Join(claudeDirectory, "skills")
	targetPath := filepath.Join("..", ".agents", "skills")

	info, err := os.Lstat(linkPath)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			existingTarget, readError := os.Readlink(linkPath)
			if readError == nil && filepath.ToSlash(filepath.Clean(existingTarget)) == expectedLinkTarget {
				return false, nil
			}
			if removeError := os.Remove(linkPath); removeError != nil {
				return false, fmt.Errorf("remove stale .claude/skills symlink: %w", removeError)
			}
		} else {
			return false, errors.New(".claude/skills exists and is not a symlink; move or remove it before running init-agents")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("inspect .claude/skills: %w", err)
	}

	if err := os.Symlink(targetPath, linkPath); err != nil {
		return false, fmt.Errorf("create .claude/skills symlink (on Windows, enable Developer Mode or grant symlink privilege, or read .agents/skills directly): %w", err)
	}
	return true, nil
}
