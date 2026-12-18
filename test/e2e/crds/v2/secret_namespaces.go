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
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	apiv2 "github.com/apache/apisix-ingress-controller/api/v2"
	"github.com/apache/apisix-ingress-controller/test/e2e/framework"
	"github.com/apache/apisix-ingress-controller/test/e2e/scaffold"
)

// The controller runs with secret_namespaces set to its own namespace, and its RBAC grants
// Secret access through a Role in that namespace only.
var _ = Describe("Test secret_namespaces", Label("apisix.apache.org", "v2", "apisixtls"), func() {
	var (
		s = scaffold.NewScaffold(scaffold.Options{
			LimitSecretsToOwnNamespace: true,
		})
		applier        = framework.NewApplier(s.GinkgoT, s.K8sClient, s.CreateResourceFromString)
		otherNamespace string
	)

	const (
		apisixTlsSpec = `
apiVersion: apisix.apache.org/v2
kind: ApisixTls
metadata:
  name: %s
spec:
  ingressClassName: %s
  hosts:
  - %s
  secret:
    name: %s
    namespace: %s
`
		tlsSecretSpec = `
apiVersion: v1
kind: Secret
metadata:
  name: %s
type: kubernetes.io/tls
data:
  tls.crt: %s
  tls.key: %s
`
		externalServiceSpec = `
apiVersion: v1
kind: Service
metadata:
  name: httpbin-external
spec:
  type: ExternalName
  externalName: httpbin-service-e2e-test.%s.svc
`
		otherNamespaceRouteSpec = `
apiVersion: apisix.apache.org/v2
kind: ApisixRoute
metadata:
  name: other-namespace-route
spec:
  ingressClassName: %s
  http:
  - name: rule0
    match:
      hosts:
      - other-namespace.example.com
      paths:
      - /get
    backends:
    - serviceName: httpbin-external
      servicePort: 80
`
	)

	sslCertificates := func() ([]string, error) {
		ssls, err := s.DefaultDataplaneResource().SSL().List(context.Background())
		if err != nil {
			return nil, err
		}
		var certs []string
		for _, ssl := range ssls {
			for _, c := range ssl.Certificates {
				certs = append(certs, c.Certificate)
			}
		}
		return certs, nil
	}

	BeforeEach(func() {
		By("create GatewayProxy")
		Expect(s.CreateResourceFromString(fmt.Sprintf(gatewayProxyYamlTls, s.Deployer.GetAdminEndpoint(), s.AdminKey()))).
			NotTo(HaveOccurred(), "creating GatewayProxy")

		By("create IngressClass")
		Expect(s.CreateResourceFromStringWithNamespace(
			fmt.Sprintf(ingressClassYamlTls, s.Namespace(), s.GetControllerName(), s.Namespace()), "")).
			NotTo(HaveOccurred(), "creating IngressClass")

		By("create ApisixRoute for TLS testing")
		var apisixRoute apiv2.ApisixRoute
		applier.MustApplyAPIv2(types.NamespacedName{Namespace: s.Namespace(), Name: "test-route-tls"},
			&apisixRoute, fmt.Sprintf(apisixRouteYamlTls, s.Namespace()))

		otherNamespace = s.Namespace() + "-other"
		s.CreateNamespace(otherNamespace)
	})

	AfterEach(func() {
		s.DeleteNamespace(otherNamespace)
	})

	It("reads Secrets only in the configured namespaces", func() {
		By("the controller started with the Secret cache limited")
		s.WaitControllerManagerLog("limiting the Secret cache to namespaces", 0, time.Minute)

		By("an ApisixTls with a Secret in scope is synced")
		Expect(s.NewKubeTlsSecret("test-tls-secret", Cert, Key)).NotTo(HaveOccurred(), "creating TLS secret")
		var inScope apiv2.ApisixTls
		applier.MustApplyAPIv2(types.NamespacedName{Namespace: s.Namespace(), Name: "in-scope"}, &inScope,
			fmt.Sprintf(apisixTlsSpec, "in-scope", s.Namespace(), "api6.com", "test-tls-secret", s.Namespace()))
		Eventually(sslCertificates).WithTimeout(30 * time.Second).ProbeEvery(time.Second).Should(ContainElement(Cert))
		s.RequestAssert(&scaffold.RequestAssert{
			Client:   s.NewAPISIXHttpsClient("api6.com"),
			Method:   "GET",
			Path:     "/get",
			Host:     "api6.com",
			Check:    scaffold.WithExpectedStatus(http.StatusOK),
			Timeout:  30 * time.Second,
			Interval: time.Second,
		})

		By("an update of the Secret in scope is reconciled")
		Expect(s.NewKubeTlsSecret("test-tls-secret", framework.TestCert, framework.TestKey)).
			NotTo(HaveOccurred(), "updating TLS secret")
		Eventually(func() (bool, error) {
			certs, err := sslCertificates()
			if err != nil {
				return false, err
			}
			for _, c := range certs {
				if strings.Contains(c, framework.TestCert) {
					return true, nil
				}
			}
			return false, nil
		}).WithTimeout(30 * time.Second).ProbeEvery(time.Second).Should(BeTrue())

		By("an ApisixTls with a Secret outside the scope reports it in its status")
		Expect(s.CreateResourceFromStringWithNamespace(fmt.Sprintf(tlsSecretSpec, "other-tls-secret",
			base64.StdEncoding.EncodeToString([]byte(Cert)), base64.StdEncoding.EncodeToString([]byte(Key))),
			otherNamespace)).NotTo(HaveOccurred(), "creating TLS secret in the other namespace")
		Expect(s.CreateResourceFromString(fmt.Sprintf(apisixTlsSpec, "out-of-scope", s.Namespace(),
			"other.example.com", "other-tls-secret", otherNamespace))).NotTo(HaveOccurred(), "creating ApisixTls")
		framework.APIv2MustHaveCondition(s.GinkgoT, s.K8sClient, 30*time.Second,
			types.NamespacedName{Namespace: s.Namespace(), Name: "out-of-scope"}, &apiv2.ApisixTls{},
			metav1.Condition{
				Type:    string(apiv2.ConditionTypeAccepted),
				Status:  metav1.ConditionFalse,
				Message: fmt.Sprintf("secret %s/other-tls-secret is outside secret_namespaces", otherNamespace),
			})

		By("resources other than Secrets in other namespaces are still processed")
		Expect(s.CreateResourceFromStringWithNamespace(fmt.Sprintf(externalServiceSpec, s.Namespace()), otherNamespace)).
			NotTo(HaveOccurred(), "creating ExternalName Service in the other namespace")
		Expect(s.CreateResourceFromStringWithNamespace(fmt.Sprintf(otherNamespaceRouteSpec, s.Namespace()), otherNamespace)).
			NotTo(HaveOccurred(), "creating ApisixRoute in the other namespace")
		Eventually(func() int {
			return s.NewAPISIXClient().GET("/get").WithHost("other-namespace.example.com").Expect().Raw().StatusCode
		}).WithTimeout(30 * time.Second).ProbeEvery(time.Second).Should(Equal(http.StatusOK))
	})
})
