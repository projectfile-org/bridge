// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package pfmodel

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/interp"
	"kiota.ch/projectfile/core/v2/pkg/mergepatch"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
)

// ImagesNS declares the foreign images a project uses, each entry by its parts.
const ImagesNS = "org.projectfile.images"

// Foreign is another project a unit runs: the images entry naming it, its owner document and the artifact the unit runs.
type Foreign struct {
	Coordinates string
	Image       string
	Owner       *projectfile.Document
	Artifact    Artifact
	Unit        map[string]any
	// Tag is the images entry’s own, expanded, keeping any `${VAR}` it defers to run time.
	Tag string
}

var (
	ownersMu sync.Mutex
	owners   = map[string]*projectfile.Document{}
)

// IsCoordinates reports whether a unit's runs names another project instead of one of its own artifacts.
func IsCoordinates(runs string) bool {
	return strings.Contains(runs, "/")
}

// ResolveForeign finds the images entry declaring the coordinates and takes the artifact it declares, else reads its owner document for it.
func ResolveForeign(doc *projectfile.Document, coords string) (Foreign, error) {
	images, _, err := lookupNS(doc, ImagesNS)
	if err != nil {
		return Foreign{}, err
	}
	for _, name := range sortedMapKeys(images) {
		scope := ImagesNS + "." + name
		declared, _ := interp.ExpandIn(doc, "${"+scope+".coordinates}", scope)
		genlog.Debug("foreign unit candidate", "image", name, "coordinates", declared, "wanted", coords)
		if declared != coords {
			continue
		}
		entry, _ := images[name].(map[string]any)
		if em, ok := entry["artifact"].(map[string]any); ok {
			unit, _ := entry["unit"].(map[string]any)
			key := strVal(entry, "name")
			tag, _ := interp.ExpandIn(doc, "${"+scope+".tag}", scope)
			genlog.Debug("foreign unit from its images entry", "coordinates", coords, "image", name, "artifact", key, "unit", len(unit), "tag", tag)
			return Foreign{Coordinates: coords, Image: name, Artifact: parseArtifact(key, em), Unit: unit, Tag: tag}, nil
		}
		url, ok := interp.ExpandIn(doc, "${"+scope+".projectfile}", scope)
		genlog.Debug("foreign unit image", "coordinates", coords, "image", name, "projectfile", url, "resolved", ok)
		if !ok || url == "" {
			return Foreign{}, fmt.Errorf("%s.projectfile: %q resolves to no URL", scope, coords)
		}
		owner, err := readOwner(url)
		if err != nil {
			return Foreign{}, fmt.Errorf("%s.projectfile: %w", scope, err)
		}
		if got := owner.Identity.Namespace + "/" + owner.Identity.Name; got != coords {
			return Foreign{}, fmt.Errorf("%s.projectfile: %s declares %q, not %q", scope, url, got, coords)
		}
		artifact, err := ownerArtifact(owner, coords)
		return Foreign{Coordinates: coords, Image: name, Owner: owner, Artifact: artifact}, err
	}
	return Foreign{}, fmt.Errorf("%s: no entry declares coordinates %q", ImagesNS, coords)
}

// readOwner reads an owner document once per process, keyed by its URL.
func readOwner(url string) (*projectfile.Document, error) {
	ownersMu.Lock()
	defer ownersMu.Unlock()
	if owner, ok := owners[url]; ok {
		genlog.Debug("foreign owner cached", "url", url)
		return owner, nil
	}
	owner, err := projectfile.ReadURL(url)
	genlog.Debug("foreign owner read", "url", url, "err", err)
	if err != nil {
		return nil, err
	}
	owners[url] = owner
	return owner, nil
}

// ownerArtifact is the owner's only service artifact, else its only image artifact.
func ownerArtifact(owner *projectfile.Document, coords string) (Artifact, error) {
	artifacts, err := GetArtifacts(owner)
	if err != nil {
		return Artifact{}, err
	}
	byKind := map[string][]Artifact{}
	for _, a := range artifacts {
		byKind[a.Kind] = append(byKind[a.Kind], a)
	}
	for _, kind := range []string{"service", "image"} {
		genlog.Debug("foreign owner artifacts", "coordinates", coords, "kind", kind, "count", len(byKind[kind]))
		switch len(byKind[kind]) {
		case 0:
			continue
		case 1:
			return byKind[kind][0], nil
		}
		return Artifact{}, fmt.Errorf("%s declares %d %s artifacts, a unit runs only one", coords, len(byKind[kind]), kind)
	}
	return Artifact{}, fmt.Errorf("%s declares no service or image artifact", coords)
}

// foreignUnit overlays a consumer's unit on the owner's own default unit for that artifact, its needs left behind.
func foreignUnit(doc *projectfile.Document, um map[string]any) (map[string]any, error) {
	coords := strVal(um, "runs")
	f, err := ResolveForeign(doc, coords)
	if err != nil {
		return nil, err
	}
	base := map[string]any{}
	for k, v := range ownedUnit(f) {
		if k != "needs" {
			base[k] = v
		}
	}
	merged, _ := mergepatch.Apply(base, um).(map[string]any)
	merged["runs"] = coords
	return merged, nil
}

// ownedUnit is the unit a foreign artifact runs as by default: its images entry's, else the owner's only unit running it.
func ownedUnit(f Foreign) map[string]any {
	if f.Owner == nil {
		return f.Unit
	}
	defaults, _, _ := lookupNS(f.Owner, DeployExtensionNS)
	units, _ := defaults[DeployDefault].(map[string]any)
	if len(units) == 0 {
		units = implicitUnit(f.Owner)
	}
	var matches []string
	for _, name := range sortedMapKeys(units) {
		if owned, _ := units[name].(map[string]any); strVal(owned, "runs") == f.Artifact.Key {
			matches = append(matches, name)
		}
	}
	genlog.Debug("foreign owner units", "coordinates", f.Coordinates, "artifact", f.Artifact.Key, "units", matches)
	if len(matches) != 1 {
		return nil
	}
	owned, _ := units[matches[0]].(map[string]any)
	return owned
}

// Fits reports whether an artifact meets a need: a port speaking its protocol that provides its capability, or one that declares neither.
func Fits(a Artifact, n DeployNeed) bool {
	_, ok := FittingPort(a, n)
	return ok
}

// FittingPort is the first port of an artifact that meets a need, as Fits judges it.
func FittingPort(a Artifact, n DeployNeed) (ArtifactPort, bool) {
	for _, p := range a.Ports {
		speaks := len(n.Speaks) == 0 || p.Speaks == "" || slices.Contains(n.Speaks, p.Speaks)
		provides := len(p.Provides) == 0 || slices.Contains(p.Provides, n.Is)
		genlog.Debug("provider port", "artifact", a.Key, "port", p.Port, "speaks", p.Speaks, "provides", p.Provides, "need", n.Name, "is", n.Is, "wants", n.Speaks)
		if !speaks || !provides {
			continue
		}
		if p.Speaks == "" || len(p.Provides) == 0 {
			genlog.Warn("provider port declares no speaks or provides, accepted unchecked", "artifact", a.Key, "port", p.Port, "need", n.Name)
		}
		return p, true
	}
	return ArtifactPort{}, false
}
