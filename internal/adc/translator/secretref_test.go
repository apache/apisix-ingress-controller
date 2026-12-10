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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/apache/apisix-ingress-controller/internal/adc/translator/annotations"
	"github.com/apache/apisix-ingress-controller/internal/provider"
	"github.com/apache/apisix-ingress-controller/internal/utils"
)

func secretRefTestIngress(anno map[string]string) *networkingv1.Ingress {
	pathType := networkingv1.PathTypePrefix
	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "test-ingress", Annotations: anno},
		Spec: networkingv1.IngressSpec{
			Rules: []networkingv1.IngressRule{{
				Host: "example.com",
				IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
					Paths: []networkingv1.HTTPIngressPath{{
						Path:     "/",
						PathType: &pathType,
						Backend: networkingv1.IngressBackend{
							Service: &networkingv1.IngressServiceBackend{
								Name: "test-svc",
								Port: networkingv1.ServiceBackendPort{Number: 80},
							},
						},
					}},
				}},
			}},
		},
	}
}

func secretRefTestTranslateContext() *provider.TranslateContext {
	return &provider.TranslateContext{
		Services: map[types.NamespacedName]*corev1.Service{
			{Namespace: "default", Name: "test-svc"}: {
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "test-svc"},
				Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
			},
		},
	}
}

func secretRefTestTLSSecret(t *testing.T, host string) *corev1.Secret {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "test-tls"},
		Data: map[string][]byte{
			corev1.TLSCertKey:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			corev1.TLSPrivateKeyKey: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		},
	}
}

func TestTranslateIngressSecretRefAnnotationsReturn500(t *testing.T) {
	cases := map[string]map[string]string{
		"response-rewrite set-header": {
			annotations.AnnotationsEnableResponseRewrite:    "true",
			annotations.AnnotationsResponseRewriteHeaderSet: "X-Key:$env://APISIX_ADMIN_KEY",
		},
		"response-rewrite body": {
			annotations.AnnotationsEnableResponseRewrite: "true",
			annotations.AnnotationsResponseRewriteBody:   "$ENV://APISIX_ADMIN_KEY",
		},
		"csrf key": {
			annotations.AnnotationsEnableCsrf: "true",
			annotations.AnnotationsCsrfKey:    "$secret://vault/1/csrf",
		},
	}
	for name, anno := range cases {
		t.Run(name, func(t *testing.T) {
			result, err := NewTranslator(logr.Discard(), "").
				TranslateIngress(secretRefTestTranslateContext(), secretRefTestIngress(anno))
			require.NoError(t, err)
			require.Len(t, result.Services, 1)
			assert.Contains(t, result.Services[0].Plugins, "fault-injection")
			assert.Empty(t, result.Services[0].Routes[0].Plugins)
			assert.False(t, utils.ObjectHasSecretRef(result))
		})
	}
}

func TestTranslateIngressSecretRefAnnotationKeepsTLS(t *testing.T) {
	tctx := secretRefTestTranslateContext()
	tctx.Secrets = map[types.NamespacedName]*corev1.Secret{
		{Namespace: "default", Name: "test-tls"}: secretRefTestTLSSecret(t, "example.com"),
	}
	ingress := secretRefTestIngress(map[string]string{
		annotations.AnnotationsEnableCsrf: "true",
		annotations.AnnotationsCsrfKey:    "$secret://vault/1/csrf",
	})
	ingress.Spec.TLS = []networkingv1.IngressTLS{{Hosts: []string{"example.com"}, SecretName: "test-tls"}}

	result, err := NewTranslator(logr.Discard(), "").TranslateIngress(tctx, ingress)
	require.NoError(t, err)
	require.Len(t, result.SSL, 1)
	require.Len(t, result.Services, 1)
	assert.Contains(t, result.Services[0].Plugins, "fault-injection")
}

func TestTranslateIngressKeepsPlainAnnotations(t *testing.T) {
	result, err := NewTranslator(logr.Discard(), "").TranslateIngress(
		secretRefTestTranslateContext(),
		secretRefTestIngress(map[string]string{
			annotations.AnnotationsEnableResponseRewrite:    "true",
			annotations.AnnotationsResponseRewriteHeaderSet: "X-Version:v1",
		}),
	)
	require.NoError(t, err)
	require.Len(t, result.Services, 1)
	assert.Contains(t, result.Services[0].Routes[0].Plugins, "response-rewrite")
}

func assertNoSecretRef(t *testing.T, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "APISIX_ADMIN_KEY")
}

func TestTranslateHTTPRouteRejectsSecretRefFilters(t *testing.T) {
	cases := map[string]gatewayv1.HTTPRouteFilter{
		"response header set": {
			Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
			ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
				Set: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$env://APISIX_ADMIN_KEY"}},
			},
		},
		"request header add": {
			Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
			RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
				Add: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$env://APISIX_ADMIN_KEY"}},
			},
		},
		"url rewrite full path": {
			Type: gatewayv1.HTTPRouteFilterURLRewrite,
			URLRewrite: &gatewayv1.HTTPURLRewriteFilter{
				Path: &gatewayv1.HTTPPathModifier{
					Type:            gatewayv1.FullPathHTTPPathModifier,
					ReplaceFullPath: ptr.To("$env://APISIX_ADMIN_KEY"),
				},
			},
		},
	}
	for name, filter := range cases {
		t.Run(name, func(t *testing.T) {
			logger, logged := newExtensionRefTestLogger()
			route := &gatewayv1.HTTPRoute{
				ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: extensionRefTestNamespace},
				Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{
					{
						Filters:     []gatewayv1.HTTPRouteFilter{filter},
						BackendRefs: []gatewayv1.HTTPBackendRef{{BackendRef: extensionRefTestBackendRef()}},
					},
					{BackendRefs: []gatewayv1.HTTPBackendRef{{BackendRef: extensionRefTestBackendRef()}}},
				}},
			}

			result, err := NewTranslator(logger, "").TranslateHTTPRoute(newExtensionRefTranslateContext(), route)
			require.NoError(t, err)
			require.Len(t, result.Services, 2)
			assertExtensionRefResponse(t, result.Services[0].Plugins)
			assertNoSecretRef(t, result.Services[0].Plugins)
			_, unaffectedRuleHasFault := result.Services[1].Plugins["fault-injection"]
			assert.False(t, unaffectedRuleHasFault)
			assertExtensionRefDiagnostic(t, logged.String(), "HTTPRoute")
		})
	}
}

func TestTranslateHTTPRouteKeepsPlainHeaderFilter(t *testing.T) {
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: extensionRefTestNamespace},
		Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{{
			Filters: []gatewayv1.HTTPRouteFilter{{
				Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
				ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Set: []gatewayv1.HTTPHeader{{Name: "X-Version", Value: "v1"}},
				},
			}},
			BackendRefs: []gatewayv1.HTTPBackendRef{{BackendRef: extensionRefTestBackendRef()}},
		}}},
	}

	result, err := NewTranslator(logr.Discard(), "").TranslateHTTPRoute(newExtensionRefTranslateContext(), route)
	require.NoError(t, err)
	require.Len(t, result.Services, 1)
	assert.Contains(t, result.Services[0].Plugins, "response-rewrite")
	assert.NotContains(t, result.Services[0].Plugins, "fault-injection")
}

func TestTranslateGRPCRouteRejectsSecretRefFilters(t *testing.T) {
	logger, logged := newExtensionRefTestLogger()
	route := &gatewayv1.GRPCRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: extensionRefTestNamespace},
		Spec: gatewayv1.GRPCRouteSpec{Rules: []gatewayv1.GRPCRouteRule{{
			Filters: []gatewayv1.GRPCRouteFilter{{
				Type: gatewayv1.GRPCRouteFilterRequestHeaderModifier,
				RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
					Set: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$secret://vault/1/APISIX_ADMIN_KEY"}},
				},
			}},
			BackendRefs: []gatewayv1.GRPCBackendRef{{BackendRef: extensionRefTestBackendRef()}},
		}}},
	}

	result, err := NewTranslator(logger, "").TranslateGRPCRoute(newExtensionRefTranslateContext(), route)
	require.NoError(t, err)
	require.Len(t, result.Services, 1)
	assertExtensionRefResponse(t, result.Services[0].Plugins)
	assertNoSecretRef(t, result.Services[0].Plugins)
	assertExtensionRefDiagnostic(t, logged.String(), "GRPCRoute")
}

func TestTranslateHTTPRouteSecretRefFilterDropsEarlierPlugins(t *testing.T) {
	route := &gatewayv1.HTTPRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "route", Namespace: extensionRefTestNamespace},
		Spec: gatewayv1.HTTPRouteSpec{Rules: []gatewayv1.HTTPRouteRule{{
			Filters: []gatewayv1.HTTPRouteFilter{
				{
					Type: gatewayv1.HTTPRouteFilterResponseHeaderModifier,
					ResponseHeaderModifier: &gatewayv1.HTTPHeaderFilter{
						Set: []gatewayv1.HTTPHeader{{Name: "X-Version", Value: "v1"}},
					},
				},
				{
					Type: gatewayv1.HTTPRouteFilterRequestHeaderModifier,
					RequestHeaderModifier: &gatewayv1.HTTPHeaderFilter{
						Set: []gatewayv1.HTTPHeader{{Name: "X-Key", Value: "$env://APISIX_ADMIN_KEY"}},
					},
				},
			},
			BackendRefs: []gatewayv1.HTTPBackendRef{{BackendRef: extensionRefTestBackendRef()}},
		}}},
	}

	result, err := NewTranslator(logr.Discard(), "").TranslateHTTPRoute(newExtensionRefTranslateContext(), route)
	require.NoError(t, err)
	require.Len(t, result.Services, 1)
	require.Len(t, result.Services[0].Plugins, 1)
	assertExtensionRefResponse(t, result.Services[0].Plugins)
}
