// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package helm

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/derive/deployunit"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	deployNS     = pfmodel.DeployExtensionNS
	unitPrefix   = "unit:"
	audienceAll  = "everyone"
	audienceOps  = "operators"
	audienceUnit = "units"
	audiencePeer = "peers"
	needInternet = "internet"
	worthNone    = "disposable"
	// addressed marks a setting the library fills from a need's owed address.
	addressed = "\x00address"
	yes       = "true"
	// wordPrivileged is the trust word and the library value that run a container privileged.
	wordPrivileged = "privileged"
	// wordUnconfined is the trust word and the library value that lift seccomp, AppArmor and /proc masking.
	wordUnconfined = "unconfined"
	// The trust words that add a capability, a device or host access.
	wordNetworkAdmin    = "network-admin"
	wordFuseDevice      = "fuse-device"
	wordTunDevice       = "tun-device"
	wordKernelLog       = "kernel-log"
	wordIPForward       = "ip-forward"
	wordHostNetwork     = "host-network"
	wordHostPID         = "host-pid"
	wordHostFilesystem  = "host-filesystem"
	wordContainerSocket = "container-socket"
	// ksvHostPath is the trivy check every hostPath volume trips.
	ksvHostPath = "KSV-0023"
	// ksvDropAll is the trivy check every container not dropping ALL capabilities trips.
	ksvDropAll = "KSV-0106"
)

// shapes are the deploy shapes the library chart runs as they are named.
var shapes = map[string]bool{"singleton": true, "scalable": true, "per-machine": true, "once": true}

// capabilities maps each `trust.requires` word to the Linux capability it adds.
var capabilities = map[string]string{wordNetworkAdmin: "NET_ADMIN", wordFuseDevice: "SYS_ADMIN"}

// devices maps each `trust.requires` word to the host character device it mounts.
var devices = map[string]string{wordTunDevice: "/dev/net/tun", wordFuseDevice: "/dev/fuse", wordKernelLog: "/dev/kmsg"}

// hostPowers maps each `trust.requires` word to the host access it sets in the library values.
var hostPowers = map[string]func(*libValues){
	wordPrivileged:      func(v *libValues) { v.Privileged = true },
	wordUnconfined:      func(v *libValues) { v.Unconfined = true },
	wordIPForward:       func(v *libValues) { v.Sysctls = map[string]string{"net.ipv4.ip_forward": "1"} },
	wordHostNetwork:     func(v *libValues) { v.host().Network = true },
	wordHostPID:         func(v *libValues) { v.host().PID = true },
	wordHostFilesystem:  func(v *libValues) { v.host().Mounts = append(v.host().Mounts, hostFilesystem...) },
	wordContainerSocket: func(v *libValues) { v.host().Mounts = append(v.host().Mounts, containerSocket) },
}

// hostNote is the values path each host power is commented on.
var hostNote = map[string]string{wordPrivileged: wordPrivileged, wordUnconfined: wordUnconfined, wordIPForward: "sysctls", wordHostNetwork: "host.network", wordHostPID: "host.pid", wordHostFilesystem: "host.mounts", wordContainerSocket: "host.mounts"}

// hostFilesystem mounts the node root, proc and sys read-only where node-exporter-style readers look for them.
var hostFilesystem = []libMount{{"/", "/rootfs", ""}, {"/proc", "/host/proc", ""}, {"/sys", "/host/sys", ""}}

// containerSocket mounts the node's container engine socket read-only.
var containerSocket = libMount{"/var/run/docker.sock", "/var/run/docker.sock", "Socket"}

// chart is everything one unit lowers to: the library values and what the operator still owes.
type chart struct {
	unit, artifact, summary string
	// name is the chart's own name: its directory under .helm/ and its OCI repository.
	name     string
	values   libValues
	secrets  []string
	hostless []string
	// why maps a values path under the library key to the source its value came from.
	why map[string]string
	// owedImages maps each sidecar whose image the operator names to the coordinates it runs.
	owedImages map[string]string
}

// note records where the value at a values path came from.
func (c *chart) note(path, why string) {
	if c.why == nil {
		c.why = map[string]string{}
	}
	c.why[path] = why
}

// lowering carries what every unit reads while it lowers.
type lowering struct {
	pf        *projectfile.Document
	config    string
	repo, tag string
	gateway   map[string]string
	artifacts map[string]pfmodel.Artifact
	// provenance ends each generated values line with its source.
	provenance bool
	// sidecar lets a foreign unit run from its consumer's images entry, as fold does.
	sidecar bool
	errs    []error
}

// render returns every file of every unit chart, nil when the project declares no deploy unit.
func render(pf *projectfile.Document) (map[string][]byte, error) {
	units, err := pfmodel.GetDeployUnits(pf, pfmodel.DeployDefault)
	if err != nil || len(units) == 0 {
		genlog.Debug("helm: no deploy unit", "units", len(units), "err", err)
		return nil, err
	}
	artifacts, err := pfmodel.GetArtifacts(pf)
	if err != nil {
		return nil, err
	}
	if pf.Identity.Version == "" {
		genlog.Warn("helm: no chart before the first release, identity.version is unset", "project", pf.Identity.Name, "units", len(units))
		return nil, nil
	}
	ref := deployunit.PrimaryRef(pf)
	l := &lowering{pf: pf, config: pfmodel.DeployDefault, artifacts: map[string]pfmodel.Artifact{}, tag: releaseTag(pf), gateway: gatewayOption(pf), provenance: provenanceOption(pf)}
	if l.repo = repository(ref); l.repo == "" {
		return nil, fmt.Errorf("%s: helm needs an image, and org.projectfile.sinks composes no primary ref", deployNS)
	}
	genlog.Debug("helm: image", "ref", ref, "repository", l.repo, "tag", l.tag)
	for _, a := range artifacts {
		l.artifacts[a.Key] = a
	}
	charts := l.lowerUnits(units)
	for i := range charts {
		charts[i].name = chartName(pf.Identity.Name, charts[i].unit, len(charts))
		genlog.Debug("helm: chart name", "unit", charts[i].unit, "chart", charts[i].name, "charts", len(charts))
	}
	overlays, err := l.configurations(charts)
	if err != nil {
		return nil, err
	}
	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	files := map[string][]byte{}
	for _, c := range charts {
		if !l.provenance {
			c.why = nil
		}
		for name, body := range write(pf, c) {
			files[root+"/"+c.name+"/"+name] = body
		}
		for config, o := range overlays[c.unit] {
			path := root + "/" + c.name + "/" + configValues(config)
			if !l.provenance {
				o.why = nil
			}
			files[path] = yamlFile(pf, path, map[string]any{libraryName: o.values}, o.why)
		}
	}
	return files, nil
}

// configValues is the chart path of one configuration's values file.
func configValues(config string) string {
	return valuesDir + "/" + config + ".yaml"
}

// configurations lowers every configuration but default, returning per unit and configuration what it changes over default.
func (l *lowering) configurations(charts []chart) (map[string]map[string]overlay, error) {
	names, err := pfmodel.GetDeployConfigurations(l.pf)
	if err != nil {
		return nil, err
	}
	base := map[string]chart{}
	for _, c := range charts {
		base[c.unit] = c
	}
	out := map[string]map[string]overlay{}
	for _, config := range names {
		units, err := pfmodel.GetDeployUnits(l.pf, config)
		if err != nil {
			return nil, err
		}
		cl := *l
		cl.config, cl.errs = config, nil
		for _, c := range cl.lowerUnits(units) {
			from, ok := base[c.unit]
			genlog.Debug("helm: configuration unit", "configuration", config, "unit", c.unit, "in-default", ok)
			if !ok {
				l.fail("%s.%s.%s: helm renders a chart per default unit, and default has no %q", deployNS, config, c.unit, c.unit)
				continue
			}
			if out[c.unit] == nil {
				out[c.unit] = map[string]overlay{}
			}
			out[c.unit][config] = overlay{diffMaps(toMap(from.values), toMap(c.values)), c.why}
		}
		l.errs = append(l.errs, cl.errs...)
	}
	return out, nil
}

// overlay is what one configuration changes over default in a chart's values, and the source of each change.
type overlay struct {
	values map[string]any
	why    map[string]string
}

// provenanceOption reads org.projectfile.bridge.helm.provenance, on unless false.
func provenanceOption(pf *projectfile.Document) bool {
	raw, _ := projectfile.LookupExtension(pf, pfmodel.BridgeExtensionNS)
	m, _ := raw.(map[string]any)
	h, _ := m["helm"].(map[string]any)
	on, set := h["provenance"].(bool)
	genlog.Debug("helm: provenance comments", "on", on || !set)
	return on || !set
}

// chartName is the project name for a project's only unit, else the project name joined with the unit's.
func chartName(project, unit string, units int) string {
	if units == 1 {
		return project
	}
	return project + "-" + unit
}

// repository strips the tag from an image ref.
func repository(ref string) string {
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

// releaseTag is the immutable tag a release publishes: the version, joined with the default cell's variant when one is declared.
func releaseTag(pf *projectfile.Document) string {
	raw, _ := projectfile.LookupExtension(pf, pfmodel.ImageExtensionNS)
	image, _ := raw.(map[string]any)
	variant, _ := image["variant"].(map[string]any)
	tmpl, _ := variant["tag"].(string)
	parts, _ := variant["parts"].([]any)
	if tmpl == "" || len(parts) == 0 {
		return pf.Identity.Version
	}
	join, _ := variant["join"].(string)
	values := make([]string, 0, len(parts))
	for _, p := range parts {
		name, _ := p.(string)
		value, _ := image[name].(string)
		values = append(values, deployunit.DefaultCell(pf, value))
	}
	genlog.Debug("helm: release tag variant", "template", tmpl, "variant", values)
	return strings.NewReplacer("${head}", pf.Identity.Version, "${variant}", strings.Join(values, join)).Replace(tmpl)
}

func (l *lowering) fail(format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf(format, args...))
}

// unit lowers one deploy unit into the library values of one chart.
func (l *lowering) unit(u pfmodel.DeployUnit) chart {
	at := deployNS + "." + l.config + "." + u.Name
	c := chart{unit: u.Name, artifact: u.Runs}
	v := &c.values
	v.Component, v.Shape, v.Size = u.Name, u.Shape, u.Size
	v.Image = libImage{Repository: l.repo, Tag: l.tag}
	c.note("component", "unit name ← "+deployNS+"."+l.config)
	c.note("shape", deployunit.Origin(l.pf, l.config, u, "shape"))
	genlog.Debug("helm: lowering unit", "unit", u.Name, "runs", u.Runs, "shape", u.Shape, "size", u.Size)
	if !shapes[u.Shape] {
		l.fail("%s.shape: helm cannot run a %q unit yet", at, u.Shape)
	}
	doc, artifact, image, err := l.owner(u.Runs)
	if err != nil {
		l.fail("%s.runs: %v", at, err)
		return c
	}
	c.artifact, c.summary, v.Image = artifact.Key, artifact.Summary, image
	c.note("image.repository", "primary ref of "+pfmodel.SinksExtensionNS)
	c.note("image.tag", "identity.version")
	if pfmodel.IsCoordinates(u.Runs) {
		c.note("image.repository", "primary ref of "+u.Runs+" ← "+deployunit.Origin(l.pf, l.config, u, "runs"))
		c.note("image.tag", "identity.version of "+u.Runs)
	}
	if v.Image.Repository == "" && !l.sidecar {
		l.fail("%s.runs: helm needs an image, and the sinks of %q compose no primary ref", at, u.Runs)
	}
	c.note("size", deployunit.Origin(l.pf, l.config, u, "size"))
	if v.Size == "" {
		v.Size = deployunit.DefaultSize
		c.note("size", "default size")
	}
	p, ok := deployunit.Presets[v.Size]
	if !ok {
		l.fail("%s.size: helm knows no size class %q", at, v.Size)
		p = deployunit.Presets[deployunit.DefaultSize]
	}
	v.Scratch = []libScratch{{"tmp", "/tmp", mebibytes(p.MemoryMiB / 4)}, {"b19", "/run/b19", mebibytes(p.MemoryMiB / 8)}}
	c.note("scratch.tmp", "a quarter of the memory, size "+v.Size)
	c.note("scratch.b19", "an eighth of the memory, size "+v.Size)
	if len(u.Command) > 0 {
		genlog.Debug("helm: unit command", "unit", v.Component, "command", u.Command)
		v.Command = u.Command
		c.note("command", deployunit.Origin(l.pf, l.config, u, "command"))
	}
	l.health(&c, doc, artifact.Key, u.Runs)
	l.trust(&c, at, u.Trust, deployunit.Origin(l.pf, l.config, u, "trust"))
	l.keeps(&c, at, u.Keeps, deployunit.Origin(l.pf, l.config, u, "keeps"))
	l.offers(&c, at, artifact, u.Offers, deployunit.Origin(l.pf, l.config, u, "offers"))
	l.settings(&c, at, artifact, u.Needs, deployunit.Origin(l.pf, l.config, u, "needs"), l.artifactKey(u.Runs, artifact.Key))
	if name := u.EnvClash(artifact); name != "" {
		l.fail("%s.env.%s: a setting of artifact %q already delivers it", at, name, artifact.Key)
	}
	for _, name := range deployunit.SortedKeys(u.Env) {
		genlog.Debug("helm: unit env", "unit", c.unit, "env", name)
		c.values.Env = append(c.values.Env, libEnv{Name: name, Value: u.Env[name]})
		c.note("env."+name, deployunit.Origin(l.pf, l.config, u, "env")+"."+name)
	}
	return c
}

// artifactKey is the key an artifact is declared at: the project's own, or the owner project's.
func (l *lowering) artifactKey(runs, key string) string {
	if pfmodel.IsCoordinates(runs) {
		return runs + " " + pfmodel.ArtifactsExtensionNS + "." + key
	}
	return pfmodel.ArtifactsExtensionNS + "." + key
}

// owner is the document, artifact and image a unit runs: the project's own, or a foreign project's published image.
func (l *lowering) owner(runs string) (*projectfile.Document, pfmodel.Artifact, libImage, error) {
	if !pfmodel.IsCoordinates(runs) {
		artifact, ok := l.artifacts[runs]
		genlog.Debug("helm: own artifact", "runs", runs, "found", ok)
		if !ok {
			return nil, artifact, libImage{}, fmt.Errorf("helm finds no artifact %q in org.projectfile.artifacts", runs)
		}
		return l.pf, artifact, libImage{Repository: l.repo, Tag: l.tag}, nil
	}
	f, err := pfmodel.ResolveForeign(l.pf, runs)
	if err != nil {
		return nil, f.Artifact, libImage{}, err
	}
	if f.Owner == nil && l.sidecar {
		image := libImage{Tag: f.Tag}
		if f.Tag == "" || strings.Contains(f.Tag, "$") {
			image.Tag = "latest"
		}
		genlog.Debug("helm: sidecar image from the images entry", "runs", runs, "image", f.Image, "repository", image.Repository, "tag", image.Tag)
		return nil, f.Artifact, image, nil
	}
	if f.Owner == nil {
		return nil, f.Artifact, libImage{}, fmt.Errorf("helm runs %q only from its owner document; bind a backing service by address instead", runs)
	}
	image := libImage{Repository: repository(deployunit.PrimaryRef(f.Owner)), Tag: releaseTag(f.Owner)}
	genlog.Debug("helm: foreign artifact", "runs", runs, "artifact", f.Artifact.Key, "repository", image.Repository, "tag", image.Tag)
	return f.Owner, f.Artifact, image, nil
}

// health lowers the readiness and liveness checks to probes, answers to the helm test, and stop-timeout to the grace period.
func (l *lowering) health(c *chart, doc *projectfile.Document, artifact, runs string) {
	if doc == nil {
		genlog.Debug("helm: no health without an owner document", "runs", runs, "artifact", artifact)
		return
	}
	v, owner := &c.values, ""
	if pfmodel.IsCoordinates(runs) {
		owner = runs + " "
	}
	ready, err := pfmodel.Readiness(doc, artifact)
	if err != nil {
		l.fail("%s: helm cannot read readiness: %v", pfmodel.HealthExtensionNS, err)
	}
	live, err := pfmodel.Liveness(doc, artifact)
	if err != nil {
		l.fail("%s: helm cannot read liveness: %v", pfmodel.HealthExtensionNS, err)
	}
	answers, err := pfmodel.Answers(doc, artifact)
	if err != nil {
		l.fail("%s: helm cannot read answers: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("helm: probes", "artifact", artifact, "readiness", ready, "liveness", live, "answers", answers)
	if len(ready)+len(live) > 0 {
		v.Probes = &libProbes{Readiness: ready, Liveness: live}
		c.note("probes.readiness", owner+pfmodel.HealthOrigin(doc, artifact, "readiness"))
		c.note("probes.liveness", owner+pfmodel.HealthOrigin(doc, artifact, "liveness"))
	}
	if len(answers) > 0 {
		v.Test = &libTest{Command: answers}
		c.note("test.command", owner+pfmodel.HealthOrigin(doc, artifact, "answers"))
	}
	grace, err := pfmodel.StopGrace(doc, artifact)
	if err != nil {
		l.fail("%s: helm cannot read stop-timeout: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("helm: grace period", "artifact", artifact, "grace", grace)
	v.GracePeriod = int(grace.Seconds())
	c.note("terminationGracePeriodSeconds", fmt.Sprintf("%s%s plus %s", owner, pfmodel.HealthOrigin(doc, artifact, "stop-timeout"), pfmodel.StopGraceMargin))
}

// trust adds each required power as a capability or a host device, failing on a word helm cannot grant.
func (l *lowering) trust(c *chart, at string, t pfmodel.DeployTrust, from string) {
	v := &c.values
	for _, word := range t.Requires {
		capability, ok := capabilities[word]
		device, isDevice := devices[word]
		grant, isHost := hostPowers[word]
		why := "trust.requires " + word + " ← " + from
		genlog.Debug("helm: trust power", "unit", v.Component, "power", word, "capability", ok, "device", device, "host", isHost)
		if isDevice {
			v.Devices = append(v.Devices, device)
			c.note("devices."+device, why)
		}
		if isHost {
			grant(v)
			c.note(hostNote[word], why)
		}
		if !ok && !isDevice && !isHost {
			l.fail("%s.trust.requires: helm cannot grant %q", at, word)
			continue
		}
		if ok {
			v.Capabilities = append(v.Capabilities, capability)
			c.note("capabilities."+capability, why)
		}
	}
}

// keeps lowers each kept path to a persistence entry carrying its worth class.
func (l *lowering) keeps(c *chart, at string, keeps []pfmodel.DeployKeep, from string) {
	v := &c.values
	for _, k := range keeps {
		genlog.Debug("helm: keep", "unit", v.Component, "keep", k.Name, "at", k.At, "worth", k.Worth, "backup", len(k.Backup), "from", k.From)
		if k.From != "" {
			genlog.Debug("helm: keep shared from a sidecar", "unit", v.Component, "keep", k.Name, "from", k.From)
			continue
		}
		if k.Worth == "" {
			l.fail("%s.keeps.%s: helm cannot lower an explicit backup norm yet, only a worth class", at, k.Name)
			continue
		}
		if v.Persistence == nil {
			v.Persistence = map[string]libPersist{}
		}
		v.Persistence[k.Name] = libPersist{Path: k.At, Worth: k.Worth}
		c.note("persistence."+k.Name, from+"."+k.Name)
	}
}

// offers lowers each offer by audience: the client label for units, nothing for operators, an HTTPRoute for a public name, the public Service for a nameless public or peer port.
func (l *lowering) offers(c *chart, at string, artifact pfmodel.Artifact, offers []pfmodel.DeployOffer, from string) {
	v := &c.values
	for _, o := range offers {
		field := at + ".offers." + o.Name
		why := from + "." + o.Name + ", to " + o.To
		port, ok := deployunit.NamedPort(artifact, o.Port)
		genlog.Debug("helm: offer", "unit", c.unit, "offer", o.Name, "port", o.Port, "to", o.To, "at", o.At, "on", o.On)
		if !ok {
			l.fail("%s.port: helm finds no port %q on artifact %q", field, o.Port, artifact.Key)
			continue
		}
		public := o.To == audienceAll || o.To == audiencePeer
		switch {
		case o.On != 0 && (!public || o.At != ""):
			l.fail("%s.on: helm publishes a port number only for a nameless offer to everyone or peers", field)
			continue
		case o.To == audienceOps && o.At != "":
			l.fail("%s.at: helm cannot restrict a public name to operators", field)
			continue
		case o.To == audiencePeer && o.At != "":
			l.fail("%s.at: helm cannot put a public name in front of %s", field, o.To)
			continue
		case o.To == audienceAll && o.At != "":
			l.route(c, o)
			c.note("routes."+o.Name, why+" at "+o.At)
		case public:
			if !v.publish(o.Port, cmp.Or(o.On, port.Port)) {
				l.fail("%s.on: helm publishes port %q once, and another offer puts it on %d", field, o.Port, v.Public.Ports[o.Port])
				continue
			}
			c.note("public.ports."+o.Port, why)
		case o.To != audienceUnit && o.To != audienceOps:
			l.fail("%s.to: helm cannot offer to %q yet", field, o.To)
			continue
		}
		v.addPort(port)
		c.note("ports."+port.Name, pfmodel.ArtifactsExtensionNS+"."+artifact.Key+".ports, offered by "+why)
	}
}

// gatewayOption reads org.projectfile.bridge.helm.gateway, the {name, namespace} every route attaches to; nil without a name.
func gatewayOption(pf *projectfile.Document) map[string]string {
	raw, _ := projectfile.LookupExtension(pf, pfmodel.BridgeExtensionNS)
	m, _ := raw.(map[string]any)
	h, _ := m["helm"].(map[string]any)
	g, _ := h["gateway"].(map[string]any)
	name, _ := g[keyName].(string)
	namespace, _ := g["namespace"].(string)
	genlog.Debug("helm: gateway option", "name", name, "namespace", namespace)
	if name == "" {
		return nil
	}
	ref := map[string]string{keyName: name}
	if namespace != "" {
		ref["namespace"] = namespace
	}
	return ref
}

// route adds one HTTPRoute, its hostname literal or owed, and admits the gateway namespace, or every one when unknown, on its port.
func (l *lowering) route(c *chart, o pfmodel.DeployOffer) {
	v := &c.values
	r := libRoute{Port: o.Port}
	from := map[string]any{}
	if l.gateway != nil {
		r.ParentRefs = []map[string]string{l.gateway}
	}
	if ns := l.gateway["namespace"]; ns != "" {
		from["matchLabels"] = map[string]string{"kubernetes.io/metadata.name": ns}
	}
	if strings.Contains(o.At, "${") {
		c.hostless = append(c.hostless, o.Name)
	} else {
		r.Hostnames = []string{o.At}
	}
	if v.Routes == nil {
		v.Routes = map[string]libRoute{}
	}
	v.Routes[o.Name] = r
	np := v.policy()
	np.Ingress = append(np.Ingress, libIngress{
		From:  []map[string]any{{"namespaceSelector": from}},
		Ports: []map[string]any{{"port": o.Port}},
	})
}

// settings delivers every artifact setting: a key of the mounted Secret, or a literal a unit need fills.
func (l *lowering) settings(c *chart, at string, artifact pfmodel.Artifact, needs []pfmodel.DeployNeed, from, key string) {
	v := &c.values
	literal := map[string]string{}
	// filled maps each setting a need fills to that need's key.
	filled := map[string]string{}
	for _, n := range needs {
		for _, setting := range n.Fills {
			filled[setting] = cmp.Or(filled[setting], from+"."+n.Name)
		}
	}
	for _, n := range needs {
		target, isUnit := strings.CutPrefix(n.Is, unitPrefix)
		genlog.Debug("helm: need", "unit", c.unit, "need", n.Name, "is", n.Is, "fills", len(n.Fills))
		if n.Is == needInternet {
			v.policy().Internet = true
			c.note("networkPolicy.internet", from+"."+n.Name)
			continue
		}
		if !isUnit && n.Optional {
			genlog.Info("helm: optional need leaves the settings no address fills unset", "unit", c.unit, "need", n.Name)
			for _, setting := range n.Fills {
				literal[setting] = addressed
			}
		}
		if !isUnit {
			l.owedAddress(v, artifact, n, literal)
			c.note("needs."+n.Name, from+"."+n.Name)
			continue
		}
		if v.PodLabels == nil {
			v.PodLabels = map[string]string{}
		}
		v.PodLabels[target+"-client"] = yes
		c.note("podLabels."+target+"-client", from+"."+n.Name)
		if setting, ok := n.Fills["host"]; ok {
			literal[setting] = target
		}
	}
	for _, name := range deployunit.SortedKeys(artifact.Settings) {
		set := artifact.Settings[name]
		value, known := literal[name]
		genlog.Debug("helm: setting", "unit", c.unit, "setting", name, "env", set.Env, "secret", set.Secret, "known", known, "addressed", value == addressed)
		switch {
		case known && value == addressed:
		case set.Env == "":
			l.fail("%s: helm needs an env name for setting %q of artifact %q", at, name, artifact.Key)
		case known && set.Secret:
			l.fail("%s.needs: helm cannot write the known value %q into secret setting %q", at, value, name)
		case known:
			v.Env = append(v.Env, libEnv{Name: set.Env, Value: value})
			c.note("env."+set.Env, key+".settings."+name+", filled by "+filled[name])
		case set.Secret:
			c.secrets = append(c.secrets, strings.ToLower(strings.ReplaceAll(set.Env, "_", ".")))
			c.note("secret.required."+c.secrets[len(c.secrets)-1], key+".settings."+name)
		default:
			l.fail("%s: helm cannot take the operator's value for setting %q of artifact %q yet", at, name, artifact.Key)
		}
	}
	for _, secret := range artifact.Secrets {
		genlog.Debug("helm: required secret", "unit", c.unit, "secret", secret, "listed", slices.Contains(c.secrets, secret))
		if !slices.Contains(c.secrets, secret) {
			c.secrets = append(c.secrets, secret)
			c.note("secret.required."+secret, key+".secrets")
		}
	}
	if len(c.secrets) > 0 {
		v.Secret = &libSecret{Required: c.secrets}
	}
}

// owedAddress turns a need filling a plain host, port or protocol setting, or requiring a directory, into a library need the operator meets.
func (l *lowering) owedAddress(v *libValues, artifact pfmodel.Artifact, n pfmodel.DeployNeed, literal map[string]string) {
	fills := map[string]string{}
	for _, part := range []string{"host", "port", "protocol"} {
		setting, ok := n.Fills[part]
		set, declared := artifact.Settings[setting]
		genlog.Debug("helm: need address part", "need", n.Name, "part", part, "setting", setting, "declared", declared, "secret", set.Secret)
		if !ok || !declared || set.Secret || set.Env == "" || (part == "protocol" && len(n.Speaks) == 0) {
			continue
		}
		fills[part] = set.Env
		literal[setting] = addressed
	}
	genlog.Debug("helm: owed need", "need", n.Name, "fills", len(fills), "at", n.At)
	if len(fills) == 0 && n.At == "" {
		return
	}
	need := libNeed{Is: n.Is, Optional: n.Optional, Fills: fills, At: n.At}
	if need.owesAddress() {
		need.Address = new(string)
	}
	if len(n.Speaks) > 0 {
		need.Speaks = n.Speaks[0]
	}
	if _, ok := fills["protocol"]; ok {
		need.Protocols = map[string]string{}
		for _, word := range n.Speaks {
			n.Bound = word
			need.Protocols[word] = n.ProtocolValue()
		}
	}
	genlog.Debug("helm: owed need", "need", n.Name, "speaks", need.Speaks, "protocols", len(need.Protocols), "optional", n.Optional)
	if v.Needs == nil {
		v.Needs = map[string]libNeed{}
	}
	v.Needs[n.Name] = need
}

// mebibytes spells a MiB count the way Kubernetes reads it: whole GiB as `Gi`, else `Mi`.
func mebibytes(n int) string {
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%dGi", n/1024)
	}
	return fmt.Sprintf("%dMi", n)
}
