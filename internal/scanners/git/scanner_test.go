// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// gitEnv drops every inherited GIT_* variable and the host config, so a fixture never writes into the real repository.
func gitEnv() []string {
	out := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
}

// TestGitEnvDropsInheritedGitState pins that a fixture command never sees a hook's GIT_DIR or the host config.
func TestGitEnvDropsInheritedGitState(t *testing.T) {
	t.Setenv("GIT_DIR", "/real/.git")
	t.Setenv("GIT_WORK_TREE", "/real")
	env := gitEnv()
	assert.NotContains(t, env, "GIT_DIR=/real/.git")
	assert.NotContains(t, env, "GIT_WORK_TREE=/real")
	assert.Contains(t, env, "GIT_CONFIG_GLOBAL="+os.DevNull)
	assert.Contains(t, env, "GIT_CONFIG_NOSYSTEM=1")
}

// gitCmd runs a git invocation in dir with deterministic identity + dates so
// the test is reproducible regardless of the host git config.
func gitCmd(t *testing.T, dir, authorDate string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitEnv(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_AUTHOR_DATE="+authorDate, "GIT_COMMITTER_DATE="+authorDate,
	)
	require.NoError(t, cmd.Run(), "git %v", args)
}

// initRepo builds a two-commit repo: root commit on 2020-01-02, HEAD on
// 2023-06-07. Created should track the root, Modified the HEAD.
func initRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	gitCmd(t, dir, "2020-01-02T10:00:00", "init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644))
	gitCmd(t, dir, "2020-01-02T10:00:00", "add", "a.txt")
	gitCmd(t, dir, "2020-01-02T10:00:00", "commit", "-m", "root")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0o644))
	gitCmd(t, dir, "2023-06-07T12:00:00", "add", "b.txt")
	gitCmd(t, dir, "2023-06-07T12:00:00", "commit", "-m", "second")
	return dir
}

func TestScanPopulatesCreatedAndModified(t *testing.T) {
	dir := initRepo(t)
	p, _, err := Scanner{}.Scan(dir)
	require.NoError(t, err)
	require.NotNil(t, p.Created)
	require.NotNil(t, p.Modified)
	assert.Equal(t, "2020-01-02", *p.Created, "created tracks the root commit")
	assert.Equal(t, "2023-06-07", *p.Modified, "modified tracks HEAD")
}

// lastCommitDate mirrors firstCommitDate but reports HEAD's date.
func TestLastCommitDate(t *testing.T) {
	dir := initRepo(t)
	assert.Equal(t, "2023-06-07", lastCommitDate(dir))
	assert.Equal(t, "2020-01-02", firstCommitDate(dir))
}

func TestLastCommitDateEmptyRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	gitCmd(t, dir, "2020-01-02T10:00:00", "init")
	assert.Empty(t, lastCommitDate(dir), "empty repo yields no modified date")
}
