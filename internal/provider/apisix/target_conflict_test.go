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
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	adctypes "github.com/apache/apisix-ingress-controller/api/adc"
	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
	apiv2 "github.com/apache/apisix-ingress-controller/api/v2"
	adcclient "github.com/apache/apisix-ingress-controller/internal/adc/client"
	"github.com/apache/apisix-ingress-controller/internal/adc/translator"
	"github.com/apache/apisix-ingress-controller/internal/controller/label"
	"github.com/apache/apisix-ingress-controller/internal/provider"
	"github.com/apache/apisix-ingress-controller/internal/types"
	"github.com/apache/apisix-ingress-controller/internal/utils"
)

var conflictTestEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func gatewayProxyKey(name string) types.NamespacedNameKind {
	return types.NamespacedNameKind{Namespace: "default", Name: name, Kind: types.KindGatewayProxy}
}

func conflictTestConfig(name string, createdAfter time.Duration, targets ...string) adctypes.Config {
	return adctypes.Config{
		Name:        gatewayProxyKey(name).String(),
		BackendType: "apisix",
		ServerAddrs: []string{"http://apisix:9180"},
		Targets:     targets,
		CreatedAt:   conflictTestEpoch.Add(createdAfter),
	}
}

func TestResolveTargetConflicts(t *testing.T) {
	cases := []struct {
		name    string
		configs []adctypes.Config
		unused  []string
		want    map[string]targetConflict
	}{
		{
			name: "distinct targets do not conflict",
			configs: []adctypes.Config{
				conflictTestConfig("a", 0, "Service default/a:9180"),
				conflictTestConfig("b", time.Second, "Service default/b:9180"),
			},
			want: map[string]targetConflict{},
		},
		{
			name: "the earliest created GatewayProxy wins",
			configs: []adctypes.Config{
				conflictTestConfig("a", time.Second, "Service default/x:9180"),
				conflictTestConfig("b", 0, "Service default/x:9180", "endpoint 10.0.0.1:9180"),
			},
			want: map[string]targetConflict{
				"a": {holder: "default/b", targets: []string{"Service default/x:9180"}},
			},
		},
		{
			name: "the name breaks a creation time tie",
			configs: []adctypes.Config{
				conflictTestConfig("b", 0, "Service default/x:9180"),
				conflictTestConfig("a", 0, "Service default/x:9180"),
			},
			want: map[string]targetConflict{
				"b": {holder: "default/a", targets: []string{"Service default/x:9180"}},
			},
		},
		{
			name: "a referenced GatewayProxy wins over an older unreferenced one",
			configs: []adctypes.Config{
				conflictTestConfig("old", 0, "Service default/x:9180"),
				conflictTestConfig("new", time.Second, "Service default/x:9180"),
			},
			unused: []string{"old"},
			want: map[string]targetConflict{
				"old": {holder: "default/new", targets: []string{"Service default/x:9180"}},
			},
		},
		{
			name: "a GatewayProxy that is not synced does not block others",
			configs: []adctypes.Config{
				conflictTestConfig("a", 0, "Service default/x:9180"),
				conflictTestConfig("b", time.Second, "Service default/x:9180", "Service default/y:9180"),
				conflictTestConfig("c", 2*time.Second, "Service default/y:9180"),
			},
			want: map[string]targetConflict{
				"b": {holder: "default/a", targets: []string{"Service default/x:9180"}},
			},
		},
		{
			name: "a config without targets never conflicts",
			configs: []adctypes.Config{
				conflictTestConfig("a", 0),
				conflictTestConfig("b", time.Second),
			},
			want: map[string]targetConflict{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configs := map[types.NamespacedNameKind]adctypes.Config{}
			for _, cfg := range tc.configs {
				var key types.NamespacedNameKind
				require.NoError(t, key.FromString(cfg.Name))
				configs[key] = cfg
			}
			unused := map[types.NamespacedNameKind]bool{}
			for _, name := range tc.unused {
				unused[gatewayProxyKey(name)] = true
			}

			got := resolveTargetConflicts(configs, func(key types.NamespacedNameKind) bool { return !unused[key] })

			want := map[types.NamespacedNameKind]targetConflict{}
			for name, conflict := range tc.want {
				want[gatewayProxyKey(name)] = conflict
			}
			assert.Equal(t, want, got)
		})
	}
}

func recordPushedConfigs(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var pushed []string
	withMockADCServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req adcclient.ADCServerRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		mu.Lock()
		pushed = append(pushed, req.Task.Opts.CacheKey)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(adctypes.SyncResult{Status: adctypes.StatusSuccess})
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		defer func() { pushed = nil }()
		return pushed
	}
}

func dataPlaneAvailableWritten(t *testing.T, updater *fakeUpdater, name string) *metav1.Condition {
	t.Helper()
	var cond *metav1.Condition
	for _, u := range updater.updates {
		if u.NamespacedName != gatewayProxyKey(name).NamespacedName() {
			continue
		}
		gp := u.Mutator.Mutate(&v1alpha1.GatewayProxy{}).(*v1alpha1.GatewayProxy)
		for i := range gp.Status.Conditions {
			if gp.Status.Conditions[i].Type == GatewayProxyConditionDataPlaneAvailable {
				cond = &gp.Status.Conditions[i]
			}
		}
	}
	return cond
}

// TestSyncSkipsGatewayProxyThatSharesATarget covers the sync side of a target conflict:
// only the earliest created GatewayProxy is pushed, the other one is reported on its
// status instead, and takes over once the holder is gone.
func TestSyncSkipsGatewayProxyThatSharesATarget(t *testing.T) {
	pushed := recordPushedConfigs(t)
	updater := &fakeUpdater{}
	d := newTestProvider(t)
	d.updater = updater

	first := conflictTestConfig("first", 0, "Service default/apisix-admin:9180")
	second := conflictTestConfig("second", time.Second, "Service default/apisix-admin:9180")
	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-1", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("first"): first})
	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-2", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("second"): second})

	require.NoError(t, d.sync(context.Background()))
	assert.Equal(t, []string{first.Name}, pushed())

	cond := dataPlaneAvailableWritten(t, updater, "second")
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionFalse, cond.Status)
	assert.Equal(t, GatewayProxyReasonTargetConflict, cond.Reason)
	assert.Contains(t, cond.Message, "[Service default/apisix-admin:9180] already synced by GatewayProxy default/first")

	d.configManager.DeleteConfig(gatewayProxyKey("first"))
	updater.updates = nil

	require.NoError(t, d.sync(context.Background()))
	assert.Equal(t, []string{second.Name}, pushed())
	cond = dataPlaneAvailableWritten(t, updater, "second")
	require.NotNil(t, cond)
	assert.Equal(t, metav1.ConditionTrue, cond.Status)
}

// TestSyncKeepsResourceFailuresOfASkippedGatewayProxy covers the resources of a
// GatewayProxy that is skipped for a target conflict: they are not synced this round, so a
// sync error recorded for them earlier must not be cleared, unless the resource has moved
// to another GatewayProxy since.
func TestSyncKeepsResourceFailuresOfASkippedGatewayProxy(t *testing.T) {
	recordPushedConfigs(t)
	updater := &fakeUpdater{}
	d := newTestProvider(t)
	d.updater = updater

	first := conflictTestConfig("first", 0, "Service default/apisix-admin:9180")
	second := conflictTestConfig("second", time.Second, "Service default/apisix-admin:9180")
	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-1", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("first"): first})
	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-2", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("second"): second})

	firstRoute := types.NamespacedNameKind{Namespace: "default", Name: "first-route", Kind: types.KindApisixRoute}
	secondRoute := types.NamespacedNameKind{Namespace: "default", Name: "second-route", Kind: types.KindApisixRoute}
	// movedRoute failed through the second GatewayProxy and was then moved to the first.
	movedRoute := types.NamespacedNameKind{Namespace: "default", Name: "moved-route", Kind: types.KindApisixRoute}
	d.configManager.Update(firstRoute, map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("first"): first})
	d.configManager.Update(secondRoute, map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("second"): second})
	d.configManager.Update(movedRoute, map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey("first"): first})
	const syncFailure = "unknown plugin"
	d.resourceFailures = map[string]map[types.NamespacedNameKind][]string{
		first.Name:  {firstRoute: {syncFailure}},
		second.Name: {secondRoute: {syncFailure}, movedRoute: {syncFailure}},
	}

	require.NoError(t, d.sync(context.Background()))

	accepted := map[string]bool{}
	for _, u := range updater.updates {
		if _, ok := u.Resource.(*apiv2.ApisixRoute); ok {
			route := u.Mutator.Mutate(&apiv2.ApisixRoute{}).(*apiv2.ApisixRoute)
			for _, c := range route.Status.Conditions {
				if c.Type == string(apiv2.ConditionTypeAccepted) {
					accepted[u.NamespacedName.Name] = c.Status == metav1.ConditionTrue
				}
			}
		}
	}
	assert.Equal(t, map[string]bool{firstRoute.Name: true, secondRoute.Name: false, movedRoute.Name: true}, accepted)
	assert.Equal(t, map[string]map[types.NamespacedNameKind][]string{
		second.Name: {secondRoute: {syncFailure}},
	}, d.resourceFailures)
}

// TestDeleteDoesNotPushAConfigThatLostItsTarget covers moving a Gateway to another
// GatewayProxy for the same target: deleting the old Gateway leaves the old GatewayProxy
// without referrers, and pushing its now empty resource set would wipe what the
// GatewayProxy still in use synced to the same target.
func TestDeleteDoesNotPushAConfigThatLostItsTarget(t *testing.T) {
	pushed := recordPushedConfigs(t)
	d := newTestProvider(t)

	oldGateway := &gatewayv1.Gateway{
		TypeMeta:   metav1.TypeMeta{Kind: types.KindGateway, APIVersion: gatewayv1.GroupVersion.String()},
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "old"},
	}
	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "old", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{
			gatewayProxyKey("old"): conflictTestConfig("old", 0, "Service default/apisix-admin:9180"),
		})
	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "new", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{
			gatewayProxyKey("new"): conflictTestConfig("new", time.Second, "Service default/apisix-admin:9180"),
		})

	require.NoError(t, d.Delete(context.Background(), oldGateway))
	assert.Empty(t, pushed())
	require.Len(t, d.syncCh, 1, "the GatewayProxy that takes the target over must be pushed by a full sync")
}

// TestDeletingTheHolderTriggersAFullSync covers the takeover after the GatewayProxy that
// holds a shared target is deleted: the other GatewayProxy's resources were never pushed,
// and no other change may trigger a sync for them.
func TestDeletingTheHolderTriggersAFullSync(t *testing.T) {
	holder := &v1alpha1.GatewayProxy{
		TypeMeta:   metav1.TypeMeta{Kind: types.KindGatewayProxy, APIVersion: v1alpha1.GroupVersion.String()},
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "first"},
	}
	for name, remove := range map[string]func(*apisixProvider) error{
		"the holder is deleted": func(d *apisixProvider) error {
			return d.Delete(context.Background(), holder)
		},
		"the holder no longer has a control plane": func(d *apisixProvider) error {
			return d.Update(context.Background(), provider.NewDefaultTranslateContext(context.Background()), holder)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newTestProvider(t)
			d.translator = translator.NewTranslator(logr.Discard(), "")

			d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-1", Kind: types.KindGateway},
				map[types.NamespacedNameKind]adctypes.Config{
					gatewayProxyKey("first"): conflictTestConfig("first", 0, "Service default/apisix-admin:9180"),
				})
			require.NoError(t, remove(d))
			assert.Empty(t, d.syncCh, "removing a GatewayProxy that shares no target must not trigger a sync")

			d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-1", Kind: types.KindGateway},
				map[types.NamespacedNameKind]adctypes.Config{
					gatewayProxyKey("first"): conflictTestConfig("first", 0, "Service default/apisix-admin:9180"),
				})
			d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-2", Kind: types.KindGateway},
				map[types.NamespacedNameKind]adctypes.Config{
					gatewayProxyKey("second"): conflictTestConfig("second", time.Second, "Service default/apisix-admin:9180"),
				})
			require.NoError(t, remove(d))
			assert.Len(t, d.syncCh, 1)
		})
	}
}

// TestDeletedGatewayProxyKeepsItsResources covers a GatewayProxy deleted while an
// IngressClass still references it: the routes belong to the IngressClass, so they are kept
// for a GatewayProxy recreated with the same name, and a route deleted or moved to another
// GatewayProxy meanwhile is still removed from the deleted one.
func TestDeletedGatewayProxyKeepsItsResources(t *testing.T) {
	const deletedName, otherName, routeName = "recreated", "other", "route"
	deleted := &v1alpha1.GatewayProxy{
		TypeMeta:   metav1.TypeMeta{Kind: types.KindGatewayProxy, APIVersion: v1alpha1.GroupVersion.String()},
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: deletedName},
	}
	route := &gatewayv1.HTTPRoute{
		TypeMeta:   metav1.TypeMeta{Kind: types.KindHTTPRoute, APIVersion: gatewayv1.GroupVersion.String()},
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: routeName},
	}
	deletedConfig := conflictTestConfig(deletedName, 0, "Service default/apisix-a:9180")
	otherConfig := conflictTestConfig(otherName, 0, "Service default/apisix-b:9180")
	apply := func(d *apisixProvider, configs map[types.NamespacedNameKind]adctypes.Config) {
		service := adctypes.NewDefaultService()
		service.Name, service.ID, service.Labels = routeName, routeName, label.GenLabel(route)
		require.NoError(t, d.applyResourceState(utils.NamespacedNameKind(route), configs, []string{adctypes.TypeService},
			&adctypes.Resources{Services: []*adctypes.Service{service}}, service.Labels, pluginsNone))
	}
	servicesOf := func(d *apisixProvider, config adctypes.Config) int {
		resources, err := d.store.GetResources(config.Name)
		require.NoError(t, err)
		return len(resources.Services)
	}

	for _, tc := range []struct {
		name                   string
		meanwhile              func(d *apisixProvider)
		wantDeleted, wantOther int
	}{
		{name: "the route is kept", meanwhile: func(*apisixProvider) {}, wantDeleted: 1},
		{
			name:      "the route is deleted",
			meanwhile: func(d *apisixProvider) { require.NoError(t, d.Delete(context.Background(), route)) },
		},
		{
			name: "the route moves to another GatewayProxy",
			meanwhile: func(d *apisixProvider) {
				apply(d, map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey(otherName): otherConfig})
			},
			wantOther: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestProvider(t)
			apply(d, map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey(deletedName): deletedConfig})

			require.NoError(t, d.Delete(context.Background(), deleted))
			tc.meanwhile(d)
			d.configManager.UpdateConfig(gatewayProxyKey(deletedName), deletedConfig)

			assert.Equal(t, tc.wantDeleted, servicesOf(d, deletedConfig))
			assert.Equal(t, tc.wantOther, servicesOf(d, otherConfig))
		})
	}
}

// TestEvictedConfigOfADeletedGatewayProxyKeepsOffAHeldTarget covers deleting a referrer
// of a GatewayProxy skipped for a target conflict while the GatewayProxy itself is being
// deleted: its evicted config is gone by the time it is pushed, and must still not push
// its empty resources to the target another GatewayProxy holds.
func TestEvictedConfigOfADeletedGatewayProxyKeepsOffAHeldTarget(t *testing.T) {
	pushed := recordPushedConfigs(t)
	d := newTestProvider(t)

	evicted := map[types.NamespacedNameKind]adctypes.Config{
		gatewayProxyKey("second"): conflictTestConfig("second", time.Second, "Service default/apisix-admin:9180"),
	}
	d.syncEvictedConfigsNow(context.Background(), evicted)
	assert.Equal(t, []string{gatewayProxyKey("second").String()}, pushed(),
		"an evicted config that shares no target cleans up its target")

	d.configManager.Update(types.NamespacedNameKind{Namespace: "default", Name: "gw-1", Kind: types.KindGateway},
		map[types.NamespacedNameKind]adctypes.Config{
			gatewayProxyKey("first"): conflictTestConfig("first", 0, "Service default/apisix-admin:9180"),
		})
	d.syncEvictedConfigsNow(context.Background(), evicted)
	assert.Empty(t, pushed())
}

// TestSyncSkipsAGatewayProxyDeletedMeanwhile covers deleting a GatewayProxy while a full
// sync pushes another one: its resources are dropped with it, and pushing what is left to
// the target the sync took from its snapshot would wipe that target.
func TestSyncSkipsAGatewayProxyDeletedMeanwhile(t *testing.T) {
	ctx := context.Background()
	var d *apisixProvider
	var mu sync.Mutex
	var pushed []string
	withMockADCServer(t, func(w http.ResponseWriter, r *http.Request) {
		var req adcclient.ADCServerRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		mu.Lock()
		pushed = append(pushed, req.Task.Opts.CacheKey)
		first := len(pushed) == 1
		mu.Unlock()
		if first {
			// Delete the other GatewayProxy while this one is being pushed.
			other := "a"
			if req.Task.Opts.CacheKey == gatewayProxyKey("a").String() {
				other = "b"
			}
			require.NoError(t, d.Delete(ctx, &v1alpha1.GatewayProxy{
				TypeMeta:   metav1.TypeMeta{Kind: types.KindGatewayProxy, APIVersion: v1alpha1.GroupVersion.String()},
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: other},
			}))
		}
		_ = json.NewEncoder(w).Encode(adctypes.SyncResult{Status: adctypes.StatusSuccess})
	})
	d = newTestProvider(t)
	d.updater = &fakeUpdater{}

	for _, name := range []string{"a", "b"} {
		config := conflictTestConfig(name, 0, "Service default/apisix-"+name+":9180")
		route := types.NamespacedNameKind{Namespace: "default", Name: "route-" + name, Kind: types.KindHTTPRoute}
		d.configManager.Update(route, map[types.NamespacedNameKind]adctypes.Config{gatewayProxyKey(name): config})
		service := adctypes.NewDefaultService()
		service.Name, service.ID, service.Labels = route.Name, route.Name, labelsOf(route)
		require.NoError(t, d.store.Insert(config.Name, []string{adctypes.TypeService},
			&adctypes.Resources{Services: []*adctypes.Service{service}}, service.Labels))
	}

	require.NoError(t, d.sync(ctx))
	assert.Len(t, pushed, 1, "the GatewayProxy deleted during the sync must not be pushed")
}
