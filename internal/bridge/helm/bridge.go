// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

// Package helm renders one `.helm/<chart>/` chart per org.projectfile.deploy unit on the projectfile library chart.
package helm

import (
	"os"
	"path/filepath"
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
)

// root is the directory every generated chart sits under, relative to the project root.
const root = ".helm"

// valuesDir holds one values file per deploy configuration inside a chart.
const valuesDir = "values"

// Bridge implements core.Renderer for the helm projection of org.projectfile.deploy.
type Bridge struct{}

func (Bridge) Name() string             { return "helm" }
func (Bridge) Filename() string         { return root }
func (Bridge) Aliases() []string        { return nil }
func (Bridge) Labels() (string, string) { return root + "/<unit>/", "projectfile" }
func (Bridge) Policy() core.Policy      { return core.Policy{Marker: true} }
func (Bridge) Describe() string {
	return root + "/<chart>/ Helm charts from org.projectfile.deploy units (one-way render)"
}

func (Bridge) FullPath(dir string, _ *projectfile.Document) string {
	return filepath.Join(dir, root)
}

func (Bridge) Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, root))
	return err == nil
}

func (Bridge) Render(pf *projectfile.Document, opts core.Options) (core.Output, error) {
	files, err := render(pf)
	if err != nil {
		return core.Output{}, err
	}
	remove := retired(opts.Dir, files)
	if files == nil && remove == nil {
		return core.Output{}, nil
	}
	return core.Output{Files: files, Remove: remove}, nil
}

// chartFiles names every file write renders inside a chart directory.
var chartFiles = []string{"Chart.yaml", "values.yaml", "ci/test-values.yaml", "values.schema.json", "values.schema.json.license", "templates/all.tpl", ".helmignore", "README.md"}

// retired marks for deletion every generated file of a chart directory under .helm/ that no unit renders any more.
func retired(dir string, files map[string][]byte) map[string][]byte {
	entries, err := os.ReadDir(filepath.Join(dir, root))
	if err != nil {
		genlog.Debug("helm: no chart directory to retire", "dir", dir, "err", err)
		return nil
	}
	out := map[string][]byte{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		at := root + "/" + e.Name() + "/"
		for _, name := range configFiles(dir, at) {
			if _, kept := files[at+name]; !kept {
				genlog.Debug("helm: retire configuration values", "chart", e.Name(), "file", name)
				out[at+name] = nil
			}
		}
		if _, kept := files[at+"Chart.yaml"]; kept {
			continue
		}
		genlog.Debug("helm: retire chart", "chart", e.Name())
		for _, name := range chartFiles {
			out[at+name] = nil
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// configFiles lists the configuration values files of one chart directory; the runner leaves an unmarked one alone.
func configFiles(dir, at string) []string {
	entries, _ := os.ReadDir(filepath.Join(dir, at, valuesDir))
	var out []string
	for _, e := range entries {
		name := valuesDir + "/" + e.Name()
		if strings.HasSuffix(name, ".yaml") {
			out = append(out, name)
		}
	}
	return out
}
