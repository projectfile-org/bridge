// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package compose

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/bridge/core"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	keyProtocol = "protocol"
	keyArtifact = "artifact"
	keyProvides = "provides"
	keyUnit     = "unit"
	capEngine   = "container-engine"
	capNetDB    = "i2p-netdb"
	needNetDB   = "netdb"
	unitDB      = "unit:db"
	protoMySQL  = "mysql"
)

const (
	keyCompose  = "compose"
	keyCommand  = "command"
	testImage   = "registry.test/o/app:latest"
	keyShape    = "shape"
	keyRuns     = "runs"
	keyOffers   = "offers"
	keyNeeds    = "needs"
	artApp      = "app"
	unitWeb     = "web"
	portHTTP    = "http"
	keyPort     = "port"
	offerSite   = "site"
	keyHost     = "host"
	keyWorth    = "worth"
	keyReadOnly = "read-only"
	worthGone   = "disposable"
	worthRedo   = "rebuildable"
	trustInside = "internal"
	keepStatic  = "static"
	domainExpr  = "${domain}"
	testConfig  = "example"
	unitWorker  = "worker"
	keyName     = "name"
	keySize     = "size"
	offerAdmin  = "admin"
	netEdge     = "edge"
	keyPublic   = "public"
	keyNetwork  = "network"
	keyEnv      = "env"
	keyKeeps    = "keeps"
	keyFills    = "fills"
	capDatabase = "relational-database"
	needStore   = "store"
	keySpeaks   = "speaks"
	keyPassword = "password"
	keyProvider = "providers"
	protoPG     = "postgresql"
	keyPorts    = "ports"
	keyImage    = "image"
	keyRequires = "requires"
	keyTrust    = "trust"
	keySettings = "settings"
	keyCoords   = "coordinates"
	shapeSolo   = "singleton"
	protoDocker = "docker"
)

// doc builds a document with one `app` artifact (an http port, a udp port, two settings), the given units and extras.
func doc(units map[string]any, extra map[string]any) *projectfile.Document {
	exts := map[string]any{
		pfmodel.SinksExtensionNS: map[string]any{"r": map[string]any{"ref": "registry.test/${path}:${tag}", "role": "primary"}},
		pfmodel.ImageExtensionNS: map[string]any{"path": "o/app", "tag": "latest"},
		pfmodel.ArtifactsExtensionNS: map[string]any{artApp: map[string]any{
			"kind": "service",
			keyPorts: []any{
				map[string]any{keyPort: 8080, keyName: portHTTP, keyProtocol: "tcp", keySpeaks: portHTTP},
				map[string]any{keyPort: 51820, keyName: "wg", keyProtocol: "udp"},
			},
			"settings": map[string]any{
				keyPassword: map[string]any{keyEnv: "APP_DB_PASSWORD", "secret": true},
				keyHost:     map[string]any{keyEnv: "APP_DB_HOST"},
			},
		}},
		pfmodel.DeployExtensionNS: map[string]any{pfmodel.DeployDefault: units, testConfig: nil},
		pfmodel.HealthExtensionNS: map[string]any{"combined": map[string]any{keyCommand: []any{"healthcheck.d"}}},
	}
	for k, v := range extra {
		exts[k] = v
	}
	return &projectfile.Document{Identity: projectfile.Identity{Name: artApp}, Extensions: exts}
}

func unit(fields map[string]any) map[string]any {
	out := map[string]any{keyRuns: artApp, keyShape: "singleton"}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

func renderString(t *testing.T, pf *projectfile.Document) string {
	t.Helper()
	body, err := render(pf, testConfig)
	require.NoError(t, err)
	return plain(string(body))
}

// sourceLine matches one provenance comment line above a generated line.
var sourceLine = regexp.MustCompile(`(?m)^ *# .*\n`)

// plain drops the provenance comments below the banner, so a case pins the compose shape alone.
func plain(body string) string {
	head, rest, ok := strings.Cut(body, core.Marker)
	if !ok {
		return body
	}
	return head + core.Marker + sourceLine.ReplaceAllString(rest, "")
}

// sourced is a generated line under its provenance comment, both at indent.
func sourced(indent, line, why string) string {
	return indent + "# " + why + "\n" + indent + line + "\n"
}

func TestRenderNoDeployIsNothing(t *testing.T) {
	pf := doc(nil, nil)
	delete(pf.Extensions, pfmodel.DeployExtensionNS)
	body, err := render(pf, testConfig)
	require.NoError(t, err)
	assert.Nil(t, body)
}

func TestRenderHardenedDefaults(t *testing.T) {
	body := renderString(t, doc(map[string]any{unitWeb: unit(nil)}, nil))
	assert.Contains(t, body, core.Marker)
	assert.Contains(t, body, "  web:\n    image: "+testImage+"\n")
	for _, want := range []string{"read_only: true", "cap_drop: [ALL]", "no-new-privileges:true", `restart: "unless-stopped"`, `test: ["CMD", "healthcheck.d"]`} {
		assert.Contains(t, body, want)
	}
	assert.Contains(t, body, "cpus: \"1.0\"\n          memory: 1g", "an absent size is the small class")
	assert.Contains(t, body, "- /tmp:size=256m\n      - /run/b19:size=128m")
}

func TestRenderSizeEdges(t *testing.T) {
	nano := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keySize: "nano"})}, nil))
	assert.Contains(t, nano, "cpus: \"0.25\"\n          memory: 128m")
	assert.Contains(t, nano, "- /tmp:size=32m\n      - /run/b19:size=16m")
	huge := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keySize: "2xlarge"})}, nil))
	assert.Contains(t, huge, "cpus: \"8.0\"\n          memory: 16g")
}

func TestMebibytesEdges(t *testing.T) {
	assert.Equal(t, "1023m", mebibytes(1023))
	assert.Equal(t, "1g", mebibytes(1024))
	assert.Equal(t, "1536m", mebibytes(1536))
	assert.Equal(t, "2g", mebibytes(2048))
}

func TestRenderShapes(t *testing.T) {
	once := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyShape: "once"})}, nil))
	assert.Contains(t, once, `restart: "no"`)
	machine := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyShape: "per-machine"})}, nil))
	assert.Contains(t, machine, `restart: "unless-stopped"`, "a compose file runs on one machine, so per-machine is one container there")
	_, err := render(doc(map[string]any{unitWeb: unit(map[string]any{keyShape: "scheduled", "every": "P1D"})}, nil), testConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "org.projectfile.deploy.example.web.shape: compose cannot run a \"scheduled\" unit")
}

func TestRenderOffersByAudience(t *testing.T) {
	offers := map[string]any{
		offerSite:  map[string]any{keyPort: portHTTP, "to": audienceAll, "at": "${public-domain}"},
		offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps},
		"tunnel":   map[string]any{keyPort: "wg", "to": "peers"},
		"private":  map[string]any{keyPort: portHTTP, "to": "units"},
	}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers})}, nil))
	assert.Contains(t, body, `- "127.0.0.1:8080:8080"`)
	assert.Contains(t, body, `- "51820:51820/udp"`)
	assert.NotContains(t, body, `- "8080:8080"`, "a units-only or routed offer publishes no port")
	assert.Contains(t, body, "traefik.http.routers.web-site.rule: \"Host(`${PUBLIC_DOMAIN:?PUBLIC_DOMAIN is required}`)\"")
	assert.Contains(t, body, `traefik.http.services.web-site.loadbalancer.server.port: "8080"`)
	pf := doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers})}, nil)
	assert.NotRegexp(t, `(?m)^ *#.*\$\{`, commented(t, pf), "a provenance comment carries no variable a compose linter would read")
}

func TestRenderPublicPortOn(t *testing.T) {
	offers := map[string]any{"tunnel": map[string]any{keyPort: "wg", "to": "peers", "on": 443}, offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps}}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers})}, nil))
	assert.Contains(t, body, `- "443:51820/udp"`, "the world dials on, the container keeps its own port")
	assert.Contains(t, body, `- "127.0.0.1:8080:8080"`, "an operator port keeps its own number")
}

func TestRenderPublicRoutePortOption(t *testing.T) {
	offers := map[string]any{offerSite: map[string]any{keyPort: portHTTP, "to": audienceAll, "at": domainExpr}}
	option := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{keyPublic: routePort}}}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers})}, option))
	assert.Contains(t, body, `- "8080:8080"`)
	assert.NotContains(t, body, "traefik.")
}

func TestRenderRefusesOperatorPublicName(t *testing.T) {
	offers := map[string]any{offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps, "at": domainExpr}}
	_, err := render(doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers})}, nil), testConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "org.projectfile.deploy.example.web.offers.admin.at: compose cannot restrict")
}

func TestRenderKeeps(t *testing.T) {
	keeps := map[string]any{
		"db":      map[string]any{"at": "/app/db", keyWorth: "irreplaceable"},
		"scratch": map[string]any{"at": "/app/scratch", keyWorth: worthGone},
		"logs":    map[string]any{"at": "/app/logs", "backup": map[string]any{"lose-at-most": "P1D", "keep": "P30D", "elsewhere": true}},
	}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyKeeps: keeps})}, nil))
	assert.Contains(t, body, "- web-db:/app/db\n      - web-logs:/app/logs\n      - /app/scratch\n")
	assert.Contains(t, body, "  web-db:\n    labels:\n      org.projectfile.deploy.worth: \"irreplaceable\"\n")
	assert.Contains(t, body, "org.projectfile.deploy.backup.elsewhere: \"true\"\n      org.projectfile.deploy.backup.keep: \"P30D\"\n      org.projectfile.deploy.backup.lose-at-most: \"P1D\"")
	assert.NotContains(t, body, "web-scratch")
}

func TestRenderSettingsAndUnitNeeds(t *testing.T) {
	units := map[string]any{
		"db":    unit(nil),
		"setup": unit(map[string]any{keyShape: "once"}),
		unitWeb: unit(map[string]any{keyNeeds: map[string]any{
			needStore: map[string]any{"is": unitDB, keyFills: map[string]any{keyHost: keyHost}},
			"migrate": "unit:setup",
		}}),
	}
	body := renderString(t, doc(units, nil))
	assert.Contains(t, body, "depends_on:\n      setup:\n        condition: service_completed_successfully\n      db:\n        condition: service_healthy\n")
	assert.Contains(t, body, "environment:\n      APP_DB_HOST: \"db\"\n    secrets:\n      - app.db.password\n")
	assert.Contains(t, body, "secrets:\n  app.db.password:\n    file: ../.secrets/app/db/password\n")
	assert.Contains(t, body, "  db:\n", "the operator's environment passes through bare on units no need fills")
	assert.Contains(t, body, "      APP_DB_HOST:\n")
}

func TestRenderRefusesKnownValueIntoSecret(t *testing.T) {
	units := map[string]any{
		"db":    unit(nil),
		unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: map[string]any{"is": unitDB, keyFills: map[string]any{keyHost: keyPassword}}}}),
	}
	_, err := render(doc(units, nil), testConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "org.projectfile.deploy.example.web.needs: compose cannot write the known value")
}

func TestRenderTrust(t *testing.T) {
	trust := map[string]any{"is": "exposed", keyRequires: []any{"network-admin", "tun-device"}}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyTrust: trust})}, nil))
	assert.Contains(t, body, "cap_add:\n      - NET_ADMIN\n    devices:\n      - /dev/net/tun\n")
	bad := map[string]any{"is": trustInside, keyRequires: []any{"raw-disk"}}
	_, err := render(doc(map[string]any{unitWeb: unit(map[string]any{keyTrust: bad})}, nil), testConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `org.projectfile.deploy.example.web.trust.requires: compose cannot grant "raw-disk"`)
}

func TestRenderNeedsAnImage(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil)}, nil)
	delete(pf.Extensions, pfmodel.SinksExtensionNS)
	delete(pf.Extensions, pfmodel.ImageExtensionNS)
	_, err := render(pf, testConfig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compose needs an image")
}

// TestRenderPassesComposeConfig runs `docker compose config` on a full render when docker is present.
func TestRenderPassesComposeConfig(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skipf("docker not on PATH: %v", err)
	}
	offers := map[string]any{offerSite: map[string]any{keyPort: portHTTP, "to": audienceAll, "at": domainExpr}}
	keeps := map[string]any{"db": map[string]any{"at": "/app/db", keyWorth: worthRedo}}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers, keyKeeps: keeps})}, nil))
	dir := t.TempDir()
	file := filepath.Join(dir, "example.yaml")
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	cmd := exec.Command("docker", "compose", "--project-directory", dir, "--file", file, "config", "--quiet")
	cmd.Env = append(os.Environ(), "DOMAIN=example.test")
	out, err := cmd.CombinedOutput()
	if err != nil && strings.Contains(string(out), "is not a docker command") {
		t.Skipf("docker compose plugin missing: %s", out)
	}
	assert.NoError(t, err, string(out))
}

func TestRenderStopGrace(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil)}, nil)
	assert.NotContains(t, renderString(t, pf), "stop_grace_period", "no timeout leaves the runtime default")
	pf.Extensions[pfmodel.HealthExtensionNS].(map[string]any)["stop-timeout"] = "PT20S"
	assert.Contains(t, renderString(t, pf), "    stop_grace_period: 30s\n")
}

func TestRenderTraefikNetworkOption(t *testing.T) {
	offers := map[string]any{offerSite: map[string]any{keyPort: portHTTP, "to": audienceAll, "at": domainExpr}, "api": map[string]any{keyPort: portHTTP, "to": audienceAll, "at": "api.example.org"}}
	units := map[string]any{unitWeb: unit(map[string]any{keyOffers: offers}), unitWorker: unit(nil)}
	plain := renderString(t, doc(units, nil))
	assert.NotContains(t, plain, "networks:", "no option leaves the default network alone")
	option := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{keyNetwork: netEdge}}}
	body := renderString(t, doc(units, option))
	assert.Equal(t, 1, strings.Count(body, "    networks:\n      - default\n      - edge\n"), "only the routed unit joins, once for two routes")
	assert.Equal(t, 1, strings.Count(body, "traefik.docker.network"))
	assert.Contains(t, body, "networks:\n  default: {}\n  edge:\n    external: true\n")
	ported := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{keyNetwork: netEdge, keyPublic: routePort}}}
	assert.NotContains(t, renderString(t, doc(units, ported)), "networks:", "a published port routes no Traefik network")
}

func TestRenderOneFilePerConfiguration(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil), unitWorker: unit(nil)}, nil)
	pf.Extensions[pfmodel.DeployExtensionNS].(map[string]any)["ci"] = map[string]any{unitWorker: nil}
	files, err := renderAll(pf)
	require.NoError(t, err)
	require.Len(t, files, 2, "default renders nothing of its own")
	assert.Contains(t, string(files[".compose/example.yaml"]), "  worker:\n")
	assert.NotContains(t, string(files[".compose/ci.yaml"]), "  worker:\n", "null deletes the unit")
	assert.Contains(t, string(files[".compose/ci.yaml"]), "# .compose/ci.yaml — generated by `pf-bridge compose` from org.projectfile.deploy. DO NOT EDIT: regenerate it instead.\n")
}

func TestRenderNamesTheConfigurationThatFails(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil)}, nil)
	pf.Extensions[pfmodel.DeployExtensionNS].(map[string]any)["ci"] = map[string]any{unitWeb: map[string]any{keyShape: "scheduled"}}
	_, err := renderAll(pf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `org.projectfile.deploy.ci.web.shape: compose cannot run a "scheduled" unit`)
	assert.NotContains(t, err.Error(), "deploy.example.")
}

func TestRenderWithoutCombinedLeavesTheImageCheck(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil), "db": unit(nil)}, nil)
	pf.Extensions[pfmodel.HealthExtensionNS] = map[string]any{"readiness": map[string]any{keyCommand: []any{"readycheck.d"}}}
	assert.NotContains(t, renderString(t, pf), "healthcheck:", "readiness never stands in for the single compose signal")
}

func TestBridgeRetiresOnlyGeneratedFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, root), 0o750))
	for name, body := range map[string]string{"old.yaml": core.Marker + "\n", "dev.yaml": "services: {}\n", "example.yaml": core.Marker + "\n", "notes.md": core.Marker + "\n"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, root, name), []byte(body), 0o600))
	}
	out, err := Bridge{}.Render(doc(map[string]any{unitWeb: unit(nil)}, nil), core.Options{Dir: dir})
	require.NoError(t, err)
	assert.Contains(t, out.Files, ".compose/example.yaml")
	assert.Equal(t, map[string][]byte{".compose/old.yaml": nil}, out.Remove)
}

// devOptions is the shape the m6e/b19 trait declares for its dev configuration.
func devOptions() map[string]any {
	return map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{
		keyNetwork: netEdge,
		"dev": map[string]any{
			"project":         "${M6E_COMPOSE_PROJECT_NAME}",
			keyImage:          "${M6E_IMAGE_FULLNAME}",
			"container-name":  "${M6E_CONTAINER_INSTANCE}",
			"default-network": map[string]any{keyName: "${M6E_NETWORK}", "external": true},
			"environment":     []any{"LANG", "B19_VERBOSITY=debug"},
			"labels":          map[string]any{"com.docker.compose.watch": true},
			"volumes":         []any{"/etc/localtime:/etc/localtime:ro"},
			keyCommand:        []any{"sleep", "infinity"},
			"publish":         false,
			keySize:           "xlarge",
		},
	}}}
}

func TestRenderOptionsOnlyConfigurationRendersDefault(t *testing.T) {
	files, err := renderAll(doc(map[string]any{unitWeb: unit(nil)}, devOptions()))
	require.NoError(t, err)
	assert.Contains(t, files, ".compose/dev.yaml", "a configuration named only in the options renders as default")
	assert.Contains(t, files, ".compose/example.yaml")
	assert.NotContains(t, files, ".compose/network.yaml", "a scalar option is never a configuration")
}

func TestRenderConfigurationOptions(t *testing.T) {
	offers := map[string]any{offerSite: map[string]any{keyPort: portHTTP, "to": audienceAll, "at": domainExpr}, offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps}}
	units := map[string]any{unitWeb: unit(map[string]any{keyOffers: offers}), unitWorker: unit(nil)}
	body, err := render(doc(units, devOptions()), "dev")
	require.NoError(t, err)
	got := plain(string(body))
	assert.Contains(t, got, "\nname: ${M6E_COMPOSE_PROJECT_NAME}\nservices:\n")
	assert.Contains(t, got, "  web:\n    image: ${M6E_IMAGE_FULLNAME}\n    container_name: ${M6E_CONTAINER_INSTANCE}\n")
	assert.Contains(t, got, "    container_name: ${M6E_CONTAINER_INSTANCE}-worker\n", "a second unit gets a suffixed name")
	assert.Contains(t, got, "      LANG:\n      B19_VERBOSITY: \"debug\"\n")
	assert.Contains(t, got, "      com.docker.compose.watch: \"true\"\n")
	assert.Contains(t, got, "      - /etc/localtime:/etc/localtime:ro\n")
	assert.Equal(t, 2, strings.Count(got, "    command:\n      - \"sleep\"\n      - \"infinity\"\n"), "the command option runs in every unit")
	assert.Contains(t, got, "networks:\n  default:\n    name: ${M6E_NETWORK}\n    external: true\n")
	assert.NotContains(t, got, "ports:", "publish false publishes no port")
	assert.Equal(t, 2, strings.Count(got, "cpus: \"4.0\"\n          memory: 8g"), "the size option sizes every unit")
	assert.NotContains(t, got, "traefik.", "publish false routes nothing")
	plain := renderString(t, doc(units, devOptions()))
	assert.NotContains(t, plain, "container_name", "another configuration's options stay its own")
	assert.NotContains(t, plain, "command:", "a configuration with no command option keeps the image's own")
	assert.Contains(t, plain, "traefik.docker.network: \"edge\"", "a shared scalar option still reaches every configuration")
}

func TestRenderOwnOptionBeatsShared(t *testing.T) {
	offers := map[string]any{offerSite: map[string]any{keyPort: portHTTP, "to": audienceAll, "at": domainExpr}}
	option := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{
		keyPublic: routePort, testConfig: map[string]any{keyPublic: "traefik", "default-network": map[string]any{keyName: "ci-net"}},
	}}}
	body := renderString(t, doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers})}, option))
	assert.Contains(t, body, "traefik.enable")
	assert.Contains(t, body, "networks:\n  default:\n    name: ci-net\n", "a renamed default is created, not external")
	assert.NotContains(t, body, "external: true")
}

func TestRenderReadOnlyOption(t *testing.T) {
	units := map[string]any{unitWeb: unit(nil)}
	writable := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{"dev": map[string]any{keyReadOnly: false}}}}
	dev, err := render(doc(units, writable), "dev")
	require.NoError(t, err)
	assert.NotContains(t, string(dev), "read_only", "read-only false leaves the root writable")
	assert.Contains(t, string(dev), "cap_drop: [ALL]", "a writable root keeps the rest of the hardening")
	assert.Contains(t, renderString(t, doc(units, writable)), "    read_only: true\n", "another configuration stays read-only")
}

const (
	dbCoords = "me.dbuho.o9s/postgresql"
	dbOwner  = `identity: {namespace: me.dbuho.o9s, name: postgresql}
org.projectfile.artifacts:
  postgresql: {kind: service, ports: [{name: sql, port: 5432}]}
org.projectfile.health:
  combined: {command: [pg-ready]}
org.projectfile.deploy:
  default:
    database: {runs: postgresql, shape: singleton, size: medium, keeps: {data: {at: /app/data/db, worth: irreplaceable}}}
`
)

// typedOwner declares what its port speaks and provides, and the password secret it reads.
const typedOwner = `identity: {namespace: me.dbuho.o9s, name: postgresql}
org.projectfile.artifacts:
  postgresql:
    kind: service
    ports: [{name: sql, port: 5432, speaks: postgresql, provides: [relational-database]}]
    settings: {password: {env: O9S_POSTGRESQL_PASSWORD, secret: true}}
org.projectfile.deploy:
  default:
    database: {runs: postgresql, shape: singleton}
`

// foreignDoc serves the postgres owner and declares it as the O9S_POSTGRESQL_IMAGE entry.
func foreignDoc(t *testing.T, units map[string]any, options map[string]any) *projectfile.Document {
	t.Helper()
	return ownerDoc(t, dbOwner, units, options)
}

// ownerDoc serves owner as the O9S_POSTGRESQL_IMAGE entry's projectfile.
func ownerDoc(t *testing.T, owner string, units map[string]any, options map[string]any) *projectfile.Document {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(owner)) }))
	t.Cleanup(srv.Close)
	images := map[string]any{"O9S_POSTGRESQL_IMAGE": map[string]any{"coordinates": dbCoords, "projectfile": srv.URL + "/" + t.Name() + ".yaml"}}
	extra := map[string]any{pfmodel.ImagesNS: images}
	if options != nil {
		extra[pfmodel.BridgeExtensionNS] = map[string]any{keyCompose: map[string]any{testConfig: options}}
	}
	return doc(units, extra)
}

// after returns body from the first marker on, failing the test when it is absent.
func after(t *testing.T, body, marker string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, marker)
	require.True(t, ok, "marker %q not rendered", marker)
	return marker + rest
}

func TestRenderForeignUnit(t *testing.T) {
	units := map[string]any{"db": map[string]any{keyRuns: dbCoords}, unitWeb: unit(nil)}
	options := map[string]any{keyCommand: []any{"sleep", "infinity"}, "labels": map[string]any{"watch": "true"}}
	body := renderString(t, foreignDoc(t, units, options))
	db, _, _ := strings.Cut(after(t, body, "  db:\n"), "  web:\n")
	assert.Contains(t, db, "    image: ${O9S_POSTGRESQL_IMAGE}\n", "the images entry names the foreign image")
	assert.Contains(t, db, `test: ["CMD", "pg-ready"]`, "health comes from the owner")
	assert.Contains(t, db, "db-data:/app/data/db", "keeps come from the owner's own unit")
	assert.NotContains(t, db, "infinity", "the project's own command never reaches a foreign unit")
	assert.NotContains(t, db, "watch", "the project's own labels never reach a foreign unit")
	assert.Contains(t, after(t, body, "  web:\n"), "infinity", "the project's own unit keeps its command")
}

func TestRenderProviderMeetsACapability(t *testing.T) {
	units := map[string]any{
		unitWeb:    unit(map[string]any{keyNeeds: map[string]any{needStore: map[string]any{"is": capDatabase, keyFills: map[string]any{keyHost: keyHost}}}}),
		unitWorker: unit(map[string]any{keyNeeds: map[string]any{needStore: capDatabase, "mail": "internet"}}),
	}
	body := renderString(t, foreignDoc(t, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}))
	assert.Equal(t, 1, strings.Count(body, "\n  postgresql:\n"), "two needs share one provider unit, named after the provider")
	assert.Contains(t, body, "image: ${O9S_POSTGRESQL_IMAGE}")
	assert.Contains(t, body, "APP_DB_HOST: \"postgresql\"", "a host fill names the provider unit")
	assert.Equal(t, 2, strings.Count(body, "      postgresql:\n        condition: service_healthy\n"), "each needing unit waits for the provider")
	assert.NotContains(t, body, "  internet:\n", "a capability with no provider stays a need")
}

func TestRenderProviderDedicatedNeedGetsItsOwnUnit(t *testing.T) {
	queue := map[string]any{"is": capDatabase, "dedicated": true, keyFills: map[string]any{keyHost: keyHost}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: capDatabase, "queue": queue}})}
	body := renderString(t, foreignDoc(t, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}))
	assert.Contains(t, body, "\n  postgresql:\n", "a shared need keeps the provider's own name")
	assert.Contains(t, body, "\n  postgresql-queue:\n", "a dedicated need gets <provider>-<need>")
	assert.Contains(t, body, "APP_DB_HOST: \"postgresql-queue\"", "a host fill names the dedicated unit")
	assert.Contains(t, body, "postgresql-queue-data:/app/data/db", "a dedicated unit keeps its own volume")
}

func TestRenderVolumePrefixPinsEveryNamedVolume(t *testing.T) {
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: capDatabase}})}
	options := map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}, "volume-prefix": "${M6E_DEV_VOLUME_PREFIX}"}
	body := renderString(t, foreignDoc(t, units, options))
	assert.Contains(t, body, "  postgresql-data:\n    name: ${M6E_DEV_VOLUME_PREFIX}-postgresql-data\n", "a provider's volume takes the prefix")
	assert.NotContains(t, renderString(t, foreignDoc(t, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}})), "    name: ", "no prefix leaves compose's project naming")
}

func TestRenderMountsTheArtifactsRequiredSecrets(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil)}, nil)
	artifact := pf.Extensions[pfmodel.ArtifactsExtensionNS].(map[string]any)[artApp].(map[string]any)
	artifact["secrets"] = []any{"app.admin.password", "app.db.password"}
	body := renderString(t, pf)
	assert.Contains(t, body, "      - app.admin.password\n", "a secret no setting carries is still mounted")
	assert.Contains(t, body, "  app.admin.password:\n    file: ../.secrets/app/admin/password\n", "and declared at the top level")
	assert.Equal(t, 1, strings.Count(body, "      - app.db.password\n"), "a secret a setting already mounts is not mounted twice")
}

func TestRenderProviderFailsNamingTheOption(t *testing.T) {
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: capDatabase}})}
	_, err := render(foreignDoc(t, units, map[string]any{keyProvider: map[string]any{capDatabase: "me.dbuho.o9s/mariadb"}}), testConfig)
	require.ErrorContains(t, err, "org.projectfile.bridge.compose.example.providers.relational-database")
}

func TestRenderForeignUnitUndeclared(t *testing.T) {
	_, err := render(doc(map[string]any{"db": map[string]any{keyRuns: dbCoords}}, nil), testConfig)
	require.ErrorContains(t, err, `no entry declares coordinates "me.dbuho.o9s/postgresql"`)
}

func TestRenderProviderByProtocolSharesTheSecret(t *testing.T) {
	need := map[string]any{"is": capDatabase, keySpeaks: protoPG, keyFills: map[string]any{keyHost: keyHost, keyPassword: keyPassword}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{protoPG: dbCoords}}))
	assert.Contains(t, body, "\n  postgresql:\n", "the provider unit is named after the provider")
	assert.Contains(t, body, "APP_DB_HOST: \"postgresql\"", "a host fill names the provider unit")
	assert.Contains(t, after(t, body, "  web:\n"), "      - source: o9s.postgresql.password\n        target: app.db.password\n", "the consumer reads the provider's secret under its own name")
	assert.NotContains(t, body, "\n  app.db.password:\n", "no second secret is minted for the same password")
}

func TestRenderProviderFromItsImagesEntry(t *testing.T) {
	need := map[string]any{"is": capDatabase, keySpeaks: protoPG, keyFills: map[string]any{keyHost: keyHost, keyPassword: keyPassword}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	entry := map[string]any{
		"coordinates": dbCoords, "name": "postgresql",
		"artifact": map[string]any{
			"ports":    []any{map[string]any{"name": "sql", keyPort: 5432, keySpeaks: protoPG, "provides": []any{capDatabase}}},
			"settings": map[string]any{keyPassword: map[string]any{keyEnv: "O9S_POSTGRESQL_PASSWORD", "secret": true}},
		},
		"unit": map[string]any{"shape": "singleton", keyKeeps: map[string]any{"data": map[string]any{"at": "/app/data/db", "worth": "irreplaceable"}}},
	}
	extra := map[string]any{
		pfmodel.ImagesNS:          map[string]any{"O9S_POSTGRESQL_IMAGE": entry},
		pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{testConfig: map[string]any{keyProvider: map[string]any{protoPG: dbCoords}}}},
	}
	body := renderString(t, doc(units, extra))
	provider, _, _ := strings.Cut(after(t, body, "  postgresql:\n"), "  web:\n")
	assert.Contains(t, provider, "image: ${O9S_POSTGRESQL_IMAGE}")
	assert.Contains(t, provider, "postgresql-data:/app/data/db", "keeps come from the entry's unit")
	assert.NotContains(t, provider, `test: ["CMD"`, "health is the image's own HEALTHCHECK")
	assert.Contains(t, body, "      postgresql:\n        condition: service_healthy\n", "a dependent waits for the image's health")
	assert.Contains(t, after(t, body, "  web:\n"), "      - source: o9s.postgresql.password\n        target: app.db.password\n")
}

func engineDoc(t *testing.T, share any) *projectfile.Document {
	t.Helper()
	need := map[string]any{"is": capEngine, keySpeaks: protoDocker, "at": "/app/certs/docker"}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{"engine": need}})}
	artifact := map[string]any{
		keyPorts:    []any{map[string]any{keyPort: 2376, keySpeaks: protoDocker, keyProvides: []any{capEngine}}},
		keySettings: map[string]any{"tls-clients": map[string]any{keyEnv: "D9T_DIND_TLS_CLIENTS"}},
	}
	if share != nil {
		artifact["shares"] = map[string]any{"certs": share}
	}
	entry := map[string]any{keyCoords: "me.dbuho.d9t/dind", keyName: "dind", keyArtifact: artifact, keyUnit: map[string]any{keyShape: shapeSolo}}
	return doc(units, map[string]any{
		pfmodel.ImagesNS:          map[string]any{"D9T_DIND_IMAGE": entry},
		pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{testConfig: map[string]any{keyProvider: map[string]any{protoDocker: "me.dbuho.d9t/dind"}}}},
	})
}

func TestRenderShareWritesEachClientItsOwnDirectory(t *testing.T) {
	body := renderString(t, engineDoc(t, map[string]any{"at": "/app/certs/client/{client}", keyProvides: []any{capEngine}, "clients": "tls-clients"}))
	consumer, provider, _ := strings.Cut(after(t, body, "  web:\n"), "\n  dind:\n")
	assert.Contains(t, provider, "D9T_DIND_TLS_CLIENTS: \"web\"", "the provider writes a directory for each reader")
	assert.Contains(t, provider, "dind-certs-web:/app/certs/client/web", "the provider writes it at its share path")
	assert.Contains(t, consumer, "dind-certs-web:/app/certs/docker:ro", "the reader mounts it read-only where its need requires it")
	assert.Contains(t, after(t, body, "\nvolumes:\n"), "dind-certs-web:", "the share volume is declared")
}

func TestRenderShareRefusesAProviderSharingNone(t *testing.T) {
	_, err := render(engineDoc(t, nil), testConfig)
	require.ErrorContains(t, err, "shares no container-engine directory for need web.engine")
}

func TestRenderShareMountsOneDirectoryEveryReaderReads(t *testing.T) {
	need := map[string]any{"is": capNetDB, "at": "/app/.i2p/netDb"}
	units := map[string]any{
		unitWeb:  unit(map[string]any{keyNeeds: map[string]any{needNetDB: need}}),
		"worker": unit(map[string]any{keyNeeds: map[string]any{needNetDB: need}}),
	}
	entry := map[string]any{
		keyCoords: "me.dbuho.f5m/i2p", keyName: "i2p",
		keyArtifact: map[string]any{
			keyPorts: []any{map[string]any{keyPort: 7657, keySpeaks: "http"}},
			"shares": map[string]any{needNetDB: map[string]any{"at": "/app/.i2p/netDb", keyProvides: []any{capNetDB}}},
		},
		keyUnit: map[string]any{keyShape: shapeSolo},
	}
	body := renderString(t, doc(units, map[string]any{
		pfmodel.ImagesNS:          map[string]any{"F5M_I2P_IMAGE": entry},
		pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{testConfig: map[string]any{keyProvider: map[string]any{capNetDB: "me.dbuho.f5m/i2p"}}}},
	}))
	assert.Equal(t, 1, strings.Count(body, "- i2p-netdb:/app/.i2p/netDb\n"), "the provider writes one directory")
	assert.Equal(t, 2, strings.Count(body, "- i2p-netdb:/app/.i2p/netDb:ro\n"), "each reader mounts it read-only")
	assert.Equal(t, 1, strings.Count(after(t, body, "\nvolumes:\n"), "  i2p-netdb:"), "one volume serves every reader")
}

func TestRenderShareRefusesAnAddress(t *testing.T) {
	need := map[string]any{"is": capDatabase, "at": "/app/peers"}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	_, err := render(foreignDoc(t, units, map[string]any{keyProvider: map[string]any{capDatabase: "db.example.test:5433"}}), testConfig)
	require.ErrorContains(t, err, "needs.store.at: compose mounts a shared directory only from a unit it runs")
}

func TestRenderProviderBindsAnAddress(t *testing.T) {
	bind := map[string]any{keyProvider: map[string]any{capDatabase: "db.example.test:5433"}}
	need := map[string]any{"is": capDatabase, keyFills: map[string]any{keyHost: keyHost}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, foreignDoc(t, units, bind))
	assert.Contains(t, body, "APP_DB_HOST: \"db.example.test\"", "the host part fills the host setting")
	assert.NotContains(t, body, "depends_on", "a running server starts no unit")
	assert.NotContains(t, body, "image: ${O9S_POSTGRESQL_IMAGE}", "an address binding starts no provider image")
	need[keyFills] = map[string]any{keyPort: keyHost}
	assert.Contains(t, renderString(t, foreignDoc(t, units, bind)), "APP_DB_HOST: \"5433\"", "the port part fills the setting it names")
}

func TestRenderProviderAddressWithoutPort(t *testing.T) {
	need := map[string]any{"is": capDatabase, keyFills: map[string]any{keyPort: keyHost}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	_, err := render(foreignDoc(t, units, map[string]any{keyProvider: map[string]any{capDatabase: "db.example.test"}}), testConfig)
	require.ErrorContains(t, err, `needs.store.fills.port: compose needs a port in the bound address "db.example.test"`)
}

func TestRenderProviderFallsBackToTheCapability(t *testing.T) {
	need := map[string]any{"is": capDatabase, keySpeaks: protoPG}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}))
	assert.Contains(t, body, "\n  postgresql:\n", "a provider keyed by capability still meets a need that names its protocol")
}

func TestRenderProviderRefusesAnotherProtocol(t *testing.T) {
	need := map[string]any{"is": capDatabase, keySpeaks: protoMySQL}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	_, err := render(ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{protoMySQL: dbCoords}}), testConfig)
	require.ErrorContains(t, err, `providers.mysql: me.dbuho.o9s/postgresql provides no relational-database speaking "mysql" for need web.store`)
}

func TestRenderProviderFillsItsPort(t *testing.T) {
	need := map[string]any{"is": capDatabase, keySpeaks: protoPG, keyFills: map[string]any{keyPort: keyHost}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{protoPG: dbCoords}}))
	assert.Contains(t, body, "APP_DB_HOST: \"5432\"", "a port fill takes the provider port that met the need")
}

func TestRenderUnitNeedPortUnknown(t *testing.T) {
	need := map[string]any{"is": unitDB, keyFills: map[string]any{keyPort: keyHost}}
	units := map[string]any{"db": unit(nil), unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	_, err := render(doc(units, nil), testConfig)
	require.ErrorContains(t, err, `needs.store.fills.port: compose cannot tell which port of "unit:db" the need dials`)
}

func TestRenderProviderTakesTheFirstProtocolItCanBind(t *testing.T) {
	protocol := map[string]any{"setting": keyHost, "as": map[string]any{protoPG: "postgres"}}
	need := map[string]any{"is": capDatabase, keySpeaks: []any{protoMySQL, protoPG}, keyFills: map[string]any{keyProtocol: protocol}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{protoPG: dbCoords}}))
	assert.Contains(t, body, "\n  postgresql:\n", "the second protocol binds when the first has no provider")
	assert.Contains(t, body, "APP_DB_HOST: \"postgres\"", "the protocol fill writes the mapped spelling")
}

func TestRenderProviderPrefersTheFirstProtocol(t *testing.T) {
	need := map[string]any{"is": capDatabase, keySpeaks: []any{protoMySQL, protoPG}, keyFills: map[string]any{keyProtocol: keyHost}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	providers := map[string]any{protoPG: dbCoords, protoMySQL: "db.example.test:3306"}
	body := renderString(t, ownerDoc(t, typedOwner, units, map[string]any{keyProvider: providers}))
	assert.Contains(t, body, "APP_DB_HOST: \"mysql\"", "an unmapped protocol passes as is")
	assert.NotContains(t, body, "image: ${O9S_POSTGRESQL_IMAGE}", "the less preferred provider never starts")
}

func TestRenderOptionalNeedUnboundIsDropped(t *testing.T) {
	need := map[string]any{"is": capDatabase, "optional": true, keyFills: map[string]any{keyHost: keyHost, keyPassword: keyPassword}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, doc(units, nil))
	assert.NotContains(t, body, "APP_DB_HOST", "a setting an unbound optional need fills stays unset")
	assert.NotContains(t, body, "app.db.password", "nor does a secret it fills")
}

func TestRenderOptionalNeedBoundStartsItsProvider(t *testing.T) {
	need := map[string]any{"is": capDatabase, "optional": true, keyFills: map[string]any{keyHost: keyHost}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	body := renderString(t, ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}))
	assert.Contains(t, body, "APP_DB_HOST: \"postgresql\"", "a bound optional need is wired like any other")
}

func TestRenderProviderUrlRefused(t *testing.T) {
	need := map[string]any{"is": capDatabase, keyFills: map[string]any{"url": keyPassword}}
	units := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	_, err := render(ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}), testConfig)
	require.ErrorContains(t, err, "needs.store.fills.url: compose cannot compose a url secret yet")
}

func TestRenderProviderCollidesWithOwnUnit(t *testing.T) {
	need := map[string]any{"is": capDatabase}
	units := map[string]any{"postgresql": unit(nil), unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: need}})}
	_, err := render(ownerDoc(t, typedOwner, units, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}), testConfig)
	require.ErrorContains(t, err, `provider unit "postgresql" collides with the project's own unit of that name`)
}

func TestRenderUnitEnv(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(nil)}, nil)
	pf.Extensions[pfmodel.DeployExtensionNS].(map[string]any)["dev"] = map[string]any{unitWeb: map[string]any{keyEnv: map[string]any{"APP_DRAFTS": "true"}}}
	files, err := renderAll(pf)
	require.NoError(t, err)
	assert.Contains(t, plain(string(files[".compose/dev.yaml"])), "      APP_DRAFTS: \"true\"\n", "the overlay's env reaches its configuration")
	assert.NotContains(t, string(files[".compose/example.yaml"]), "APP_DRAFTS", "and no other")
}

func TestRenderUnitEnvRefusesASettingsVariable(t *testing.T) {
	pf := doc(map[string]any{unitWeb: unit(map[string]any{keyEnv: map[string]any{"APP_DB_HOST": "db"}})}, nil)
	_, err := renderAll(pf)
	require.ErrorContains(t, err, `web.env.APP_DB_HOST: a setting of artifact "app" already delivers it`)
}

func TestRenderImplicitUnitIdles(t *testing.T) {
	image := map[string]any{pfmodel.ArtifactsExtensionNS: map[string]any{artApp: map[string]any{"kind": keyImage, keyPorts: []any{map[string]any{keyPort: 8080, keyName: portHTTP}}}}}
	idle := "    command:\n      - \"sleep\"\n      - \"infinity\"\n"
	assert.Contains(t, renderString(t, doc(map[string]any{}, image)), idle, "a project that declares no unit idles its image")
	off := map[string]any{pfmodel.ArtifactsExtensionNS: image[pfmodel.ArtifactsExtensionNS], pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{testConfig: map[string]any{"idle": false}}}}
	assert.NotContains(t, renderString(t, doc(map[string]any{}, off)), "command:", "idle false keeps the image's own command")
	own := map[string]any{pfmodel.ArtifactsExtensionNS: image[pfmodel.ArtifactsExtensionNS], pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{testConfig: map[string]any{keyCommand: []any{"serve"}}}}}
	assert.Contains(t, renderString(t, doc(map[string]any{}, own)), "    command:\n      - \"serve\"\n", "a command option beats the idle default")
	assert.NotContains(t, renderString(t, doc(map[string]any{unitWorker: unit(nil)}, nil)), "command:", "a declared unit that offers nothing runs its own process")
	for name, overlay := range map[string]map[string]any{"offers a port": {keyOffers: map[string]any{offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps}}}, "runs once": {keyShape: shapeOnce}} {
		pf := doc(map[string]any{}, image)
		pf.Extensions[pfmodel.DeployExtensionNS] = map[string]any{testConfig: map[string]any{artApp: overlay}}
		assert.NotContains(t, renderString(t, pf), "infinity", "an implicit unit that %s runs its own process", name)
	}
}

// commented renders the example configuration with its provenance comments kept.
func commented(t *testing.T, pf *projectfile.Document) string {
	t.Helper()
	body, err := render(pf, testConfig)
	require.NoError(t, err)
	return string(body)
}

func TestRenderProvenanceNamesEachSource(t *testing.T) {
	units := map[string]any{
		"db": unit(nil),
		unitWeb: unit(map[string]any{
			keyNeeds:  map[string]any{needStore: map[string]any{"is": unitDB, keyFills: map[string]any{keyHost: keyHost}}},
			keyOffers: map[string]any{offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps}},
			keyKeeps:  map[string]any{"data": map[string]any{"at": "/app/data", keyWorth: worthRedo}},
			keyEnv:    map[string]any{"APP_MODE": "on"},
		}),
	}
	pf := doc(units, nil)
	pf.Extensions[pfmodel.DeployExtensionNS].(map[string]any)[testConfig] = map[string]any{unitWeb: map[string]any{keySize: "large"}}
	body := commented(t, pf)
	for _, want := range []string{
		sourced("          ", `cpus: "2.0"`, "size large ← org.projectfile.deploy.example.web.size"),
		sourced("          ", `cpus: "1.0"`, "size small ← default size"),
		sourced("    ", `restart: "unless-stopped"`, "shape singleton ← org.projectfile.deploy.default.web.shape"),
		sourced("    ", "read_only: true", "secure default; org.projectfile.bridge.compose.example.read-only: false disables"),
		sourced("      ", "db:", "org.projectfile.deploy.default.web.needs.store"),
		sourced("      ", `APP_DB_HOST: "db"`, "org.projectfile.artifacts.app.settings.host, filled by org.projectfile.deploy.default.web.needs.store"),
		sourced("      ", "APP_DB_HOST:", "org.projectfile.artifacts.app.settings.host, the operator's value"),
		sourced("      ", `APP_MODE: "on"`, "org.projectfile.deploy.default.web.env.APP_MODE"),
		sourced("      ", "- app.db.password", "org.projectfile.artifacts.app.settings.password"),
		sourced("      ", `- "127.0.0.1:8080:8080"`, "org.projectfile.deploy.default.web.offers.admin, to operators"),
		sourced("      ", "- web-data:/app/data", "org.projectfile.deploy.default.web.keeps.data"),
		sourced("  ", "web-data:", "org.projectfile.deploy.default.web.keeps.data"),
		sourced("      ", `test: ["CMD", "healthcheck.d"]`, "org.projectfile.health.combined"),
		sourced("    ", "image: "+testImage, "primary ref of "+pfmodel.SinksExtensionNS),
	} {
		assert.Contains(t, body, want)
	}
}

func TestRenderProvenanceIdleNamesItsSwitch(t *testing.T) {
	pf := doc(nil, nil)
	pf.Extensions[pfmodel.ArtifactsExtensionNS].(map[string]any)[artApp].(map[string]any)["kind"] = keyImage
	pf.Extensions[pfmodel.DeployExtensionNS] = map[string]any{testConfig: nil}
	assert.Contains(t, commented(t, pf), sourced("    ", "command:", "implicit unit idles; org.projectfile.bridge.compose.example.idle: false disables"))
}

func TestRenderProvenanceSharedOptionNamesTheSharedKey(t *testing.T) {
	option := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: map[string]any{keySize: "nano", keyReadOnly: false}}}
	body := commented(t, doc(map[string]any{unitWeb: unit(nil)}, option))
	assert.Contains(t, body, sourced("          ", `cpus: "0.25"`, "size nano ← org.projectfile.bridge.compose.size"))
	assert.NotContains(t, body, "read_only")
}

func TestRenderProvenanceOff(t *testing.T) {
	units := map[string]any{unitWeb: unit(map[string]any{keyOffers: map[string]any{offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps}}})}
	for _, scope := range []map[string]any{{"provenance": false}, {testConfig: map[string]any{"provenance": false}}} {
		option := map[string]any{pfmodel.BridgeExtensionNS: map[string]any{keyCompose: scope}}
		body := commented(t, doc(units, option))
		assert.Equal(t, plain(body), body, "provenance: false writes no comment")
	}
	assert.NotEqual(t, plain(commented(t, doc(units, nil))), commented(t, doc(units, nil)), "comments are on by default")
}

func TestRenderProvenanceForeignAndProviderUnits(t *testing.T) {
	units := map[string]any{"db": map[string]any{keyRuns: dbCoords}, unitWeb: unit(nil)}
	db := after(t, commented(t, foreignDoc(t, units, nil)), "  db:\n")
	assert.Contains(t, db, sourced("    ", "image: ${O9S_POSTGRESQL_IMAGE}", dbCoords+" ← org.projectfile.deploy.default.db.runs"))
	assert.Contains(t, db, sourced("      ", "- db-data:/app/data/db", dbCoords+" deploy unit keeps.data"), "a field the owner declares names the owner")
	needs := map[string]any{unitWeb: unit(map[string]any{keyNeeds: map[string]any{needStore: capDatabase}})}
	provided := commented(t, foreignDoc(t, needs, map[string]any{keyProvider: map[string]any{capDatabase: dbCoords}}))
	assert.Contains(t, provided, sourced("    ", "image: ${O9S_POSTGRESQL_IMAGE}", dbCoords+" ← org.projectfile.bridge.compose.example.providers."+capDatabase))
}

func TestRenderHostPowers(t *testing.T) {
	offers := map[string]any{offerAdmin: map[string]any{keyPort: portHTTP, "to": audienceOps}}
	trust := map[string]any{"is": trustInside, keyRequires: []any{"privileged", "host-network", "host-pid", "host-filesystem", "container-socket", "fuse-device", "kernel-log"}}
	body := commented(t, doc(map[string]any{unitWeb: unit(map[string]any{keyOffers: offers, keyTrust: trust})}, nil))
	for _, want := range []string{
		sourced("    ", "privileged: true", "trust.requires privileged ← org.projectfile.deploy.default.web.trust"),
		sourced("    ", "network_mode: host", "trust.requires host-network ← org.projectfile.deploy.default.web.trust"),
		sourced("    ", "pid: host", "trust.requires host-pid ← org.projectfile.deploy.default.web.trust"),
		sourced("      ", "- /:/rootfs:ro", "trust.requires host-filesystem ← org.projectfile.deploy.default.web.trust"),
		"      - /sys:/host/sys:ro",
		"# trust.requires container-socket ← org.projectfile.deploy.default.web.trust\n      - /var/run/docker.sock:/var/run/docker.sock:ro\n",
		"    group_add:\n      # trust.requires container-socket ← org.projectfile.deploy.default.web.trust\n      - \"${DOCKER_GID:-995}\"\n",
		"# trust.requires fuse-device ← org.projectfile.deploy.default.web.trust\n      - SYS_ADMIN\n",
		"# trust.requires fuse-device ← org.projectfile.deploy.default.web.trust\n      - /dev/fuse\n",
		"# trust.requires kernel-log ← org.projectfile.deploy.default.web.trust\n      - /dev/kmsg\n",
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "ports:", "the host network publishes every port itself")
	assert.NotContains(t, renderString(t, doc(map[string]any{unitWeb: unit(nil)}, nil)), "privileged", "no power is granted unless declared")
}

func TestRenderUnconfinedAndIPForward(t *testing.T) {
	trust := map[string]any{"is": trustInside, keyRequires: []any{"unconfined", "ip-forward"}}
	body := commented(t, doc(map[string]any{unitWeb: unit(map[string]any{keyTrust: trust})}, nil))
	for _, want := range []string{
		sourced("      ", "- seccomp=unconfined", "trust.requires unconfined ← org.projectfile.deploy.default.web.trust"),
		"      - apparmor=unconfined\n",
		"      - systempaths=unconfined\n",
		sourced("      ", "- net.ipv4.ip_forward=1", "trust.requires ip-forward ← org.projectfile.deploy.default.web.trust"),
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "privileged", "unconfined keeps the default capabilities")
	assert.NotContains(t, body, "cap_drop", "unconfined keeps the engine's default capability set")
	assert.NotContains(t, body, "no-new-privileges", "a nested engine runs setuid helpers")
	assert.Contains(t, renderString(t, doc(map[string]any{unitWeb: unit(nil)}, nil)), "security_opt: [no-new-privileges:true]\n", "an unconfined-free unit keeps the inline form")
}

func TestRenderUnitCommand(t *testing.T) {
	body := commented(t, doc(map[string]any{unitWeb: unit(map[string]any{"command": []any{"app", "worker"}})}, nil))
	assert.Contains(t, body, sourced("    ", "command:", "org.projectfile.deploy.default.web.command"))
	assert.Contains(t, body, "      - \"app\"\n      - \"worker\"\n")
}

func TestRenderSharedKeep(t *testing.T) {
	units := map[string]any{
		"db":    unit(map[string]any{keyKeeps: map[string]any{keepStatic: map[string]any{"at": "/app/static", keyWorth: worthRedo}}}),
		unitWeb: unit(map[string]any{keyKeeps: map[string]any{keepStatic: map[string]any{"at": "/app/public", "from": "db.static", keyReadOnly: true}}}),
	}
	body := renderString(t, doc(units, nil))
	assert.Contains(t, body, "      - db-static:/app/static\n")
	assert.Contains(t, body, "      - db-static:/app/public:ro\n")
	assert.NotContains(t, body, "web-static", "a shared keep declares no volume of its own")
	for name, from := range map[string]string{"no such keep": "db.nothing", worthGone: "db.scratch"} {
		units["db"] = unit(map[string]any{keyKeeps: map[string]any{"scratch": map[string]any{"at": "/app/scratch", keyWorth: worthGone}}})
		units[unitWeb] = unit(map[string]any{keyKeeps: map[string]any{keepStatic: map[string]any{"at": "/app/public", "from": from}}})
		_, err := render(doc(units, nil), testConfig)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "org.projectfile.deploy.example.web.keeps.static.from: compose", name)
	}
}
