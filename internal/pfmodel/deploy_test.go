// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package pfmodel_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	keySpeaks  = "speaks"
	protoMySQL = "mysql"
	partHost   = "host"
	keyNeeds   = "needs"
)

const (
	keyCommand     = "command"
	keyStopTimeout = "stop-timeout"
	keyRuns        = "runs"
	keyShape       = "shape"
	keyArtifacts   = "artifacts"
	implicitName   = "bun"
	implicitKey    = "image"
	implicitConfig = "dev"
	keyKind        = "kind"
	keySize        = "size"
	shapeSingleton = "singleton"
	keyEnv         = "env"
	keyCoordinates = "coordinates"
	capCache       = "key-value-cache"
	protoResp      = "resp"
	keyPassword    = "password"
)

func TestGetDeployUnits(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{pfmodel.DeployDefault: map[string]any{
		"b": map[string]any{
			keyRuns: "x", keyShape: shapeSingleton, "trust": "internal",
			keyNeeds: map[string]any{"db": capRelational, "cache": map[string]any{"is": "unit:a", "fills": map[string]any{partHost: "h"}}},
			"keeps":  map[string]any{"k": map[string]any{"at": "/k", "backup": map[string]any{"keep": "P1Y", "elsewhere": false}}},
		},
		"a": map[string]any{keyRuns: "x", keyShape: "scalable"},
	}}}}
	units, err := pfmodel.GetDeployUnits(doc, pfmodel.DeployDefault)
	require.NoError(t, err)
	require.Len(t, units, 2)
	assert.Equal(t, "a", units[0].Name, "units sort by name")
	assert.Equal(t, pfmodel.DeployTrust{Is: "exposed"}, units[0].Trust, "absent trust is exposed with no powers")
	assert.Equal(t, "internal", units[1].Trust.Is)
	assert.Equal(t, []pfmodel.DeployNeed{{Name: "cache", Is: "unit:a", Fills: map[string]string{partHost: "h"}}, {Name: "db", Is: capRelational}}, units[1].Needs)
	assert.Equal(t, map[string]string{"keep": "P1Y", "elsewhere": "false"}, units[1].Keeps[0].Backup)
}

func TestGetDeployUnitsAbsent(t *testing.T) {
	units, err := pfmodel.GetDeployUnits(&projectfile.Document{}, pfmodel.DeployDefault)
	require.NoError(t, err)
	assert.Nil(t, units)
}

func TestGetDeployUnitsImplicit(t *testing.T) {
	image := map[string]any{keyKind: implicitKey}
	doc := func(artifacts map[string]any) *projectfile.Document {
		return &projectfile.Document{
			Identity:   projectfile.Identity{Name: implicitName},
			Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{implicitConfig: map[string]any{implicitName: map[string]any{keySize: "xlarge"}}}, pfmodel.ArtifactsExtensionNS: artifacts},
		}
	}
	units, err := pfmodel.GetDeployUnits(doc(map[string]any{implicitKey: image, "cli": map[string]any{keyKind: "binary"}}), implicitConfig)
	require.NoError(t, err)
	require.Len(t, units, 1, "a deploy block with no unit runs its only image")
	want := pfmodel.DeployUnit{Name: implicitName, Runs: implicitKey, Shape: shapeSingleton, Size: "xlarge", Trust: pfmodel.DeployTrust{Is: "exposed"}, Implicit: true}
	assert.Equal(t, want, units[0], "an overlay patches the implicit unit by the project name")
	for name, artifacts := range map[string]map[string]any{"no image": {}, "two images": {"a": image, "b": image}} {
		units, err := pfmodel.GetDeployUnits(doc(artifacts), pfmodel.DeployDefault)
		require.NoError(t, err)
		assert.Empty(t, units, name)
	}
}

func TestGetDeployConfigurationsMergeOverDefault(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{
		pfmodel.DeployDefault: map[string]any{
			"a": map[string]any{keyRuns: "x", keyShape: shapeSingleton, keySize: "small"},
			"b": map[string]any{keyRuns: "y", keyShape: "once"},
		},
		"dev":     map[string]any{"a": map[string]any{keySize: "medium"}, "b": nil},
		"example": nil,
	}}}
	names, err := pfmodel.GetDeployConfigurations(doc)
	require.NoError(t, err)
	assert.Equal(t, []string{"dev", "example"}, names, "default is the base, never a configuration of its own")
	dev, err := pfmodel.GetDeployUnits(doc, "dev")
	require.NoError(t, err)
	require.Len(t, dev, 1, "null deletes a unit")
	assert.Equal(t, "medium", dev[0].Size)
	assert.Equal(t, "x", dev[0].Runs, "an overlay keeps every field it does not name")
	example, err := pfmodel.GetDeployUnits(doc, "example")
	require.NoError(t, err)
	assert.Len(t, example, 2, "an empty overlay is default unchanged")
	base, err := pfmodel.GetDeployUnits(doc, pfmodel.DeployDefault)
	require.NoError(t, err)
	assert.Equal(t, "small", base[0].Size, "an overlay never writes through to default")
}

func TestCombinedOverride(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{
		"combined":   map[string]any{keyCommand: []any{"healthcheck.d"}},
		keyArtifacts: map[string]any{"w": map[string]any{"combined": map[string]any{keyCommand: []any{"wg", "show"}}}},
	}}}
	own, err := pfmodel.Combined(doc, "w")
	require.NoError(t, err)
	assert.Equal(t, pfmodel.HealthCheck{"wg", "show"}, own)
	shared, err := pfmodel.Combined(doc, "other")
	require.NoError(t, err)
	assert.Equal(t, pfmodel.HealthCheck{"healthcheck.d"}, shared)
}

func TestReadinessOverride(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{
		"readiness": map[string]any{keyCommand: []any{"readycheck.d"}},
		keyArtifacts: map[string]any{
			"own":  map[string]any{"readiness": map[string]any{keyCommand: []any{"probe", "--ready"}}},
			"live": map[string]any{"liveness": map[string]any{keyCommand: []any{"alive"}}},
		},
	}}}
	own, err := pfmodel.Readiness(doc, "own")
	require.NoError(t, err)
	assert.Equal(t, pfmodel.HealthCheck{"probe", "--ready"}, own)
	inherited, _ := pfmodel.Readiness(doc, "live")
	assert.Equal(t, pfmodel.HealthCheck{"readycheck.d"}, inherited, "an override without readiness inherits the project one")
	none, _ := pfmodel.Readiness(&projectfile.Document{}, "own")
	assert.Nil(t, none)
	live, _ := pfmodel.Liveness(doc, "live")
	assert.Equal(t, pfmodel.HealthCheck{"alive"}, live)
	absent, _ := pfmodel.Liveness(doc, "own")
	assert.Nil(t, absent, "no project-level liveness and no override is no check")
}

func TestArtifactSettingsAndSpeaks(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.ArtifactsExtensionNS: map[string]any{"s": map[string]any{
		keyKind:    "service",
		"ports":    []any{map[string]any{"port": 6379, keySpeaks: protoResp}},
		"settings": map[string]any{keyPassword: map[string]any{keyEnv: "P", "secret": true}, "user": map[string]any{keyEnv: "N"}},
	}}}}
	arts, err := pfmodel.GetArtifacts(doc)
	require.NoError(t, err)
	assert.Equal(t, protoResp, arts[0].Ports[0].Speaks)
	assert.Equal(t, map[string]pfmodel.ArtifactSetting{keyPassword: {Env: "P", Secret: true}, "user": {Env: "N"}}, arts[0].Settings)
}

func TestStopGrace(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{
		keyStopTimeout: "PT20S",
		keyArtifacts:   map[string]any{"slow": map[string]any{keyStopTimeout: "PT1H2M3S"}, "bad": map[string]any{keyStopTimeout: "PT"}},
	}}}
	inherited, err := pfmodel.StopGrace(doc, "app")
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, inherited, "the project timeout plus the margin")
	own, _ := pfmodel.StopGrace(doc, "slow")
	assert.Equal(t, time.Hour+2*time.Minute+13*time.Second, own, "an override wins")
	_, err = pfmodel.StopGrace(doc, "bad")
	require.Error(t, err, "an empty time part is refused")
	none, err := pfmodel.StopGrace(&projectfile.Document{}, "app")
	require.NoError(t, err)
	assert.Zero(t, none, "no timeout is no grace period")
	zero, _ := pfmodel.StopGrace(&projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{keyStopTimeout: "PT0S"}}}, "app")
	assert.Equal(t, pfmodel.StopGraceMargin, zero, "a zero timeout still gets the margin")
}

func TestGetDeployUnitsNeedProtocols(t *testing.T) {
	protocol := map[string]any{"setting": "db-type", "as": map[string]any{protoPostgres: "postgres"}}
	fills := map[string]any{partHost: "db-host", "protocol": protocol}
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{pfmodel.DeployDefault: map[string]any{
		"a": map[string]any{keyRuns: "x", keyNeeds: map[string]any{
			"one":  map[string]any{"is": capRelational, keySpeaks: protoPostgres},
			"many": map[string]any{"is": capRelational, keySpeaks: []any{protoPostgres, protoMySQL}, "optional": true, "fills": fills},
		}},
	}}}}
	units, err := pfmodel.GetDeployUnits(doc, pfmodel.DeployDefault)
	require.NoError(t, err)
	many, one := units[0].Needs[0], units[0].Needs[1]
	assert.Equal(t, []string{protoPostgres}, one.Speaks, "one protocol word reads as a list of one")
	assert.False(t, one.Optional, "absent optional is false")
	assert.Equal(t, []string{protoPostgres, protoMySQL}, many.Speaks, "a list keeps its preference order")
	assert.True(t, many.Optional)
	assert.Equal(t, map[string]string{partHost: "db-host", "protocol": "db-type"}, many.Fills, "the object form names its setting")
	many.Bound = protoPostgres
	assert.Equal(t, "postgres", many.ProtocolValue(), "a mapped protocol takes its spelling")
	many.Bound = protoMySQL
	assert.Equal(t, protoMySQL, many.ProtocolValue(), "an unmapped protocol passes as is")
	assert.Contains(t, fills, "protocol", "parsing never mutates the document")
}

func TestDeployOriginOverlayThenDefault(t *testing.T) {
	const web = "web"
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{
		pfmodel.DeployDefault: map[string]any{web: map[string]any{keyShape: shapeSingleton, keySize: "nano"}},
		implicitConfig:        map[string]any{web: map[string]any{keySize: "2xlarge"}},
	}}}
	assert.Equal(t, pfmodel.DeployExtensionNS+"."+implicitConfig+".web.size", pfmodel.DeployOrigin(doc, implicitConfig, web, keySize), "the overlay declares it")
	assert.Equal(t, pfmodel.DeployExtensionNS+".default.web.shape", pfmodel.DeployOrigin(doc, implicitConfig, web, keyShape), "default declares it")
	assert.Empty(t, pfmodel.DeployOrigin(doc, implicitConfig, web, keyNeeds), "nobody declares it")
	assert.Empty(t, pfmodel.DeployOrigin(doc, implicitConfig, "worker", keyShape), "no such unit")
}

func TestHealthOriginOverrideThenProject(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{
		keyStopTimeout: "PT5S",
		keyArtifacts:   map[string]any{"app": map[string]any{keyStopTimeout: "PT9S"}},
	}}}
	assert.Equal(t, pfmodel.HealthExtensionNS+".artifacts.app.stop-timeout", pfmodel.HealthOrigin(doc, "app", keyStopTimeout))
	assert.Equal(t, pfmodel.HealthExtensionNS+".stop-timeout", pfmodel.HealthOrigin(doc, "cli", keyStopTimeout))
}
