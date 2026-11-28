// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package deployunit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"
)

func TestDefaultCell(t *testing.T) {
	ci := map[string]any{"matrix": map[string]any{"axes": map[string]any{"SERIES": []any{"19", "18"}}}}
	pf := &projectfile.Document{Extensions: map[string]any{"org.projectfile.ci": ci}}
	assert.Equal(t, "r/pg:pg19", DefaultCell(pf, "r/pg:pg{SERIES}"), "no build arg takes the first axis value")
	pf.Extensions["org.projectfile.build"] = map[string]any{"args": map[string]any{"SERIES": "18"}}
	assert.Equal(t, "r/pg:pg18", DefaultCell(pf, "r/pg:pg{SERIES}"), "the build arg is the default")
}

func TestPrimaryRefNoSink(t *testing.T) {
	assert.Empty(t, PrimaryRef(&projectfile.Document{}))
}
