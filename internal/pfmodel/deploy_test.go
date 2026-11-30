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
	keyCommand     = "command"
	keyStopTimeout = "stop-timeout"
)

func TestGetDeployUnits(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.DeployExtensionNS: map[string]any{
		"b": map[string]any{
			"runs": "x", "shape": "singleton", "trust": "internal",
			"needs": map[string]any{"db": "relational-database", "cache": map[string]any{"is": "unit:a", "fills": map[string]any{"host": "h"}}},
			"keeps": map[string]any{"k": map[string]any{"at": "/k", "backup": map[string]any{"keep": "P1Y", "elsewhere": false}}},
		},
		"a": map[string]any{"runs": "x", "shape": "scalable"},
	}}}
	units, err := pfmodel.GetDeployUnits(doc)
	require.NoError(t, err)
	require.Len(t, units, 2)
	assert.Equal(t, "a", units[0].Name, "units sort by name")
	assert.Equal(t, pfmodel.DeployTrust{Is: "exposed"}, units[0].Trust, "absent trust is exposed with no powers")
	assert.Equal(t, "internal", units[1].Trust.Is)
	assert.Equal(t, []pfmodel.DeployNeed{{Name: "cache", Is: "unit:a", Fills: map[string]string{"host": "h"}}, {Name: "db", Is: "relational-database"}}, units[1].Needs)
	assert.Equal(t, map[string]string{"keep": "P1Y", "elsewhere": "false"}, units[1].Keeps[0].Backup)
}

func TestGetDeployUnitsAbsent(t *testing.T) {
	units, err := pfmodel.GetDeployUnits(&projectfile.Document{})
	require.NoError(t, err)
	assert.Nil(t, units)
}

func TestReadinessOverride(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{
		"readiness": map[string]any{keyCommand: []any{"readycheck.d"}},
		"artifacts": map[string]any{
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
		"kind":     "service",
		"ports":    []any{map[string]any{"port": 6379, "speaks": "resp"}},
		"settings": map[string]any{"password": map[string]any{"env": "P", "secret": true}, "user": map[string]any{"env": "N"}},
	}}}}
	arts, err := pfmodel.GetArtifacts(doc)
	require.NoError(t, err)
	assert.Equal(t, "resp", arts[0].Ports[0].Speaks)
	assert.Equal(t, map[string]pfmodel.ArtifactSetting{"password": {Env: "P", Secret: true}, "user": {Env: "N"}}, arts[0].Settings)
}

func TestStopGrace(t *testing.T) {
	doc := &projectfile.Document{Extensions: map[string]any{pfmodel.HealthExtensionNS: map[string]any{
		keyStopTimeout: "PT20S",
		"artifacts":    map[string]any{"slow": map[string]any{keyStopTimeout: "PT1H2M3S"}, "bad": map[string]any{keyStopTimeout: "PT"}},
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
