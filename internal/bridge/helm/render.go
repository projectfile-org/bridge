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
)

// shapes are the deploy shapes the library chart runs as they are named.
var shapes = map[string]bool{"singleton": true, "scalable": true, "per-machine": true, "once": true}

// capabilities maps each `trust.requires` word to the Linux capability it adds.
var capabilities = map[string]string{"network-admin": "NET_ADMIN"}

// devices maps each `trust.requires` word to the host character device it mounts.
var devices = map[string]string{"tun-device": "/dev/net/tun"}

// chart is everything one unit lowers to: the library values and what the operator still owes.
type chart struct {
	unit, artifact, summary string
	// name is the chart's own name: its directory under .helm/ and its OCI repository.
	name     string
	values   libValues
	secrets  []string
	hostless []string
}

// lowering carries what every unit reads while it lowers.
type lowering struct {
	pf        *projectfile.Document
	config    string
	repo, tag string
	gateway   map[string]string
	artifacts map[string]pfmodel.Artifact
	errs      []error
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
		return nil, fmt.Errorf("%s: helm needs identity.version for the chart version", deployNS)
	}
	ref := deployunit.PrimaryRef(pf)
	l := &lowering{pf: pf, config: pfmodel.DeployDefault, artifacts: map[string]pfmodel.Artifact{}, tag: releaseTag(pf), gateway: gatewayOption(pf)}
	if l.repo = repository(ref); l.repo == "" {
		return nil, fmt.Errorf("%s: helm needs an image, and org.projectfile.sinks composes no primary ref", deployNS)
	}
	genlog.Debug("helm: image", "ref", ref, "repository", l.repo, "tag", l.tag)
	for _, a := range artifacts {
		l.artifacts[a.Key] = a
	}
	charts := make([]chart, 0, len(units))
	for _, u := range units {
		c := l.unit(u)
		c.name = chartName(pf.Identity.Name, u.Name, len(units))
		genlog.Debug("helm: chart name", "unit", u.Name, "chart", c.name, "units", len(units))
		charts = append(charts, c)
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
		for name, body := range write(pf, c) {
			files[root+"/"+c.name+"/"+name] = body
		}
		for config, values := range overlays[c.unit] {
			path := root + "/" + c.name + "/" + configValues(config)
			files[path] = yamlFile(pf, path, values)
		}
	}
	return files, nil
}

// configValues is the chart path of one configuration's values file.
func configValues(config string) string {
	return valuesDir + "/" + config + ".yaml"
}

// configurations lowers every configuration but default, returning per unit and configuration what it changes over default.
func (l *lowering) configurations(charts []chart) (map[string]map[string]any, error) {
	names, err := pfmodel.GetDeployConfigurations(l.pf)
	if err != nil {
		return nil, err
	}
	base := map[string]chart{}
	for _, c := range charts {
		base[c.unit] = c
	}
	out := map[string]map[string]any{}
	for _, config := range names {
		units, err := pfmodel.GetDeployUnits(l.pf, config)
		if err != nil {
			return nil, err
		}
		cl := *l
		cl.config, cl.errs = config, nil
		for _, u := range units {
			from, ok := base[u.Name]
			genlog.Debug("helm: configuration unit", "configuration", config, "unit", u.Name, "in-default", ok)
			if !ok {
				l.fail("%s.%s.%s: helm renders a chart per default unit, and default has no %q", deployNS, config, u.Name, u.Name)
				continue
			}
			values := map[string]any{libraryName: diffMaps(toMap(from.values), toMap(cl.unit(u).values))}
			if out[u.Name] == nil {
				out[u.Name] = map[string]any{}
			}
			out[u.Name][config] = values
		}
		l.errs = append(l.errs, cl.errs...)
	}
	return out, nil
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
	if v.Image.Repository == "" {
		l.fail("%s.runs: helm needs an image, and the sinks of %q compose no primary ref", at, u.Runs)
	}
	if v.Size == "" {
		v.Size = deployunit.DefaultSize
	}
	p, ok := deployunit.Presets[v.Size]
	if !ok {
		l.fail("%s.size: helm knows no size class %q", at, v.Size)
		p = deployunit.Presets[deployunit.DefaultSize]
	}
	v.Scratch = []libScratch{{"tmp", "/tmp", mebibytes(p.MemoryMiB / 4)}, {"b19", "/run/b19", mebibytes(p.MemoryMiB / 8)}}
	l.health(v, doc, artifact.Key)
	l.trust(v, at, u.Trust)
	l.keeps(v, at, u.Keeps)
	l.offers(&c, at, artifact, u.Offers)
	l.settings(&c, at, artifact, u.Needs)
	if name := u.EnvClash(artifact); name != "" {
		l.fail("%s.env.%s: a setting of artifact %q already delivers it", at, name, artifact.Key)
	}
	for _, name := range deployunit.SortedKeys(u.Env) {
		genlog.Debug("helm: unit env", "unit", c.unit, "env", name)
		c.values.Env = append(c.values.Env, libEnv{Name: name, Value: u.Env[name]})
	}
	return c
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
	if f.Owner == nil {
		return nil, f.Artifact, libImage{}, fmt.Errorf("helm runs %q only from its owner document; bind a backing service by address instead", runs)
	}
	image := libImage{Repository: repository(deployunit.PrimaryRef(f.Owner)), Tag: releaseTag(f.Owner)}
	genlog.Debug("helm: foreign artifact", "runs", runs, "artifact", f.Artifact.Key, "repository", image.Repository, "tag", image.Tag)
	return f.Owner, f.Artifact, image, nil
}

// health lowers the readiness and liveness checks to probes, answers to the helm test, and stop-timeout to the grace period.
func (l *lowering) health(v *libValues, doc *projectfile.Document, artifact string) {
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
	}
	if len(answers) > 0 {
		v.Test = &libTest{Command: answers}
	}
	grace, err := pfmodel.StopGrace(doc, artifact)
	if err != nil {
		l.fail("%s: helm cannot read stop-timeout: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("helm: grace period", "artifact", artifact, "grace", grace)
	v.GracePeriod = int(grace.Seconds())
}

// trust adds each required power as a capability or a host device, failing on a word helm cannot grant.
func (l *lowering) trust(v *libValues, at string, t pfmodel.DeployTrust) {
	for _, word := range t.Requires {
		capability, ok := capabilities[word]
		device, isDevice := devices[word]
		genlog.Debug("helm: trust power", "unit", v.Component, "power", word, "capability", ok, "device", device)
		if isDevice {
			v.Devices = append(v.Devices, device)
			continue
		}
		if !ok {
			l.fail("%s.trust.requires: helm cannot grant %q", at, word)
			continue
		}
		v.Capabilities = append(v.Capabilities, capability)
	}
}

// keeps lowers each kept path to a persistence entry carrying its worth class.
func (l *lowering) keeps(v *libValues, at string, keeps []pfmodel.DeployKeep) {
	for _, k := range keeps {
		genlog.Debug("helm: keep", "unit", v.Component, "keep", k.Name, "at", k.At, "worth", k.Worth, "backup", len(k.Backup))
		if k.Worth == "" {
			l.fail("%s.keeps.%s: helm cannot lower an explicit backup norm yet, only a worth class", at, k.Name)
			continue
		}
		if v.Persistence == nil {
			v.Persistence = map[string]libPersist{}
		}
		v.Persistence[k.Name] = libPersist{Path: k.At, Worth: k.Worth}
	}
}

// offers lowers each offer by audience: the client label for units, nothing for operators, an HTTPRoute for a public name, the public Service for a nameless public or peer port.
func (l *lowering) offers(c *chart, at string, artifact pfmodel.Artifact, offers []pfmodel.DeployOffer) {
	v := &c.values
	for _, o := range offers {
		field := at + ".offers." + o.Name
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
		case public:
			if !v.publish(o.Port, cmp.Or(o.On, port.Port)) {
				l.fail("%s.on: helm publishes port %q once, and another offer puts it on %d", field, o.Port, v.Public.Ports[o.Port])
				continue
			}
		case o.To != audienceUnit && o.To != audienceOps:
			l.fail("%s.to: helm cannot offer to %q yet", field, o.To)
			continue
		}
		v.addPort(port)
	}
}

// gatewayOption reads org.projectfile.bridge.helm.gateway, the {name, namespace} every route attaches to; nil without a name.
func gatewayOption(pf *projectfile.Document) map[string]string {
	raw, _ := projectfile.LookupExtension(pf, pfmodel.BridgeExtensionNS)
	m, _ := raw.(map[string]any)
	h, _ := m["helm"].(map[string]any)
	g, _ := h["gateway"].(map[string]any)
	name, _ := g["name"].(string)
	namespace, _ := g["namespace"].(string)
	genlog.Debug("helm: gateway option", "name", name, "namespace", namespace)
	if name == "" {
		return nil
	}
	ref := map[string]string{"name": name}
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
func (l *lowering) settings(c *chart, at string, artifact pfmodel.Artifact, needs []pfmodel.DeployNeed) {
	v := &c.values
	literal := map[string]string{}
	for _, n := range needs {
		target, isUnit := strings.CutPrefix(n.Is, unitPrefix)
		genlog.Debug("helm: need", "unit", c.unit, "need", n.Name, "is", n.Is, "fills", len(n.Fills))
		if n.Is == needInternet {
			v.policy().Internet = true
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
			continue
		}
		if v.PodLabels == nil {
			v.PodLabels = map[string]string{}
		}
		v.PodLabels[target+"-client"] = yes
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
		case set.Secret:
			c.secrets = append(c.secrets, strings.ToLower(strings.ReplaceAll(set.Env, "_", ".")))
		default:
			l.fail("%s: helm cannot take the operator's value for setting %q of artifact %q yet", at, name, artifact.Key)
		}
	}
	for _, secret := range artifact.Secrets {
		genlog.Debug("helm: required secret", "unit", c.unit, "secret", secret, "listed", slices.Contains(c.secrets, secret))
		if !slices.Contains(c.secrets, secret) {
			c.secrets = append(c.secrets, secret)
		}
	}
	if len(c.secrets) > 0 {
		v.Secret = &libSecret{Required: c.secrets}
	}
}

// owedAddress turns a need filling a plain host, port or protocol setting into a library need whose address the operator owes.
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
	if len(fills) == 0 {
		return
	}
	need := libNeed{Is: n.Is, Optional: n.Optional, Fills: fills}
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
