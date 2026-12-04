// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package pfmodel

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"time"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/mergepatch"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
)

// DeployUnit is one running part of a project, a key of org.projectfile.deploy.
type DeployUnit struct {
	Name   string
	Runs   string
	Shape  string
	Every  string
	At     string
	Size   string
	Keeps  []DeployKeep
	Offers []DeployOffer
	Needs  []DeployNeed
	Trust  DeployTrust
	// Env holds the plain environment variables the unit sets beside its artifact's settings.
	Env map[string]string
	// Command replaces the artifact's default command, nil to keep it.
	Command []string
	// Implicit marks the unit a deploy block with no unit of its own runs.
	Implicit bool
}

// DeployKeep is one thing a unit keeps: a path and either a worth class or an explicit backup norm.
type DeployKeep struct {
	Name   string
	At     string
	Worth  string
	Backup map[string]string
	// From names the `<unit>.<keep>` this keep shares, empty for a keep of its own.
	From     string
	ReadOnly bool
}

// DeployOffer is one thing a unit serves: an artifact port name, an audience and an optional public name.
type DeployOffer struct {
	Name string
	Port string
	To   string
	At   string
	// On is the port number the world dials, 0 for the artifact's own.
	On int
}

// DeployNeed is one thing a unit needs: a capability (or `unit:<name>`), the protocol it dials and the settings it fills, by part.
type DeployNeed struct {
	Name string
	Is   string
	// Speaks lists every protocol the unit can dial, most preferred first; empty accepts any.
	Speaks []string
	// Optional drops an unbound need: the unit then runs on a store of its own.
	Optional bool
	// Dedicated gives a started provider to this need alone, named `<provider>-<need>`.
	Dedicated bool
	Fills     map[string]string
	// ProtocolAs maps a bound protocol word to the value the `protocol` fill writes.
	ProtocolAs map[string]string
	// Port is the provider port a renderer bound the need to, 0 until bound.
	Port int
	// Bound is the protocol a renderer bound the need to, empty until bound.
	Bound string
	// At is the path the unit requires a provider's shared directory at, empty when it reads none.
	At string
	// Share is the bound provider's share providing Is, nil until bound or when it shares none.
	Share *Share
}

// ProtocolValue is what the `protocol` fill writes for the bound protocol: its mapped spelling, else the word itself.
func (n DeployNeed) ProtocolValue() string {
	if v, ok := n.ProtocolAs[n.Bound]; ok {
		return v
	}
	return n.Bound
}

// DeployTrust is how far a unit is trusted and the powers it cannot run without.
type DeployTrust struct {
	Is       string
	Requires []string
}

// HealthCheck is one exec-form check command; nil when the signal is absent.
type HealthCheck []string

// DeployDefault names the base configuration every other one overlays.
const DeployDefault = "default"

// GetDeployConfigurations returns the name of every configuration but default, sorted; nil when absent.
func GetDeployConfigurations(doc *projectfile.Document) ([]string, error) {
	m, present, err := lookupNS(doc, DeployExtensionNS)
	if err != nil || !present {
		return nil, err
	}
	var out []string
	for _, name := range sortedMapKeys(m) {
		if name != DeployDefault {
			out = append(out, name)
		}
	}
	genlog.Debug("deploy configurations", "count", len(out), "names", out)
	return out, nil
}

// GetDeployUnits parses one configuration of org.projectfile.deploy, merged over default per RFC 7386, into units sorted by name.
func GetDeployUnits(doc *projectfile.Document, configuration string) ([]DeployUnit, error) {
	m, present, err := lookupNS(doc, DeployExtensionNS)
	if err != nil || !present {
		return nil, err
	}
	units, _ := m[DeployDefault].(map[string]any)
	implicit := len(units) == 0
	if implicit {
		units = implicitUnit(doc)
	}
	if overlay := m[configuration]; configuration != DeployDefault && overlay != nil {
		units, _ = mergepatch.Apply(units, overlay).(map[string]any)
	}
	genlog.Debug("deploy units", "configuration", configuration, "units", len(units), "implicit", implicit)
	out := make([]DeployUnit, 0, len(units))
	for _, name := range sortedMapKeys(units) {
		um, ok := units[name].(map[string]any)
		if !ok {
			continue
		}
		if IsCoordinates(strVal(um, "runs")) {
			if um, err = foreignUnit(doc, um); err != nil {
				return nil, fmt.Errorf("%s.%s.%s.runs: %w", DeployExtensionNS, configuration, name, err)
			}
		}
		u := parseUnit(name, um)
		u.Implicit = implicit && name == doc.Identity.Name
		out = append(out, u)
	}
	return out, nil
}

// DeployOrigin is the key that declares a unit's field in one configuration: the overlay's, else default's, "" when neither does.
func DeployOrigin(doc *projectfile.Document, configuration, unit, field string) string {
	m, _, _ := lookupNS(doc, DeployExtensionNS)
	for _, name := range []string{configuration, DeployDefault} {
		units, _ := m[name].(map[string]any)
		um, _ := units[unit].(map[string]any)
		if um[field] != nil {
			return fmt.Sprintf("%s.%s.%s.%s", DeployExtensionNS, name, unit, field)
		}
	}
	return ""
}

// HealthOrigin is the key an artifact's health field is read from: its override, else the project-level one.
func HealthOrigin(doc *projectfile.Document, artifact, field string) string {
	m, _, _ := lookupNS(doc, HealthExtensionNS)
	overrides, _ := m["artifacts"].(map[string]any)
	if own, ok := overrides[artifact].(map[string]any); ok && own[field] != nil {
		return fmt.Sprintf("%s.artifacts.%s.%s", HealthExtensionNS, artifact, field)
	}
	return HealthExtensionNS + "." + field
}

// ForeignDeployUnit builds a unit named name that runs another project by its coordinates, over the owner's own unit.
func ForeignDeployUnit(doc *projectfile.Document, name, coords string) (DeployUnit, error) {
	um, err := foreignUnit(doc, map[string]any{"runs": coords})
	if err != nil {
		return DeployUnit{}, err
	}
	return parseUnit(name, um), nil
}

// parseUnit reads one unit's fields from its map.
func parseUnit(name string, um map[string]any) DeployUnit {
	return DeployUnit{
		Name:    name,
		Runs:    strVal(um, "runs"),
		Shape:   strVal(um, "shape"),
		Every:   strVal(um, "every"),
		At:      strVal(um, "at"),
		Size:    strVal(um, "size"),
		Keeps:   parseKeeps(um),
		Offers:  parseOffers(um),
		Needs:   parseNeeds(um),
		Trust:   parseTrust(um["trust"]),
		Env:     strMapVal(um, "env"),
		Command: strListVal(um, "command"),
	}
}

// implicitUnit is the default of a deploy block that declares no unit: one singleton named after the project, running its only image artifact.
func implicitUnit(doc *projectfile.Document) map[string]any {
	artifacts, _ := GetArtifacts(doc)
	var images []string
	for _, a := range artifacts {
		if a.Kind == "image" {
			images = append(images, a.Key)
		}
	}
	genlog.Debug("deploy implicit unit", "project", doc.Identity.Name, "images", images)
	if len(images) != 1 || doc.Identity.Name == "" {
		return nil
	}
	return map[string]any{doc.Identity.Name: map[string]any{"runs": images[0], "shape": "singleton"}}
}

// Combined returns the single-signal check for an artifact: its override, else the project-level one.
func Combined(doc *projectfile.Document, artifact string) (HealthCheck, error) {
	return signal(doc, artifact, "combined")
}

// Readiness returns the readiness check for an artifact: its override, else the project-level one.
func Readiness(doc *projectfile.Document, artifact string) (HealthCheck, error) {
	return signal(doc, artifact, "readiness")
}

// Liveness returns the liveness check for an artifact: its override, else the project-level one.
func Liveness(doc *projectfile.Document, artifact string) (HealthCheck, error) {
	return signal(doc, artifact, "liveness")
}

// Answers returns the client check run against each port of an artifact: its override, else the project-level one.
func Answers(doc *projectfile.Document, artifact string) (HealthCheck, error) {
	return signal(doc, artifact, "answers")
}

// StopGraceMargin is what a reader adds to a declared stop timeout before it kills the service.
const StopGraceMargin = 10 * time.Second

var stopTimeoutRE = regexp.MustCompile(`^PT(?:([0-9]+)H)?(?:([0-9]+)M)?(?:([0-9]+)S)?$`)

// StopGrace returns an artifact's stop-timeout plus StopGraceMargin, or 0 when none is declared.
func StopGrace(doc *projectfile.Document, artifact string) (time.Duration, error) {
	m, present, err := lookupNS(doc, HealthExtensionNS)
	if err != nil || !present {
		return 0, err
	}
	raw := strVal(m, "stop-timeout")
	overrides, _ := m["artifacts"].(map[string]any)
	if own, ok := overrides[artifact].(map[string]any); ok && strVal(own, "stop-timeout") != "" {
		raw = strVal(own, "stop-timeout")
	}
	if raw == "" {
		return 0, nil
	}
	g := stopTimeoutRE.FindStringSubmatch(raw)
	if g == nil || raw == "PT" {
		return 0, fmt.Errorf("stop-timeout %q is not an ISO 8601 time duration", raw)
	}
	var d time.Duration
	for i, unit := range []time.Duration{time.Hour, time.Minute, time.Second} {
		n, _ := strconv.Atoi(g[i+1])
		d += time.Duration(n) * unit
	}
	return d + StopGraceMargin, nil
}

// signal reads one health signal for an artifact: its override, else the project-level one.
func signal(doc *projectfile.Document, artifact, key string) (HealthCheck, error) {
	if doc == nil {
		return nil, nil
	}
	m, present, err := lookupNS(doc, HealthExtensionNS)
	if err != nil || !present {
		return nil, err
	}
	overrides, _ := m["artifacts"].(map[string]any)
	if own, ok := overrides[artifact].(map[string]any); ok {
		if c := checkVal(own, key); c != nil {
			return c, nil
		}
	}
	return checkVal(m, key), nil
}

// checkVal reads `<key>.command` as an exec-form list.
func checkVal(m map[string]any, key string) HealthCheck {
	cm, ok := m[key].(map[string]any)
	if !ok {
		return nil
	}
	return strListVal(cm, "command")
}

func parseKeeps(um map[string]any) []DeployKeep {
	m, _ := um["keeps"].(map[string]any)
	var out []DeployKeep
	for _, name := range sortedMapKeys(m) {
		km, _ := m[name].(map[string]any)
		backup, _ := km["backup"].(map[string]any)
		var norm map[string]string
		for k, v := range backup {
			if norm == nil {
				norm = map[string]string{}
			}
			norm[k] = scalarString(v)
		}
		out = append(out, DeployKeep{Name: name, At: strVal(km, "at"), Worth: strVal(km, "worth"), Backup: norm, From: strVal(km, "from"), ReadOnly: boolVal(km, "read-only")})
	}
	return out
}

func parseOffers(um map[string]any) []DeployOffer {
	m, _ := um["offers"].(map[string]any)
	var out []DeployOffer
	for _, name := range sortedMapKeys(m) {
		om, _ := m[name].(map[string]any)
		out = append(out, DeployOffer{Name: name, Port: strVal(om, "port"), To: strVal(om, "to"), At: strVal(om, "at"), On: intVal(om, "on")})
	}
	return out
}

func parseNeeds(um map[string]any) []DeployNeed {
	m, _ := um["needs"].(map[string]any)
	var out []DeployNeed
	for _, name := range sortedMapKeys(m) {
		if s, ok := m[name].(string); ok {
			out = append(out, DeployNeed{Name: name, Is: s})
			continue
		}
		nm, _ := m[name].(map[string]any)
		out = append(out, parseNeed(name, nm))
	}
	return out
}

// parseNeed reads the object form: speaks as one word or a list, and a protocol fill as a setting or {setting, as}.
func parseNeed(name string, nm map[string]any) DeployNeed {
	n := DeployNeed{Name: name, Is: strVal(nm, "is"), Speaks: strListVal(nm, "speaks"), Fills: map[string]string{}}
	if word := strVal(nm, "speaks"); word != "" {
		n.Speaks = []string{word}
	}
	n.Optional, _ = nm["optional"].(bool)
	n.Dedicated, _ = nm["dedicated"].(bool)
	n.At = strVal(nm, "at")
	fills, _ := nm["fills"].(map[string]any)
	for part, v := range fills {
		switch value := v.(type) {
		case string:
			n.Fills[part] = value
		case map[string]any:
			n.Fills[part] = strVal(value, "setting")
			n.ProtocolAs = strMapVal(value, "as")
		default:
			genlog.Warn("ignored a fill that is neither a setting nor {setting, as}", "need", name, "part", part)
		}
	}
	genlog.Debug("deploy need", "need", name, "is", n.Is, "speaks", n.Speaks, "optional", n.Optional, "dedicated", n.Dedicated, "at", n.At, "fills", len(n.Fills))
	return n
}

// parseTrust reads the bare-word or object form; absent is `exposed` with no powers.
func parseTrust(v any) DeployTrust {
	switch t := v.(type) {
	case string:
		return DeployTrust{Is: t}
	case map[string]any:
		return DeployTrust{Is: strVal(t, "is"), Requires: strListVal(t, "requires")}
	}
	return DeployTrust{Is: "exposed"}
}

// scalarString renders a YAML scalar (string, bool, number) as text.
func scalarString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case bool:
		if s {
			return "true"
		}
		return "false"
	}
	return ""
}

func sortedMapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// EnvClash names the first unit env variable, in sorted order, that one of the artifact's settings already delivers; empty when none does.
func (u DeployUnit) EnvClash(a Artifact) string {
	delivered := map[string]bool{}
	for _, set := range a.Settings {
		delivered[set.Env] = true
	}
	for _, name := range slices.Sorted(maps.Keys(u.Env)) {
		genlog.Debug("deploy: unit env", "unit", u.Name, "env", name, "delivered", delivered[name])
		if delivered[name] {
			return name
		}
	}
	return ""
}
