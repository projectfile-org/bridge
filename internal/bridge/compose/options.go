// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package compose

import (
	"fmt"
	"slices"
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/derive/deployunit"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

// optionsKey is the compose subtree of org.projectfile.bridge.
const optionsKey = "compose"

// idleCommand keeps a unit that serves nothing running, so a dev or ci stack has a container to exec into.
var idleCommand = []string{"sleep", "infinity"}

// options reads org.projectfile.bridge.compose: a map key holds one configuration's options, a scalar key every configuration's.
type options struct {
	own, shared map[string]any
	// at is the key path of this configuration's options.
	at string
}

// composeOptions returns org.projectfile.bridge.compose, nil when absent.
func composeOptions(pf *projectfile.Document) map[string]any {
	raw, _ := projectfile.LookupExtension(pf, pfmodel.BridgeExtensionNS)
	m, _ := raw.(map[string]any)
	c, _ := m[optionsKey].(map[string]any)
	return c
}

// optionsFor returns the options one configuration renders with.
func optionsFor(pf *projectfile.Document, configuration string) options {
	c := composeOptions(pf)
	own, _ := c[configuration].(map[string]any)
	genlog.Debug("compose: options", "configuration", configuration, "own", len(own), "shared", len(c))
	return options{own: own, shared: c, at: pfmodel.BridgeExtensionNS + "." + optionsKey + "." + configuration}
}

// optionConfigurations names every configuration the options declare, default excluded, sorted.
func optionConfigurations(pf *projectfile.Document) []string {
	var out []string
	c := composeOptions(pf)
	for _, name := range deployunit.SortedKeys(c) {
		if _, ok := c[name].(map[string]any); ok && name != pfmodel.DeployDefault {
			out = append(out, name)
		}
	}
	genlog.Debug("compose: option configurations", "names", out)
	return out
}

// mergeNames returns the sorted union of two name lists.
func mergeNames(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

func (o options) value(key string) any {
	if v, ok := o.own[key]; ok {
		return v
	}
	if _, isConfiguration := o.shared[key].(map[string]any); isConfiguration {
		return nil
	}
	return o.shared[key]
}

// str reads a string option, the configuration's own over the shared one.
func (o options) str(key string) string {
	v, _ := o.value(key).(string)
	return v
}

// flag reads a boolean option, fallback when unset.
func (o options) flag(key string, fallback bool) bool {
	if v, ok := o.value(key).(bool); ok {
		return v
	}
	return fallback
}

// sub reads a map option as options of its own.
func (o options) sub(key string) options {
	m, _ := o.own[key].(map[string]any)
	return options{own: m, at: o.at + "." + key}
}

// key is the path an option is read from: the configuration's own, else the shared one.
func (o options) key(name string) string {
	if _, own := o.own[name]; !own && o.value(name) != nil {
		return pfmodel.BridgeExtensionNS + "." + optionsKey + "." + name
	}
	return o.at + "." + name
}

// list reads a list option as strings.
func (o options) list(key string) []string {
	raw, _ := o.own[key].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		out = append(out, fmt.Sprint(item))
	}
	return out
}

// pairs reads a map option as sorted pairs.
func (o options) pairs(key string) []pair {
	m, _ := o.own[key].(map[string]any)
	out := make([]pair, 0, len(m))
	for _, k := range deployunit.SortedKeys(m) {
		out = append(out, pair{k, fmt.Sprint(m[k])})
	}
	return out
}

// apply adds the configuration's container name, environment, labels, command, volumes and root mode to the i-th service.
func (o options) apply(s service, i int, own bool) service {
	if name := o.str("container-name"); name != "" {
		s.containerName = name
		if i > 0 {
			s.containerName = name + "-" + s.name
		}
		s.note("container_name", o.key("container-name"))
	}
	for _, item := range o.list("environment") {
		key, value, _ := strings.Cut(item, "=")
		s.environment = append(s.environment, pair{key, value})
		s.note("environment:"+key, o.key("environment"))
	}
	s.note("read_only", "secure default")
	if !own {
		genlog.Debug("compose: options applied to a foreign unit", "unit", s.name, "container", s.containerName, "environment", len(s.environment))
		return s
	}
	for _, p := range o.pairs("labels") {
		s.labels = append(s.labels, p)
		s.note("labels:"+p.key, o.key("labels"))
	}
	if command := o.list("command"); len(command) > 0 {
		s.command = command
		s.note("command", o.key("command"))
	} else if s.idle && o.flag("idle", true) {
		s.command = idleCommand
		s.note("command", "implicit unit idles; "+o.key("idle")+": false disables")
	}
	for _, v := range o.list("volumes") {
		s.volumes = append(s.volumes, v)
		s.note("volumes:"+v, o.key("volumes"))
	}
	s.writable = !o.flag("read-only", true)
	s.note("read_only", o.key("read-only"))
	if o.value("read-only") == nil {
		s.note("read_only", "secure default; "+o.key("read-only")+": false disables")
	}
	genlog.Debug("compose: options applied", "unit", s.name, "container", s.containerName, "environment", len(s.environment), "labels", len(s.labels), "writable", s.writable, "command", s.command)
	return s
}
