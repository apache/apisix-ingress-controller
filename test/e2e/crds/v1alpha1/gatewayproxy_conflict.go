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

package v1alpha1

import (
	"fmt"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/apache/apisix-ingress-controller/test/e2e/framework"
	"github.com/apache/apisix-ingress-controller/test/e2e/scaffold"
)

var _ = Describe("Test GatewayProxy target conflict", Label("apisix.apache.org", "v1alpha1", "gatewayproxy"), func() {
	var s = scaffold.NewDefaultScaffold()

	// The second GatewayProxy reaches the same admin Service as the scaffold's one through
	// its cluster DNS name, which the webhook-less default scaffold lets through.
	const conflictingProxySpec = `
apiVersion: apisix.apache.org/v1alpha1
kind: GatewayProxy
metadata:
  name: conflicting-proxy
spec:
  provider:
    type: ControlPlane
    controlPlane:
      endpoints:
      - http://%s.%s.svc.cluster.local:9180
      auth:
        type: AdminKey
        adminKey:
          value: "%s"
`
	const ingressClassSpec = `
apiVersion: networking.k8s.io/v1
kind: IngressClass
metadata:
  name: %s
spec:
  controller: %s
  parameters:
    apiGroup: "apisix.apache.org"
    kind: "GatewayProxy"
    name: %s
    namespace: %s
    scope: Namespace
`
	const apisixRouteSpec = `
apiVersion: apisix.apache.org/v2
kind: ApisixRoute
metadata:
  name: %s
spec:
  ingressClassName: %s
  http:
  - name: rule0
    match:
      hosts:
      - %s
      paths:
      - /*
    backends:
    - serviceName: httpbin-service-e2e-test
      servicePort: 80
`

	request := func(host string) int {
		return s.NewAPISIXClient().GET("/get").WithHost(host).Expect().Raw().StatusCode
	}
	dataPlaneAvailable := func() (string, error) {
		return s.GetOutputFromString("GatewayProxy", "conflicting-proxy", "-o",
			`jsonpath={.status.conditions[?(@.type=="DataPlaneAvailable")]['status','reason','message']}`)
	}

	DescribeTable("syncs only the earliest GatewayProxy and hands the target over once it is deleted", func(deleteIngressClass bool) {
		conflictingClass := s.Namespace() + "-conflicting"

		By("create the first GatewayProxy and a route through it")
		Expect(s.CreateResourceFromString(s.GetGatewayProxySpec())).NotTo(HaveOccurred(), "creating GatewayProxy")
		Expect(s.CreateResourceFromStringWithNamespace(s.GetIngressClassYaml(), "")).NotTo(HaveOccurred(), "creating IngressClass")
		Expect(s.CreateResourceFromString(fmt.Sprintf(apisixRouteSpec, "first", s.Namespace(), "first"))).
			NotTo(HaveOccurred(), "creating ApisixRoute")
		Eventually(request).WithArguments("first").WithTimeout(30 * time.Second).ProbeEvery(time.Second).
			Should(Equal(http.StatusOK))

		By("create a second GatewayProxy for the same admin Service and a route through it")
		Expect(s.CreateResourceFromString(fmt.Sprintf(conflictingProxySpec, framework.ProviderType, s.Namespace(), s.AdminKey()))).
			NotTo(HaveOccurred(), "creating conflicting GatewayProxy")
		Expect(s.CreateResourceFromStringWithNamespace(fmt.Sprintf(ingressClassSpec,
			conflictingClass, s.GetControllerName(), "conflicting-proxy", s.Namespace()), "")).
			NotTo(HaveOccurred(), "creating conflicting IngressClass")
		Expect(s.CreateResourceFromString(fmt.Sprintf(apisixRouteSpec, "second", conflictingClass, "second"))).
			NotTo(HaveOccurred(), "creating ApisixRoute")

		By("the second GatewayProxy reports the conflict")
		s.RetryAssertion(dataPlaneAvailable).Should(And(
			HavePrefix("False TargetConflict "),
			ContainSubstring(fmt.Sprintf("already synced by GatewayProxy %s/apisix-proxy-config", s.Namespace())),
		))

		By("only the first GatewayProxy is synced")
		Consistently(request).WithArguments("first").WithTimeout(15 * time.Second).ProbeEvery(time.Second).
			Should(Equal(http.StatusOK))
		Consistently(request).WithArguments("second").WithTimeout(5 * time.Second).ProbeEvery(time.Second).
			Should(Equal(http.StatusNotFound))

		By("delete the first GatewayProxy")
		if deleteIngressClass {
			Expect(s.DeleteResource("IngressClass", s.Namespace())).NotTo(HaveOccurred(), "deleting IngressClass")
		}
		Expect(s.DeleteResource("GatewayProxy", "apisix-proxy-config")).NotTo(HaveOccurred(), "deleting GatewayProxy")

		By("the second GatewayProxy takes the target over")
		Eventually(request).WithArguments("second").WithTimeout(30 * time.Second).ProbeEvery(time.Second).
			Should(Equal(http.StatusOK))
		Eventually(request).WithArguments("first").WithTimeout(30 * time.Second).ProbeEvery(time.Second).
			Should(Equal(http.StatusNotFound))
		s.RetryAssertion(dataPlaneAvailable).Should(HavePrefix("True "))

		Expect(s.DeleteResource("IngressClass", conflictingClass)).NotTo(HaveOccurred(), "deleting IngressClass")
		if !deleteIngressClass {
			Expect(s.DeleteResource("IngressClass", s.Namespace())).NotTo(HaveOccurred(), "deleting IngressClass")
		}
	},
		Entry("with its IngressClass", true),
		Entry("while its IngressClass still references it", false),
	)
})
