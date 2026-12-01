// SPDX-FileCopyrightText: 2026 Damián Búho <damian.buho@proton.me>
//
// SPDX-License-Identifier: MIT

package helm

import (
	"reflect"

	"go.yaml.in/yaml/v3"
)

// toMap turns library values into the generic map their values.yaml holds.
func toMap(v libValues) map[string]any {
	out := map[string]any{}
	raw, _ := yaml.Marshal(v)
	_ = yaml.Unmarshal(raw, &out)
	return out
}

// diffMaps returns the RFC 7386 patch that turns from into to: changed keys, null for removed ones, maps recursed, lists whole.
func diffMaps(from, to map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range to {
		old, had := from[k]
		switch {
		case !had:
			out[k] = v
		case reflect.DeepEqual(old, v):
		default:
			om, oldIsMap := old.(map[string]any)
			nm, newIsMap := v.(map[string]any)
			if oldIsMap && newIsMap {
				out[k] = diffMaps(om, nm)
				continue
			}
			out[k] = v
		}
	}
	for k := range from {
		if _, kept := to[k]; !kept {
			out[k] = nil
		}
	}
	return out
}
