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
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
	apiv2 "github.com/apache/apisix-ingress-controller/api/v2"
	"github.com/apache/apisix-ingress-controller/internal/provider"
	"github.com/apache/apisix-ingress-controller/internal/utils"
)

func TestApisixRouteSetLoadBalancerStatus(t *testing.T) {
	lbService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "infra", Name: "apisix-lb"},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer},
		Status: corev1.ServiceStatus{
			LoadBalancer: corev1.LoadBalancerStatus{
				Ingress: []corev1.LoadBalancerIngress{{IP: "203.0.113.20"}, {Hostname: "lb.example.com"}},
			},
		},
	}
	previous := []apiv2.ApisixRouteLoadBalancerIngress{{IP: "198.51.100.1"}}

	tests := []struct {
		name    string
		spec    *v1alpha1.GatewayProxySpec
		objects []client.Object
		want    []apiv2.ApisixRouteLoadBalancerIngress
	}{
		{
			name: "status addresses",
			spec: &v1alpha1.GatewayProxySpec{
				StatusAddress: []string{"10.24.87.13", "gw.example.com", "10.24.87.13", ""},
			},
			// entries come back sorted and deduplicated
			want: []apiv2.ApisixRouteLoadBalancerIngress{{Hostname: "gw.example.com"}, {IP: "10.24.87.13"}},
		},
		{
			name:    "load balancer publish service",
			spec:    &v1alpha1.GatewayProxySpec{PublishService: "apisix-lb"},
			objects: []client.Object{lbService},
			want:    []apiv2.ApisixRouteLoadBalancerIngress{{Hostname: "lb.example.com"}, {IP: "203.0.113.20"}},
		},
		{
			name: "nothing to publish",
			spec: &v1alpha1.GatewayProxySpec{},
			want: nil,
		},
		{
			name: "missing publish service keeps the previous addresses",
			spec: &v1alpha1.GatewayProxySpec{PublishService: "apisix-lb"},
			want: previous,
		},
		{
			name: "no gateway proxy keeps the previous addresses",
			want: previous,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(scheme))
			require.NoError(t, v1alpha1.AddToScheme(scheme))

			ingressClass := &networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "apisix"}}
			cli := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tt.objects...).Build()
			r := &ApisixRouteReconciler{Client: cli, Log: logr.Discard()}

			tctx := provider.NewDefaultTranslateContext(context.Background())
			if tt.spec != nil {
				tctx.GatewayProxies[utils.NamespacedNameKind(ingressClass)] = v1alpha1.GatewayProxy{
					ObjectMeta: metav1.ObjectMeta{Namespace: "infra", Name: "proxy"},
					Spec:       *tt.spec,
				}
			}

			ar := &apiv2.ApisixRoute{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "route"}}
			ar.Status.LoadBalancer.Ingress = previous

			r.setLoadBalancerStatus(context.Background(), tctx, ar, ingressClass)
			assert.Equal(t, tt.want, ar.Status.LoadBalancer.Ingress)
		})
	}
}

func TestGatewayProxyPublishesService(t *testing.T) {
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "infra", Name: "apisix-lb"}}
	tests := []struct {
		name string
		spec v1alpha1.GatewayProxySpec
		want bool
	}{
		{name: "namespaced name", spec: v1alpha1.GatewayProxySpec{PublishService: "infra/apisix-lb"}, want: true},
		{name: "bare name in the GatewayProxy namespace", spec: v1alpha1.GatewayProxySpec{PublishService: "apisix-lb"}, want: true},
		{name: "other namespace", spec: v1alpha1.GatewayProxySpec{PublishService: "other/apisix-lb"}},
		{name: "other service", spec: v1alpha1.GatewayProxySpec{PublishService: "infra/other"}},
		{name: "statusAddress wins over publishService", spec: v1alpha1.GatewayProxySpec{
			StatusAddress: []string{"10.0.0.1"}, PublishService: "infra/apisix-lb"}},
		{name: "no publishService"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gp := &v1alpha1.GatewayProxy{ObjectMeta: metav1.ObjectMeta{Namespace: "infra", Name: "proxy"}, Spec: tt.spec}
			assert.Equal(t, tt.want, gatewayProxyPublishesService(gp, svc))
		})
	}
}

func TestPublishServiceAddressChangedPredicate(t *testing.T) {
	lb := func(addrs ...corev1.LoadBalancerIngress) *corev1.Service {
		return &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Namespace: "infra", Name: "apisix-lb"},
			Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer},
			Status:     corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: addrs}},
		}
	}
	addrA := corev1.LoadBalancerIngress{IP: "203.0.113.10"}
	addrB := corev1.LoadBalancerIngress{Hostname: "lb.example.com"}
	relabeled := lb(addrA)
	relabeled.Labels = map[string]string{"team": "edge"}
	clusterIP := lb(addrA)
	clusterIP.Spec.Type = corev1.ServiceTypeClusterIP

	p := publishServiceAddressChangedPredicate()
	tests := []struct {
		name     string
		old, new *corev1.Service
		want     bool
	}{
		{name: "address assigned", old: lb(), new: lb(addrA), want: true},
		{name: "address changed", old: lb(addrA), new: lb(addrB), want: true},
		{name: "address removed", old: lb(addrA), new: lb(), want: true},
		{name: "type changed", old: lb(addrA), new: clusterIP, want: true},
		{name: "only labels changed", old: lb(addrA), new: relabeled},
		{name: "nothing changed", old: lb(addrA), new: lb(addrA)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, p.Update(event.UpdateEvent{ObjectOld: tt.old, ObjectNew: tt.new}))
		})
	}
	assert.True(t, p.Create(event.CreateEvent{Object: lb()}))
	assert.True(t, p.Delete(event.DeleteEvent{Object: lb()}))
}
