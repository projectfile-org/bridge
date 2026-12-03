// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

// Package deployunit holds what every projection of org.projectfile.deploy reads the same way.
package deployunit

import (
	"sort"
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/derive/ocisinks"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

// DefaultSize is the size class of a unit that names none.
const DefaultSize = "small"

// Preset is one fleet size class: a CPU ceiling and a memory ceiling in MiB.
type Preset struct {
	CPUs      string
	MemoryMiB int
}

// Presets is the fleet size-class table.
var Presets = map[string]Preset{
	"nano": {"0.25", 128}, "micro": {"0.5", 256}, "tiny": {"0.5", 512}, "small": {"1.0", 1024},
	"medium": {"2.0", 2048}, "large": {"2.0", 4096}, "xlarge": {"4.0", 8192}, "2xlarge": {"8.0", 16384},
}

// PrimaryRef returns the composed ref of the sink whose role is primary, its axes filled with their defaults.
func PrimaryRef(pf *projectfile.Document) string {
	refs := ocisinks.Refs(pf)
	for _, name := range SortedKeys(refs) {
		entry, _ := refs[name].(map[string]any)
		ref, _ := entry[pfmodel.SinkRefKey].(string)
		genlog.Debug("deploy: sink candidate", "sink", name, "role", entry[pfmodel.SinkRoleKey], "ref", ref)
		if entry[pfmodel.SinkRoleKey] == pfmodel.SinkRolePrimary {
			return DefaultCell(pf, ref)
		}
	}
	return ""
}

// DefaultCell fills each `{AXIS}` placeholder with the axis default: its build arg, else its first value.
func DefaultCell(pf *projectfile.Document, s string) string {
	raw, _ := projectfile.LookupExtension(pf, "org.projectfile.build")
	build, _ := raw.(map[string]any)
	args, _ := build["args"].(map[string]any)
	axes := pfmodel.MatrixAxes(pf, "org.projectfile.ci")
	for _, axis := range SortedKeys(axes) {
		value := pfmodel.ScalarToString(args[axis])
		if value == "" && len(axes[axis]) > 0 {
			value = axes[axis][0]
		}
		genlog.Debug("deploy: axis default", "axis", axis, "value", value)
		s = strings.ReplaceAll(s, "{"+axis+"}", value)
	}
	return s
}

// NamedPort returns the artifact port declared under name.
func NamedPort(a pfmodel.Artifact, name string) (pfmodel.ArtifactPort, bool) {
	for _, p := range a.Ports {
		if p.Name == name {
			return p, true
		}
	}
	return pfmodel.ArtifactPort{}, false
}

// SortedKeys returns the keys of m in order.
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Origin is the key a unit's field was declared at in a configuration, or the rule that supplied it.
func Origin(pf *projectfile.Document, configuration string, u pfmodel.DeployUnit, field string) string {
	if key := pfmodel.DeployOrigin(pf, configuration, u.Name, field); key != "" {
		return key
	}
	if !pfmodel.IsCoordinates(u.Runs) && u.Implicit {
		return "implicit unit"
	}
	if !pfmodel.IsCoordinates(u.Runs) {
		return "unset"
	}
	if f, _ := pfmodel.ResolveForeign(pf, u.Runs); f.Owner == nil {
		return pfmodel.ImagesNS + "." + f.Image + ".unit." + field
	}
	return u.Runs + " deploy unit " + field
}
