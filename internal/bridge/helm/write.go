// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package helm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
	"projectfile.org/projectfile/bridge/v4/internal/derive/deployunit"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	libraryName       = "projectfile"
	libraryVersion    = "0.9.0"
	libraryRepository = "oci://kiota.ch/projectfile/charts"
	kubeVersion       = ">=1.30.0-0"
	ciPlaceholder     = "ci-placeholder"
	ciGateway         = "gateway"
	jsonSchemaDialect = "http://json-schema.org/draft-07/schema#"
	keySecret         = "secret"
	keyData           = "data"
	keyRoutes         = "routes"
	keySidecars       = "sidecars"
	keyImage          = "image"
	keyRepository     = "repository"
	keyParentRefs     = "parentRefs"
	keyHostnames      = "hostnames"
	keyType           = "type"
	keyNeeds          = "needs"
	keyAddress        = "address"
	keyVolume         = "volume"
	keySpeaks         = "speaks"
	keyName           = "name"
)

type libValues struct {
	Component     string                `yaml:"component"`
	Image         libImage              `yaml:"image"`
	Shape         string                `yaml:"shape"`
	Size          string                `yaml:"size"`
	Ports         []libPort             `yaml:"ports,omitempty"`
	Env           []libEnv              `yaml:"env,omitempty"`
	Needs         map[string]libNeed    `yaml:"needs,omitempty"`
	Secret        *libSecret            `yaml:"secret,omitempty"`
	Scratch       []libScratch          `yaml:"scratch"`
	Persistence   map[string]libPersist `yaml:"persistence,omitempty"`
	Sidecars      map[string]libSidecar `yaml:"sidecars,omitempty"`
	Probes        *libProbes            `yaml:"probes,omitempty"`
	Test          *libTest              `yaml:"test,omitempty"`
	GracePeriod   int                   `yaml:"terminationGracePeriodSeconds,omitempty"`
	Capabilities  []string              `yaml:"capabilities,omitempty"`
	Devices       []string              `yaml:"devices,omitempty"`
	Privileged    bool                  `yaml:"privileged,omitempty"`
	Unconfined    bool                  `yaml:"unconfined,omitempty"`
	Sysctls       map[string]string     `yaml:"sysctls,omitempty"`
	Command       []string              `yaml:"command,omitempty"`
	Host          *libHost              `yaml:"host,omitempty"`
	Public        *libPublic            `yaml:"public,omitempty"`
	Routes        map[string]libRoute   `yaml:"routes,omitempty"`
	NetworkPolicy *libNetworkPolicy     `yaml:"networkPolicy,omitempty"`
	PodLabels     map[string]string     `yaml:"podLabels,omitempty"`
}

// libHost is the node access a unit asked for: its namespaces and read-only paths.
type libHost struct {
	Network bool       `yaml:"network,omitempty"`
	PID     bool       `yaml:"pid,omitempty"`
	Mounts  []libMount `yaml:"mounts,omitempty"`
}

type libMount struct {
	Path      string `yaml:"path"`
	MountPath string `yaml:"mountPath"`
	Type      string `yaml:"type,omitempty"`
}

// host returns the unit's node access, creating it on first use.
func (v *libValues) host() *libHost {
	if v.Host == nil {
		v.Host = &libHost{}
	}
	return v.Host
}

type libImage struct {
	Repository string `yaml:"repository"`
	Tag        string `yaml:"tag"`
	Digest     string `yaml:"digest"`
}

type libPort struct {
	Name     string `yaml:"name"`
	Port     int    `yaml:"port"`
	Protocol string `yaml:"protocol"`
	Speaks   string `yaml:"speaks,omitempty"`
}

type libEnv struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

// libNeed is a backing service the operator runs: its address is owed at install, fills maps host and port to env names.
type libNeed struct {
	Is        string            `yaml:"is"`
	Speaks    string            `yaml:"speaks,omitempty"`
	Protocols map[string]string `yaml:"protocols,omitempty"`
	Optional  bool              `yaml:"optional,omitempty"`
	Address   *string           `yaml:"address,omitempty"`
	Fills     map[string]string `yaml:"fills,omitempty"`
	At        string            `yaml:"at,omitempty"`
}

// owesAddress reports whether the operator owes the need an address: it fills one, or it requires no directory.
func (n libNeed) owesAddress() bool {
	return len(n.Fills) > 0 || n.At == ""
}

type libSecret struct {
	Required []string `yaml:"required"`
}

type libScratch struct {
	Name      string `yaml:"name"`
	Path      string `yaml:"path"`
	SizeLimit string `yaml:"sizeLimit"`
}

type libPersist struct {
	Path     string `yaml:"path"`
	Worth    string `yaml:"worth"`
	ReadOnly bool   `yaml:"readOnly,omitempty"`
}

// libSidecar is a unit run beside the workload in its Pod, mounting the persistence entries it shares.
type libSidecar struct {
	Image   libImage          `yaml:"image"`
	Command []string          `yaml:"command,omitempty"`
	Env     []libEnv          `yaml:"env,omitempty"`
	Size    string            `yaml:"size"`
	Probes  *libProbes        `yaml:"probes,omitempty"`
	Scratch []libScratch      `yaml:"scratch"`
	Mounts  []libSidecarMount `yaml:"mounts"`
}

type libSidecarMount struct {
	Persistence string `yaml:"persistence"`
	Path        string `yaml:"path"`
}

type libProbes struct {
	Readiness []string `yaml:"readiness,omitempty"`
	Liveness  []string `yaml:"liveness,omitempty"`
}

type libTest struct {
	Command []string `yaml:"command"`
}

type libRoute struct {
	Port       string              `yaml:"port"`
	Hostnames  []string            `yaml:"hostnames,omitempty"`
	ParentRefs []map[string]string `yaml:"parentRefs,omitempty"`
}

// owed lists the route keys the operator still supplies.
func (r libRoute) owed() []string {
	var out []string
	if len(r.ParentRefs) == 0 {
		out = append(out, keyParentRefs)
	}
	if len(r.Hostnames) == 0 {
		out = append(out, keyHostnames)
	}
	return out
}

type libNetworkPolicy struct {
	Internet bool         `yaml:"internet,omitempty"`
	Ingress  []libIngress `yaml:"ingress,omitempty"`
}

// libPublic maps each port the library serves to the internet on its LoadBalancer Service to the number the world dials.
type libPublic struct {
	Ports map[string]int `yaml:"ports"`
}

// policy returns the unit's NetworkPolicy values, creating them on first use.
func (v *libValues) policy() *libNetworkPolicy {
	if v.NetworkPolicy == nil {
		v.NetworkPolicy = &libNetworkPolicy{}
	}
	return v.NetworkPolicy
}

// publish puts a port on the public Service at the number the world dials, false when it is already there at another.
func (v *libValues) publish(port string, on int) bool {
	if v.Public == nil {
		v.Public = &libPublic{Ports: map[string]int{}}
	}
	if have, ok := v.Public.Ports[port]; ok && have != on {
		return false
	}
	v.Public.Ports[port] = on
	return true
}

type libIngress struct {
	From  []map[string]any `yaml:"from"`
	Ports []map[string]any `yaml:"ports"`
}

// addPort adds an artifact port once, its protocol spelled the way Kubernetes reads it.
func (v *libValues) addPort(p pfmodel.ArtifactPort) {
	for _, have := range v.Ports {
		if have.Name == p.Name {
			return
		}
	}
	protocol := strings.ToUpper(p.Protocol)
	if protocol == "" {
		protocol = "TCP"
	}
	v.Ports = append(v.Ports, libPort{Name: p.Name, Port: p.Port, Protocol: protocol, Speaks: p.Speaks})
}

type chartMeta struct {
	APIVersion   string            `yaml:"apiVersion"`
	Name         string            `yaml:"name"`
	Description  string            `yaml:"description,omitempty"`
	Type         string            `yaml:"type"`
	Version      string            `yaml:"version"`
	AppVersion   string            `yaml:"appVersion"`
	KubeVersion  string            `yaml:"kubeVersion"`
	Home         string            `yaml:"home,omitempty"`
	Sources      []string          `yaml:"sources,omitempty"`
	Keywords     []string          `yaml:"keywords,omitempty"`
	Dependencies []chartDependency `yaml:"dependencies"`
	Annotations  map[string]string `yaml:"annotations,omitempty"`
}

type chartDependency struct {
	Name       string `yaml:"name"`
	Version    string `yaml:"version"`
	Repository string `yaml:"repository"`
}

// write returns the files of one unit chart, keyed by their path inside the chart directory.
func write(pf *projectfile.Document, c chart) map[string][]byte {
	at := root + "/" + c.name + "/"
	inner := reuseInner(pf)
	return map[string][]byte{
		"Chart.yaml":                 yamlFile(pf, at+"Chart.yaml", meta(pf, c), nil),
		"values.yaml":                yamlFile(pf, at+"values.yaml", map[string]libValues{libraryName: c.values}, c.why),
		"ci/test-values.yaml":        yamlFile(pf, at+"ci/test-values.yaml", ciValues(c), nil),
		"values.schema.json":         schema(c),
		"values.schema.json.license": []byte(inner),
		"templates/all.tpl":          []byte("{{- /*\n" + inner + core.Provenance(at+"templates/all.tpl", "helm", deployNS) + "\n*/ -}}\n{{ include \"projectfile.all\" . }}\n"),
		".helmignore":                []byte(banner(pf, at+".helmignore") + "ci/\n"),
		"README.md":                  readme(pf, c),
	}
}

// banner is the hash-comment head of a generated file: REUSE block, provenance line, marker.
func banner(pf *projectfile.Document, path string) string {
	return core.REUSEHeader(pf, core.StyleHash) + "# " + core.Provenance(path, "helm", deployNS) + "\n" + core.Marker + "\n\n"
}

// reuseInner is the managed REUSE block without a comment wrapper, for a template comment and a `.license` sidecar.
func reuseInner(pf *projectfile.Document) string {
	lines := strings.Split(core.ManagedREUSEHeader(pf), "\n")
	var b strings.Builder
	for _, line := range lines {
		if line != "<!--" && line != "-->" && line != "" {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// yamlFile encodes body under the banner, each value under the library key headed by its source from why.
func yamlFile(pf *projectfile.Document, path string, body any, why map[string]string) []byte {
	var b bytes.Buffer
	b.WriteString(core.YAMLDocStart + banner(pf, path))
	var node yaml.Node
	_ = node.Encode(body)
	annotate(&node, "", why)
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(&node)
	_ = enc.Close()
	return b.Bytes()
}

// annotate heads each value whose path under the library key has a source; a list entry's path segment is its name or value.
func annotate(n *yaml.Node, path string, why map[string]string) {
	if len(why) == 0 {
		return
	}
	children := n.Content
	for i := 0; n.Kind == yaml.MappingNode && i+1 < len(children); i += 2 {
		key, value := children[i], children[i+1]
		at := strings.TrimPrefix(strings.TrimPrefix(path+"."+key.Value, "."), libraryName+".")
		comment(key, why[at])
		annotate(value, at, why)
	}
	for _, item := range children {
		if n.Kind != yaml.SequenceNode {
			break
		}
		name := entry(item)
		comment(item, why[path+"."+name])
		annotate(item, path+"."+name, why)
	}
}

// comment puts a source on the line above a node.
func comment(n *yaml.Node, why string) {
	if why != "" {
		n.HeadComment = "# " + why
	}
}

// entry names a list entry by its value or its `name` field.
func entry(item *yaml.Node) string {
	for i := 0; item.Kind == yaml.MappingNode && i+1 < len(item.Content); i += 2 {
		if item.Content[i].Value == keyName {
			return item.Content[i+1].Value
		}
	}
	return item.Value
}

// meta is Chart.yaml: the project version for chart and app, the library as the one dependency.
func meta(pf *projectfile.Document, c chart) chartMeta {
	m := chartMeta{
		APIVersion: "v2", Name: c.name, Description: description(pf, c), Type: "application",
		Version: pf.Identity.Version, AppVersion: pf.Identity.Version, KubeVersion: kubeVersion,
		Home: pfmodel.LinkURL(pf, "homepage"), Keywords: pf.Keywords,
		Dependencies: []chartDependency{{libraryName, libraryVersion, libraryRepository}},
	}
	for _, link := range pfmodel.LinksByType(pf, "source-code") {
		m.Sources = append(m.Sources, link.URL)
	}
	if pf.Identity.Visibility == projectfile.VisibilityPublic {
		m.Annotations = map[string]string{"artifacthub.io/images": fmt.Sprintf("- name: %s\n  image: %s:%s\n", c.name, c.values.Image.Repository, c.values.Image.Tag)}
		if pf.License != nil && pf.License.Spdx != "" {
			m.Annotations["artifacthub.io/license"] = pf.License.Spdx
		}
	}
	return m
}

// description is the artifact summary, else the project summary.
func description(pf *projectfile.Document, c chart) string {
	if s := c.summary; s != "" {
		return s
	}
	return projectfile.ExtractLocalizedString(pf.Identity.Summary)
}

// ciValues fills what the operator owes with placeholders, so lint and template run with no hand edit.
func ciValues(c chart) map[string]any {
	v := map[string]any{}
	if len(c.secrets) > 0 {
		data := map[string]string{}
		for _, key := range c.secrets {
			data[key] = ciPlaceholder
		}
		v[keySecret] = map[string]any{keyData: data}
	}
	needs := map[string]any{}
	for name, n := range c.values.Needs {
		if n.Optional {
			continue
		}
		need := map[string]any{}
		if n.owesAddress() {
			need[keyAddress] = name + ".example.test:1"
		}
		if n.At != "" {
			need[keyVolume] = map[string]any{"emptyDir": map[string]any{}}
		}
		needs[name] = need
	}
	if len(needs) > 0 {
		v[keyNeeds] = needs
	}
	routes := map[string]any{}
	for name, r := range c.values.Routes {
		entry := map[string]any{}
		if len(r.ParentRefs) == 0 {
			entry[keyParentRefs] = []map[string]string{{"name": ciGateway}}
		}
		if len(r.Hostnames) == 0 {
			entry[keyHostnames] = []string{c.unit + "-" + name + ".example.test"}
		}
		if len(entry) > 0 {
			routes[name] = entry
		}
	}
	if len(routes) > 0 {
		v[keyRoutes] = routes
	}
	sidecars := map[string]any{}
	for name := range c.owedImages {
		host, _, _ := strings.Cut(c.values.Image.Repository, "/")
		sidecars[name] = map[string]any{keyImage: map[string]any{keyRepository: host + "/" + ciPlaceholder + "/" + name, "digest": "sha256:" + strings.Repeat("0", 64)}}
	}
	if len(sidecars) > 0 {
		v[keySidecars] = sidecars
	}
	return map[string]any{libraryName: v}
}

// object is a JSON Schema object with its required members and properties, each left out when empty.
func object(required []string, props map[string]any) map[string]any {
	o := map[string]any{keyType: "object"}
	if len(required) > 0 {
		o["required"] = required
	}
	if len(props) > 0 {
		o["properties"] = props
	}
	return o
}

// schema is values.schema.json: it requires what the operator owes, a Secret per secret setting and a gateway per route.
func schema(c chart) []byte {
	props := map[string]any{}
	var required []string
	if len(c.secrets) > 0 {
		props[keySecret] = map[string]any{"anyOf": []any{
			object([]string{"existing"}, map[string]any{"existing": nonEmpty()}),
			object([]string{keyData}, map[string]any{keyData: object(c.secrets, nil)}),
		}}
		required = append(required, keySecret)
	}
	needs := map[string]any{}
	var owedNeeds []string
	for _, name := range deployunit.SortedKeys(c.values.Needs) {
		n := c.values.Needs[name]
		fields := map[string]any{}
		if n.owesAddress() {
			fields[keyAddress] = nonEmpty()
		}
		// An optional need defaults to an empty address, which leaves it unbound.
		if n.Optional && n.owesAddress() {
			fields[keyAddress] = map[string]any{keyType: "string"}
		}
		if len(n.Protocols) > 0 {
			fields[keySpeaks] = map[string]any{"enum": deployunit.SortedKeys(n.Protocols)}
		}
		var owe []string
		if n.owesAddress() {
			owe = append(owe, keyAddress)
		}
		if n.At != "" {
			fields[keyVolume] = map[string]any{keyType: "object", "minProperties": 1}
			owe = append(owe, keyVolume)
		}
		if n.Optional {
			needs[name] = object(nil, fields)
			continue
		}
		needs[name] = object(owe, fields)
		owedNeeds = append(owedNeeds, name)
	}
	if len(needs) > 0 {
		props[keyNeeds] = object(owedNeeds, needs)
	}
	if len(owedNeeds) > 0 {
		required = append(required, keyNeeds)
	}
	routes := map[string]any{}
	for name, r := range c.values.Routes {
		if owed := r.owed(); len(owed) > 0 {
			nonEmpty := map[string]any{keyType: "array", "minItems": 1}
			routes[name] = object(owed, map[string]any{keyParentRefs: nonEmpty, keyHostnames: nonEmpty})
		}
	}
	if len(routes) > 0 {
		props[keyRoutes] = object(deployunit.SortedKeys(routes), routes)
		required = append(required, keyRoutes)
	}
	if len(c.owedImages) > 0 {
		sidecars := map[string]any{}
		for name := range c.owedImages {
			sidecars[name] = object([]string{keyImage}, map[string]any{keyImage: object([]string{keyRepository}, map[string]any{keyRepository: nonEmpty()})})
		}
		props[keySidecars] = object(deployunit.SortedKeys(c.owedImages), sidecars)
		required = append(required, keySidecars)
	}
	doc := object([]string{libraryName}, map[string]any{libraryName: object(required, props)})
	doc["$comment"], doc["$schema"] = core.MarkerInner, jsonSchemaDialect
	body, _ := json.MarshalIndent(doc, "", "  ")
	return append(body, '\n')
}

// readme is the chart README: what it runs and what the operator supplies, in English only.
func readme(pf *projectfile.Document, c chart) []byte {
	var b strings.Builder
	b.WriteString(core.ManagedREUSEHeader(pf))
	fmt.Fprintf(&b, "# `%s`\n\n%s\n\n", c.name, description(pf, c))
	fmt.Fprintf(&b, "Generated by `pf-bridge helm` from `%s` on the `%s` library chart %s.\n\n", deployNS, libraryName, libraryVersion)
	fmt.Fprintf(&b, "## Image\n\n`%s:%s`, pinned by digest when the chart is published.\n\n", c.values.Image.Repository, c.values.Image.Tag)
	b.WriteString("## Values the operator supplies\n\n")
	owed := len(c.secrets)
	for _, key := range c.secrets {
		fmt.Fprintf(&b, "- `projectfile.secret.data.%s`, or one Secret for every key named in `projectfile.secret.existing`.\n", key)
	}
	for _, name := range deployunit.SortedKeys(c.values.Needs) {
		n := c.values.Needs[name]
		what := "`" + n.Is + "`"
		if n.Speaks != "" {
			what += " speaking `" + n.Speaks + "`"
		}
		if n.owesAddress() {
			owed++
			fmt.Fprintf(&b, "- `projectfile.needs.%s.address`, the `host[:port]` of a %s you run%s.\n", name, what, needNote(n))
		}
		if n.At != "" {
			owed++
			fmt.Fprintf(&b, "- `projectfile.needs.%s.volume`, a volume source holding the %s directory, mounted read-only at `%s`.\n", name, what, n.At)
		}
	}
	for _, name := range deployunit.SortedKeys(c.values.Routes) {
		for _, key := range c.values.Routes[name].owed() {
			owed++
			fmt.Fprintf(&b, "- `projectfile.routes.%s.%s`, %s.\n", name, key, map[string]string{keyParentRefs: "the Gateway that serves it", keyHostnames: "the names it answers to"}[key])
		}
	}
	for _, name := range deployunit.SortedKeys(c.owedImages) {
		owed++
		fmt.Fprintf(&b, "- `projectfile.sidecars.%s.image.repository`, the image of `%s` it runs beside the workload; `image.tag` defaults to `%s`.\n", name, c.owedImages[name], c.values.Sidecars[name].Image.Tag)
	}
	if owed == 0 {
		b.WriteString("None.\n\n")
	} else {
		b.WriteString("\n`ci/test-values.yaml` fills each with a placeholder for lint and template runs.\n\n")
	}
	fmt.Fprintf(&b, "## Install\n\nName the release `%s`: a unit that needs this one reaches it by that name.\n", c.unit)
	return []byte(b.String())
}

// needNote tells the operator what an optional need or a protocol choice changes.
func needNote(n libNeed) string {
	note := ""
	if n.Optional {
		note += "; optional, unset the workload uses its own store"
	}
	if len(n.Protocols) > 1 {
		note += fmt.Sprintf("; set `speaks` to one of `%s`", strings.Join(deployunit.SortedKeys(n.Protocols), "`, `"))
	}
	return note
}

// nonEmpty is the schema of a string the operator must supply.
func nonEmpty() map[string]any {
	return map[string]any{keyType: "string", "minLength": 1}
}
