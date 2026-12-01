// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package core_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
)

const (
	testStubTXT = "STUB.txt"
	testFileA   = "A.txt"
	testFileB   = "B.txt"
)

// ── Stub Renderer ────────────────────────────────────────────────────────────

type stubRenderer struct {
	filename string
	policy   core.Policy
	// Single-file output when files is nil.
	content []byte
	// Multi-file output; takes priority over content when set.
	files map[string][]byte
	// Files to retire (Output.Remove): nil deletes, a body rewrites.
	remove map[string][]byte
	// renderErr fails Render when set — the one error every driver must wrap.
	renderErr error
}

func (r *stubRenderer) Name() string             { return "stub-renderer" }
func (r *stubRenderer) Filename() string         { return r.filename }
func (r *stubRenderer) Aliases() []string        { return nil }
func (r *stubRenderer) Labels() (string, string) { return r.filename, pfLabel }
func (r *stubRenderer) Policy() core.Policy      { return r.policy }

func (r *stubRenderer) Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, r.filename))
	return err == nil
}

func (r *stubRenderer) FullPath(dir string, _ *projectfile.Document) string {
	return filepath.Join(dir, r.filename)
}

func (r *stubRenderer) Render(_ *projectfile.Document, _ core.Options) (core.Output, error) {
	if r.renderErr != nil {
		return core.Output{}, r.renderErr
	}
	if r.files != nil || r.remove != nil {
		return core.Output{Files: r.files, Remove: r.remove}, nil
	}
	return core.Output{Files: map[string][]byte{r.filename: r.content}}, nil
}

// ── Tests ────────────────────────────────────────────────────────────────────

func TestRunRenderCreatesFile(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{filename: testStubTXT, content: []byte("hello")}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: false}))
	data, err := os.ReadFile(filepath.Join(dir, testStubTXT))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
}

func TestRunRenderDryRunDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{filename: testStubTXT, content: []byte("hello")}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, DryRun: true}))
	_, err := os.Stat(filepath.Join(dir, testStubTXT))
	assert.True(t, os.IsNotExist(err), "dry-run must not create the file")
}

// captureStdout redirects os.Stdout for the duration of fn and returns
// everything written to it.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()

	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out)
}

func TestRunRenderPreviewDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{filename: testStubTXT, content: []byte("hello")}
	out := captureStdout(t, func() {
		require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, Preview: true}))
	})
	assert.Equal(t, "hello", out)
	_, err := os.Stat(filepath.Join(dir, testStubTXT))
	assert.True(t, os.IsNotExist(err), "preview must not create the file")
}

// TestRunRenderPreviewBypassesPolicyGate pins the point of --preview: it shows
// what a render WOULD produce regardless of whether the write gate would
// refuse it, so trying out a template never requires clearing --force first.
func TestRunRenderPreviewBypassesPolicyGate(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, testStubTXT)
	require.NoError(t, os.WriteFile(target, []byte("hand-edited, no marker"), 0o644))

	r := &stubRenderer{
		filename: testStubTXT,
		policy:   core.Policy{Marker: true},
		content:  []byte("would-be generated content"),
	}
	out := captureStdout(t, func() {
		require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, Preview: true}))
	})
	assert.Equal(t, "would-be generated content", out)
	data, _ := os.ReadFile(target)
	assert.Equal(t, "hand-edited, no marker", string(data), "preview must not touch the existing file")
}

func TestRunRenderPreviewMultiFileHeaders(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{
		filename: testFileA,
		files: map[string][]byte{
			testFileA: []byte("content-a"),
			testFileB: []byte("content-b"),
		},
	}
	out := captureStdout(t, func() {
		require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, Preview: true}))
	})
	assert.Equal(t, "--- A.txt ---\ncontent-a--- B.txt ---\ncontent-b", out)
}

func TestRunRenderMarkerRefusesHandEdited(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, testStubTXT)
	require.NoError(t, os.WriteFile(target, []byte("hand-edited, no marker"), 0o644))

	r := &stubRenderer{
		filename: testStubTXT,
		policy:   core.Policy{Marker: true},
		content:  []byte("generated"),
	}
	err := core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir})
	assert.Error(t, err, "marker policy must refuse a file that lacks the sentinel")
}

func TestRunRenderDetachLeavesHandEditedAlone(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, testStubTXT)
	require.NoError(t, os.WriteFile(target, []byte("hand-edited, no marker"), 0o644))

	r := &stubRenderer{
		filename: testStubTXT,
		policy:   core.Policy{Marker: true, Detach: true},
		content:  []byte("# pf-cli-managed: yes\ngenerated"),
	}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir}), "a detached file is no refusal")
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, Check: true, DryRun: true, WarnOnly: false}), "a detached file is no drift")
	data, _ := os.ReadFile(target)
	assert.Equal(t, "hand-edited, no marker", string(data))
}

func TestRunRenderMarkerAllowsManagedFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, testStubTXT)
	require.NoError(t, os.WriteFile(target, []byte("# pf-cli-managed: yes\nold"), 0o644))

	r := &stubRenderer{
		filename: testStubTXT,
		policy:   core.Policy{Marker: true},
		content:  []byte("# pf-cli-managed: yes\nnew"),
	}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: false}))
	data, _ := os.ReadFile(target)
	assert.Equal(t, "# pf-cli-managed: yes\nnew", string(data))
}

func TestRunRenderMarkerForceOverridesCheck(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, testStubTXT)
	require.NoError(t, os.WriteFile(target, []byte("no marker here"), 0o644))

	r := &stubRenderer{
		filename: testStubTXT,
		policy:   core.Policy{Marker: true},
		content:  []byte("forced content"),
	}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, Force: true, NoCreate: false}))
	data, _ := os.ReadFile(target)
	assert.Equal(t, "forced content", string(data))
}

func TestRunRenderMultiFile(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{
		filename: testFileA,
		files: map[string][]byte{
			testFileA: []byte("content-a"),
			testFileB: []byte("content-b"),
		},
	}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: false}))

	a, err := os.ReadFile(filepath.Join(dir, testFileA))
	require.NoError(t, err)
	assert.Equal(t, "content-a", string(a))

	b, err := os.ReadFile(filepath.Join(dir, testFileB))
	require.NoError(t, err)
	assert.Equal(t, "content-b", string(b))
}

func TestRunRenderCreatesSubdirectory(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{
		filename: "sub/dir/FILE.txt",
		files: map[string][]byte{
			"sub/dir/FILE.txt": []byte("nested"),
		},
	}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: false}))
	data, err := os.ReadFile(filepath.Join(dir, "sub", "dir", "FILE.txt"))
	require.NoError(t, err)
	assert.Equal(t, "nested", string(data))
}

// TestRunRenderNoCreateSkips: with --create-all not set (the default), a renderer
// silently skips a file that does not exist instead of creating it, and returns nil.
func TestRunRenderNoCreateSkips(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{
		filename: testStubTXT,
		content:  []byte("would-be content"),
	}
	err := core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: true})
	assert.NoError(t, err, "--create-all not set should skip missing files silently, not error")
	_, statErr := os.Stat(filepath.Join(dir, testStubTXT))
	assert.True(t, os.IsNotExist(statErr), "the file must not have been created")
}

// TestRunRenderNoCreateSkipsMultiFile: when some files exist and some don't,
// only the existing ones are updated; missing files are skipped with no error.
func TestRunRenderNoCreateSkipsMultiFile(t *testing.T) {
	dir := t.TempDir()

	// Create one file, leave the other missing.
	existing := filepath.Join(dir, "A.txt")
	require.NoError(t, os.WriteFile(existing, []byte("old-a"), 0o644))

	r := &stubRenderer{
		filename: "A.txt",
		files: map[string][]byte{
			"A.txt": []byte("new-a"),
			"B.txt": []byte("new-b"),
		},
	}
	err := core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: true})
	assert.NoError(t, err, "missing files should be skipped, not fail the run")
	updated, _ := os.ReadFile(existing)
	assert.Equal(t, "new-a", string(updated))
	_, statErr := os.Stat(filepath.Join(dir, "B.txt"))
	assert.True(t, os.IsNotExist(statErr), "B.txt must not have been created")
}

// TestRunRenderCreateAllowed: when --create-all is passed, files are
// created even if they don't exist (the old default behaviour, now opt-in).
func TestRunRenderCreateAllowed(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{
		filename: testStubTXT,
		content:  []byte("new content"),
	}
	err := core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: false})
	assert.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(dir, testStubTXT))
	require.NoError(t, err)
	assert.Equal(t, "new content", string(data))
}

// TestRunRenderNoCreateIgnoresExisting: --create-all blocks creation of missing
// files but does not block updates of files that already exist.
func TestRunRenderNoCreateIgnoresExisting(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, testStubTXT)
	require.NoError(t, os.WriteFile(target, []byte("old content"), 0o644))

	r := &stubRenderer{
		filename: testStubTXT,
		content:  []byte("new content"),
	}
	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir, NoCreate: true}))
	data, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "new content", string(data))
}

// A render that fails takes the whole run with it, named for a fan-out log.
func TestRunRenderRenderErrorSurfaces(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{filename: testStubTXT, renderErr: assert.AnError}

	err := core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir})

	require.Error(t, err)
	assert.Contains(t, err.Error(), testStubTXT)
}

// A renderer that produced no files is a no-op rather than a phantom create.
func TestRunRenderNoOpOnEmptyOutput(t *testing.T) {
	dir := t.TempDir()
	r := &stubRenderer{filename: testStubTXT, files: map[string][]byte{}}

	require.NoError(t, core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir}))

	_, err := os.Stat(filepath.Join(dir, testStubTXT))
	assert.True(t, os.IsNotExist(err))
}

// A target that cannot be read as a file is a broken run, not a refusal.
func TestRunRenderFailsOnUnreadableTarget(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, testStubTXT), 0o755))
	r := &stubRenderer{filename: testStubTXT, content: []byte("generated")}

	err := core.RunRender(r, &projectfile.Document{}, core.Options{Dir: dir})
	assert.Error(t, err)
}

// Under --check with --create-all not set, a missing file is expected, not drift.
func TestCheckNoCreateTreatsMissingAsExpected(t *testing.T) {
	err := core.RunRender(
		&stubRenderer{filename: testStubTXT, content: []byte("hello")},
		&projectfile.Document{},
		core.Options{Dir: t.TempDir(), Check: true, DryRun: true, NoCreate: true},
	)
	assert.NoError(t, err)
}
