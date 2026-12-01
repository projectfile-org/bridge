// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

// Package compose renders `.compose/<configuration>.yaml` from org.projectfile.deploy, one file per configuration and one service per unit.
package compose

import (
	"os"
	"path/filepath"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
)

// root is the directory every generated compose file sits in, relative to the project root.
const root = ".compose"

// fileFor names the compose file a configuration renders to.
func fileFor(configuration string) string {
	return root + "/" + configuration + ".yaml"
}

// Bridge implements core.Renderer for the compose projection of org.projectfile.deploy.
type Bridge struct{}

func (Bridge) Name() string             { return "compose" }
func (Bridge) Filename() string         { return root }
func (Bridge) Aliases() []string        { return nil }
func (Bridge) Labels() (string, string) { return root + "/<configuration>.yaml", "projectfile" }
func (Bridge) Policy() core.Policy      { return core.Policy{Marker: true, Detach: true} }
func (Bridge) Describe() string {
	return root + "/<configuration>.yaml from org.projectfile.deploy configurations (one-way render)"
}

func (Bridge) FullPath(dir string, _ *projectfile.Document) string {
	return filepath.Join(dir, root)
}

func (Bridge) Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, root))
	return err == nil
}

func (Bridge) Render(pf *projectfile.Document, opts core.Options) (core.Output, error) {
	files, err := renderAll(pf)
	if err != nil {
		return core.Output{}, err
	}
	remove := retired(opts.Dir, files)
	if files == nil && remove == nil {
		return core.Output{}, nil
	}
	return core.Output{Files: files, Remove: remove}, nil
}

// retired marks for deletion every generated compose file no configuration renders any more; core keeps a hand-written one.
func retired(dir string, files map[string][]byte) map[string][]byte {
	entries, err := os.ReadDir(filepath.Join(dir, root))
	if err != nil {
		genlog.Debug("compose: no directory to retire from", "dir", dir, "err", err)
		return nil
	}
	var out map[string][]byte
	for _, e := range entries {
		rel := root + "/" + e.Name()
		if _, kept := files[rel]; kept || e.IsDir() || filepath.Ext(rel) != ".yaml" {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, rel)) // #nosec G304 -- rel is an entry ReadDir listed under the project's .compose
		managed := err == nil && core.HasMarker(body)
		genlog.Debug("compose: retire candidate", "file", rel, "managed", managed)
		if !managed {
			continue
		}
		if out == nil {
			out = map[string][]byte{}
		}
		out[rel] = nil
	}
	return out
}
