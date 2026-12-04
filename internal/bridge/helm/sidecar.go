// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package helm

import (
	"strings"

	"kiota.ch/projectfile/core/v2/pkg/genlog"

	"projectfile.org/projectfile/bridge/v4/internal/derive/deployunit"
	"projectfile.org/projectfile/bridge/v4/internal/pfmodel"
)

// lowerUnits lowers each unit to a chart, folding a unit whose keep another unit shares into that unit's Pod as a sidecar.
func (l *lowering) lowerUnits(units []pfmodel.DeployUnit) []chart {
	byName := map[string]pfmodel.DeployUnit{}
	for _, u := range units {
		byName[u.Name] = u
	}
	hosts := map[string]string{}
	for _, u := range units {
		for _, k := range u.Keeps {
			owner, _, _ := strings.Cut(k.From, ".")
			if owner == "" {
				continue
			}
			if prev, ok := hosts[owner]; ok && prev != u.Name {
				l.fail("%s.%s.%s.keeps.%s.from: helm runs %s as a sidecar of one unit, and %s shares it too", deployNS, l.config, u.Name, k.Name, owner, prev)
				continue
			}
			hosts[owner] = u.Name
		}
	}
	charts := make([]chart, 0, len(units))
	for _, u := range units {
		if host, ok := hosts[u.Name]; ok {
			genlog.Debug("helm: unit runs as a sidecar", "configuration", l.config, "unit", u.Name, "pod", host)
			continue
		}
		c := l.unit(u)
		for _, owner := range deployunit.SortedKeys(hosts) {
			if hosts[owner] != u.Name {
				continue
			}
			o, ok := byName[owner]
			if !ok {
				l.fail("%s.%s.%s.keeps: a keep shares unit %q, which this configuration does not run", deployNS, l.config, u.Name, owner)
				continue
			}
			l.fold(&c, u, o)
		}
		charts = append(charts, c)
	}
	return charts
}

// fold runs the owner unit as a sidecar in the chart of the unit sharing its keeps, the owner writing them and the host mounting them.
func (l *lowering) fold(c *chart, host, owner pfmodel.DeployUnit) {
	at := deployNS + "." + l.config + "." + owner.Name
	genlog.Debug("helm: fold sidecar", "configuration", l.config, "unit", owner.Name, "pod", host.Name, "shape", host.Shape)
	if host.Shape != "singleton" {
		l.fail("%s: helm runs it as a sidecar of %s, which needs shape singleton, not %s", at, host.Name, host.Shape)
		return
	}
	if len(owner.Offers) > 0 || len(owner.Needs) > 0 || len(owner.Trust.Requires) > 0 {
		l.fail("%s: helm cannot run a sidecar that offers, needs or requires trust yet", at)
		return
	}
	sl := *l
	sl.sidecar, sl.errs = true, nil
	oc := sl.unit(owner)
	l.errs = append(l.errs, sl.errs...)
	if oc.values.Secret != nil {
		l.fail("%s: helm cannot hand a sidecar its secrets yet", at)
		return
	}
	side := libSidecar{Image: oc.values.Image, Command: oc.values.Command, Env: oc.values.Env, Size: oc.values.Size, Probes: oc.values.Probes, Scratch: oc.values.Scratch}
	v := &c.values
	for _, k := range host.Keeps {
		unit, keep, _ := strings.Cut(k.From, ".")
		if unit != owner.Name {
			continue
		}
		p, ok := oc.values.Persistence[keep]
		if !ok {
			l.fail("%s.%s.%s.keeps.%s.from: %s keeps no %q", deployNS, l.config, host.Name, k.Name, owner.Name, keep)
			continue
		}
		if _, clash := v.Persistence[keep]; clash {
			l.fail("%s.%s.%s.keeps.%s.from: %s keeps its own %q too", deployNS, l.config, host.Name, k.Name, host.Name, keep)
			continue
		}
		genlog.Debug("helm: shared keep", "pod", host.Name, "keep", keep, "owner", owner.Name, "at", k.At, "read-only", k.ReadOnly)
		if v.Persistence == nil {
			v.Persistence = map[string]libPersist{}
		}
		v.Persistence[keep] = libPersist{Path: k.At, Worth: p.Worth, ReadOnly: k.ReadOnly}
		side.Mounts = append(side.Mounts, libSidecarMount{Persistence: keep, Path: p.Path})
		c.note("persistence."+keep, deployunit.Origin(l.pf, l.config, owner, "keeps")+"."+keep+", shared by "+host.Name)
	}
	if len(side.Mounts) != len(oc.values.Persistence) {
		l.fail("%s.keeps: helm runs a sidecar only with every keep it owns shared by %s", at, host.Name)
		return
	}
	if v.Sidecars == nil {
		v.Sidecars = map[string]libSidecar{}
	}
	v.Sidecars[owner.Name] = side
	if side.Image.Repository == "" {
		genlog.Debug("helm: sidecar image owed", "unit", owner.Name, "runs", owner.Runs, "tag", side.Image.Tag)
		if c.owedImages == nil {
			c.owedImages = map[string]string{}
		}
		c.owedImages[owner.Name] = owner.Runs
	}
	c.note("sidecars", "unit "+owner.Name+" ← "+deployunit.Origin(l.pf, l.config, owner, "runs"))
}
