// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package vulnerabilities

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	testTrivyIgnore = ".trivyignore"
	testGrypeYAML   = ".grype.yaml"
	testCVE1        = "CVE-2026-1"
	testCVE2        = "CVE-2025-2"
	testPkg         = "linux-libc-dev"
)

// sampleDoc builds a Document carrying the vulnerabilities extension in the
// map form the parser produces (the getter type-asserts map[string]any, not
// the typed struct), mirroring real round-trip behaviour.
func sampleDoc(suppress []pfmodel.VulnerabilitySuppress, generate ...string) *projectfile.Document {
	sup := make([]any, len(suppress))
	for i, e := range suppress {
		entry := map[string]any{}
		if e.ID != "" {
			entry["id"] = e.ID
		}
		if e.Package != "" {
			entry["package"] = e.Package
		}
		if e.Reason != "" {
			entry["reason"] = e.Reason
		}
		sup[i] = entry
	}
	ns := map[string]any{"suppress": sup}
	if len(generate) > 0 {
		g := make([]any, len(generate))
		for i, x := range generate {
			g[i] = x
		}
		ns["generate"] = g
	}
	return &projectfile.Document{
		Identity:   projectfile.Identity{Name: "p"},
		Extensions: map[string]any{pfmodel.VulnerabilitiesExtensionNS: ns},
	}
}

// Each scanner renders the same IDs to its own format.
func TestRenderAllFormats(t *testing.T) {
	suppress := []pfmodel.VulnerabilitySuppress{
		{ID: "CVE-2026-46320", Reason: "unfixable kernel headers"},
		{ID: "CVE-2025-40190"},
		{ID: "GO-2026-5005"}, // non-CVE/GHSA ids MUST fan out too (Go vuln DB).
	}
	doc := sampleDoc(suppress)

	t.Run(scannerTrivy, func(t *testing.T) {
		b := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}
		out, err := b.Render(doc, core.Options{})
		assert.NoError(t, err)
		body := string(out.Files[testTrivyIgnore])
		assert.Contains(t, body, core.Marker)
		assert.Contains(t, body, "CVE-2025-40190")
		assert.Contains(t, body, "CVE-2026-46320")
		assert.Contains(t, body, "GO-2026-5005") // GO-* ids are not filtered out.
		// Sorted.
		assert.Less(t, strings.Index(body, "CVE-2025-40190"), strings.Index(body, "CVE-2026-46320"))
		// Plain dialect carries no reason.
		assert.NotContains(t, body, "unfixable kernel headers")
	})

	t.Run(scannerGrype, func(t *testing.T) {
		b := Bridge{scanner: scannerGrype, filename: testGrypeYAML}
		out, err := b.Render(doc, core.Options{})
		assert.NoError(t, err)
		body := string(out.Files[testGrypeYAML])
		assert.True(t, strings.HasPrefix(body, core.YAMLDocStart))
		assert.Contains(t, body, "ignore:")
		assert.Contains(t, body, "vulnerability: CVE-2026-46320  # unfixable kernel headers")
		assert.Contains(t, body, "vulnerability: CVE-2025-40190")
	})

	t.Run(scannerOSV, func(t *testing.T) {
		b := Bridge{scanner: scannerOSV, filename: "osv-scanner.toml"}
		out, err := b.Render(doc, core.Options{})
		assert.NoError(t, err)
		body := string(out.Files["osv-scanner.toml"])
		assert.Contains(t, body, "[[IgnoredVulns]]")
		assert.Contains(t, body, `id = "CVE-2026-46320"`)
		assert.Contains(t, body, `reason = "unfixable kernel headers"`)
		assert.Contains(t, body, `id = "CVE-2025-40190"`)
		// An entry with no reason emits no reason line.
		assert.NotContains(t, body, `reason = ""`)
	})

	t.Run(scannerAuditCI, func(t *testing.T) {
		b := Bridge{scanner: scannerAuditCI, filename: "audit-ci.jsonc"}
		out, err := b.Render(doc, core.Options{})
		assert.NoError(t, err)
		body := string(out.Files["audit-ci.jsonc"])
		assert.Contains(t, body, core.MarkerSlash)
		assert.Contains(t, body, `"low": true`)
		assert.Contains(t, body, `"CVE-2026-46320"`)
		assert.Contains(t, body, "// unfixable kernel headers")
		assert.Contains(t, body, `"CVE-2025-40190"`)
		// `#` never leaks into the JSONC header; only `//` comments.
		assert.NotContains(t, body, "\n#")
	})
}

// Dedup + sort is stable regardless of input order or duplicates.
func TestDedupSorted(t *testing.T) {
	in := []pfmodel.VulnerabilitySuppress{
		{ID: testCVE1},
		{ID: testCVE2},
		{ID: testCVE1}, // dup
		{ID: ""},
		{Package: testPkg},
		{Package: testPkg}, // dup
		{ID: ""},
	}
	out := dedupSorted(in)
	assert.Equal(t, []string{testCVE2, testCVE1, "package:" + testPkg}, []string{
		out[0].ID, out[1].ID, "package:" + out[2].Package,
	})
}

// Empty / absent suppress list emits no file for any scanner.
func TestRenderEmptySuppressesNoFile(t *testing.T) {
	cases := []struct {
		name string
		doc  *projectfile.Document
	}{
		{"absent", &projectfile.Document{Identity: projectfile.Identity{Name: "p"}}},
		{"empty", sampleDoc(nil)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, s := range []string{scannerTrivy, scannerGrype, scannerOSV, scannerAuditCI} {
				b := Bridge{scanner: s, filename: s}
				out, err := b.Render(c.doc, core.Options{})
				assert.NoError(t, err)
				assert.Empty(t, out.Files)
			}
		})
	}
}

// A trivy misconfiguration ID reaches .trivyignore only; vulnerability IDs still reach every scanner.
func TestMisconfigReachesTrivyOnly(t *testing.T) {
	doc := sampleDoc([]pfmodel.VulnerabilitySuppress{{ID: "KSV-0021"}, {ID: testCVE1}})
	for _, s := range []string{scannerTrivy, scannerGrype, scannerOSV, scannerAuditCI} {
		out, err := Bridge{scanner: s, filename: s}.Render(doc, core.Options{})
		require.NoError(t, err)
		body := string(out.Files[s])
		assert.Contains(t, body, testCVE1, s)
		assert.Equal(t, s == scannerTrivy, strings.Contains(body, "KSV-0021"), s)
	}
}

// A list of misconfigurations alone retires every non-trivy file, as an empty source does.
func TestMisconfigOnlyRetiresOtherScanners(t *testing.T) {
	doc := sampleDoc([]pfmodel.VulnerabilitySuppress{{ID: "KSV-0116"}})
	for _, s := range []string{scannerGrype, scannerOSV, scannerAuditCI} {
		out, err := Bridge{scanner: s, filename: s}.Render(doc, core.Options{})
		require.NoError(t, err)
		assert.Empty(t, out.Files, s)
		assert.Contains(t, out.Remove, s, s)
	}
	out, err := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}.Render(doc, core.Options{})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files[testTrivyIgnore]), "https://avd.aquasec.com/misconfig/ksv-0116")
}

// A package-scoped entry reaches grype only: it is the one scanner with a package-level ignore rule.
func TestPackageScopeReachesGrypeOnly(t *testing.T) {
	doc := sampleDoc([]pfmodel.VulnerabilitySuppress{{Package: testPkg, Reason: "kernel headers"}})
	for _, s := range []string{scannerTrivy, scannerOSV, scannerAuditCI} {
		out, err := Bridge{scanner: s, filename: s}.Render(doc, core.Options{})
		require.NoError(t, err)
		assert.Empty(t, out.Files, s)
		assert.Contains(t, out.Remove, s, s)
	}
	out, err := Bridge{scanner: scannerGrype, filename: testGrypeYAML}.Render(doc, core.Options{})
	require.NoError(t, err)
	body := string(out.Files[testGrypeYAML])
	assert.Contains(t, body, "- package:")
	assert.Contains(t, body, "name: linux-libc-dev  # kernel headers")
	assert.NotContains(t, body, "- vulnerability:")
}

// `generate` opts a project out of scanners it does not run.
func TestGenerateOptsOut(t *testing.T) {
	suppress := []pfmodel.VulnerabilitySuppress{{ID: testCVE1}}
	doc := sampleDoc(suppress, scannerTrivy) // only trivy
	for _, c := range []struct {
		scanner string
		want    bool
	}{
		{scannerTrivy, true},
		{scannerGrype, false},
		{scannerOSV, false},
	} {
		b := Bridge{scanner: c.scanner, filename: c.scanner}
		out, err := b.Render(doc, core.Options{})
		assert.NoError(t, err)
		if c.want {
			assert.NotEmpty(t, out.Files, c.scanner)
		} else {
			assert.Empty(t, out.Files, c.scanner)
		}
	}
}

// Shorthand bare-string suppress list (no reasons) parses and renders.
func TestShorthandStringList(t *testing.T) {
	doc := &projectfile.Document{
		Identity: projectfile.Identity{Name: "p"},
		Extensions: map[string]any{
			pfmodel.VulnerabilitiesExtensionNS: map[string]any{
				"suppress": []any{testCVE1, testCVE2},
			},
		},
	}
	ext, err := pfmodel.GetVulnerabilitiesExtension(doc)
	assert.NoError(t, err)
	assert.Len(t, ext.Suppress, 2)
	b := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}
	out, err := b.Render(doc, core.Options{})
	assert.NoError(t, err)
	assert.Contains(t, string(out.Files[testTrivyIgnore]), testCVE1)
}

// TestBridgeIdentitySurface pins the registry-facing identity argv dispatch reads.
func TestBridgeIdentitySurface(t *testing.T) {
	b := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}
	assert.Equal(t, scannerTrivy+"-vulnignore", b.Name())
	label, kind := b.Labels()
	assert.Equal(t, testTrivyIgnore, label, "the label is the managed filename")
	assert.Equal(t, "projectfile", kind)
}

// TestBridgePolicyMarker pins the marker every scanner ignore file carries.
func TestBridgePolicyMarker(t *testing.T) {
	b := Bridge{scanner: scannerGrype, filename: testGrypeYAML}
	assert.True(t, b.Policy().Marker, "a scanner ignore file must be marker-managed")
}

// TestBridgePathAndExists drives Exists across the absent and the written file.
func TestBridgePathAndExists(t *testing.T) {
	b := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}
	dir := t.TempDir()
	assert.False(t, b.Exists(dir), "an empty directory holds no ignore file")
	assert.Equal(t, filepath.Join(dir, testTrivyIgnore), b.FullPath(dir, nil))
	require.NoError(t, os.WriteFile(filepath.Join(dir, testTrivyIgnore), []byte("CVE-1\n"), 0o644))
	assert.True(t, b.Exists(dir), "the written ignore file must be detected")
}

// TestRenderScalarNamespaceFails rejects the namespace written as a bare scalar.
func TestRenderScalarNamespaceFails(t *testing.T) {
	pf := &projectfile.Document{
		Identity:   projectfile.Identity{Name: "p"},
		Extensions: map[string]any{pfmodel.VulnerabilitiesExtensionNS: "flat"},
	}
	_, err := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}.Render(pf, core.Options{})
	require.Error(t, err, "a scalar namespace is a malformed extension, not an opt-out")
	assert.Contains(t, err.Error(), "is not a map")
}

// Every configuration's trust words suppress the trivy checks they trip, with no suppress list declared.
func TestTrustWordsReachTrivyOnly(t *testing.T) {
	unit := func(words ...any) map[string]any {
		return map[string]any{"runs": "x", "shape": "singleton", "trust": map[string]any{"is": "exposed", "requires": words}}
	}
	doc := &projectfile.Document{Identity: projectfile.Identity{Name: "p"}, Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{
		pfmodel.DeployDefault: map[string]any{"web": unit("host-pid")},
		"ci":                  map[string]any{"web": unit("host-pid", "unconfined")},
	}}}
	out, err := Bridge{scanner: scannerTrivy, filename: testTrivyIgnore}.Render(doc, core.Options{})
	require.NoError(t, err)
	body := string(out.Files[testTrivyIgnore])
	assert.Contains(t, body, "\nKSV-0010\n", "default's host-pid")
	assert.Contains(t, body, "\nKSV-0027\n", "the ci overlay's unconfined")
	assert.Equal(t, 1, strings.Count(body, "\nKSV-0010\n"), "one entry per id")
	out, err = Bridge{scanner: scannerGrype, filename: testGrypeYAML}.Render(doc, core.Options{})
	require.NoError(t, err)
	assert.Contains(t, out.Remove, testGrypeYAML, "grype reports no misconfiguration")
}
