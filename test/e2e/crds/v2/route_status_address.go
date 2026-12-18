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

package v2

import (
	"context"
	"fmt"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	apiv2 "github.com/apache/apisix-ingress-controller/api/v2"
	"github.com/apache/apisix-ingress-controller/test/e2e/framework"
	"github.com/apache/apisix-ingress-controller/test/e2e/scaffold"
)

var _ = Describe("Test ApisixRoute status address", Label("apisix.apache.org", "v2", "apisixroute"), func() {
	var (
		s       = scaffold.NewDefaultScaffold()
		applier = framework.NewApplier(s.GinkgoT, s.K8sClient, s.CreateResourceFromString)
	)

	const publishServiceName = "apisix-publish-svc"

	const gatewayProxyWithPublishService = `
apiVersion: apisix.apache.org/v1alpha1
kind: GatewayProxy
metadata:
  name: apisix-proxy-config
spec:
  publishService: %s/%s
  provider:
    type: ControlPlane
    controlPlane:
      service:
        name: %s
        port: 9180
      auth:
        type: AdminKey
        adminKey:
          value: "%s"
`

	const publishService = `
apiVersion: v1
kind: Service
metadata:
  name: %s
spec:
  type: LoadBalancer
  selector:
    app: httpbin
  ports:
  - port: 80
    targetPort: 80
`

	const apisixRoute = `
apiVersion: apisix.apache.org/v2
kind: ApisixRoute
metadata:
  name: default
  namespace: %s
spec:
  ingressClassName: %s
  http:
  - name: rule0
    match:
      hosts:
      - httpbin.example.com
      paths:
      - /get
    backends:
    - serviceName: httpbin-service-e2e-test
      servicePort: 80
`

	// setPublishServiceAddress writes the load balancer address into the Service status,
	// since kind has no cloud provider to do it.
	setPublishServiceAddress := func(lbIngress ...corev1.LoadBalancerIngress) {
		var svc corev1.Service
		Expect(s.K8sClient.Get(context.Background(), types.NamespacedName{
			Namespace: s.Namespace(),
			Name:      publishServiceName,
		}, &svc)).NotTo(HaveOccurred(), "getting publish Service")
		svc.Status.LoadBalancer.Ingress = lbIngress
		Expect(s.K8sClient.Status().Update(context.Background(), &svc)).
			NotTo(HaveOccurred(), "updating publish Service status")
	}

	routeAddresses := func() ([]apiv2.ApisixRouteLoadBalancerIngress, error) {
		var ar apiv2.ApisixRoute
		if err := s.K8sClient.Get(context.Background(), types.NamespacedName{
			Namespace: s.Namespace(),
			Name:      "default",
		}, &ar); err != nil {
			return nil, err
		}
		return ar.Status.LoadBalancer.Ingress, nil
	}

	expectRouteAddresses := func(want ...apiv2.ApisixRouteLoadBalancerIngress) {
		Eventually(func() error {
			got, err := routeAddresses()
			if err != nil {
				return err
			}
			if !slices.Equal(got, want) {
				return fmt.Errorf("expected route addresses %+v, got %+v", want, got)
			}
			return nil
		}).WithTimeout(30 * time.Second).ProbeEvery(time.Second).ShouldNot(HaveOccurred())
	}

	BeforeEach(func() {
		By("create a LoadBalancer publish Service without an address")
		Expect(s.CreateResourceFromString(fmt.Sprintf(publishService, publishServiceName))).
			NotTo(HaveOccurred(), "creating publish Service")

		By("create GatewayProxy with publishService")
		Expect(s.CreateResourceFromString(fmt.Sprintf(gatewayProxyWithPublishService,
			s.Namespace(), publishServiceName, framework.ProviderType, s.AdminKey()))).
			NotTo(HaveOccurred(), "creating GatewayProxy")

		By("create IngressClass")
		Expect(s.CreateResourceFromStringWithNamespace(s.GetIngressClassYaml(), "")).
			NotTo(HaveOccurred(), "creating IngressClass")
	})

	It("follows the publish Service address without touching the route or GatewayProxy", func() {
		By("apply ApisixRoute")
		var ar apiv2.ApisixRoute
		applier.MustApplyAPIv2(types.NamespacedName{Namespace: s.Namespace(), Name: "default"},
			&ar, fmt.Sprintf(apisixRoute, s.Namespace(), s.Namespace()))

		By("no address is published yet")
		Consistently(func() (int, error) {
			got, err := routeAddresses()
			return len(got), err
		}).WithTimeout(5 * time.Second).ProbeEvery(time.Second).Should(Equal(0))

		By("the load balancer gets address A")
		setPublishServiceAddress(corev1.LoadBalancerIngress{IP: "10.99.88.77"})
		expectRouteAddresses(apiv2.ApisixRouteLoadBalancerIngress{IP: "10.99.88.77"})

		By("the load balancer moves to address B")
		setPublishServiceAddress(corev1.LoadBalancerIngress{Hostname: "lb-b.example.com"})
		expectRouteAddresses(apiv2.ApisixRouteLoadBalancerIngress{Hostname: "lb-b.example.com"})
	})
})
