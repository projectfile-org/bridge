// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package contributing_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"kiota.ch/projectfile/core/v2/pkg/userconfig"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/contributing"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	testRecommendToStar   = "recommend-to-star"
	testRecommendToFollow = "recommend-to-follow"
	testMastodon          = "mastodon"
	testMastodonHandle    = "m.to/@a"
	testGitHub            = "github"
	testAuthor            = "testauthor"
	testSourceCode        = "source-code"
	testAIProject         = "ai-proj"
	testAIAttitude        = "attitude"
	testAIWelcoming       = "welcoming"
	testBugs              = "bugs"
)

func docWithSourceCodeLinks(urls ...string) *projectfile.Document {
	links := make([]projectfile.Link, 0, len(urls))
	for _, u := range urls {
		links = append(links, projectfile.Link{Type: testSourceCode, URL: u})
	}
	return &projectfile.Document{
		Identity: projectfile.Identity{Name: "multi-forge-proj"},
		Links:    links,
	}
}

// ── Forge star block ───────────────────────────────────────────────────────

// TestRenderStarLinePerForge is the regression for the bug where the
// "Star the project" appreciation block named only the primary forge. A
// project mirrored to several forges must list one star line per
// links[type=source-code] entry. recommend-to-star must be opted in.
func TestRenderStarLinePerForge(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithSourceCodeLinks(
		"https://codeberg.org/projectfile/cli",
		"https://github.com/damian-buho/projectfile-cli",
		"https://kiota.ch/projectfile/cli",
	), map[string]any{testRecommendToStar: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Star the project on [codeberg.org](https://codeberg.org/projectfile/cli)")
	assert.Contains(t, body, "Star the project on [github.com](https://github.com/damian-buho/projectfile-cli)")
	assert.Contains(t, body, "Star the project on [kiota.ch](https://kiota.ch/projectfile/cli)")
}

// TestRenderStarEnabledNoForgesBareLine confirms the template degrades to a
// bare "Star the project" line (no link) when stars are enabled but no
// source-code link is declared.
func TestRenderStarEnabledNoForgesBareLine(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(&projectfile.Document{Identity: projectfile.Identity{Name: "no-forge"}},
		map[string]any{testRecommendToStar: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "> - Star the project")
	assert.NotContains(t, body, "Star the project on")
}

// TestRenderStarDisabledNoBlock confirms that when recommend-to-star is off
// (here: unset) the bare "Star the project" line does NOT render either.
func TestRenderStarDisabledNoBlock(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: "no-forge"}}
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.NotContains(t, body, "Star the project",
		"unset recommend-to-star must suppress the whole star block")
}

// TestRenderStarLineDedup guards against duplicate star lines when several
// includes merge in the same repository URL.
func TestRenderStarLineDedup(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithSourceCodeLinks(
		"https://codeberg.org/projectfile/cli",
		"https://codeberg.org/projectfile/cli",
	), map[string]any{testRecommendToStar: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Equal(t, 1, strings.Count(body, "Star the project on [codeberg.org]"),
		"duplicate source-code URLs must collapse to one star line")
}

// TestRenderStarLinePriorityOrdersForges: a §139 `priority` on a source-code
// link reorders the "Star the project" lines (higher first). The pinned forge
// rises to the head of the list.
func TestRenderStarLinePriorityOrdersForges(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(&projectfile.Document{
		Identity: projectfile.Identity{Name: "multi-forge-proj"},
		Links: []projectfile.Link{
			{Type: testSourceCode, URL: "https://codeberg.org/projectfile/cli"},
			{
				Type: testSourceCode, URL: "https://kiota.ch/projectfile/cli",
				Extra: map[string]any{"priority": 300},
			},
			{Type: testSourceCode, URL: "https://github.com/damian-buho/projectfile-cli"},
		},
	}, map[string]any{testRecommendToStar: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])

	kiotaIdx := strings.Index(body, "Star the project on [kiota.ch]")
	codebergIdx := strings.Index(body, "Star the project on [codeberg.org]")
	require.NotEqual(t, -1, kiotaIdx)
	require.NotEqual(t, -1, codebergIdx)
	assert.Less(t, kiotaIdx, codebergIdx,
		"higher-priority kiota.ch forge renders before the default-priority codeberg one")
}

// ── Bridge identity ─────────────────────────────────────────────────────────

func TestBridgeFilename(t *testing.T) {
	assert.Equal(t, "CONTRIBUTING.md", contributing.Bridge{}.Filename())
}

func TestBridgePolicyMarker(t *testing.T) {
	assert.True(t, contributing.Bridge{}.Policy().Marker,
		"CONTRIBUTING.md must use Marker policy")
}

// TestRenderCarriesTheSentinel pins the rule that every generated file
// carries the sentinel: the marker is what lets the dispatcher tell a
// still-managed file from a hand-edited one on the next run.
func TestRenderCarriesTheSentinel(t *testing.T) {
	out, err := contributing.Bridge{}.Render(docWithSourceCodeLinks(), core.Options{Offline: true})
	require.NoError(t, err)
	body := out.Files["CONTRIBUTING.md"]
	assert.Contains(t, string(body), core.MarkerInner+"\n-->",
		"the sentinel must be folded into the SPDX header")
	assert.True(t, core.HasMarker(body), "the header must read as managed")
}

// ── See also section ─────────────────────────────────────────────────────────

// TestSeeAlsoAbsentWithNoTaggedLinks pins the gate: See also is entirely
// project-authored, so a project with no links[] carrying the "contributing"
// tag grows no orphan "## See also" heading.
func TestSeeAlsoAbsentWithNoTaggedLinks(t *testing.T) {
	out, err := contributing.Bridge{}.Render(docWithSourceCodeLinks(), core.Options{Offline: true})
	require.NoError(t, err)
	assert.NotContains(t, string(out.Files["CONTRIBUTING.md"]), "## See also")
}

// TestSeeAlsoListsLinksTaggedForThisDocument is the user-facing contract:
// links:
//   - label: ...
//     tags: [contributing]
//
// surfaces in CONTRIBUTING.md's See also section; a link tagged for a
// different document does not.
func TestSeeAlsoListsLinksTaggedForThisDocument(t *testing.T) {
	pf := docWithSourceCodeLinks()
	pf.Links = append(pf.Links,
		projectfile.Link{
			Type:  "docs",
			URL:   "https://example.org/style-guide",
			Label: &projectfile.LocalizedString{Bare: "Our style guide"},
			Extra: map[string]any{"tags": []any{"contributing"}},
		},
		projectfile.Link{
			Type:  "chat",
			URL:   "https://example.org/chat",
			Extra: map[string]any{"tags": []any{"support"}},
		},
	)
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "## See also\n\n- [Our style guide](https://example.org/style-guide)\n")
	assert.NotContains(t, body, "example.org/chat", "a link tagged support must not leak into CONTRIBUTING.md")
}

// ── how-to-link footer toggle ───────────────────────────────────────────────

func TestHowToLinkOffByDefault(t *testing.T) {
	out, err := contributing.Bridge{}.Render(docWithSourceCodeLinks(), core.Options{Offline: true})
	require.NoError(t, err)
	assert.NotContains(t, string(out.Files["CONTRIBUTING.md"]), "Generated from projectfile",
		"the footer must be opt-in, not on by default")
}

func TestHowToLinkEnabled(t *testing.T) {
	pf := withContributing(docWithSourceCodeLinks(), map[string]any{"how-to-link": true})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "Generated from projectfile",
		"how-to-link: true must restore the footer")
}

// withContributing attaches an org.projectfile.contributing extension to pf.
func withContributing(pf *projectfile.Document, ext map[string]any) *projectfile.Document {
	if len(ext) > 0 {
		projectfile.SetExtension(pf, pfmodel.ContributingExtensionNS, ext)
	}
	return pf
}

// withConventions attaches an org.projectfile.conventions extension to pf.
func withConventions(pf *projectfile.Document, ext map[string]any) *projectfile.Document {
	if len(ext) > 0 {
		projectfile.SetExtension(pf, pfmodel.ConventionsExtensionNS, ext)
	}
	return pf
}

func docWithAuthor(handles map[string]any) *projectfile.Document {
	return &projectfile.Document{
		Identity: projectfile.Identity{Name: "follow-proj"},
		People: []projectfile.Person{{
			GivenNames:  testGivenNames,
			FamilyNames: testFamilyAuthor,
			Roles:       []string{"author"},
			Handles:     handles,
		}},
	}
}

// ── recommend-to-star toggle (default: no recommendation) ───────────────────

func TestStarToggleUnsetHidesAll(t *testing.T) {
	b := contributing.Bridge{}
	pf := docWithSourceCodeLinks("https://codeberg.org/o/r", "https://github.com/o/r")
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.NotContains(t, body, "Star the project on",
		"unset recommend-to-star must show no star lines")
}

func TestStarToggleBoolTrueShowsAll(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithSourceCodeLinks(
		"https://codeberg.org/o/r", "https://github.com/o/r",
	),
		map[string]any{testRecommendToStar: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Star the project on [codeberg.org]")
	assert.Contains(t, body, "Star the project on [github.com]")
}

func TestStarToggleBoolFalseHidesAll(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithSourceCodeLinks(
		"https://codeberg.org/o/r", "https://github.com/o/r",
	),
		map[string]any{testRecommendToStar: false})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.NotContains(t, body, "Star the project on")
}

func TestStarToggleMapAllowlist(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithSourceCodeLinks(
		"https://codeberg.org/o/r",
		"https://github.com/o/r",
		"https://kiota.ch/o/r",
	),
		map[string]any{"recommend-to-star": map[string]any{
			"github.com":   true,
			"kiota.ch":     false,
			"codeberg.org": true,
		}})

	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Star the project on [github.com]")
	assert.Contains(t, body, "Star the project on [codeberg.org]")
	assert.NotContains(t, body, "Star the project on [kiota.ch]", "false key must be hidden")
}

// ── recommend-to-follow toggle (default: no contacts) ───────────────────────

func TestFollowToggleUnsetHidesAll(t *testing.T) {
	b := contributing.Bridge{}
	pf := docWithAuthor(map[string]any{
		testMastodon: testMastodonHandle,
		testGitHub:   testAuthor,
	})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.NotContains(t, body, "Follow [author")
}

func TestFollowToggleBoolTrueShowsAll(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithAuthor(map[string]any{
		testMastodon: testMastodonHandle,
		testGitHub:   testAuthor,
	}), map[string]any{testRecommendToFollow: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Follow [author (m.to/@a) on Mastodon](https://m.to/@a)")
	assert.Contains(t, body, "Follow [author (testauthor) on GitHub](https://github.com/testauthor)")
}

func TestFollowToggleMapAllowlist(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(docWithAuthor(map[string]any{
		testMastodon: testMastodonHandle,
		testGitHub:   testAuthor,
		"codeberg":   testAuthor,
	}), map[string]any{testRecommendToFollow: map[string]any{
		testMastodon: true,
		testGitHub:   false,
	}})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Follow [author (m.to/@a) on Mastodon](https://m.to/@a)")
	assert.NotContains(t, body, "on GitHub]", "false key must be hidden")
	assert.NotContains(t, body, "on Codeberg]", "absent key must be hidden in allowlist mode")
}

// TestAuthorSiteUsesDomain confirms the author-site line links the full URL and
// shows the host domain rather than the author's repeated name.
func TestAuthorSiteUsesDomain(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(&projectfile.Document{
		Identity: projectfile.Identity{Name: "site-proj"},
		People: []projectfile.Person{{
			GivenNames:  testGivenNames,
			FamilyNames: testFamilyAuthor,
			Roles:       []string{"author"},
			URL:         "https://dbuho.me",
		}},
	}, map[string]any{testRecommendToFollow: true})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Visit the [author’s site (dbuho.me)](https://dbuho.me)")
}

// ── Conventions section ─────────────────────────────────────────────────────

// TestRenderConventionsReplacesOldSections confirms the compact Conventions
// section replaced the old "Your First Code Contribution" and "Style guides"
// blocks in the default section list.
func TestRenderConventionsReplacesOldSections(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: "conv-proj"}}
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "## Conventions")
	assert.NotContains(t, body, "## Your First Code Contribution", "old section must be gone")
	assert.NotContains(t, body, "## Style guides", "old section must be gone")
}

// TestRenderConventionsVersioningKnown renders the SemVer link for the
// documented semantic value.
func TestRenderConventionsVersioningKnown(t *testing.T) {
	b := contributing.Bridge{}
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityVProj}},
		map[string]any{"versioning": "semantic"})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**Versioning:** [Semantic Versioning](https://semver.org/)")
}

// TestRenderConventionsVersioningArbitrary guards the graceful-degradation
// rule: an unknown versioning value must surface as a raw bullet, not vanish.
func TestRenderConventionsVersioningArbitrary(t *testing.T) {
	b := contributing.Bridge{}
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityVProj}},
		map[string]any{"versioning": "my-scheme"})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**Versioning:** my-scheme", "unknown value must render raw, not drop")
}

// TestRenderConventionsWorkflowArbitrary guards that an unknown workflow value
// still surfaces verbatim as a raw bullet rather than vanishing.
func TestRenderConventionsWorkflowArbitrary(t *testing.T) {
	b := contributing.Bridge{}
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: "w-proj"}},
		map[string]any{"workflow": "weird-flow"})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**Workflow:** weird-flow")
}

// TestRenderConventionsWorkflowRenderedRaw confirms the workflow row shows the
// raw value verbatim — the descriptive sentences were dropped as dogmatic.
func TestRenderConventionsWorkflowRenderedRaw(t *testing.T) {
	b := contributing.Bridge{}
	pf := withConventions(&projectfile.Document{
		Identity: projectfile.Identity{Name: "w-proj"},
	}, map[string]any{"workflow": "git-flow"})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**Workflow:** git-flow")
}

// TestRenderConventionsLanguageStyles renders one bullet per declared stack
// style-guide-url, labelled by the raw stack tag.
func TestRenderConventionsLanguageStyles(t *testing.T) {
	b := contributing.Bridge{}
	pf := withConventions(&projectfile.Document{
		Identity: projectfile.Identity{Name: "ls-proj"},
		Stack:    []string{"js"},
	}, map[string]any{"js": map[string]any{"style-guide-url": "https://standardjs.com"}})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**js style:** <https://standardjs.com>")
}

// TestRenderConventionsCommitsDefault confirms an unset commit-style still
// renders the default Conventional Commits bullet (prior behaviour preserved).
func TestRenderConventionsCommitsDefault(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: testIdentityCProj}}
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**Commits:** [Conventional Commits](https://www.conventionalcommits.org/)")
}

// ── Docs-improvement URL ────────────────────────────────────────────────────

// docWithDocsInclude is the shape every m6e consumer has after the merge: the
// specification article contributed by m6e/core under type=documentation.
func docWithDocsInclude() *projectfile.Document {
	return &projectfile.Document{
		Identity: projectfile.Identity{Name: "docs-proj"},
		Links: []projectfile.Link{
			{Type: "documentation", URL: "https://projectfile.org"},
		},
	}
}

// TestRenderDocsURLSkipsSpecArticle: the specification article the shared
// m6e include merges under type=documentation is not THIS project's
// documentation — the section falls back to docs/, relative to each language’s CONTRIBUTING.
func TestRenderDocsURLSkipsSpecArticle(t *testing.T) {
	b := contributing.Bridge{}
	pf := docWithDocsInclude()
	projectfile.SetExtension(pf, pfmodel.I18NExtensionNS, map[string]any{"languages": []any{"es"}})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Documentation lives at [docs/](docs)",
		"the docs section must fall back to the repo docs directory")
	assert.NotContains(t, body, "](/docs)", "a root-absolute path points at the forge host, never the repository")
	assert.Contains(t, string(out.Files["docs/es/CONTRIBUTING.md"]), "[docs/](..)", "a variant links the same directory from docs/es/")
	assert.NotContains(t, body, "https://projectfile.org)",
		"the specification article must not stand in as the project's documentation")
}

// TestRenderDocsURLKeepsDeclaredLink: a documentation link the project owns
// (anything off the spec host, relative or absolute) keeps winning.
func TestRenderDocsURLKeepsDeclaredLink(t *testing.T) {
	b := contributing.Bridge{}
	pf := docWithDocsInclude()
	pf.Links[0].URL = "https://example.com/handbook"
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Documentation lives at [https://example.com/handbook](https://example.com/handbook)")
}

// ── Forge-named issue tracker ───────────────────────────────────────────────

// TestRenderNamesTheForgeIssues: the tracker sentences name the forge behind
// the bugs URL instead of the bare word "issues".
func TestRenderNamesTheForgeIssues(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{
		Identity: projectfile.Identity{Name: "tracker-proj"},
		Links:    []projectfile.Link{{Type: testBugs, URL: "https://codeberg.org/d9t/thing/issues"}},
	}
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "We use [Codeberg Issues](https://codeberg.org/d9t/thing/issues) to track bugs and errors.")
	assert.Contains(t, body, "Enhancement suggestions are tracked as [Codeberg Issues](https://codeberg.org/d9t/thing/issues).")
}

// TestRenderUnknownForgeFallsBackToIssues: an unrecognized tracker host keeps
// the generic wording — no invented forge name.
func TestRenderUnknownForgeFallsBackToIssues(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{
		Identity: projectfile.Identity{Name: "tracker-proj"},
		Links:    []projectfile.Link{{Type: testBugs, URL: "https://bugs.example.com"}},
	}
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "We use [issues](https://bugs.example.com) to track bugs and errors.")
}

// ── Conventions LLM row ─────────────────────────────────────────────────────

// TestRenderConventionsLLMRow: a declared org.projectfile.ai namespace adds a
// Conventions row pointing at the LLM policy document.
func TestRenderConventionsLLMRow(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: testAIProject}}
	projectfile.SetExtension(pf, pfmodel.AIExtensionNS, map[string]any{testAIAttitude: testAIWelcoming})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**AI Policy:** [Read our AI policy](AI_POLICY.md)")
}

// TestRenderConventionsNoLLMRowWithoutNamespace: the row is gated on the
// namespace, so a project with no LLM policy renders none.
func TestRenderConventionsNoLLMRowWithoutNamespace(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: testAIProject}}
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.NotContains(t, body, "AI Policy:")
}

// TestRenderAIPolicyNoDuplicateFooter: when Conventions renders (the
// default), the trailing "AI and LLM policy" line must not repeat the
// pointer the Conventions row already gives.
func TestRenderAIPolicyNoDuplicateFooter(t *testing.T) {
	b := contributing.Bridge{}
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: testAIProject}}
	projectfile.SetExtension(pf, pfmodel.AIExtensionNS, map[string]any{testAIAttitude: testAIWelcoming})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**AI Policy:** [Read our AI policy](AI_POLICY.md)")
	assert.NotContains(t, body, "AI and LLM policy")
}

// TestRenderAIPolicyFooterFallsBackWithoutConventions: a project that omits
// the Conventions section loses the row that would otherwise carry the
// pointer, so the footer stays as the only place it appears.
func TestRenderAIPolicyFooterFallsBackWithoutConventions(t *testing.T) {
	b := contributing.Bridge{}
	pf := withContributing(&projectfile.Document{Identity: projectfile.Identity{Name: testAIProject}},
		map[string]any{"sections": []string{"question", testBugs}})
	projectfile.SetExtension(pf, pfmodel.AIExtensionNS, map[string]any{testAIAttitude: testAIWelcoming})
	out, err := b.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.NotContains(t, body, "AI Policy:")
	assert.Contains(t, body, "AI and LLM policy")
}

// TestBuildDocLinkedWhenReadmeRendersIt: CONTRIBUTING points at docs/BUILD.md only once the readme opts into it.
func TestBuildDocLinkedWhenReadmeRendersIt(t *testing.T) {
	pf := withContributing(&projectfile.Document{Identity: projectfile.Identity{Name: "demo"}}, map[string]any{"sections": []any{"build"}})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.NotContains(t, string(out.Files["CONTRIBUTING.md"]), "docs/BUILD.md")

	dir := t.TempDir()
	projectfile.SetExtension(pf, pfmodel.ReadmeExtensionNS, map[string]any{"build-doc": true})
	out, err = contributing.Bridge{}.Render(pf, core.Options{Offline: true, Dir: dir})
	require.NoError(t, err)
	assert.NotContains(t, string(out.Files["CONTRIBUTING.md"]), "docs/BUILD.md", "no link before the readme has rendered it")

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "BUILD.md"), []byte("# Building\n"), 0o644))
	out, err = contributing.Bridge{}.Render(pf, core.Options{Offline: true, Dir: dir})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "is in [Building](docs/BUILD.md).")
}

// ── Path probes, registry surface and the remaining helper contracts ────────

const (
	testRoleAuthor      = "author"
	testKeyVersioning   = "versioning"
	testKeyCommitStyle  = "commit-style"
	testKeyWorkflow     = "workflow"
	testKeySections     = "sections"
	testKeyStyleGuide   = "style-guide-url"
	testSocialURL       = "https://m.to/@proj"
	testSocialMirrorURL = "https://m.to/@other"
	testIdentityCProj   = "c-proj"
	testIdentityVProj   = "v-proj"
	testGivenNames      = "Test"
	testFamilyAuthor    = "Author"
	testChatKind        = "chat"
)

// TestBridgePathAndExists isolates the user config so the path resolves to the
// default filename rather than a developer's own generate.defaults entry.
func TestBridgePathAndExists(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	userconfig.SetIgnored(false)
	t.Cleanup(func() { userconfig.SetIgnored(true) })
	b := contributing.Bridge{}
	dir := t.TempDir()
	assert.False(t, b.Exists(dir), "no CONTRIBUTING.md yet")
	assert.Equal(t, filepath.Join(dir, "CONTRIBUTING.md"), b.FullPath(dir, nil))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "CONTRIBUTING.md"), []byte("# C\n"), 0o600))
	assert.True(t, b.Exists(dir), "the written file must be seen")
}

// TestBridgeIdentitySurface pins the registry-facing one-liners.
func TestBridgeIdentitySurface(t *testing.T) {
	b := contributing.Bridge{}
	assert.Equal(t, "contributing", b.Name())
	label, category := b.Labels()
	assert.Equal(t, "CONTRIBUTING.md", label)
	assert.Equal(t, "projectfile", category)
}

// TestRenderRefusesAScalarNamespace reaches GetContributingExtension's error
// return: a namespace holding a scalar cannot unmarshal into the extension.
func TestRenderRefusesAScalarNamespace(t *testing.T) {
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: "scalar-proj"}}
	projectfile.SetExtension(pf, pfmodel.ContributingExtensionNS, "not-a-map")
	_, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a map")
}

// TestRenderUsesTheDeclaredBranchAndLicense takes the checkout branch from
// repositories[].branch and names the licence in the acknowledgement section.
func TestRenderUsesTheDeclaredBranchAndLicense(t *testing.T) {
	pf := withConventions(&projectfile.Document{
		Identity: projectfile.Identity{Name: "branch-proj"},
		Repositories: []projectfile.Repository{{
			URL:    "https://github.com/damian-buho/branch-proj",
			Role:   projectfile.RepositoryRoleOrigin,
			Branch: "trunk",
		}},
		License: &projectfile.License{Spdx: "MIT"},
	}, map[string]any{testKeyWorkflow: "trunk-based"})
	withContributing(pf, map[string]any{
		testKeySections: []any{"submitting", "license_acknowledgement"},
	})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "branch from `trunk`", "repositories[].branch must replace the main default")
	assert.Contains(t, body, "the project’s MIT license")
}

// TestRenderChatURLLetsTheExtensionOverrideLinks keeps the backwards-compatible
// precedence: an extension value wins over the links[type=chat] entry.
func TestRenderChatURLLetsTheExtensionOverrideLinks(t *testing.T) {
	pf := withContributing(&projectfile.Document{
		Identity: projectfile.Identity{Name: "chat-proj"},
		Links:    []projectfile.Link{{Type: testChatKind, URL: "https://links-chat.example.org"}},
	}, map[string]any{
		testKeySections: []any{testChatKind},
		"chat-url":      "https://ext-chat.example.org",
	})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Join the project chat at <https://ext-chat.example.org>")
	assert.NotContains(t, body, "links-chat", "the links[] value loses to the extension field")
}

// TestRenderAIPolicyRowFallsBackToEnglishForAnUntranslatedDefault keeps the
// Conventions pointer when the primary language has no localised row.
func TestRenderAIPolicyRowFallsBackToEnglishForAnUntranslatedDefault(t *testing.T) {
	pf := &projectfile.Document{Identity: projectfile.Identity{Name: testAIProject}}
	projectfile.SetExtension(pf, pfmodel.AIExtensionNS, map[string]any{testAIAttitude: testAIWelcoming})
	projectfile.SetExtension(pf, pfmodel.I18NExtensionNS, map[string]any{"default-language": "de"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "**AI Policy:** [Read our AI policy](AI_POLICY.md)")
}

// TestRenderConventionsCommitsGitmoji maps the gitmoji value to its guide.
func TestRenderConventionsCommitsGitmoji(t *testing.T) {
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityCProj}},
		map[string]any{testKeyCommitStyle: "gitmoji"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "**Commits:** [Gitmoji](https://gitmoji.dev/)")
}

// TestRenderConventionsCommitsFree renders the "no strict convention" sentence
// for the documented free value.
func TestRenderConventionsCommitsFree(t *testing.T) {
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityCProj}},
		map[string]any{testKeyCommitStyle: "free"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]),
		"**Commits:** no strict convention — write clear, descriptive messages.")
}

// TestRenderConventionsCommitsArbitrary degrades an unknown commit-style to the
// raw value instead of dropping the row.
func TestRenderConventionsCommitsArbitrary(t *testing.T) {
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityCProj}},
		map[string]any{testKeyCommitStyle: "angular"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "**Commits:** angular")
}

// TestRenderConventionsVersioningCalver links the Calendar Versioning site.
func TestRenderConventionsVersioningCalver(t *testing.T) {
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityVProj}},
		map[string]any{testKeyVersioning: "calver"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "**Versioning:** [Calendar Versioning](https://calver.org/)")
}

// TestRenderConventionsVersioningRolling spells out the rolling release model.
func TestRenderConventionsVersioningRolling(t *testing.T) {
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityVProj}},
		map[string]any{testKeyVersioning: "rolling"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "**Versioning:** rolling — no discrete releases.")
}

// TestRenderConventionsVersioningNone states that no releases are cut.
func TestRenderConventionsVersioningNone(t *testing.T) {
	pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: testIdentityVProj}},
		map[string]any{testKeyVersioning: "none"})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), "**Versioning:** none.")
}

// TestRenderConventionsLanguageStylesRemainderAndEmpty renders the stack tags
// absent from pf.Stack and drops a language declared without a style guide.
func TestRenderConventionsLanguageStylesRemainderAndEmpty(t *testing.T) {
	pf := withConventions(&projectfile.Document{
		Identity: projectfile.Identity{Name: "ls-proj"},
		Stack:    []string{"js"},
	}, map[string]any{
		"js":   map[string]any{testKeyStyleGuide: "https://standardjs.com"},
		"go":   map[string]any{testKeyStyleGuide: "https://go.dev/doc/effective_go"},
		"rust": map[string]any{},
	})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "**js style:** <https://standardjs.com>")
	assert.Contains(t, body, "**go style:** <https://go.dev/doc/effective_go>",
		"a language absent from pf.Stack still renders, after the declared stack tags")
	assert.NotContains(t, body, "rust style", "a language with no style-guide-url renders no row")
}

// TestRenderAuthorHandlesOfEveryShape flattens the three spec §4.5.1 handle
// shapes into follow links and drops the leaves that are not strings.
func TestRenderAuthorHandlesOfEveryShape(t *testing.T) {
	pf := withContributing(&projectfile.Document{
		Identity: projectfile.Identity{Name: "follow-proj"},
		People: []projectfile.Person{{
			GivenNames:  testGivenNames,
			FamilyNames: testFamilyAuthor,
			Roles:       []string{testRoleAuthor},
			URL:         "https://www.dbuho.me",
			Handles: map[string]any{
				testMastodon: testMastodonHandle,
				"bluesky":    []any{"b1", "", 7},
				testGitHub:   []string{"g1", "g2", ""},
				"codeberg":   map[string]any{"home": "c1"},
				"linkedin":   7,
			},
		}, {
			GivenNames:  "Other",
			FamilyNames: "Maintainer",
			Roles:       []string{"maintainer"},
			URL:         "https://example.org",
		}},
	}, map[string]any{testRecommendToFollow: true})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "on Mastodon", "a bare handle string becomes one follow link")
	assert.Contains(t, body, "on Bluesky", "an array of any keeps only its string leaves")
	assert.Contains(t, body, "on GitHub", "a []string shape keeps only its non-empty entries")
	assert.Contains(t, body, "on Codeberg", "a map shape contributes its values")
	assert.NotContains(t, body, "on LinkedIn", "an unknown handle shape yields no link")
	assert.Contains(t, body, "Visit the [author’s site (dbuho.me)](https://www.dbuho.me)")
	assert.NotContains(t, body, "https://example.org", "a maintainer is not an author")
}

// TestRenderProjectSocialsDedupAndPriority keeps one line per handle URL and
// orders the peers of one platform by their declared priority.
func TestRenderProjectSocialsDedupAndPriority(t *testing.T) {
	pf := withContributing(&projectfile.Document{
		Identity: projectfile.Identity{Name: "social-proj"},
		Links: []projectfile.Link{
			{Type: testMastodon, URL: testSocialURL},
			{Type: testMastodon, URL: testSocialURL},
			{Type: testMastodon, URL: testSocialMirrorURL, Extra: map[string]any{"priority": 5}},
		},
	}, map[string]any{testRecommendToFollow: true})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	body := string(out.Files["CONTRIBUTING.md"])
	assert.Contains(t, body, "Follow [social-proj on mastodon]("+testSocialURL+")")
	assert.Contains(t, body, "Follow [social-proj on mastodon]("+testSocialMirrorURL+")")
	assert.Equal(t, 1, strings.Count(body, testSocialURL), "a duplicate URL must collapse to one line")
	pinned := strings.Index(body, "https://m.to/@proj)")
	assert.Less(t, pinned, strings.Index(body, "https://m.to/@other)"),
		"the default priority outranks a declared 5")
}

// TestRenderStarLineForAnUnparseableForgeURL keeps the raw URL as the star
// label when the host cannot be parsed, rather than dropping the mirror.
func TestRenderStarLineForAnUnparseableForgeURL(t *testing.T) {
	pf := withContributing(&projectfile.Document{
		Identity: projectfile.Identity{Name: "weird-forge"},
		Links:    []projectfile.Link{{Type: testSourceCode, URL: "https://exa mple.org/cli"}},
	}, map[string]any{testRecommendToStar: true})
	out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["CONTRIBUTING.md"]),
		"Star the project on [https://exa mple.org/cli](https://exa mple.org/cli)")
}

const testGitFlow = "git-flow"

// TestRenderSubmittingGitFlowBranches pins the git-flow branch sentence to the declared and the default integration branch.
func TestRenderSubmittingGitFlowBranches(t *testing.T) {
	cases := map[string]struct {
		conv map[string]any
		want string
	}{
		"default develop": {map[string]any{testKeyWorkflow: testGitFlow}, "feature branch from `develop` and open your pull request against `develop`"},
		"declared dev":    {map[string]any{testKeyWorkflow: testGitFlow, "development-branch": "dev"}, "only fast-forwards to `dev` at release, so a pull request against `main` is retargeted"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: "b-proj"}}, tc.conv)
			out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
			require.NoError(t, err)
			body := string(out.Files["CONTRIBUTING.md"])
			assert.Contains(t, body, "## Submitting Changes")
			assert.Contains(t, body, tc.want)
		})
	}
}

// TestRenderSubmittingAtomicCommits pins both sides of the atomic-commits flag.
func TestRenderSubmittingAtomicCommits(t *testing.T) {
	cases := map[bool]string{
		true:  "make every commit atomic: one logical change that builds and passes the tests on its own.",
		false: "keep commits small and focused.",
	}
	for atomic, want := range cases {
		pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: "a-proj"}}, map[string]any{"atomic-commits": atomic})
		out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
		require.NoError(t, err)
		assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), want, "atomic-commits=%v", atomic)
	}
}

// TestRenderSubmittingSignedCommits pins both sides of the signed-commits flag.
func TestRenderSubmittingSignedCommits(t *testing.T) {
	cases := map[bool]string{
		true:  "for the commit message, and sign every commit (`git commit --gpg-sign`, or an SSH or S/MIME signing key): unsigned commits are not merged.",
		false: "for the commit message.\n",
	}
	for signed, want := range cases {
		pf := withConventions(&projectfile.Document{Identity: projectfile.Identity{Name: "s-proj"}}, map[string]any{"signed-commits": signed})
		out, err := contributing.Bridge{}.Render(pf, core.Options{Offline: true})
		require.NoError(t, err)
		assert.Contains(t, string(out.Files["CONTRIBUTING.md"]), want, "signed-commits=%v", signed)
	}
}
