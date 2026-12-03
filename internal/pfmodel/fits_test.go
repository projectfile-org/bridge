// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package pfmodel_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

const (
	capRelational = "relational-database"
	protoPostgres = "postgresql"
)

func TestFits(t *testing.T) {
	typed := pfmodel.Artifact{Key: "db", Ports: []pfmodel.ArtifactPort{{Port: 5432, Speaks: protoPostgres, Provides: []string{capRelational}}}}
	bare := pfmodel.Artifact{Key: "db", Ports: []pfmodel.ArtifactPort{{Port: 5432}}}
	cases := []struct {
		name     string
		artifact pfmodel.Artifact
		need     pfmodel.DeployNeed
		want     bool
	}{
		{"protocol and capability match", typed, pfmodel.DeployNeed{Is: capRelational, Speaks: []string{protoPostgres}}, true},
		{"any protocol when the need names none", typed, pfmodel.DeployNeed{Is: capRelational}, true},
		{"another protocol", typed, pfmodel.DeployNeed{Is: capRelational, Speaks: []string{protoMySQL}}, false},
		{"another capability", typed, pfmodel.DeployNeed{Is: capCache, Speaks: []string{protoPostgres}}, false},
		{"an undeclared port is accepted unchecked", bare, pfmodel.DeployNeed{Is: capRelational, Speaks: []string{protoMySQL}}, true},
		{"no port at all", pfmodel.Artifact{Key: "db"}, pfmodel.DeployNeed{Is: capRelational}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, pfmodel.Fits(c.artifact, c.need))
		})
	}
}
