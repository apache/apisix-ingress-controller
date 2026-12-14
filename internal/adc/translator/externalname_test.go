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

package translator

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	apiv2 "github.com/apache/apisix-ingress-controller/api/v2"
	"github.com/apache/apisix-ingress-controller/internal/provider"
)

func localExternalNameService(namespace, name, target string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: corev1.ServiceSpec{
			Type:         corev1.ServiceTypeExternalName,
			ExternalName: target,
			Ports:        []corev1.ServicePort{{Name: "http", Port: 9090}},
		},
	}
}

func TestTranslateIngressSkipsLocalExternalName(t *testing.T) {
	translator := NewTranslator(logr.Discard(), "")
	pathType := networkingv1.PathTypePrefix
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "lo"},
		Spec: networkingv1.IngressSpec{
			Rules: []networkingv1.IngressRule{{
				Host: "ctl.team.test",
				IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{{
						Path:     "/",
						PathType: &pathType,
						Backend: networkingv1.IngressBackend{
							Service: &networkingv1.IngressServiceBackend{
								Name: "lo",
								Port: networkingv1.ServiceBackendPort{Number: 9090},
							},
						},
					}},
				}},
			}},
		},
	}

	for _, target := range []string{"127.0.0.1", "localhost", "169.254.169.254"} {
		t.Run(target, func(t *testing.T) {
			tctx := provider.NewDefaultTranslateContext(context.Background())
			tctx.Services[types.NamespacedName{Namespace: "team", Name: "lo"}] = localExternalNameService("team", "lo", target)

			result, err := translator.TranslateIngress(tctx, ingress)
			require.NoError(t, err)
			require.Len(t, result.Services, 1)
			require.NotNil(t, result.Services[0].Upstream)
			assert.Empty(t, result.Services[0].Upstream.Nodes)
		})
	}

	t.Run("remote target", func(t *testing.T) {
		tctx := provider.NewDefaultTranslateContext(context.Background())
		tctx.Services[types.NamespacedName{Namespace: "team", Name: "lo"}] = localExternalNameService("team", "lo", "10.0.0.1")

		result, err := translator.TranslateIngress(tctx, ingress)
		require.NoError(t, err)
		require.Len(t, result.Services, 1)
		require.Len(t, result.Services[0].Upstream.Nodes, 1)
		assert.Equal(t, "10.0.0.1", result.Services[0].Upstream.Nodes[0].Host)
	})
}

func TestTranslateHTTPRouteRejectsLocalExternalName(t *testing.T) {
	translator := NewTranslator(logr.Discard(), "")
	tctx := provider.NewDefaultTranslateContext(context.Background())
	tctx.Services[types.NamespacedName{Namespace: "team", Name: "lo"}] = localExternalNameService("team", "lo", "127.0.0.1")

	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "lo"},
		Spec: gatewayv1.HTTPRouteSpec{
			Rules: []gatewayv1.HTTPRouteRule{{
				BackendRefs: []gatewayv1.HTTPBackendRef{{
					BackendRef: gatewayv1.BackendRef{
						BackendObjectReference: gatewayv1.BackendObjectReference{
							Name: "lo",
							Port: ptr.To(gatewayv1.PortNumber(9090)),
						},
					},
				}},
			}},
		},
	}

	result, err := translator.TranslateHTTPRoute(tctx, route)
	require.NoError(t, err)
	require.Len(t, result.Services, 1)
	svc := result.Services[0]
	if svc.Upstream != nil {
		assert.Empty(t, svc.Upstream.Nodes)
	}
	require.Contains(t, svc.Plugins, "fault-injection")
	abort := svc.Plugins["fault-injection"].(map[string]any)["abort"].(map[string]any)
	assert.Equal(t, 500, abort["http_status"])
}

func TestTranslateApisixUpstreamRejectsLocalExternalName(t *testing.T) {
	translator := NewTranslator(logr.Discard(), "")
	tctx := provider.NewDefaultTranslateContext(context.Background())
	tctx.Services[types.NamespacedName{Namespace: "team", Name: "lo"}] = localExternalNameService("team", "lo", "0.0.0.0")

	au := &apiv2.ApisixUpstream{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "lo"},
		Spec: apiv2.ApisixUpstreamSpec{
			ExternalNodes: []apiv2.ApisixUpstreamExternalNode{{
				Name: "lo",
				Type: apiv2.ExternalTypeService,
			}},
		},
	}

	_, err := translator.translateApisixUpstream(tctx, au)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "local address")
}
