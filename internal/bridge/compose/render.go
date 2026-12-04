// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package compose

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
	"projectfile.org/projectfile/bridge/v4/internal/derive/deployunit"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	deployNS = pfmodel.DeployExtensionNS
	// routeTraefik lowers a public named offer to Traefik router labels, routePort to a published port.
	routeTraefik = "traefik"
	routePort    = "port"
	routeNone    = "none"
	// secretsDir is where m6e secrets-provision writes `a.b.c` as `a/b/c`, seen from `.compose/`.
	secretsDir = "../.secrets/"
	unitPrefix = "unit:"
	// droppedNeed marks an optional need nothing was bound to, and every setting it fills.
	droppedNeed = "\x00dropped"
	// addressPrefix marks a need a provider binds to a running server rather than a started unit.
	addressPrefix = "address:"
	labelPrefix   = deployNS + "."
	shapeOnce     = "once"
	audienceAll   = "everyone"
	audienceOps   = "operators"
	audienceUnit  = "units"
	audiencePeer  = "peers"
	yes           = "true"
)

// powers maps each `trust.requires` word to the compose grant it needs.
var powers = map[string]func(*service){
	"network-admin":   func(s *service) { s.capAdd = append(s.capAdd, "NET_ADMIN") },
	"tun-device":      func(s *service) { s.devices = append(s.devices, "/dev/net/tun") },
	"fuse-device":     func(s *service) { s.capAdd, s.devices = append(s.capAdd, "SYS_ADMIN"), append(s.devices, "/dev/fuse") },
	"kernel-log":      func(s *service) { s.devices = append(s.devices, "/dev/kmsg") },
	"privileged":      func(s *service) { s.privileged = true },
	"unconfined":      func(s *service) { s.securityOpt, s.defaultCaps = append(s.securityOpt, unconfined...), true },
	"ip-forward":      func(s *service) { s.sysctls = append(s.sysctls, "net.ipv4.ip_forward=1") },
	"host-network":    func(s *service) { s.networkMode = "host" },
	"host-pid":        func(s *service) { s.pid = "host" },
	"host-filesystem": func(s *service) { s.volumes = append(s.volumes, hostFilesystem...) },
	"container-socket": func(s *service) {
		s.volumes, s.groupAdd = append(s.volumes, containerSocket), append(s.groupAdd, socketGroup)
	},
}

// unconfined lifts the seccomp, AppArmor and masked-path confinement a nested container engine needs, keeping the default capabilities.
var unconfined = []string{"seccomp=unconfined", "apparmor=unconfined", "systempaths=unconfined"}

// hostFilesystem mounts the host root, proc and sys read-only where node-exporter-style readers look for them.
var hostFilesystem = []string{"/:/rootfs:ro", "/proc:/host/proc:ro", "/sys:/host/sys:ro"}

const (
	// containerSocket mounts the host's container engine read-only.
	containerSocket = "/var/run/docker.sock:/var/run/docker.sock:ro"
	// socketGroup joins the group owning the socket, the operator's DOCKER_GID or the common default.
	socketGroup = `"${DOCKER_GID:-995}"`
)

// deploymentValue matches a `${name}` deployment value inside an offer's public name.
var deploymentValue = regexp.MustCompile(`\$\{([a-z][a-z0-9-]*)\}`)

type pair struct{ key, value string }

type service struct {
	name, image, restart string
	containerName        string
	cpus, memory         string
	tmpfs, health        []string
	command              []string
	stopGrace            string
	capAdd, devices      []string
	securityOpt, sysctls []string
	groupAdd             []string
	privileged           bool
	defaultCaps          bool
	networkMode, pid     string
	environment          []pair
	secrets, volumes     []string
	ports, networks      []string
	labels               []pair
	dependsOn            []pair
	writable             bool
	idle                 bool
	// why maps a field, or `field:item` for one entry of it, to the source its value came from.
	why map[string]string
}

// noted looks up the source of one entry of a map field.
func (s *service) noted(prefix string) func(string) string {
	return func(key string) string { return s.why[prefix+key] }
}

// note records where a field's value came from; a later note for the same field replaces it.
func (s *service) note(field, why string) {
	if s.why == nil {
		s.why = map[string]string{}
	}
	s.why[field] = why
}

// shareIssue is one directory a provider unit shares and the consumer units reading it, in order.
type shareIssue struct {
	share   pfmodel.Share
	clients []string
}

type volume struct {
	name, why string
	// fixed is the engine-level name the `volume-prefix` option pins, empty to let compose prefix it with the project.
	fixed  string
	labels []pair
}

// lowering carries what every unit reads while it lowers.
type lowering struct {
	pf        *projectfile.Document
	config    string
	at        string
	image     string
	imageWhy  string
	route     string
	network   string
	size      string
	joined    bool
	units     map[string]pfmodel.DeployUnit
	artifacts map[string]pfmodel.Artifact
	volumes   []volume
	// secrets maps each secret file to the source that asked for it.
	secrets map[string]string
	// providers maps each provider unit to the option key that started it.
	providers map[string]string
	// volumePrefix pins every named volume to `<prefix>-<name>`, empty for compose's project prefix.
	volumePrefix string
	// shares lists each provider unit's shared directories; read maps "<consumer>/<need>" to the one it mounts.
	shares map[string][]*shareIssue
	read   map[string]*shareIssue
	opts   options
	errs   []error
}

// renderAll returns one compose file per configuration but default, nil when the project declares none.
func renderAll(pf *projectfile.Document) (map[string][]byte, error) {
	names, err := pfmodel.GetDeployConfigurations(pf)
	if err != nil {
		return nil, err
	}
	if names = mergeNames(names, optionConfigurations(pf)); len(names) == 0 {
		genlog.Debug("compose: no deploy configuration", "configurations", len(names))
		return nil, nil
	}
	files := map[string][]byte{}
	var errs []error
	for _, name := range names {
		body, err := render(pf, name)
		genlog.Debug("compose: configuration rendered", "configuration", name, "bytes", len(body), "err", err)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if body != nil {
			files[fileFor(name)] = body
		}
	}
	return files, errors.Join(errs...)
}

// render returns the compose file body of one configuration, nil when it holds no unit.
func render(pf *projectfile.Document, configuration string) ([]byte, error) {
	units, err := pfmodel.GetDeployUnits(pf, configuration)
	if err != nil || len(units) == 0 {
		genlog.Debug("compose: no deploy unit", "configuration", configuration, "units", len(units), "err", err)
		return nil, err
	}
	artifacts, err := pfmodel.GetArtifacts(pf)
	if err != nil {
		return nil, err
	}
	opts := optionsFor(pf, configuration)
	l := &lowering{pf: pf, config: configuration, at: labelPrefix + configuration + ".", route: routeOption(opts), network: opts.str("network"), size: opts.str("size"), units: map[string]pfmodel.DeployUnit{}, artifacts: map[string]pfmodel.Artifact{}, secrets: map[string]string{}, providers: map[string]string{}, shares: map[string][]*shareIssue{}, read: map[string]*shareIssue{}, volumePrefix: opts.str("volume-prefix"), opts: opts}
	for _, a := range artifacts {
		l.artifacts[a.Key] = a
	}
	if units, err = provide(pf, configuration, units, opts.sub("providers"), l.providers); err != nil {
		return nil, err
	}
	for _, u := range units {
		l.units[u.Name] = u
	}
	l.collectShares(units)
	l.imageWhy = opts.key("image")
	if l.image = opts.str("image"); l.image == "" {
		l.image, l.imageWhy = deployunit.PrimaryRef(pf), "primary ref of "+pfmodel.SinksExtensionNS
	}
	if l.image == "" {
		return nil, fmt.Errorf("%s: compose needs an image, and org.projectfile.sinks composes no primary ref", deployNS)
	}
	services := make([]service, 0, len(units))
	for i, u := range units {
		services = append(services, opts.apply(l.unit(u), i, !pfmodel.IsCoordinates(u.Runs)))
	}
	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	n := networks{defaultName: opts.sub("default-network").str("name"), defaultExternal: opts.sub("default-network").flag("external", false)}
	if l.joined {
		n.external = l.network
	}
	n.why = opts.key("network")
	w := writer{on: opts.flag("provenance", true), opts: opts}
	genlog.Debug("compose: provenance comments", "configuration", configuration, "on", w.on)
	if project := opts.str("project"); project != "" {
		w.project, w.projectWhy = project, opts.key("project")
	}
	return w.write(pf, fileFor(configuration), services, l.volumes, l.secrets, n), nil
}

// routeOption reads the `public` option: Traefik labels unless it says `port`, nothing when `publish` is false.
func routeOption(opts options) string {
	route := routeTraefik
	switch {
	case !opts.flag("publish", true):
		route = routeNone
	case opts.str("public") == routePort:
		route = routePort
	}
	genlog.Debug("compose: public offer route", "route", route)
	return route
}

func (l *lowering) fail(format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf(format, args...))
}

// unit lowers one deploy unit into one compose service.
func (l *lowering) unit(u pfmodel.DeployUnit) service {
	at := l.at + u.Name
	s := service{name: u.Name, image: l.image, restart: "unless-stopped"}
	s.note("restart", "shape "+u.Shape+" ← "+l.field(u, "shape"))
	genlog.Debug("compose: lowering unit", "unit", u.Name, "runs", u.Runs, "shape", u.Shape, "size", u.Size)
	switch u.Shape {
	case "singleton", "scalable", "per-machine":
	case shapeOnce:
		s.restart = "no"
	default:
		l.fail("%s.shape: compose cannot run a %q unit yet", at, u.Shape)
	}
	doc, artifact, image, err := l.owner(u.Runs)
	if err != nil {
		l.fail("%s.runs: %v", at, err)
		return s
	}
	s.image = image
	s.note("image", l.imageSource(u))
	size, sizeWhy := u.Size, l.field(u, "size")
	if l.size != "" {
		size, sizeWhy = l.size, l.opts.key("size")
	}
	if size == "" {
		size, sizeWhy = deployunit.DefaultSize, "default size"
	}
	p, ok := deployunit.Presets[size]
	if !ok {
		l.fail("%s.size: compose knows no size class %q", at, size)
		p = deployunit.Presets[deployunit.DefaultSize]
	}
	s.cpus, s.memory = p.CPUs, mebibytes(p.MemoryMiB)
	s.tmpfs = []string{"/tmp:size=" + mebibytes(p.MemoryMiB/4), "/run/b19:size=" + mebibytes(p.MemoryMiB/8)}
	sized := "size " + size + " ← " + sizeWhy
	s.note("cpus", sized)
	s.note("memory", sized)
	s.note("tmpfs:"+s.tmpfs[0], "a quarter of the memory, "+sized)
	s.note("tmpfs:"+s.tmpfs[1], "an eighth of the memory, "+sized)
	s.note("cap_drop", "secure default")
	s.note("security_opt", "secure default")
	l.health(&s, doc, artifact.Key, u.Runs)
	l.trust(&s, at, u.Trust, l.field(u, "trust"))
	l.keeps(&s, at, u.Keeps, l.field(u, "keeps"))
	l.offers(&s, at, artifact, u.Offers, l.field(u, "offers"))
	l.settings(&s, at, artifact, u.Needs, l.field(u, "needs"), l.artifactKey(u.Runs, artifact.Key))
	l.env(&s, at, artifact, u)
	if len(u.Command) > 0 {
		genlog.Debug("compose: unit command", "unit", s.name, "command", u.Command)
		s.command = u.Command
		s.note("command", l.field(u, "command"))
	}
	if s.networkMode != "" && len(s.ports) > 0 {
		genlog.Info("compose: a host-network unit publishes its ports itself", "unit", s.name, "ports", s.ports)
	}
	s.idle = u.Implicit && len(u.Offers) == 0 && u.Shape != shapeOnce
	return s
}

// env adds the unit's plain environment variables after its settings, refusing one a setting already delivers.
func (l *lowering) env(s *service, at string, artifact pfmodel.Artifact, u pfmodel.DeployUnit) {
	if name := u.EnvClash(artifact); name != "" {
		l.fail("%s.env.%s: a setting of artifact %q already delivers it", at, name, artifact.Key)
		return
	}
	for _, name := range deployunit.SortedKeys(u.Env) {
		genlog.Debug("compose: unit env", "unit", s.name, "env", name)
		s.environment = append(s.environment, pair{name, u.Env[name]})
		s.note("environment:"+name, l.field(u, "env")+"."+name)
	}
}

// field is the key a unit's field was declared at, or the rule that supplied it.
func (l *lowering) field(u pfmodel.DeployUnit, name string) string {
	return deployunit.Origin(l.pf, l.config, u, name)
}

// imageSource names where a unit's image reference came from.
func (l *lowering) imageSource(u pfmodel.DeployUnit) string {
	if !pfmodel.IsCoordinates(u.Runs) {
		return l.imageWhy
	}
	runs := l.field(u, "runs")
	if key, ok := l.providers[u.Name]; ok {
		runs = key
	}
	return u.Runs + " ← " + runs
}

// artifactKey is the key an artifact is declared at: the project's own, an images entry, or the owner project's.
func (l *lowering) artifactKey(runs, key string) string {
	if !pfmodel.IsCoordinates(runs) {
		return pfmodel.ArtifactsExtensionNS + "." + key
	}
	f, _ := pfmodel.ResolveForeign(l.pf, runs)
	if f.Owner == nil {
		return pfmodel.ImagesNS + "." + f.Image + ".artifact"
	}
	return runs + " " + pfmodel.ArtifactsExtensionNS + "." + key
}

// owner is the document, artifact and image a unit runs: the project's own, or a foreign project's under its images entry.
func (l *lowering) owner(runs string) (*projectfile.Document, pfmodel.Artifact, string, error) {
	if !pfmodel.IsCoordinates(runs) {
		artifact, ok := l.artifacts[runs]
		genlog.Debug("compose: own artifact", "runs", runs, "found", ok)
		if !ok {
			return nil, artifact, "", fmt.Errorf("compose finds no artifact %q in org.projectfile.artifacts", runs)
		}
		return l.pf, artifact, l.image, nil
	}
	f, err := pfmodel.ResolveForeign(l.pf, runs)
	genlog.Debug("compose: foreign artifact", "runs", runs, "image", f.Image, "artifact", f.Artifact.Key, "err", err)
	return f.Owner, f.Artifact, "${" + f.Image + "}", err
}

// sharedSecrets maps each secret file the target unit reads to the consumer setting the need fills with it, matched by part.
func (l *lowering) sharedSecrets(target string, fills map[string]string) map[string]string {
	out := map[string]string{}
	u, ok := l.units[target]
	if !ok {
		return out
	}
	_, artifact, _, err := l.owner(u.Runs)
	if err != nil {
		return out
	}
	for part, setting := range fills {
		set, ok := artifact.Settings[part]
		genlog.Debug("compose: shared secret", "target", target, "part", part, "setting", setting, "found", ok, "secret", set.Secret)
		if ok && set.Secret && set.Env != "" {
			out[strings.ToLower(strings.ReplaceAll(set.Env, "_", "."))] = setting
		}
	}
	return out
}

// health lowers the artifact's combined check to a compose healthcheck and its stop-timeout to a stop grace period.
func (l *lowering) health(s *service, doc *projectfile.Document, artifact, runs string) {
	owner := ""
	if pfmodel.IsCoordinates(runs) {
		owner = runs + " "
	}
	check, err := pfmodel.Combined(doc, artifact)
	if err != nil {
		l.fail("%s: compose cannot read the combined check: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("compose: combined check", "artifact", artifact, "command", check)
	if len(check) > 0 {
		s.health = append([]string{"CMD"}, check...)
		s.note("healthcheck", owner+pfmodel.HealthOrigin(doc, artifact, "combined"))
	}
	grace, err := pfmodel.StopGrace(doc, artifact)
	if err != nil {
		l.fail("%s: compose cannot read stop-timeout: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("compose: stop grace", "artifact", artifact, "grace", grace)
	if grace > 0 {
		s.stopGrace = fmt.Sprintf("%ds", int(grace.Seconds()))
		s.note("stop_grace_period", fmt.Sprintf("%s%s plus %s", owner, pfmodel.HealthOrigin(doc, artifact, "stop-timeout"), pfmodel.StopGraceMargin))
	}
}

// trust grants each required power, failing on a word compose cannot grant.
func (l *lowering) trust(s *service, at string, t pfmodel.DeployTrust, from string) {
	for _, word := range t.Requires {
		grant, ok := powers[word]
		genlog.Debug("compose: trust power", "unit", s.name, "power", word, "known", ok)
		if !ok {
			l.fail("%s.trust.requires: compose cannot grant %q", at, word)
			continue
		}
		grant(s)
		why := "trust.requires " + word + " ← " + from
		for field, items := range map[string][]string{"cap_add": s.capAdd, "devices": s.devices, "volumes": s.volumes, "group_add": s.groupAdd, "security_opt": s.securityOpt, "sysctls": s.sysctls} {
			for _, item := range items {
				if _, noted := s.why[field+":"+item]; !noted {
					s.note(field+":"+item, why)
				}
			}
		}
		for field, set := range map[string]bool{"privileged": s.privileged, "network_mode": s.networkMode != "", "pid": s.pid != ""} {
			if _, noted := s.why[field]; set && !noted {
				s.note(field, why)
			}
		}
	}
}

// keeps lowers each kept path to a labelled named volume, or an anonymous one when disposable.
func (l *lowering) keeps(s *service, at string, keeps []pfmodel.DeployKeep, from string) {
	for _, k := range keeps {
		why := from + "." + k.Name
		genlog.Debug("compose: keep", "unit", s.name, "keep", k.Name, "at", k.At, "worth", k.Worth, "from", k.From)
		if k.From != "" {
			l.sharedKeep(s, at, k, why)
			continue
		}
		if k.Worth == "disposable" {
			s.volumes = append(s.volumes, k.At)
			s.note("volumes:"+k.At, why)
			continue
		}
		name := s.name + "-" + k.Name
		v := volume{name: name, why: why}
		if l.volumePrefix != "" {
			v.fixed = l.volumePrefix + "-" + name
		}
		genlog.Debug("compose: named volume", "unit", s.name, "volume", name, "fixed", v.fixed)
		if k.Worth != "" {
			v.labels = append(v.labels, pair{labelPrefix + "worth", k.Worth})
		}
		for _, key := range deployunit.SortedKeys(k.Backup) {
			v.labels = append(v.labels, pair{labelPrefix + "backup." + key, k.Backup[key]})
		}
		if len(v.labels) == 0 {
			l.fail("%s.keeps.%s: compose needs a worth or a backup norm", at, k.Name)
		}
		s.volumes = append(s.volumes, name+":"+k.At)
		s.note("volumes:"+name+":"+k.At, why)
		l.volumes = append(l.volumes, v)
	}
}

// sharedKeep mounts the named volume of another unit's keep, read-only when the keep says so.
func (l *lowering) sharedKeep(s *service, at string, k pfmodel.DeployKeep, why string) {
	owner, name, _ := strings.Cut(k.From, ".")
	u, ok := l.units[owner]
	var source pfmodel.DeployKeep
	for _, candidate := range u.Keeps {
		if candidate.Name == name {
			source = candidate
		}
	}
	genlog.Debug("compose: shared keep", "unit", s.name, "keep", k.Name, "from", k.From, "owner", ok, "source", source.Name, "worth", source.Worth)
	switch {
	case !ok || source.Name == "" || source.From != "":
		l.fail("%s.keeps.%s.from: compose finds no keep %q owned by a unit", at, k.Name, k.From)
		return
	case source.Worth == "disposable":
		l.fail("%s.keeps.%s.from: compose shares no disposable keep, %q lives in one container", at, k.Name, k.From)
		return
	}
	mount := owner + "-" + name + ":" + k.At
	if k.ReadOnly {
		mount += ":ro"
	}
	s.volumes = append(s.volumes, mount)
	s.note("volumes:"+mount, why+" from "+k.From)
}

// offers lowers each offer by audience: nothing for units, a loopback port for operators, Traefik or a port for everyone.
func (l *lowering) offers(s *service, at string, artifact pfmodel.Artifact, offers []pfmodel.DeployOffer, from string) {
	for _, o := range offers {
		field := at + ".offers." + o.Name
		why := from + "." + o.Name + ", to " + o.To
		port, ok := deployunit.NamedPort(artifact, o.Port)
		genlog.Debug("compose: offer", "unit", s.name, "offer", o.Name, "port", o.Port, "to", o.To, "at", o.At, "on", o.On, "route", l.route)
		if !ok {
			l.fail("%s.port: compose finds no port %q on artifact %q", field, o.Port, artifact.Key)
			continue
		}
		published := portMapping(port.Port, port)
		switch {
		case o.To == audienceUnit:
		case o.To == audienceOps && o.At != "":
			l.fail("%s.at: compose cannot restrict a public name to operators", field)
		case l.route == routeNone && slices.Contains([]string{audienceOps, audienceAll, audiencePeer}, o.To):
		case o.To == audienceOps:
			s.ports = append(s.ports, "127.0.0.1:"+published)
			s.note("ports:127.0.0.1:"+published, why)
		case o.To == audienceAll && o.At != "" && l.route == routeTraefik:
			s.labels = appendTraefik(s.labels, s.name+"-"+o.Name, o.At, port.Port)
			for _, p := range s.labels {
				if _, noted := s.why["labels:"+p.key]; !noted {
					s.note("labels:"+p.key, why)
				}
			}
			l.joinNetwork(s)
		case o.To == audienceAll, o.To == audiencePeer:
			s.ports = append(s.ports, portMapping(cmp.Or(o.On, port.Port), port))
			s.note("ports:"+portMapping(cmp.Or(o.On, port.Port), port), why)
		default:
			l.fail("%s.to: compose knows no audience %q", field, o.To)
		}
	}
}

// portMapping publishes a container port on a host port, its transport suffixed for UDP.
func portMapping(host int, port pfmodel.ArtifactPort) string {
	out := fmt.Sprintf("%d:%d", host, port.Port)
	if port.Protocol == "udp" {
		out += "/udp"
	}
	return out
}

// joinNetwork puts a routed service on the network Traefik shares, when the option names one.
func (l *lowering) joinNetwork(s *service) {
	genlog.Debug("compose: traefik network", "unit", s.name, "network", l.network, "joined", len(s.networks) > 0)
	if l.network == "" || len(s.networks) > 0 {
		return
	}
	l.joined = true
	s.networks = []string{"default", l.network}
	s.labels = append(s.labels, pair{"traefik.docker.network", l.network})
	s.note("networks:"+l.network, l.opts.key("network"))
	s.note("labels:traefik.docker.network", l.opts.key("network"))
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
func (l *lowering) settings(s *service, at string, artifact pfmodel.Artifact, needs []pfmodel.DeployNeed, from, key string) {
	literal := map[string]string{}
	// filled maps each setting a need fills to that need's key.
	filled := map[string]string{}
	shared := map[string]string{}
	mounted := map[string]bool{}
	l.shareIssuer(s, at, artifact, literal)
	for _, n := range needs {
		target, isUnit := strings.CutPrefix(n.Is, unitPrefix)
		genlog.Debug("compose: need", "unit", s.name, "need", n.Name, "is", n.Is, "fills", len(n.Fills))
		if n.Is == droppedNeed {
			for _, setting := range n.Fills {
				literal[setting] = droppedNeed
			}
			continue
		}
		l.protocol(at+".needs."+n.Name, n, literal)
		if address, ok := strings.CutPrefix(n.Is, addressPrefix); ok {
			l.address(at+".needs."+n.Name, address, n.Fills, literal)
			continue
		}
		if !isUnit {
			continue
		}
		s.dependsOn = append(s.dependsOn, pair{target, l.condition(target)})
		if setting, ok := n.Fills["host"]; ok {
			literal[setting] = target
		}
		if setting, ok := n.Fills["port"]; ok {
			l.unitPort(at+".needs."+n.Name+".fills.port", n, setting, literal)
		}
		if n.At != "" {
			l.shareClient(s, target, n, from)
		}
		for secret, setting := range l.sharedSecrets(target, n.Fills) {
			shared[setting] = secret
		}
		s.note("depends_on:"+target, from+"."+n.Name)
	}
	for _, n := range needs {
		for _, setting := range n.Fills {
			filled[setting] = cmp.Or(filled[setting], from+"."+n.Name)
		}
	}
	for _, name := range deployunit.SortedKeys(artifact.Settings) {
		set := artifact.Settings[name]
		value, known := literal[name]
		genlog.Debug("compose: setting", "unit", s.name, "setting", name, "env", set.Env, "secret", set.Secret, "known", known)
		switch {
		case value == droppedNeed:
		case set.Env == "":
			l.fail("%s: compose needs an env name for setting %q of artifact %q", at, name, artifact.Key)
		case known && set.Secret:
			l.fail("%s.needs: compose cannot write the known value %q into secret setting %q", at, value, name)
		case known:
			s.environment = append(s.environment, pair{set.Env, value})
			s.note("environment:"+set.Env, key+".settings."+name+", filled by "+filled[name])
		case set.Secret:
			secret := strings.ToLower(strings.ReplaceAll(set.Env, "_", "."))
			source, why := secret, key+".settings."+name
			if from, ok := shared[name]; ok {
				source, why = from, why+", shared by "+filled[name]
			}
			s.secrets = append(s.secrets, secretMount(source, secret))
			s.note("secrets:"+secretMount(source, secret), why)
			l.secrets[source] = cmp.Or(l.secrets[source], why)
			mounted[secret] = true
		default:
			s.environment = append(s.environment, pair{set.Env, ""})
			s.note("environment:"+set.Env, key+".settings."+name+", the operator's value")
		}
	}
	for _, secret := range artifact.Secrets {
		genlog.Debug("compose: required secret", "unit", s.name, "secret", secret, "mounted", mounted[secret])
		if !mounted[secret] {
			s.secrets = append(s.secrets, secret)
			s.note("secrets:"+secret, key+".secrets")
			l.secrets[secret] = cmp.Or(l.secrets[secret], key+".secrets")
		}
	}
}

// collectShares records, for each provider unit, the directories its consumers' needs require at a path, and their volumes.
func (l *lowering) collectShares(units []pfmodel.DeployUnit) {
	for _, u := range units {
		for _, n := range u.Needs {
			if n.At == "" || n.Is == droppedNeed {
				continue
			}
			at := l.at + u.Name + ".needs." + n.Name + ".at"
			target, isUnit := strings.CutPrefix(n.Is, unitPrefix)
			share := cmp.Or(n.Share, l.unitShare(target))
			genlog.Debug("compose: share reader", "unit", u.Name, "need", n.Name, "target", target, "unit-bound", isUnit, "shared", share != nil)
			switch {
			case !isUnit:
				l.fail("%s: compose mounts a shared directory only from a unit it runs, not from %q", at, n.Is)
				continue
			case share == nil:
				l.fail("%s: unit %q shares no directory", at, target)
				continue
			}
			issue := l.issue(target, *share)
			l.read[u.Name+"/"+n.Name] = issue
			if share.Clients == "" && len(issue.clients) > 0 {
				issue.clients = append(issue.clients, u.Name)
				continue
			}
			issue.clients = append(issue.clients, u.Name)
			name := shareVolume(target, *share, u.Name)
			v := volume{name: name, why: at, labels: []pair{{labelPrefix + "worth", "rebuildable"}}}
			if l.volumePrefix != "" {
				v.fixed = l.volumePrefix + "-" + name
			}
			l.volumes = append(l.volumes, v)
		}
	}
}

// issue is the record of one provider unit's share, created on first use.
func (l *lowering) issue(unit string, share pfmodel.Share) *shareIssue {
	for _, issue := range l.shares[unit] {
		if issue.share.Name == share.Name {
			return issue
		}
	}
	issue := &shareIssue{share: share}
	l.shares[unit] = append(l.shares[unit], issue)
	return issue
}

// unitShare is the first directory a unit's artifact shares, nil when it shares none.
func (l *lowering) unitShare(unit string) *pfmodel.Share {
	u, ok := l.units[unit]
	if !ok {
		return nil
	}
	_, artifact, _, err := l.owner(u.Runs)
	if err != nil || len(artifact.Shares) == 0 {
		return nil
	}
	return &artifact.Shares[0]
}

// shareVolume names the volume a provider writes a share to: one per consumer when the share names clients.
func shareVolume(provider string, share pfmodel.Share, consumer string) string {
	if share.Clients == "" {
		return provider + "-" + share.Name
	}
	return provider + "-" + share.Name + "-" + consumer
}

// shareIssuer lists each share's readers in its clients setting and mounts their volumes where the unit writes the directory.
func (l *lowering) shareIssuer(s *service, at string, artifact pfmodel.Artifact, literal map[string]string) {
	for _, issue := range l.shares[s.name] {
		genlog.Debug("compose: share writer", "unit", s.name, "share", issue.share.Name, "clients", issue.clients, "setting", issue.share.Clients)
		if issue.share.Clients == "" {
			mount := shareVolume(s.name, issue.share, "") + ":" + issue.share.At
			s.volumes = append(s.volumes, mount)
			s.note("volumes:"+mount, "share "+issue.share.Name)
			continue
		}
		if _, ok := artifact.Settings[issue.share.Clients]; !ok {
			l.fail("%s: artifact %q declares no setting %q for the clients of share %q", at, artifact.Key, issue.share.Clients, issue.share.Name)
			continue
		}
		literal[issue.share.Clients] = strings.Join(issue.clients, " ")
		for _, client := range issue.clients {
			mount := shareVolume(s.name, issue.share, client) + ":" + strings.ReplaceAll(issue.share.At, "{client}", client)
			s.volumes = append(s.volumes, mount)
			s.note("volumes:"+mount, "share "+issue.share.Name+" client "+client)
		}
	}
}

// shareClient mounts the directory a provider shares with this unit read-only where the need requires it.
func (l *lowering) shareClient(s *service, target string, n pfmodel.DeployNeed, from string) {
	issue := l.read[s.name+"/"+n.Name]
	if issue == nil {
		return
	}
	mount := shareVolume(target, issue.share, s.name) + ":" + n.At + ":ro"
	genlog.Debug("compose: share mount", "unit", s.name, "need", n.Name, "share", issue.share.Name, "at", n.At)
	s.volumes = append(s.volumes, mount)
	s.note("volumes:"+mount, from+"."+n.Name+".at")
}

// secretMount is the short form when the file keeps its name, else the long form mounting source under the consumer's own name.
func secretMount(source, target string) string {
	if source == target {
		return source
	}
	return "source: " + source + "\n        target: " + target
}

// protocol fills the setting a need names for its bound protocol, and refuses a url compose cannot compose.
func (l *lowering) protocol(at string, n pfmodel.DeployNeed, literal map[string]string) {
	if _, ok := n.Fills["url"]; ok && (strings.HasPrefix(n.Is, unitPrefix) || strings.HasPrefix(n.Is, addressPrefix)) {
		l.fail("%s.fills.url: compose cannot compose a url secret yet", at)
	}
	setting, ok := n.Fills["protocol"]
	genlog.Debug("compose: need protocol", "need", at, "setting", setting, "bound", n.Bound)
	switch {
	case !ok:
	case n.Bound == "" && (strings.HasPrefix(n.Is, unitPrefix) || strings.HasPrefix(n.Is, addressPrefix)):
		l.fail("%s.fills.protocol: compose cannot tell which protocol of %v the need was bound to", at, n.Speaks)
	case n.Bound != "":
		literal[setting] = n.ProtocolValue()
	}
}

// unitPort fills a port setting with the provider port the need was bound to, failing when no provider chose one.
func (l *lowering) unitPort(at string, n pfmodel.DeployNeed, setting string, literal map[string]string) {
	genlog.Debug("compose: need port", "need", at, "port", n.Port)
	if n.Port == 0 {
		l.fail("%s: compose cannot tell which port of %q the need dials", at, n.Is)
		return
	}
	literal[setting] = strconv.Itoa(n.Port)
}

// address fills the host and port parts of a need bound to a running server's `host[:port]`.
func (l *lowering) address(at, address string, fills, literal map[string]string) {
	host, port, hasPort := strings.Cut(address, ":")
	genlog.Debug("compose: need bound to an address", "need", at, "host", host, "port", port)
	if setting, ok := fills["host"]; ok {
		literal[setting] = host
	}
	setting, ok := fills["port"]
	switch {
	case ok && hasPort:
		literal[setting] = port
	case ok:
		l.fail("%s.fills.port: compose needs a port in the bound address %q", at, address)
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
	if doc, artifact, _, err := l.owner(u.Runs); err == nil {
		genlog.Debug("compose: dependency condition", "target", target, "owner-document", doc != nil)
		if doc == nil {
			return "service_healthy"
		}
		if check, _ := pfmodel.Combined(doc, artifact.Key); len(check) > 0 {
			return "service_healthy"
		}
	}
	return "service_started"
}

// provide adds a unit for every capability a provider meets and points each such need at it, or at the address a provider names.
func provide(pf *projectfile.Document, configuration string, units []pfmodel.DeployUnit, providers options, startedBy map[string]string) ([]pfmodel.DeployUnit, error) {
	own := map[string]bool{}
	for _, u := range units {
		own[u.Name] = true
	}
	started := map[string]string{}
	var added []pfmodel.DeployUnit
	for i := range units {
		needs := units[i].Needs[:0]
		for _, n := range units[i].Needs {
			key, coords := providerFor(n, providers)
			genlog.Debug("compose: provider", "configuration", configuration, "unit", units[i].Name, "need", n.Name, "is", n.Is, "speaks", n.Speaks, "key", key, "provider", coords, "optional", n.Optional)
			switch {
			case coords == "" && n.Optional:
				genlog.Info("compose: optional need left unbound, its settings stay unset", "unit", units[i].Name, "need", n.Name)
				n.Is = droppedNeed
			case coords == "":
			case !pfmodel.IsCoordinates(coords):
				n.Bound = boundProtocol(n, key, "")
				n.Is = addressPrefix + coords
			default:
				at := fmt.Sprintf("%s.%s.providers.%s", pfmodel.BridgeExtensionNS+"."+optionsKey, configuration, key)
				name, unit, err := startProvider(pf, &n, units[i].Name, key, coords, at)
				if err != nil {
					return nil, err
				}
				switch prior, seen := started[name]; {
				case own[name]:
					return nil, fmt.Errorf("%s: provider unit %q collides with the project's own unit of that name", at, name)
				case seen && prior != coords:
					return nil, fmt.Errorf("%s: provider unit %q already runs %s", at, name, prior)
				case !seen:
					started[name], startedBy[name] = coords, at
					added = append(added, unit)
				}
				n.Is = unitPrefix + name
			}
			needs = append(needs, n)
		}
		units[i].Needs = needs
	}
	return append(units, added...), nil
}

// providerFor is the providers key and binding for a need: its protocols in preference order, then its capability.
func providerFor(n pfmodel.DeployNeed, providers options) (string, string) {
	for _, key := range append(slices.Clone(n.Speaks), n.Is) {
		if coords := providers.str(key); coords != "" {
			return key, coords
		}
	}
	return "", ""
}

// startProvider binds a need to the provider at coords and returns the unit it starts, named after the provider's own name.
func startProvider(pf *projectfile.Document, n *pfmodel.DeployNeed, owner, key, coords, at string) (string, pfmodel.DeployUnit, error) {
	f, err := pfmodel.ResolveForeign(pf, coords)
	if err != nil {
		return "", pfmodel.DeployUnit{}, fmt.Errorf("%s: %w", at, err)
	}
	wanted := *n
	if slices.Contains(n.Speaks, key) {
		wanted.Speaks = []string{key}
	}
	// A need reading only a directory dials no port.
	dials := n.At == "" || len(n.Speaks) > 0 || len(n.Fills) > 0
	var port pfmodel.ArtifactPort
	fits := false
	if dials {
		port, fits = pfmodel.FittingPort(f.Artifact, wanted)
	}
	share := f.Artifact.Share(n.Is)
	genlog.Debug("compose: provider fit", "coordinates", coords, "need", n.Name, "dials", dials, "port", port.Port, "fits", fits, "at", n.At, "shared", share != nil)
	switch {
	case n.At != "" && share == nil:
		return "", pfmodel.DeployUnit{}, fmt.Errorf("%s: %s shares no %s directory for need %s.%s", at, coords, n.Is, owner, n.Name)
	case dials && !fits:
		return "", pfmodel.DeployUnit{}, fmt.Errorf("%s: %s provides no %s speaking %q for need %s.%s", at, coords, n.Is, strings.Join(wanted.Speaks, " or "), owner, n.Name)
	}
	n.Port = port.Port
	if n.At != "" {
		n.Share = share
	}
	n.Bound = boundProtocol(*n, key, port.Speaks)
	name := path.Base(coords)
	if n.Dedicated {
		name += "-" + n.Name
	}
	unit, err := pfmodel.ForeignDeployUnit(pf, name, coords)
	if err != nil {
		return "", pfmodel.DeployUnit{}, fmt.Errorf("%s: %w", at, err)
	}
	genlog.Debug("compose: provider bound", "need", n.Name, "unit", name, "port", n.Port, "protocol", n.Bound)
	return name, unit, nil
}

// boundProtocol is the protocol a binding settles on: the key when it is one the need speaks, the port's word, or the need's only one.
func boundProtocol(n pfmodel.DeployNeed, key, portSpeaks string) string {
	switch {
	case slices.Contains(n.Speaks, key):
		return key
	case portSpeaks != "":
		return portSpeaks
	case len(n.Speaks) == 1:
		return n.Speaks[0]
	}
	return ""
}

// mebibytes spells a MiB count the way compose reads it: whole GiB as `g`, else `m`.
func mebibytes(n int) string {
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%dg", n/1024)
	}
	return fmt.Sprintf("%dm", n)
}

// networks is the top-level networks block: a renamed or external default, and the joined Traefik network.
type networks struct {
	defaultName     string
	defaultExternal bool
	external        string
	why             string
}

// writer emits a compose file, heading each line with the source of its value when on.
type writer struct {
	b                   strings.Builder
	on                  bool
	opts                options
	project, projectWhy string
}

// line writes one line under its provenance comment, indented like it.
func (w *writer) line(text, why string) {
	if w.on && why != "" {
		w.b.WriteString(text[:len(text)-len(strings.TrimLeft(text, " "))] + "# " + why + "\n")
	}
	w.b.WriteString(text + "\n")
}

// write emits the compose file: doc start, REUSE header, banner, project name, services, volumes, secrets, networks.
func (w *writer) write(pf *projectfile.Document, filename string, services []service, volumes []volume, secrets map[string]string, n networks) []byte {
	w.b.WriteString(core.YAMLDocStart)
	w.b.WriteString(core.REUSEHeader(pf, core.StyleHash))
	fmt.Fprintf(&w.b, "# %s\n%s\n\n", core.Provenance(filename, "compose", deployNS), core.Marker)
	if w.project != "" {
		w.line("name: "+w.project, w.projectWhy)
	}
	w.b.WriteString("services:\n")
	for _, s := range services {
		w.service(s)
	}
	if len(volumes) > 0 {
		w.b.WriteString("volumes:\n")
		for _, v := range volumes {
			w.line("  "+v.name+":", v.why)
			if v.fixed != "" {
				w.line("    name: "+v.fixed, w.opts.key("volume-prefix"))
			}
			w.pairs("    labels:", "      ", v.labels, func(string) string { return v.why })
		}
	}
	if len(secrets) > 0 {
		w.b.WriteString("secrets:\n")
		for _, name := range deployunit.SortedKeys(secrets) {
			w.line("  "+name+":", secrets[name])
			w.line("    file: "+secretsDir+strings.ReplaceAll(name, ".", "/"), "written by m6e secrets-provision")
		}
	}
	w.networks(n)
	return []byte(w.b.String())
}

// networks emits the networks block only when the default is renamed or a Traefik network is joined.
func (w *writer) networks(n networks) {
	if n.defaultName == "" && n.external == "" {
		return
	}
	w.b.WriteString("networks:\n")
	switch {
	case n.defaultName == "":
		w.line("  default: {}", "")
	case n.defaultExternal:
		w.line("  default:", "")
		w.line("    name: "+n.defaultName, w.opts.sub("default-network").key("name"))
		w.line("    external: true", w.opts.sub("default-network").key("external"))
	default:
		w.line("  default:", "")
		w.line("    name: "+n.defaultName, w.opts.sub("default-network").key("name"))
	}
	if n.external != "" {
		w.line("  "+n.external+":", n.why)
		w.line("    external: true", n.why)
	}
}

func (w *writer) service(s service) {
	w.line("  "+s.name+":", "")
	w.line("    image: "+s.image, s.why["image"])
	if s.containerName != "" {
		w.line("    container_name: "+s.containerName, s.why["container_name"])
	}
	w.line(fmt.Sprintf("    restart: %q", s.restart), s.why["restart"])
	if !s.writable {
		w.line("    read_only: true", s.why["read_only"])
	}
	if s.privileged {
		w.line("    privileged: true", s.why["privileged"])
	}
	if s.networkMode != "" {
		w.line("    network_mode: "+s.networkMode, s.why["network_mode"])
	}
	if s.pid != "" {
		w.line("    pid: "+s.pid, s.why["pid"])
	}
	w.list("command", quoted(s.command), s)
	if !s.defaultCaps {
		w.line("    cap_drop: [ALL]", s.why["cap_drop"])
	}
	if len(s.securityOpt) == 0 {
		w.line("    security_opt: [no-new-privileges:true]", s.why["security_opt"])
	} else {
		w.b.WriteString("    security_opt:\n")
		if !s.defaultCaps {
			w.line("      - no-new-privileges:true", s.why["security_opt"])
		}
		for _, opt := range s.securityOpt {
			w.line("      - "+opt, s.why["security_opt:"+opt])
		}
	}
	w.list("cap_add", s.capAdd, s)
	w.list("sysctls", s.sysctls, s)
	w.list("devices", s.devices, s)
	w.list("group_add", s.groupAdd, s)
	w.list("tmpfs", s.tmpfs, s)
	w.b.WriteString("    deploy:\n      resources:\n        limits:\n")
	w.line(fmt.Sprintf("          cpus: %q", s.cpus), s.why["cpus"])
	w.line("          memory: "+s.memory, s.why["memory"])
	if len(s.health) > 0 {
		w.b.WriteString("    healthcheck:\n")
		w.line("      test: ["+strings.Join(quoted(s.health), ", ")+"]", s.why["healthcheck"])
	}
	if s.stopGrace != "" {
		w.line("    stop_grace_period: "+s.stopGrace, s.why["stop_grace_period"])
	}
	if len(s.dependsOn) > 0 {
		w.b.WriteString("    depends_on:\n")
		for _, d := range s.dependsOn {
			w.line("      "+d.key+":", s.why["depends_on:"+d.key])
			w.line("        condition: "+d.value, "")
		}
	}
	w.pairs("    environment:", "      ", s.environment, s.noted("environment:"))
	w.list("secrets", s.secrets, s)
	w.list("volumes", s.volumes, s)
	if s.networkMode == "" {
		w.list("ports", s.ports, s)
		w.list("networks", s.networks, s)
	}
	w.pairs("    labels:", "      ", s.labels, s.noted("labels:"))
}

// list emits a list field, each item with the source noted under `key:item`, ports quoted.
func (w *writer) list(key string, items []string, s service) {
	if len(items) == 0 {
		return
	}
	w.line("    "+key+":", s.why[key])
	for _, item := range items {
		text := item
		if key == "ports" {
			text = fmt.Sprintf("%q", item)
		}
		w.line("      - "+text, s.why[key+":"+item])
	}
}

// pairs emits a map block; an empty value is written bare so compose passes the operator's value through.
func (w *writer) pairs(head, indent string, pairs []pair, why func(string) string) {
	if len(pairs) == 0 {
		return
	}
	w.line(head, "")
	for _, p := range pairs {
		if p.value == "" {
			w.line(indent+p.key+":", why(p.key))
			continue
		}
		w.line(fmt.Sprintf("%s%s: %q", indent, p.key, p.value), why(p.key))
	}
}

func quoted(items []string) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = fmt.Sprintf("%q", item)
	}
	return out
}
