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
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	adctypes "github.com/apache/apisix-ingress-controller/api/adc"
	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
	apiv2 "github.com/apache/apisix-ingress-controller/api/v2"
	"github.com/apache/apisix-ingress-controller/internal/adc/cache"
	adcclient "github.com/apache/apisix-ingress-controller/internal/adc/client"
	"github.com/apache/apisix-ingress-controller/internal/adc/translator"
	"github.com/apache/apisix-ingress-controller/internal/controller/label"
	"github.com/apache/apisix-ingress-controller/internal/controller/status"
	"github.com/apache/apisix-ingress-controller/internal/manager/readiness"
	"github.com/apache/apisix-ingress-controller/internal/provider"
	"github.com/apache/apisix-ingress-controller/internal/provider/common"
	"github.com/apache/apisix-ingress-controller/internal/types"
	"github.com/apache/apisix-ingress-controller/internal/utils"
	pkgmetrics "github.com/apache/apisix-ingress-controller/pkg/metrics"
)

const (
	ProviderTypeAPISIX = "apisix"

	RetryBaseDelay = 1 * time.Second
	RetryMaxDelay  = 1000 * time.Second

	MinSyncPeriod = 1 * time.Second
)

// pluginSource says whose global_rules and plugin_metadata a translate result carries.
type pluginSource int

const (
	pluginsNone pluginSource = iota
	// pluginsFromGatewayProxy is GatewayProxy.Spec.Plugins and .PluginMetadata, owned by
	// each target config's GatewayProxy rather than the Gateway or IngressClass that was
	// reconciled.
	pluginsFromGatewayProxy
	// pluginsFromResource is the reconciled resource's own global rules.
	pluginsFromResource
)

// apisixProvider owns AIC's own view of what should be live: which Kubernetes resource
// targets which GatewayProxy config (configManager) and the merged, translated resource
// snapshot per config (store). It builds the input the adc client package needs and hands
// it over on every call; the client package holds none of this state itself.
type apisixProvider struct {
	provider.Options
	sync.Mutex

	translator *translator.Translator

	store         *cache.Store
	configManager *common.ConfigManager[types.NamespacedNameKind, adctypes.Config]
	debugProvider *common.ADCDebugProvider

	// syncLocks serializes, per cacheKey, reading that GatewayProxy's current resource
	// snapshot together with pushing it
	syncLocks *keyedMutex

	// standaloneSyncer owns apisix-standalone's ADC diff-baseline recovery: the
	// BypassCache decision, the one retry for a stale conf_version, and the per-term
	// record of which cacheKeys it has rebuilt. Unused for every other backend type.
	standaloneSyncer *adcclient.StandaloneSyncer

	updater status.Updater
	// resourceFailures holds, per config name, which non-GatewayProxy resources currently
	// have a sync error recorded, so the next round that stops seeing one can clear it.
	// GatewayProxy keeps no such history: see updateStatusFromSyncResults.
	resourceFailures map[string]map[types.NamespacedNameKind][]string

	readier readiness.ReadinessManager

	syncCh chan struct{}

	client *adcclient.Client
	log    logr.Logger
}

func New(log logr.Logger, updater status.Updater, readier readiness.ReadinessManager, opts ...provider.Option) (provider.Provider, error) {
	o := provider.Options{}
	o.ApplyOptions(opts)
	if o.DefaultBackendMode == "" {
		o.DefaultBackendMode = ProviderTypeAPISIX
	}

	logger := log.WithName("provider")

	cli, err := adcclient.New(logger, o.DefaultBackendMode, o.SyncTimeout)
	if err != nil {
		return nil, err
	}

	store := cache.NewStore(logger)
	configManager := common.NewConfigManager[types.NamespacedNameKind, adctypes.Config]()

	return &apisixProvider{
		client:           cli,
		store:            store,
		configManager:    configManager,
		debugProvider:    common.NewADCDebugProvider(store, configManager),
		syncLocks:        newKeyedMutex(),
		standaloneSyncer: adcclient.NewStandaloneSyncer(cli, logger),
		Options:          o,
		translator:       translator.NewTranslator(log, o.ListenerPortMatchMode),
		updater:          updater,
		readier:          readier,
		syncCh:           make(chan struct{}, 1),
		log:              logger,
	}, nil
}

func (d *apisixProvider) Register(pathPrefix string, mux *http.ServeMux) {
	d.debugProvider.SetupHandler(pathPrefix, mux)
}

func (d *apisixProvider) Update(ctx context.Context, tctx *provider.TranslateContext, obj client.Object) error {
	d.log.V(1).Info("updating object", "object", utils.NamespacedNameKind(obj))
	var (
		result        *translator.TranslateResult
		resourceTypes []string
		plugins       pluginSource
		err           error
	)

	rk := utils.NamespacedNameKind(obj)

	switch t := obj.(type) {
	case *gatewayv1.HTTPRoute:
		result, err = d.translator.TranslateHTTPRoute(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService)
	case *gatewayv1.TCPRoute:
		result, err = d.translator.TranslateTCPRoute(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService)
	case *gatewayv1.UDPRoute:
		result, err = d.translator.TranslateUDPRoute(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService)
	case *gatewayv1.TLSRoute:
		result, err = d.translator.TranslateTLSRoute(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService)
	case *gatewayv1.GRPCRoute:
		result, err = d.translator.TranslateGRPCRoute(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService)
	case *gatewayv1.Gateway:
		result, err = d.translator.TranslateGateway(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeSSL)
		plugins = pluginsFromGatewayProxy
	case *networkingv1.Ingress:
		result, err = d.translator.TranslateIngress(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService, adctypes.TypeSSL)
	case *v1alpha1.Consumer:
		result, err = d.translator.TranslateConsumerV1alpha1(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeConsumer)
	case *networkingv1.IngressClass:
		result, err = d.translator.TranslateIngressClass(tctx, t.DeepCopy())
		plugins = pluginsFromGatewayProxy
	case *apiv2.ApisixRoute:
		result, err = d.translator.TranslateApisixRoute(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeService)
	case *apiv2.ApisixGlobalRule:
		result, err = d.translator.TranslateApisixGlobalRule(tctx, t.DeepCopy())
		plugins = pluginsFromResource
	case *apiv2.ApisixTls:
		result, err = d.translator.TranslateApisixTls(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeSSL)
	case *apiv2.ApisixConsumer:
		result, err = d.translator.TranslateApisixConsumer(tctx, t.DeepCopy())
		resourceTypes = append(resourceTypes, adctypes.TypeConsumer)
	case *v1alpha1.GatewayProxy:
		return d.updateConfigForGatewayProxy(tctx, t)
	}
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}

	configs, err := d.buildConfig(tctx, rk)
	if err != nil {
		return err
	}

	if len(configs) == 0 {
		return nil
	}

	defer d.syncNotify()

	resources := &adctypes.Resources{
		GlobalRules:    result.GlobalRules,
		PluginMetadata: result.PluginMetadata,
		Services:       result.Services,
		SSLs:           result.SSL,
		Consumers:      result.Consumers,
	}
	labels := label.GenLabel(obj)
	d.log.V(1).Info("updating config", "resourceKey", rk, "configs", configs, "resourceTypes", resourceTypes)

	return d.applyResourceState(rk, configs, resourceTypes, resources, labels, plugins)
}

func (d *apisixProvider) Delete(ctx context.Context, obj client.Object) error {
	d.log.V(1).Info("deleting object", "object", utils.NamespacedNameKind(obj))

	if _, ok := obj.(*v1alpha1.GatewayProxy); ok {
		d.removeGatewayProxyConfig(utils.NamespacedNameKind(obj))
		return nil
	}

	var (
		resourceTypes []string
		labels        map[string]string
		plugins       pluginSource
		// IngressClass deletion clears its config; Gateways can share a config.
		wholeConfig   bool
		immediateSync bool
	)
	switch obj.(type) {
	case *gatewayv1.HTTPRoute, *apiv2.ApisixRoute, *gatewayv1.GRPCRoute, *gatewayv1.TCPRoute, *gatewayv1.UDPRoute, *gatewayv1.TLSRoute:
		resourceTypes = append(resourceTypes, adctypes.TypeService)
		labels = label.GenLabel(obj)
	case *gatewayv1.Gateway:
		resourceTypes = append(resourceTypes, adctypes.TypeSSL)
		labels = label.GenLabel(obj)
		plugins = pluginsFromGatewayProxy
		immediateSync = true
	case *networkingv1.IngressClass:
		wholeConfig = true
		immediateSync = true
	case *networkingv1.Ingress:
		resourceTypes = append(resourceTypes, adctypes.TypeService, adctypes.TypeSSL)
		labels = label.GenLabel(obj)
	case *v1alpha1.Consumer:
		resourceTypes = append(resourceTypes, adctypes.TypeConsumer)
		labels = label.GenLabel(obj)
	case *apiv2.ApisixGlobalRule:
		plugins = pluginsFromResource
		labels = label.GenLabel(obj)
	case *apiv2.ApisixTls:
		resourceTypes = append(resourceTypes, adctypes.TypeSSL)
		labels = label.GenLabel(obj)
	case *apiv2.ApisixConsumer:
		resourceTypes = append(resourceTypes, adctypes.TypeConsumer)
		labels = label.GenLabel(obj)
	}
	nnk := utils.NamespacedNameKind(obj)
	handsOverTargets := immediateSync && d.hasTargetConflicts()

	removed, err := d.removeResourceState(nnk, resourceTypes, labels, plugins, wholeConfig)
	if err != nil {
		return err
	}
	// Push deletions immediately even when the deleted resource was the last
	// source of a config and no scheduled sync will pick it up.
	if immediateSync {
		d.syncEvictedConfigsNow(ctx, removed)
		if handsOverTargets {
			d.syncNotify()
		}
		return nil
	}
	// Syncing pushes the whole store to every data plane. Objects this controller never
	// configured delete nothing, and reconciles for them are frequent, so notify only
	// when the store actually changed.
	if len(removed) > 0 {
		d.syncNotify()
	}
	return nil
}

// applyResourceState upserts a resource's config associations and its contribution to each
// target config's cached resource snapshot, the AIC-side bookkeeping the adc client
// package no longer holds itself.
func (d *apisixProvider) applyResourceState(
	rk types.NamespacedNameKind,
	configs map[types.NamespacedNameKind]adctypes.Config,
	resourceTypes []string,
	resources *adctypes.Resources,
	labels map[string]string,
	plugins pluginSource,
) error {
	d.Lock()
	defer d.Unlock()

	// Evict by key: the config of a deleted GatewayProxy is gone, while the resources
	// stored for it are kept until their owner moves away from it.
	evicted := slices.DeleteFunc(d.configManager.ConfigKeys(rk), func(key types.NamespacedNameKind) bool {
		_, kept := configs[key]
		return kept
	})
	d.configManager.Update(rk, configs)
	if err := d.evictFromStore(rk, evicted, resourceTypes, labels, plugins); err != nil {
		return err
	}
	for gatewayProxy, cfg := range configs {
		if len(resourceTypes) > 0 {
			if err := d.store.Insert(cfg.Name, resourceTypes, resources, labels); err != nil {
				return fmt.Errorf("store insert failed for config %s: %w", cfg.Name, err)
			}
		}
		switch plugins {
		case pluginsNone:
			// Most resource kinds carry no global_rules or plugin_metadata at all.
		case pluginsFromGatewayProxy:
			if err := d.store.SetGlobalRules(cfg.Name, gatewayProxy, resources.GlobalRules); err != nil {
				return fmt.Errorf("store global rules failed for config %s: %w", cfg.Name, err)
			}
			if err := d.store.SetPluginMetadata(cfg.Name, resources.PluginMetadata); err != nil {
				return fmt.Errorf("store plugin metadata failed for config %s: %w", cfg.Name, err)
			}
		case pluginsFromResource:
			if err := d.store.SetGlobalRules(cfg.Name, rk, resources.GlobalRules); err != nil {
				return fmt.Errorf("store global rules failed for config %s: %w", cfg.Name, err)
			}
		}
	}
	return nil
}

// removeResourceState forgets a resource's config associations and evicts its contribution
// from each config it used to reference, returning those configs so an immediate-push
// caller (see syncEvictedConfigsNow) knows what to push right away. wholeConfig wipes each
// of those configs entirely instead.
func (d *apisixProvider) removeResourceState(
	rk types.NamespacedNameKind,
	resourceTypes []string,
	labels map[string]string,
	plugins pluginSource,
	wholeConfig bool,
) (map[types.NamespacedNameKind]adctypes.Config, error) {
	d.Lock()
	defer d.Unlock()

	// The store is cleaned by key, also for configs deleted since; only the configs that
	// still exist are returned to be pushed.
	keys := d.configManager.ConfigKeys(rk)
	evicted := d.configManager.Get(rk)
	d.configManager.Delete(rk)
	if wholeConfig {
		for _, key := range keys {
			d.store.DeleteAll(key.String())
		}
		return evicted, nil
	}
	if err := d.evictFromStore(rk, keys, resourceTypes, labels, plugins); err != nil {
		return nil, err
	}
	return evicted, nil
}

// evictFromStore deletes rk's contribution from each of the given configs' cached
// snapshots. global_rules and plugin_metadata sourced from a GatewayProxy belong to that
// GatewayProxy's own config and are left in place until no Gateway or IngressClass
// references it any more. Callers must already hold d.Lock.
func (d *apisixProvider) evictFromStore(
	rk types.NamespacedNameKind,
	gatewayProxies []types.NamespacedNameKind,
	resourceTypes []string,
	labels map[string]string,
	plugins pluginSource,
) error {
	for _, gatewayProxy := range gatewayProxies {
		configName := gatewayProxy.String()
		if err := d.store.Delete(configName, resourceTypes, labels); err != nil {
			return fmt.Errorf("store delete failed for config %s: %w", configName, err)
		}
		owner := rk
		switch {
		case plugins == pluginsFromGatewayProxy && !d.configManager.HasResource(gatewayProxy, isGatewayProxyReferrer):
			owner = gatewayProxy
			if err := d.store.SetPluginMetadata(configName, nil); err != nil {
				return fmt.Errorf("store plugin metadata failed for config %s: %w", configName, err)
			}
		case plugins != pluginsFromResource:
			continue
		}
		if err := d.store.SetGlobalRules(configName, owner, nil); err != nil {
			return fmt.Errorf("store global rules failed for config %s: %w", configName, err)
		}
	}
	return nil
}

func isGatewayProxyReferrer(rk types.NamespacedNameKind) bool {
	return rk.Kind == types.KindGateway || rk.Kind == types.KindIngressClass
}

// syncConfigNow reads name's current data (via build, called only once this cacheKey's
// lock is actually held) and pushes it, one atomic read-then-push step per cacheKey, so
// whichever caller is granted the lock decides what to push only once it holds it: nothing
// it sends can already be stale relative to whatever the other caller committed to the
// store before losing the race for the same key. See keyedMutex.
//
// A nil result means build itself failed before anything could be dispatched to the data
// plane: this round never actually reached pushConfig for this cacheKey, and the caller
// should leave its status untouched rather than treat the absence of an execution error
// as success. A non-nil result, empty or not, means pushConfig actually ran.
func (d *apisixProvider) syncConfigNow(
	ctx context.Context,
	name string,
	build func() (adcclient.SyncInput, error),
) (result *types.ADCExecutionErrors, err error) {
	unlock := d.syncLocks.Lock(name)
	defer unlock()

	input, err := build()
	if err != nil {
		return nil, err
	}
	execErrs := d.pushConfig(ctx, input)
	if len(execErrs.Errors) > 0 {
		return &execErrs, execErrs
	}
	return &execErrs, nil
}

// pushConfig sends input to its data plane and shapes whatever failed into the form
// status reporting consumes. apisix-standalone goes through standaloneSyncer, which may
// rebuild ADC's diff baseline and retry once; every other backend type is a single
// one-shot push through the adc client, which never retries.
//
// Metrics are recorded here, once per call, around whichever of those two logical syncs
// ran: the adc client itself records nothing, since a caller that retries may drive it
// more than once for what is, from the outside, one sync attempt, and only this layer
// knows when that attempt is actually over.
func (d *apisixProvider) pushConfig(ctx context.Context, input adcclient.SyncInput) types.ADCExecutionErrors {
	backend := input.Config.BackendType
	if backend == "" {
		backend = d.DefaultBackendMode
	}

	if backend != adcclient.BackendAPISIXStandalone {
		// Scope both regular syncs and empty-config cleanup to controller-owned resources;
		// only standalone, which replaces the whole configuration, stays unscoped.
		// ADC does not apply label selectors to global rules or plugin metadata.
		input.Labels = maps.Clone(input.Labels)
		if input.Labels == nil {
			input.Labels = make(map[string]string)
		}
		input.Labels[label.LabelManagedBy] = label.LabelManagedByValue
	}

	startTime := time.Now()
	resourceType := strings.Join(input.ResourceTypes, ",")
	if resourceType == "" {
		resourceType = "all"
	}

	var errs []error
	if backend == adcclient.BackendAPISIXStandalone {
		errs = d.standaloneSyncer.Sync(ctx, input)
	} else if err := d.client.Sync(ctx, input); err != nil {
		errs = []error{err}
	}

	status := adctypes.StatusSuccess
	if len(errs) > 0 {
		status = "failure"
		errorType := "unknown"
		var addrErr types.ADCExecutionServerAddrError
		if errors.As(errs[len(errs)-1], &addrErr) {
			errorType = "sync_failed"
		}
		pkgmetrics.RecordExecutionError(input.Name, errorType)
	}
	pkgmetrics.RecordSyncDuration(input.Name, resourceType, status, time.Since(startTime).Seconds())

	var execErrs types.ADCExecutionErrors
	for _, err := range errs {
		execErrs.Errors = append(execErrs.Errors, toADCExecutionError(input.Name, err))
	}
	return execErrs
}

// toADCExecutionError shapes one sync error into the per-config form status reporting
// consumes. A parsed per-server error travels through with its structured detail intact;
// anything else becomes a bare message.
func toADCExecutionError(name string, err error) types.ADCExecutionError {
	var addrErr types.ADCExecutionServerAddrError
	if errors.As(err, &addrErr) {
		return types.ADCExecutionError{Name: name, FailedErrors: []types.ADCExecutionServerAddrError{addrErr}}
	}
	return types.ADCExecutionError{Name: name, FailedErrors: []types.ADCExecutionServerAddrError{{Err: err.Error()}}}
}

// syncEvictedConfigsNow pushes the remaining snapshot immediately after deleting
// a Gateway or IngressClass. Read it under the sync lock so a concurrent update
// cannot be overwritten by a stale snapshot or an unconditional empty push.
func (d *apisixProvider) syncEvictedConfigsNow(
	ctx context.Context,
	configs map[types.NamespacedNameKind]adctypes.Config,
) {
	conflicts := d.evictedTargetConflicts(configs)
	for key, cfg := range configs {
		if _, ok := conflicts[key]; ok {
			continue
		}
		_, err := d.syncConfigNow(ctx, cfg.Name, func() (adcclient.SyncInput, error) {
			resources, err := d.store.GetResources(cfg.Name)
			if err != nil {
				return adcclient.SyncInput{}, err
			}
			return adcclient.SyncInput{
				Name:      cfg.Name,
				Config:    cfg,
				Resources: resources,
			}, nil
		})
		if err != nil {
			d.log.Error(err, "failed to sync deleted config", "config", cfg)
		}
	}
}

func (d *apisixProvider) buildConfig(tctx *provider.TranslateContext, nnk types.NamespacedNameKind) (map[types.NamespacedNameKind]adctypes.Config, error) {
	configs := make(map[types.NamespacedNameKind]adctypes.Config, len(tctx.ResourceParentRefs[nnk]))
	for _, gp := range tctx.GatewayProxies {
		config, err := d.translator.TranslateGatewayProxyToConfig(tctx, &gp, d.DefaultResolveEndpoints)
		if err != nil {
			return nil, err
		}
		configs[utils.NamespacedNameKind(&gp)] = *config
	}
	return configs, nil
}

func (d *apisixProvider) Start(ctx context.Context) error {
	// Start only runs once this pod has won the election, and a leadership change is the
	// one thing that leaves the ADC sidecar holding a baseline from an earlier term: it
	// survives the manager container, the configuration it was derived from does not.
	// Rebuild every baseline from the data plane before syncing from it.
	d.standaloneSyncer.InvalidateBaselines()

	d.log.Info("starting provider, waiting for readiness")
	d.readier.WaitReady(ctx, 5*time.Minute)
	d.log.Info("Ready detected, starting sync loop")

	initalSyncDelay := d.InitSyncDelay
	if initalSyncDelay > 0 {
		time.AfterFunc(initalSyncDelay, d.syncNotify)
	}

	syncPeriod := d.SyncPeriod
	if syncPeriod < MinSyncPeriod {
		syncPeriod = MinSyncPeriod
	}
	ticker := time.NewTicker(syncPeriod)
	defer ticker.Stop()

	retrier := common.NewRetrier(common.NewExponentialBackoff(RetryBaseDelay, RetryMaxDelay))

	for {
		select {
		case <-d.syncCh:
		case <-ticker.C:
		case <-retrier.C():
		case <-ctx.Done():
			retrier.Reset()
			return nil
		}
		if err := d.sync(ctx); err != nil {
			d.log.Error(err, "failed to sync")
			retrier.Next()
		} else {
			retrier.Reset()
		}
	}
}

// sync pushes every GatewayProxy AIC currently knows about, config by config, each one's
// current resource snapshot is only read once syncConfigNow actually holds that
// cacheKey's lock, so a slow round can never push a snapshot that was already stale by
// the time its turn came up. results collects one entry per config this round actually
// reached pushConfig for, success (a zero-value types.ADCExecutionErrors) or failure. A
// config whose build itself failed (a local error, before anything reached the data
// plane) is left out of results entirely and its status goes untouched this round,
// logged here rather than silently treated as either outcome; see
// updateStatusFromSyncResults for what results feeds into. A config that loses a target
// conflict is not pushed at all, see resolveTargetConflicts.
// errConfigChanged means a config was deleted or changed after a sync took its snapshot.
var errConfigChanged = errors.New("config changed since the sync started")

func (d *apisixProvider) sync(ctx context.Context) error {
	configs, conflicts := d.configsAndTargetConflicts()

	results := map[string]types.ADCExecutionErrors{}
	var errs []error
	for key, config := range configs {
		if conflict, ok := conflicts[key]; ok {
			d.log.Info("skipping GatewayProxy that shares a target with another GatewayProxy",
				"config", config.Name, "holder", conflict.holder, "targets", conflict.targets)
			d.reportTargetConflict(config.Name, conflict)
			continue
		}
		result, err := d.syncConfigNow(ctx, config.Name, func() (adcclient.SyncInput, error) {
			d.Lock()
			defer d.Unlock()
			// A GatewayProxy deleted since the snapshot has its resources dropped, and pushing
			// none to its old target would wipe it. A changed one is pushed by the next sync.
			if current, ok := d.configManager.GetConfig(key); !ok || !reflect.DeepEqual(current, config) {
				return adcclient.SyncInput{}, errConfigChanged
			}
			resources, err := d.store.GetResources(config.Name)
			if err != nil {
				return adcclient.SyncInput{}, fmt.Errorf("failed to get resources from store: %w", err)
			}
			return adcclient.SyncInput{Name: config.Name, Config: config, Resources: resources}, nil
		})
		if errors.Is(err, errConfigChanged) {
			d.log.V(1).Info("skipping GatewayProxy changed since the sync started", "config", config.Name)
			continue
		}
		if result == nil {
			d.log.Error(err, "failed to build sync input, leaving this GatewayProxy's status untouched this round", "config", config.Name)
			errs = append(errs, fmt.Errorf("config %s: %w", config.Name, err))
			continue
		}
		results[config.Name] = *result
		if err != nil {
			errs = append(errs, fmt.Errorf("config %s: %w", config.Name, err))
		}
	}

	d.updateStatusFromSyncResults(ctx, configs, results)
	return errors.Join(errs...)
}

func (d *apisixProvider) syncNotify() {
	select {
	case d.syncCh <- struct{}{}:
	default:
	}
}

func (d *apisixProvider) NeedLeaderElection() bool {
	return true
}

// removeGatewayProxyConfig stops syncing a GatewayProxy. The resources stored for it stay:
// they belong to the Gateways and IngressClasses that still reference it, and are evicted
// by key when their owner is deleted or moves to another GatewayProxy.
func (d *apisixProvider) removeGatewayProxyConfig(nnk types.NamespacedNameKind) {
	handsOverTargets := d.hasTargetConflicts()
	d.Lock()
	d.configManager.DeleteConfig(nnk)
	d.Unlock()
	if handsOverTargets {
		d.syncNotify()
	}
}

// updateConfigForGatewayProxy update config for all referrers of the GatewayProxy
func (d *apisixProvider) updateConfigForGatewayProxy(tctx *provider.TranslateContext, gp *v1alpha1.GatewayProxy) error {
	config, err := d.translator.TranslateGatewayProxyToConfig(tctx, gp, d.DefaultResolveEndpoints)
	if err != nil {
		return err
	}

	nnk := utils.NamespacedNameKind(gp)
	if config == nil {
		d.removeGatewayProxyConfig(nnk)
		return nil
	}

	referrers := tctx.GatewayProxyReferrers[utils.NamespacedName(gp)]
	d.Lock()
	d.configManager.SetConfigRefs(nnk, referrers)
	d.configManager.UpdateConfig(nnk, *config)
	d.Unlock()
	d.syncNotify()
	return nil
}
