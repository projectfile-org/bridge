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
		pfmodel.ImagesNS:          map[string]any{"F5M_I2P_IMAGE": map[string]any{"org": "f5m", keyName: "i2p", "coordinates": routerCoords, keyProjectfile: url}},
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
			"coordinates": "me.dbuho.${org}/${name}", keyProjectfile: "${org.projectfile.forge.projectfile}",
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
