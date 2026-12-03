// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package pfmodel_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	routerCoords   = "me.dbuho.f5m/i2p"
	keyProjectfile = "projectfile"
	routerOwner    = `identity: {namespace: me.dbuho.f5m, name: i2p}
org.projectfile.artifacts:
  i2p: {kind: service, ports: [{name: console, port: 7657}]}
  image: {kind: image}
org.projectfile.deploy:
  default:
    router:
      runs: i2p
      shape: singleton
      size: large
      keeps: {state: {at: /app/data, worth: rebuildable}}
      needs: {peers: internet}
`
)

// serveOwner publishes owner documents by path, under an isolated include cache.
func serveOwner(t *testing.T, docs map[string]string) string {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := docs[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// consumer declares one images entry and one deploy default.
func consumer(url string, units map[string]any) *projectfile.Document {
	return &projectfile.Document{Extensions: map[string]any{
		pfmodel.ImagesNS:          map[string]any{"F5M_I2P_IMAGE": map[string]any{"org": "f5m", keyName: "i2p", keyCoordinates: routerCoords, keyProjectfile: url}},
		pfmodel.DeployExtensionNS: map[string]any{pfmodel.DeployDefault: units},
	}}
}

func TestIsCoordinates(t *testing.T) {
	assert.True(t, pfmodel.IsCoordinates(routerCoords))
	assert.False(t, pfmodel.IsCoordinates("i2p"))
}

func TestResolveForeignPicksTheServiceArtifact(t *testing.T) {
	base := serveOwner(t, map[string]string{"/pick.yaml": routerOwner})
	f, err := pfmodel.ResolveForeign(consumer(base+"/pick.yaml", nil), routerCoords)
	require.NoError(t, err)
	assert.Equal(t, "F5M_I2P_IMAGE", f.Image)
	assert.Equal(t, "i2p", f.Artifact.Key, "a service artifact wins over an image one")
}

func TestResolveForeignExpandsTheEntryParts(t *testing.T) {
	base := serveOwner(t, map[string]string{"/f5m/i2p.yaml": routerOwner})
	doc := &projectfile.Document{Extensions: map[string]any{
		"org.projectfile.forge": map[string]any{keyProjectfile: base + "/${path}.yaml"},
		pfmodel.ImagesNS: map[string]any{"F5M_I2P_IMAGE": map[string]any{
			"org": "f5m", keyName: "i2p", "path": "${org}/${name}",
			keyCoordinates: "me.dbuho.${org}/${name}", keyProjectfile: "${org.projectfile.forge.projectfile}",
		}},
	}}
	f, err := pfmodel.ResolveForeign(doc, routerCoords)
	require.NoError(t, err)
	assert.Equal(t, "F5M_I2P_IMAGE", f.Image, "derived coordinates match the unit's runs")
}

func TestGetDeployUnitsInheritsTheOwnerUnit(t *testing.T) {
	base := serveOwner(t, map[string]string{"/inherit.yaml": routerOwner})
	doc := consumer(base+"/inherit.yaml", map[string]any{"router": map[string]any{keyRuns: routerCoords, keySize: "small"}})
	units, err := pfmodel.GetDeployUnits(doc, pfmodel.DeployDefault)
	require.NoError(t, err)
	require.Len(t, units, 1)
	u := units[0]
	assert.Equal(t, routerCoords, u.Runs, "runs keeps the coordinates")
	assert.Equal(t, shapeSingleton, u.Shape, "the owner's shape fills what the consumer leaves out")
	assert.Equal(t, "small", u.Size, "the consumer overrides the owner")
	assert.Equal(t, []pfmodel.DeployKeep{{Name: "state", At: "/app/data", Worth: "rebuildable"}}, u.Keeps)
	assert.Empty(t, u.Needs, "the owner's needs name its own deployment, never the consumer's")
}

// providerEntry is a consumer whose images entry declares the provider's artifact and unit, and an owner URL that must never be read.
func providerEntry(t *testing.T) (*projectfile.Document, *int) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	reads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return &projectfile.Document{Extensions: map[string]any{pfmodel.ImagesNS: map[string]any{"O9S_VALKEY_IMAGE": map[string]any{
		keyName: "valkey", keyCoordinates: "me.dbuho.o9s/valkey", keyProjectfile: srv.URL + "/private.yaml",
		"artifact": map[string]any{
			"ports":    []any{map[string]any{keyName: protoResp, "port": 6379, keySpeaks: protoResp, "provides": []any{capCache}}},
			"settings": map[string]any{keyPassword: map[string]any{keyEnv: "O9S_VLKY_PASSWORD", "secret": true}},
		},
		"unit": map[string]any{"shape": shapeSingleton, keySize: "tiny", keyNeeds: map[string]any{"peers": "internet"}},
	}}}}, &reads
}

func TestResolveForeignTakesTheEntryArtifactWithoutReadingTheOwner(t *testing.T) {
	doc, reads := providerEntry(t)
	f, err := pfmodel.ResolveForeign(doc, "me.dbuho.o9s/valkey")
	require.NoError(t, err)
	assert.Zero(t, *reads, "an entry declaring its artifact never fetches the owner")
	assert.Nil(t, f.Owner)
	assert.Equal(t, "valkey", f.Artifact.Key, "the artifact is named after the entry")
	require.Len(t, f.Artifact.Ports, 1)
	assert.Equal(t, []string{capCache}, f.Artifact.Ports[0].Provides)
	assert.Equal(t, "O9S_VLKY_PASSWORD", f.Artifact.Settings[keyPassword].Env)
}

func TestForeignDeployUnitInheritsTheEntryUnit(t *testing.T) {
	doc, reads := providerEntry(t)
	u, err := pfmodel.ForeignDeployUnit(doc, protoResp, "me.dbuho.o9s/valkey")
	require.NoError(t, err)
	assert.Zero(t, *reads)
	assert.Equal(t, shapeSingleton, u.Shape)
	assert.Equal(t, "tiny", u.Size)
	assert.Empty(t, u.Needs, "the entry's needs name its own deployment, never the consumer's")
}

func TestCombinedWithoutAnOwnerDeclaresNoCheck(t *testing.T) {
	check, err := pfmodel.Combined(nil, "valkey")
	require.NoError(t, err)
	assert.Empty(t, check, "an entry-only provider relies on its image's own HEALTHCHECK")
}

func TestResolveForeignFailures(t *testing.T) {
	two := "identity: {namespace: me.dbuho.f5m, name: i2p}\norg.projectfile.artifacts: {a: {kind: service}, b: {kind: service}}\n"
	base := serveOwner(t, map[string]string{
		"/other.yaml": "identity: {namespace: me.dbuho.f5m, name: tor}\n",
		"/two.yaml":   two,
		"/none.yaml":  "identity: {namespace: me.dbuho.f5m, name: i2p}\n",
	})
	cases := []struct{ name, url, coords, want string }{
		{"undeclared coordinates", base + "/other.yaml", "me.dbuho.f5m/tor", "no entry declares"},
		{"owner names another project", base + "/other.yaml", routerCoords, `declares "me.dbuho.f5m/tor"`},
		{"two services", base + "/two.yaml", routerCoords, "2 service artifacts"},
		{"no artifact", base + "/none.yaml", routerCoords, "no service or image artifact"},
		{"owner unreachable", base + "/gone.yaml", routerCoords, "404"},
		{"no url", "", routerCoords, "resolves to no URL"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := pfmodel.ResolveForeign(consumer(c.url, nil), c.coords)
			require.ErrorContains(t, err, c.want)
		})
	}
}
