// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

// Package helm renders one `.helm/<chart>/` chart per org.projectfile.deploy unit on the projectfile library chart.
package helm

import (
	"os"
	"path/filepath"

	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
)

// root is the directory every generated chart sits under, relative to the project root.
const root = ".helm"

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

func (Bridge) Render(pf *projectfile.Document, _ core.Options) (core.Output, error) {
	files, err := render(pf)
	if err != nil || files == nil {
		return core.Output{}, err
	}
	return core.Output{Files: files}, nil
}
