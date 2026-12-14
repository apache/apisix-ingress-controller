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

package controller

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
	"github.com/apache/apisix-ingress-controller/internal/adc/translator/annotations"
	"github.com/apache/apisix-ingress-controller/internal/controller/indexer"
	"github.com/apache/apisix-ingress-controller/internal/provider"
	"github.com/apache/apisix-ingress-controller/internal/types"
)

func TestHTTPRouteFilterSecretRefError(t *testing.T) {
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: "default"},
		Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{{
			Filters: []gatewayv1.HTTPRouteFilter{{
				Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
				ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Set: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$env://APISIX_ADMIN_KEY"}},
				},
			}},
		}}},
	}

	err := httpRouteFilterSecretRefError(route)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ResponseHeaderModifier filter must not hold")
}

func TestGRPCRouteFilterSecretRefError(t *testing.T) {
	route := &gatewayv1.GRPCRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: "default"},
		Spec: gatewayv1.GRPCRouteSpec{Rules: []gatewayv1.GRPCRouteRule{{
			Filters: []gatewayv1.GRPCRouteFilter{{
				Type: gatewayv1.GRPCRouteFilterRequestHeaderModifier,
				RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Add: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$secret://vault/1/key"}},
				},
			}},
		}}},
	}

	err := grpcRouteFilterSecretRefError(route)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "RequestHeaderModifier filter must not hold")
}

// A secret reference filter must not replace a backend error from another rule.
func TestProcessHTTPRouteKeepsBackendErrorWithSecretRefFilter(t *testing.T) {
	r := &HTTPRouteReconciler{Client: fake.NewClientBuilder().Build()}
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: "default"},
		Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{
			{BackendRefs: []gatewayv1.HTTPBackendRef{{BackendRef: gatewayv1.BackendRef{
				BackendObjectReference: gatewayv1.BackendObjectReference{Kind: ptrTo(gatewayv1.Kind("ConfigMap")), Name: "cm"},
			}}}},
			{Filters: []gatewayv1.HTTPRouteFilter{{
				Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
				ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Set: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$env://APISIX_ADMIN_KEY"}},
				},
			}}},
		}},
	}

	err := r.processHTTPRoute(provider.NewDefaultTranslateContext(context.Background()), route)
	require.Error(t, err)
	assert.True(t, types.IsSomeReasonError(err, gatewayv1.RouteReasonInvalidKind))
	require.Error(t, httpRouteFilterSecretRefError(route))
}

// A secret reference filter must not replace a backend error from another rule.
func TestProcessGRPCRouteKeepsBackendErrorWithSecretRefFilter(t *testing.T) {
	r := &GRPCRouteReconciler{Client: fake.NewClientBuilder().Build()}
	route := &gatewayv1.GRPCRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: "default"},
		Spec: gatewayv1.GRPCRouteSpec{Rules: []gatewayv1.GRPCRouteRule{
			{BackendRefs: []gatewayv1.GRPCBackendRef{{BackendRef: gatewayv1.BackendRef{
				BackendObjectReference: gatewayv1.BackendObjectReference{Kind: ptrTo(gatewayv1.Kind("ConfigMap")), Name: "cm"},
			}}}},
			{Filters: []gatewayv1.GRPCRouteFilter{{
				Type: gatewayv1.GRPCRouteFilterRequestHeaderModifier,
				RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Add: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$secret://vault/1/key"}},
				},
			}}},
		}},
	}

	err := r.processGRPCRoute(provider.NewDefaultTranslateContext(context.Background()), route)
	require.Error(t, err)
	assert.True(t, types.IsSomeReasonError(err, gatewayv1.RouteReasonInvalidKind))
	require.Error(t, grpcRouteFilterSecretRefError(route))
}

func TestIngressReconcile_RecordsEventForSecretRefAnnotation(t *testing.T) {
	scheme := retractPluginConfigScheme(t)
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: retractPluginConfigNamespace,
			Name:      "ing",
			Annotations: map[string]string{
				annotations.AnnotationsEnableCsrf: "true",
				annotations.AnnotationsCsrfKey:    "$secret://vault/1/csrf",
			},
		},
		Spec: networkingv1.IngressSpec{IngressClassName: ptrTo("apisix")},
	}
	cli := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(retractIngressClass(), ingress).
		WithStatusSubresource(ingress).
		WithIndex(&v1alpha1.HTTPRoutePolicy{}, indexer.PolicyTargetRefs,
			func(client.Object) []string { return nil }).
		Build()
	recorder := record.NewFakeRecorder(10)
	prov := &recordingProvider{}
	r := &IngressReconciler{
		Client:        cli,
		Scheme:        scheme,
		Log:           logr.Discard(),
		EventRecorder: recorder,
		Provider:      prov,
		Updater:       &recordingUpdater{},
		Readier:       newRetractReadier(t, cli),
	}

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: retractIngressKey})
	require.NoError(t, err)
	assert.Equal(t, 1, prov.updated)
	require.Len(t, recorder.Events, 1)
	event := <-recorder.Events
	assert.Contains(t, event, "Warning InvalidAnnotation")
	assert.Contains(t, event, annotations.AnnotationsCsrfKey)
}

// A missing plugin config must not retract an Ingress whose annotations are
// already void because of a secret reference.
func TestIngressReconcile_SecretRefAnnotationSkipsMissingPluginConfig(t *testing.T) {
	scheme := retractPluginConfigScheme(t)
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: retractPluginConfigNamespace,
			Name:      "ing",
			Annotations: map[string]string{
				annotations.AnnotationsCsrfKey:          "$env://KEY",
				annotations.AnnotationsPluginConfigName: "missing",
			},
		},
		Spec: networkingv1.IngressSpec{IngressClassName: ptrTo("apisix")},
	}
	cli := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(retractIngressClass(), ingress).
		WithStatusSubresource(ingress).
		WithIndex(&v1alpha1.HTTPRoutePolicy{}, indexer.PolicyTargetRefs,
			func(client.Object) []string { return nil }).
		Build()
	recorder := record.NewFakeRecorder(10)
	prov := &recordingProvider{}
	r := &IngressReconciler{
		Client:        cli,
		Scheme:        scheme,
		Log:           logr.Discard(),
		EventRecorder: recorder,
		Provider:      prov,
		Updater:       &recordingUpdater{},
		Readier:       newRetractReadier(t, cli),
	}

	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: retractIngressKey})
	require.NoError(t, err)
	assert.Empty(t, prov.deleted)
	assert.Equal(t, 1, prov.updated)
	require.Len(t, recorder.Events, 1)
	assert.Contains(t, <-recorder.Events, "Warning InvalidAnnotation")
}
