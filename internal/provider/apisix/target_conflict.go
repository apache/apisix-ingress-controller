// Licensed to the Apache Software Foundation (ASF) under one
// or more contributor license agreements.  See the NOTICE file
// distributed with this work for additional information
// regarding copyright ownership.  The ASF licenses this file
// to you under the Apache License, Version 2.0 (the
// "License"); you may not use this file except in compliance
// with the License.  You may obtain a copy of the License at
//
//   http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package apisix

import (
	"fmt"
	"slices"
	"strings"

	adctypes "github.com/apache/apisix-ingress-controller/api/adc"
	"github.com/apache/apisix-ingress-controller/internal/types"
)

// targetConflict is why a config is not synced: holder is already synced to targets.
// When several holders are involved, only the first one is reported.
type targetConflict struct {
	holder  string
	targets []string
}

func (c targetConflict) message() string {
	return fmt.Sprintf("[%s] already synced by GatewayProxy %s; this GatewayProxy is not synced while it shares a target with it",
		strings.Join(c.targets, ", "), c.holder)
}

// resolveTargetConflicts picks the one config synced to each target that several configs
// write to; every other config sharing a target with it is returned and must not be
// synced, as a full sync would delete what the holder wrote.
//
// Configs referenced by a Gateway or an IngressClass go first, before configs that are
// only still around to clean up after their last referrer. Then the earliest created
// GatewayProxy wins, with the name as tie-breaker. The outcome only depends on the
// current configs, never on an earlier round, so it survives restarts and leader changes,
// and deleting the holder hands its targets to the next config in line.
//
// A config that loses claims nothing, so it does not block a third config that only
// shares a different target with it.
func resolveTargetConflicts(
	configs map[types.NamespacedNameKind]adctypes.Config,
	inUse func(types.NamespacedNameKind) bool,
) map[types.NamespacedNameKind]targetConflict {
	type candidate struct {
		key   types.NamespacedNameKind
		cfg   adctypes.Config
		inUse bool
	}
	candidates := make([]candidate, 0, len(configs))
	for key, cfg := range configs {
		if len(cfg.Targets) > 0 {
			candidates = append(candidates, candidate{key: key, cfg: cfg, inUse: inUse(key)})
		}
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if a.inUse != b.inUse {
			if a.inUse {
				return -1
			}
			return 1
		}
		if c := a.cfg.CreatedAt.Compare(b.cfg.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.cfg.Name, b.cfg.Name)
	})

	holders := map[string]string{}
	conflicts := map[types.NamespacedNameKind]targetConflict{}
	for _, c := range candidates {
		var conflict targetConflict
		for _, target := range c.cfg.Targets {
			holder, ok := holders[target]
			if !ok || (conflict.holder != "" && conflict.holder != holder) {
				continue
			}
			conflict.holder = holder
			conflict.targets = append(conflict.targets, target)
		}
		if len(conflict.targets) > 0 {
			conflicts[c.key] = conflict
			continue
		}
		for _, target := range c.cfg.Targets {
			holders[target] = c.key.NamespacedName().String()
		}
	}
	return conflicts
}

// configsAndTargetConflicts returns every config known and its target conflicts, both
// from one snapshot so that a sync pushes the configs the conflicts were resolved for.
func (d *apisixProvider) configsAndTargetConflicts() (
	map[types.NamespacedNameKind]adctypes.Config,
	map[types.NamespacedNameKind]targetConflict,
) {
	configs, inUse := d.configManager.ListReferenced(isGatewayProxyReferrer)
	return configs, resolveTargetConflicts(configs, func(key types.NamespacedNameKind) bool { return inUse[key] })
}

// evictedTargetConflicts resolves target conflicts for pushing evicted configs. An evicted
// config can be gone by now, e.g. as its GatewayProxy was deleted meanwhile, and must still
// not push to a target another config holds.
func (d *apisixProvider) evictedTargetConflicts(
	evicted map[types.NamespacedNameKind]adctypes.Config,
) map[types.NamespacedNameKind]targetConflict {
	configs, inUse := d.configManager.ListReferenced(isGatewayProxyReferrer)
	for key, cfg := range evicted {
		configs[key] = cfg
	}
	return resolveTargetConflicts(configs, func(key types.NamespacedNameKind) bool { return inUse[key] })
}

// targetConflicts resolves target conflicts among every config currently known.
func (d *apisixProvider) targetConflicts() map[types.NamespacedNameKind]targetConflict {
	_, conflicts := d.configsAndTargetConflicts()
	return conflicts
}

// hasTargetConflicts reports whether any GatewayProxy is skipped for a target conflict.
// Removing a GatewayProxy or one of its referrers can then hand a target to one whose
// resources were never pushed, which only a full sync does.
func (d *apisixProvider) hasTargetConflicts() bool {
	return len(d.targetConflicts()) > 0
}
