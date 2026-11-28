// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

// Package compose renders `.compose/example.yaml` from org.projectfile.deploy, one service per unit.
package compose

import (
	"os"
	"path/filepath"

	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
)

// filename is the generated compose file, relative to the project root.
const filename = ".compose/example.yaml"

// Bridge implements core.Renderer for the compose projection of org.projectfile.deploy.
type Bridge struct{}

func (Bridge) Name() string             { return "compose" }
func (Bridge) Filename() string         { return filename }
func (Bridge) Aliases() []string        { return nil }
func (Bridge) Labels() (string, string) { return filename, "projectfile" }
func (Bridge) Policy() core.Policy      { return core.Policy{Marker: true} }
func (Bridge) Describe() string {
	return filename + " from org.projectfile.deploy units (one-way render)"
}

func (Bridge) FullPath(dir string, _ *projectfile.Document) string {
	return filepath.Join(dir, filename)
}

func (Bridge) Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, filename))
	return err == nil
}

func (Bridge) Render(pf *projectfile.Document, _ core.Options) (core.Output, error) {
	body, err := render(pf)
	if err != nil || body == nil {
		return core.Output{}, err
	}
	return core.Output{Files: map[string][]byte{filename: body}}, nil
}
