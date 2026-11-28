// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package compose

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
	"projectfile.org/projectfile/bridge/v4/internal/derive/ocisinks"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	deployNS    = pfmodel.DeployExtensionNS
	defaultSize = "small"
	// routeTraefik lowers a public named offer to Traefik router labels, routePort to a published port.
	routeTraefik = "traefik"
	routePort    = "port"
	// secretsDir is where m6e secrets-provision writes `a.b.c` as `a/b/c`, seen from `.compose/`.
	secretsDir   = "../.secrets/"
	unitPrefix   = "unit:"
	labelPrefix  = deployNS + "."
	shapeOnce    = "once"
	audienceAll  = "everyone"
	audienceOps  = "operators"
	audienceUnit = "units"
	audiencePeer = "peers"
	yes          = "true"
)

// preset is one fleet size class: a CPU ceiling and a memory ceiling in MiB.
type preset struct {
	cpus      string
	memoryMiB int
}

var presets = map[string]preset{
	"nano": {"0.25", 128}, "micro": {"0.5", 256}, "tiny": {"0.5", 512}, "small": {"1.0", 1024},
	"medium": {"2.0", 2048}, "large": {"2.0", 4096}, "xlarge": {"4.0", 8192}, "2xlarge": {"8.0", 16384},
}

// powers maps each `trust.requires` word to the compose grant it needs.
var powers = map[string]func(*service){
	"network-admin": func(s *service) { s.capAdd = append(s.capAdd, "NET_ADMIN") },
	"tun-device":    func(s *service) { s.devices = append(s.devices, "/dev/net/tun") },
}

// deploymentValue matches a `${name}` deployment value inside an offer's public name.
var deploymentValue = regexp.MustCompile(`\$\{([a-z][a-z0-9-]*)\}`)

type pair struct{ key, value string }

type service struct {
	name, image, restart string
	cpus, memory         string
	tmpfs, health        []string
	capAdd, devices      []string
	environment          []pair
	secrets, volumes     []string
	ports                []string
	labels               []pair
	dependsOn            []pair
}

type volume struct {
	name   string
	labels []pair
}

// lowering carries what every unit reads while it lowers.
type lowering struct {
	pf        *projectfile.Document
	image     string
	route     string
	units     map[string]pfmodel.DeployUnit
	artifacts map[string]pfmodel.Artifact
	volumes   []volume
	secrets   map[string]bool
	errs      []error
}

// render returns the compose file body, nil when the project declares no deploy unit.
func render(pf *projectfile.Document) ([]byte, error) {
	units, err := pfmodel.GetDeployUnits(pf)
	if err != nil || len(units) == 0 {
		genlog.Debug("compose: no deploy unit", "units", len(units), "err", err)
		return nil, err
	}
	artifacts, err := pfmodel.GetArtifacts(pf)
	if err != nil {
		return nil, err
	}
	l := &lowering{pf: pf, route: routeOption(pf), units: map[string]pfmodel.DeployUnit{}, artifacts: map[string]pfmodel.Artifact{}, secrets: map[string]bool{}}
	for _, a := range artifacts {
		l.artifacts[a.Key] = a
	}
	for _, u := range units {
		l.units[u.Name] = u
	}
	if l.image = primaryRef(pf); l.image == "" {
		return nil, fmt.Errorf("%s: compose needs an image, and org.projectfile.sinks composes no primary ref", deployNS)
	}
	services := make([]service, 0, len(units))
	for _, u := range units {
		services = append(services, l.unit(u))
	}
	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	return write(pf, services, l.volumes, l.secrets), nil
}

// routeOption reads org.projectfile.bridge.compose.public; Traefik labels unless it says `port`.
func routeOption(pf *projectfile.Document) string {
	raw, _ := projectfile.LookupExtension(pf, pfmodel.BridgeExtensionNS)
	m, _ := raw.(map[string]any)
	c, _ := m["compose"].(map[string]any)
	route := routeTraefik
	if v, _ := c["public"].(string); v == routePort {
		route = routePort
	}
	genlog.Debug("compose: public offer route", "route", route)
	return route
}

// primaryRef returns the composed ref of the sink whose role is primary.
func primaryRef(pf *projectfile.Document) string {
	refs := ocisinks.Refs(pf)
	names := make([]string, 0, len(refs))
	for name := range refs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry, _ := refs[name].(map[string]any)
		ref, _ := entry[pfmodel.SinkRefKey].(string)
		genlog.Debug("compose: sink candidate", "sink", name, "role", entry[pfmodel.SinkRoleKey], "ref", ref)
		if entry[pfmodel.SinkRoleKey] == pfmodel.SinkRolePrimary {
			return defaultCell(pf, ref)
		}
	}
	return ""
}

// defaultCell fills each `{AXIS}` placeholder with the axis default: its build arg, else its first value.
func defaultCell(pf *projectfile.Document, ref string) string {
	raw, _ := projectfile.LookupExtension(pf, "org.projectfile.build")
	build, _ := raw.(map[string]any)
	args, _ := build["args"].(map[string]any)
	axes := pfmodel.MatrixAxes(pf, "org.projectfile.ci")
	for _, axis := range sortedKeys(axes) {
		value := pfmodel.ScalarToString(args[axis])
		if value == "" && len(axes[axis]) > 0 {
			value = axes[axis][0]
		}
		genlog.Debug("compose: image axis default", "axis", axis, "value", value)
		ref = strings.ReplaceAll(ref, "{"+axis+"}", value)
	}
	return ref
}

func (l *lowering) fail(format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf(format, args...))
}

// unit lowers one deploy unit into one compose service.
func (l *lowering) unit(u pfmodel.DeployUnit) service {
	at := labelPrefix + u.Name
	s := service{name: u.Name, image: l.image, restart: "unless-stopped"}
	genlog.Debug("compose: lowering unit", "unit", u.Name, "runs", u.Runs, "shape", u.Shape, "size", u.Size)
	switch u.Shape {
	case "singleton", "scalable":
	case shapeOnce:
		s.restart = "no"
	default:
		l.fail("%s.shape: compose cannot run a %q unit yet", at, u.Shape)
	}
	artifact, ok := l.artifacts[u.Runs]
	if !ok {
		l.fail("%s.runs: compose finds no artifact %q in org.projectfile.artifacts", at, u.Runs)
		return s
	}
	size := u.Size
	if size == "" {
		size = defaultSize
	}
	p, ok := presets[size]
	if !ok {
		l.fail("%s.size: compose knows no size class %q", at, size)
		p = presets[defaultSize]
	}
	s.cpus, s.memory = p.cpus, mebibytes(p.memoryMiB)
	s.tmpfs = []string{"/tmp:size=" + mebibytes(p.memoryMiB/4), "/run/b19:size=" + mebibytes(p.memoryMiB/8)}
	l.health(&s, u.Runs)
	l.trust(&s, at, u.Trust)
	l.keeps(&s, at, u.Keeps)
	l.offers(&s, at, artifact, u.Offers)
	l.settings(&s, at, artifact, u.Needs)
	return s
}

// health lowers the artifact's readiness check to a compose healthcheck.
func (l *lowering) health(s *service, artifact string) {
	check, err := pfmodel.Readiness(l.pf, artifact)
	if err != nil {
		l.fail("%s: compose cannot read readiness: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("compose: readiness", "artifact", artifact, "command", check)
	if len(check) > 0 {
		s.health = append([]string{"CMD"}, check...)
	}
}

// trust grants each required power, failing on a word compose cannot grant.
func (l *lowering) trust(s *service, at string, t pfmodel.DeployTrust) {
	for _, word := range t.Requires {
		grant, ok := powers[word]
		genlog.Debug("compose: trust power", "unit", s.name, "power", word, "known", ok)
		if !ok {
			l.fail("%s.trust.requires: compose cannot grant %q", at, word)
			continue
		}
		grant(s)
	}
}

// keeps lowers each kept path to a labelled named volume, or an anonymous one when disposable.
func (l *lowering) keeps(s *service, at string, keeps []pfmodel.DeployKeep) {
	for _, k := range keeps {
		genlog.Debug("compose: keep", "unit", s.name, "keep", k.Name, "at", k.At, "worth", k.Worth)
		if k.Worth == "disposable" {
			s.volumes = append(s.volumes, k.At)
			continue
		}
		name := s.name + "-" + k.Name
		v := volume{name: name}
		if k.Worth != "" {
			v.labels = append(v.labels, pair{labelPrefix + "worth", k.Worth})
		}
		for _, key := range sortedKeys(k.Backup) {
			v.labels = append(v.labels, pair{labelPrefix + "backup." + key, k.Backup[key]})
		}
		if len(v.labels) == 0 {
			l.fail("%s.keeps.%s: compose needs a worth or a backup norm", at, k.Name)
		}
		s.volumes = append(s.volumes, name+":"+k.At)
		l.volumes = append(l.volumes, v)
	}
}

// offers lowers each offer by audience: nothing for units, a loopback port for operators, Traefik or a port for everyone.
func (l *lowering) offers(s *service, at string, artifact pfmodel.Artifact, offers []pfmodel.DeployOffer) {
	for _, o := range offers {
		field := at + ".offers." + o.Name
		port, ok := namedPort(artifact, o.Port)
		genlog.Debug("compose: offer", "unit", s.name, "offer", o.Name, "port", o.Port, "to", o.To, "at", o.At, "route", l.route)
		if !ok {
			l.fail("%s.port: compose finds no port %q on artifact %q", field, o.Port, artifact.Key)
			continue
		}
		published := fmt.Sprintf("%d:%d", port.Port, port.Port)
		if port.Protocol == "udp" {
			published += "/udp"
		}
		switch {
		case o.To == audienceUnit:
		case o.To == audienceOps && o.At != "":
			l.fail("%s.at: compose cannot restrict a public name to operators", field)
		case o.To == audienceOps:
			s.ports = append(s.ports, "127.0.0.1:"+published)
		case o.To == audienceAll && o.At != "" && l.route == routeTraefik:
			s.labels = appendTraefik(s.labels, s.name+"-"+o.Name, o.At, port.Port)
		case o.To == audienceAll, o.To == audiencePeer:
			s.ports = append(s.ports, published)
		default:
			l.fail("%s.to: compose knows no audience %q", field, o.To)
		}
	}
}

// appendTraefik adds the router and service labels that serve one public name over TLS.
func appendTraefik(labels []pair, router, name string, port int) []pair {
	if !slices.Contains(labels, pair{"traefik.enable", yes}) {
		labels = append(labels, pair{"traefik.enable", yes})
	}
	host := deploymentValue.ReplaceAllStringFunc(name, func(m string) string {
		v := strings.ToUpper(strings.ReplaceAll(deploymentValue.FindStringSubmatch(m)[1], "-", "_"))
		return "${" + v + ":?" + v + " is required}"
	})
	r := "traefik.http.routers." + router
	return append(
		labels,
		pair{r + ".rule", "Host(`" + host + "`)"},
		pair{r + ".entrypoints", "websecure"},
		pair{r + ".tls", yes},
		pair{r + ".service", router},
		pair{"traefik.http.services." + router + ".loadbalancer.server.port", fmt.Sprint(port)},
	)
}

// settings delivers every artifact setting: a secret file, a literal a unit need fills, or the operator's environment.
func (l *lowering) settings(s *service, at string, artifact pfmodel.Artifact, needs []pfmodel.DeployNeed) {
	literal := map[string]string{}
	for _, n := range needs {
		target, isUnit := strings.CutPrefix(n.Is, unitPrefix)
		genlog.Debug("compose: need", "unit", s.name, "need", n.Name, "is", n.Is, "fills", len(n.Fills))
		if !isUnit {
			continue
		}
		s.dependsOn = append(s.dependsOn, pair{target, l.condition(target)})
		if setting, ok := n.Fills["host"]; ok {
			literal[setting] = target
		}
	}
	for _, name := range sortedKeys(artifact.Settings) {
		set := artifact.Settings[name]
		value, known := literal[name]
		genlog.Debug("compose: setting", "unit", s.name, "setting", name, "env", set.Env, "secret", set.Secret, "known", known)
		switch {
		case set.Env == "":
			l.fail("%s: compose needs an env name for setting %q of artifact %q", at, name, artifact.Key)
		case known && set.Secret:
			l.fail("%s.needs: compose cannot write the known value %q into secret setting %q", at, value, name)
		case known:
			s.environment = append(s.environment, pair{set.Env, value})
		case set.Secret:
			secret := strings.ToLower(strings.ReplaceAll(set.Env, "_", "."))
			s.secrets = append(s.secrets, secret)
			l.secrets[secret] = true
		default:
			s.environment = append(s.environment, pair{set.Env, ""})
		}
	}
}

// condition picks how long a dependent waits: completion for a once unit, health when readiness exists, start otherwise.
func (l *lowering) condition(target string) string {
	u, ok := l.units[target]
	if !ok {
		return "service_started"
	}
	if u.Shape == shapeOnce {
		return "service_completed_successfully"
	}
	if check, _ := pfmodel.Readiness(l.pf, u.Runs); len(check) > 0 {
		return "service_healthy"
	}
	return "service_started"
}

func namedPort(a pfmodel.Artifact, name string) (pfmodel.ArtifactPort, bool) {
	for _, p := range a.Ports {
		if p.Name == name {
			return p, true
		}
	}
	return pfmodel.ArtifactPort{}, false
}

// mebibytes spells a MiB count the way compose reads it: whole GiB as `g`, else `m`.
func mebibytes(n int) string {
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%dg", n/1024)
	}
	return fmt.Sprintf("%dm", n)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// write emits the compose file: doc start, REUSE header, banner, services, volumes, secrets.
func write(pf *projectfile.Document, services []service, volumes []volume, secrets map[string]bool) []byte {
	var b strings.Builder
	b.WriteString(core.YAMLDocStart)
	b.WriteString(core.REUSEHeader(pf, core.StyleHash))
	fmt.Fprintf(&b, "# %s — generated by `pf-bridge compose` from %s\n%s\n\nservices:\n", filename, deployNS, core.Marker)
	for _, s := range services {
		writeService(&b, s)
	}
	if len(volumes) > 0 {
		b.WriteString("volumes:\n")
		for _, v := range volumes {
			fmt.Fprintf(&b, "  %s:\n", v.name)
			writePairs(&b, "    labels:\n", "      ", v.labels)
		}
	}
	if len(secrets) > 0 {
		b.WriteString("secrets:\n")
		for _, name := range sortedKeys(secrets) {
			fmt.Fprintf(&b, "  %s:\n    file: %s%s\n", name, secretsDir, strings.ReplaceAll(name, ".", "/"))
		}
	}
	return []byte(b.String())
}

func writeService(b *strings.Builder, s service) {
	fmt.Fprintf(b, "  %s:\n    image: %s\n    restart: %q\n    read_only: true\n", s.name, s.image, s.restart)
	b.WriteString("    cap_drop: [ALL]\n    security_opt: [no-new-privileges:true]\n")
	writeList(b, "cap_add", s.capAdd)
	writeList(b, "devices", s.devices)
	writeList(b, "tmpfs", s.tmpfs)
	fmt.Fprintf(b, "    deploy:\n      resources:\n        limits:\n          cpus: %q\n          memory: %s\n", s.cpus, s.memory)
	if len(s.health) > 0 {
		fmt.Fprintf(b, "    healthcheck:\n      test: [%s]\n", strings.Join(quoted(s.health), ", "))
	}
	if len(s.dependsOn) > 0 {
		b.WriteString("    depends_on:\n")
		for _, d := range s.dependsOn {
			fmt.Fprintf(b, "      %s:\n        condition: %s\n", d.key, d.value)
		}
	}
	writePairs(b, "    environment:\n", "      ", s.environment)
	writeList(b, "secrets", s.secrets)
	writeList(b, "volumes", s.volumes)
	writeList(b, "ports", quoted(s.ports))
	writePairs(b, "    labels:\n", "      ", s.labels)
}

func writeList(b *strings.Builder, key string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "    %s:\n", key)
	for _, item := range items {
		fmt.Fprintf(b, "      - %s\n", item)
	}
}

// writePairs emits a map block; an empty value is written bare so compose passes the operator's value through.
func writePairs(b *strings.Builder, head, indent string, pairs []pair) {
	if len(pairs) == 0 {
		return
	}
	b.WriteString(head)
	for _, p := range pairs {
		if p.value == "" {
			fmt.Fprintf(b, "%s%s:\n", indent, p.key)
			continue
		}
		fmt.Fprintf(b, "%s%s: %q\n", indent, p.key, p.value)
	}
}

func quoted(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = fmt.Sprintf("%q", item)
	}
	return out
}
