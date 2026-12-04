// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package helm

import (
	"slices"

	"kiota.ch/projectfile/core/v2/pkg/genlog"
	"kiota.ch/projectfile/core/v2/pkg/projectfile"

	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

// trustMisconfigs maps each `trust.requires` word to the trivy checks the access it grants trips, measured on the library chart.
var trustMisconfigs = map[string][]string{
	wordPrivileged:      {"KSV-0001", "KSV-0017"},
	wordUnconfined:      {"KSV-0001", "KSV-0003", "KSV-0004", "KSV-0027", "KSV-0030", "KSV-0104", ksvDropAll},
	wordNetworkAdmin:    {"KSV-0022", ksvDropAll},
	wordFuseDevice:      {"KSV-0005", "KSV-0022", ksvHostPath, ksvDropAll},
	wordTunDevice:       {ksvHostPath},
	wordKernelLog:       {ksvHostPath},
	wordIPForward:       {"KSV-0026"},
	wordHostNetwork:     {"KSV-0009"},
	wordHostPID:         {"KSV-0010"},
	wordHostFilesystem:  {ksvHostPath, "KSV-0121"},
	wordContainerSocket: {"KSV-0006", ksvHostPath},
}

// TrustSuppressions returns the trivy checks every configuration's declared trust words accept, one entry per id.
func TrustSuppressions(pf *projectfile.Document) []pfmodel.VulnerabilitySuppress {
	names, err := pfmodel.GetDeployConfigurations(pf)
	if err != nil {
		genlog.Debug("helm: trust suppressions skipped", "error", err)
		return nil
	}
	var out []pfmodel.VulnerabilitySuppress
	for _, config := range append([]string{pfmodel.DeployDefault}, names...) {
		units, err := pfmodel.GetDeployUnits(pf, config)
		if err != nil {
			genlog.Debug("helm: trust suppressions skipped", "configuration", config, "error", err)
			continue
		}
		for _, u := range units {
			for _, word := range u.Trust.Requires {
				for _, id := range trustMisconfigs[word] {
					if !slices.ContainsFunc(out, func(e pfmodel.VulnerabilitySuppress) bool { return e.ID == id }) {
						genlog.Debug("helm: trust suppression", "configuration", config, "unit", u.Name, "word", word, "id", id)
						out = append(out, pfmodel.VulnerabilitySuppress{ID: id, Reason: "by design, " + u.Name + " declares trust.requires " + word})
					}
				}
			}
		}
	}
	return out
}
