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
	"network-admin": func(s *service) { s.capAdd = append(s.capAdd, "NET_ADMIN") },
	"tun-device":    func(s *service) { s.devices = append(s.devices, "/dev/net/tun") },
}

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
	environment          []pair
	secrets, volumes     []string
	ports, networks      []string
	labels               []pair
	dependsOn            []pair
	writable             bool
	idle                 bool
}

type volume struct {
	name string
	// fixed is the engine-level name the `volume-prefix` option pins, empty to let compose prefix it with the project.
	fixed  string
	labels []pair
}

// lowering carries what every unit reads while it lowers.
type lowering struct {
	pf        *projectfile.Document
	at        string
	image     string
	route     string
	network   string
	size      string
	joined    bool
	units     map[string]pfmodel.DeployUnit
	artifacts map[string]pfmodel.Artifact
	volumes   []volume
	secrets   map[string]bool
	// volumePrefix pins every named volume to `<prefix>-<name>`, empty for compose's project prefix.
	volumePrefix string
	errs         []error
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
	l := &lowering{pf: pf, at: labelPrefix + configuration + ".", route: routeOption(opts), network: opts.str("network"), size: opts.str("size"), units: map[string]pfmodel.DeployUnit{}, artifacts: map[string]pfmodel.Artifact{}, secrets: map[string]bool{}, volumePrefix: opts.str("volume-prefix")}
	for _, a := range artifacts {
		l.artifacts[a.Key] = a
	}
	if units, err = provide(pf, configuration, units, opts.sub("providers")); err != nil {
		return nil, err
	}
	for _, u := range units {
		l.units[u.Name] = u
	}
	if l.image = opts.str("image"); l.image == "" {
		l.image = deployunit.PrimaryRef(pf)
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
	return write(pf, fileFor(configuration), opts.str("project"), services, l.volumes, l.secrets, n), nil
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
	genlog.Debug("compose: lowering unit", "unit", u.Name, "runs", u.Runs, "shape", u.Shape, "size", u.Size)
	switch u.Shape {
	case "singleton", "scalable":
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
	size := u.Size
	if l.size != "" {
		size = l.size
	}
	if size == "" {
		size = deployunit.DefaultSize
	}
	p, ok := deployunit.Presets[size]
	if !ok {
		l.fail("%s.size: compose knows no size class %q", at, size)
		p = deployunit.Presets[deployunit.DefaultSize]
	}
	s.cpus, s.memory = p.CPUs, mebibytes(p.MemoryMiB)
	s.tmpfs = []string{"/tmp:size=" + mebibytes(p.MemoryMiB/4), "/run/b19:size=" + mebibytes(p.MemoryMiB/8)}
	l.health(&s, doc, artifact.Key)
	l.trust(&s, at, u.Trust)
	l.keeps(&s, at, u.Keeps)
	l.offers(&s, at, artifact, u.Offers)
	l.settings(&s, at, artifact, u.Needs)
	l.env(&s, at, artifact, u)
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
	}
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
func (l *lowering) health(s *service, doc *projectfile.Document, artifact string) {
	check, err := pfmodel.Combined(doc, artifact)
	if err != nil {
		l.fail("%s: compose cannot read the combined check: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("compose: combined check", "artifact", artifact, "command", check)
	if len(check) > 0 {
		s.health = append([]string{"CMD"}, check...)
	}
	grace, err := pfmodel.StopGrace(doc, artifact)
	if err != nil {
		l.fail("%s: compose cannot read stop-timeout: %v", pfmodel.HealthExtensionNS, err)
	}
	genlog.Debug("compose: stop grace", "artifact", artifact, "grace", grace)
	if grace > 0 {
		s.stopGrace = fmt.Sprintf("%ds", int(grace.Seconds()))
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
		l.volumes = append(l.volumes, v)
	}
}

// offers lowers each offer by audience: nothing for units, a loopback port for operators, Traefik or a port for everyone.
func (l *lowering) offers(s *service, at string, artifact pfmodel.Artifact, offers []pfmodel.DeployOffer) {
	for _, o := range offers {
		field := at + ".offers." + o.Name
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
		case o.To == audienceAll && o.At != "" && l.route == routeTraefik:
			s.labels = appendTraefik(s.labels, s.name+"-"+o.Name, o.At, port.Port)
			l.joinNetwork(s)
		case o.To == audienceAll, o.To == audiencePeer:
			s.ports = append(s.ports, portMapping(cmp.Or(o.On, port.Port), port))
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
	shared := map[string]string{}
	mounted := map[string]bool{}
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
		for secret, setting := range l.sharedSecrets(target, n.Fills) {
			shared[setting] = secret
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
		case set.Secret:
			secret := strings.ToLower(strings.ReplaceAll(set.Env, "_", "."))
			source := secret
			if from, ok := shared[name]; ok {
				source = from
			}
			s.secrets = append(s.secrets, secretMount(source, secret))
			l.secrets[source] = true
			mounted[secret] = true
		default:
			s.environment = append(s.environment, pair{set.Env, ""})
		}
	}
	for _, secret := range artifact.Secrets {
		genlog.Debug("compose: required secret", "unit", s.name, "secret", secret, "mounted", mounted[secret])
		if !mounted[secret] {
			s.secrets = append(s.secrets, secret)
			l.secrets[secret] = true
		}
	}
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
func provide(pf *projectfile.Document, configuration string, units []pfmodel.DeployUnit, providers options) ([]pfmodel.DeployUnit, error) {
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
					started[name] = coords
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
	port, fits := pfmodel.FittingPort(f.Artifact, wanted)
	if !fits {
		return "", pfmodel.DeployUnit{}, fmt.Errorf("%s: %s provides no %s speaking %q for need %s.%s", at, coords, n.Is, strings.Join(wanted.Speaks, " or "), owner, n.Name)
	}
	n.Port = port.Port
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
}

// write emits the compose file: doc start, REUSE header, banner, project name, services, volumes, secrets, networks.
func write(pf *projectfile.Document, filename, project string, services []service, volumes []volume, secrets map[string]bool, n networks) []byte {
	var b strings.Builder
	b.WriteString(core.YAMLDocStart)
	b.WriteString(core.REUSEHeader(pf, core.StyleHash))
	fmt.Fprintf(&b, "# %s\n%s\n\n", core.Provenance(filename, "compose", deployNS), core.Marker)
	if project != "" {
		fmt.Fprintf(&b, "name: %s\n", project)
	}
	b.WriteString("services:\n")
	for _, s := range services {
		writeService(&b, s)
	}
	if len(volumes) > 0 {
		b.WriteString("volumes:\n")
		for _, v := range volumes {
			fmt.Fprintf(&b, "  %s:\n", v.name)
			if v.fixed != "" {
				fmt.Fprintf(&b, "    name: %s\n", v.fixed)
			}
			writePairs(&b, "    labels:\n", "      ", v.labels)
		}
	}
	if len(secrets) > 0 {
		b.WriteString("secrets:\n")
		for _, name := range deployunit.SortedKeys(secrets) {
			fmt.Fprintf(&b, "  %s:\n    file: %s%s\n", name, secretsDir, strings.ReplaceAll(name, ".", "/"))
		}
	}
	writeNetworks(&b, n)
	return []byte(b.String())
}

// writeNetworks emits the networks block only when the default is renamed or a Traefik network is joined.
func writeNetworks(b *strings.Builder, n networks) {
	if n.defaultName == "" && n.external == "" {
		return
	}
	b.WriteString("networks:\n  default:")
	switch {
	case n.defaultName == "":
		b.WriteString(" {}\n")
	case n.defaultExternal:
		fmt.Fprintf(b, "\n    name: %s\n    external: true\n", n.defaultName)
	default:
		fmt.Fprintf(b, "\n    name: %s\n", n.defaultName)
	}
	if n.external != "" {
		fmt.Fprintf(b, "  %s:\n    external: true\n", n.external)
	}
}

func writeService(b *strings.Builder, s service) {
	fmt.Fprintf(b, "  %s:\n    image: %s\n", s.name, s.image)
	if s.containerName != "" {
		fmt.Fprintf(b, "    container_name: %s\n", s.containerName)
	}
	fmt.Fprintf(b, "    restart: %q\n", s.restart)
	if !s.writable {
		b.WriteString("    read_only: true\n")
	}
	writeList(b, "command", quoted(s.command))
	b.WriteString("    cap_drop: [ALL]\n    security_opt: [no-new-privileges:true]\n")
	writeList(b, "cap_add", s.capAdd)
	writeList(b, "devices", s.devices)
	writeList(b, "tmpfs", s.tmpfs)
	fmt.Fprintf(b, "    deploy:\n      resources:\n        limits:\n          cpus: %q\n          memory: %s\n", s.cpus, s.memory)
	if len(s.health) > 0 {
		fmt.Fprintf(b, "    healthcheck:\n      test: [%s]\n", strings.Join(quoted(s.health), ", "))
	}
	if s.stopGrace != "" {
		fmt.Fprintf(b, "    stop_grace_period: %s\n", s.stopGrace)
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
	writeList(b, "networks", s.networks)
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
