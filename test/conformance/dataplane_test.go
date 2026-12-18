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

package conformance

import (
	"context"
	"fmt"
	"time"

	"github.com/gruntwork-io/terratest/modules/k8s"
	. "github.com/onsi/ginkgo/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/apache/apisix-ingress-controller/test/e2e/scaffold"
)

// The APISIX listens a Gateway's TLS port can be forwarded to. Each of them
// handles TLS in one way only, see test/e2e/framework/manifests/apisix.yaml.
const (
	apisixHTTPSPort          = 9443
	apisixTLSTerminatePort   = 9110
	apisixTLSPassthroughPort = 9120
)

const dataplaneNamespaceLabel = "apisix.apache.org/conformance-dataplane"

// The owner reference removes the GatewayProxy together with its Gateway.
const gatewayProxyYaml = `
apiVersion: apisix.apache.org/v1alpha1
kind: GatewayProxy
metadata:
  name: %[1]s
  namespace: %[2]s
  ownerReferences:
    - apiVersion: gateway.networking.k8s.io/v1
      kind: Gateway
      name: %[1]s
      uid: %[3]s
spec:
  statusAddress:
    - %[4]s
  provider:
    type: ControlPlane
    controlPlane:
      endpoints:
        - %[5]s
      auth:
        type: AdminKey
        adminKey:
          value: %[6]s
`

// provisionGatewayDataplanes gives every Gateway the suite creates an APISIX of
// its own and binds the two through a GatewayProxy, until ctx is done.
//
// The suite expects Gateways to be independent: several of them declare the same
// port, with different protocols or overlapping hostnames. The controller does
// not deploy data planes, so that takes one APISIX per Gateway here.
func provisionGatewayDataplanes(ctx context.Context, k8sClient client.Client, adminKey string) {
	provisioned := sets.New[k8stypes.UID]()

	wait.UntilWithContext(ctx, func(ctx context.Context) {
		var gateways gatewayv1.GatewayList
		if err := k8sClient.List(ctx, &gateways); err != nil {
			GinkgoT().Logf("Failed to list Gateways: %v", err)
			return
		}

		existing := sets.New[k8stypes.UID]()
		for i := range gateways.Items {
			gateway := &gateways.Items[i]
			existing.Insert(gateway.UID)

			// Some tests reference parameters of their own, which must be kept.
			hasParameters := gateway.Spec.Infrastructure != nil && gateway.Spec.Infrastructure.ParametersRef != nil
			if hasParameters || provisioned.Has(gateway.UID) {
				continue
			}
			provisioned.Insert(gateway.UID)

			go func() {
				if err := provisionGatewayDataplane(ctx, k8sClient, gateway, adminKey); err != nil {
					// Also reached when a test deletes its Gateway before the data
					// plane is up, so it is left to the test to fail.
					GinkgoT().Logf("Failed to provision a data plane for Gateway %s/%s: %v", gateway.Namespace, gateway.Name, err)
				}
			}()
		}

		for uid := range provisioned.Difference(existing) {
			provisioned.Delete(uid)
			namespace := dataplaneNamespace(uid)
			if err := k8s.DeleteNamespaceE(GinkgoT(), k8s.NewKubectlOptions("", "", ""), namespace); err != nil {
				GinkgoT().Logf("Failed to delete data plane namespace %s: %v", namespace, err)
			}
		}
	}, time.Second)
}

func provisionGatewayDataplane(ctx context.Context, k8sClient client.Client, gateway *gatewayv1.Gateway, adminKey string) error {
	namespace := dataplaneNamespace(gateway.UID)
	kubectl := k8s.NewKubectlOptions("", "", namespace)
	if err := k8s.CreateNamespaceWithMetadataE(GinkgoT(), kubectl, metav1.ObjectMeta{
		Name:   namespace,
		Labels: map[string]string{dataplaneNamespaceLabel: "true"},
	}); err != nil {
		return fmt.Errorf("creating namespace: %w", err)
	}

	httpPort, tlsPort, tlsTargetPort := dataplanePorts(gateway)
	svc, err := scaffold.DeployDataplaneE(GinkgoT(), kubectl, scaffold.APISIXDeployOptions{
		Namespace:              namespace,
		AdminKey:               adminKey,
		ServiceType:            "LoadBalancer",
		ServiceHTTPPort:        httpPort,
		ServiceHTTPSPort:       tlsPort,
		ServiceHTTPSTargetPort: tlsTargetPort,
	})
	if err != nil {
		return err
	}

	var address string
	if err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(context.Context) (bool, error) {
		svc, err := k8s.GetServiceE(GinkgoT(), kubectl, svc.Name)
		if err != nil || len(svc.Status.LoadBalancer.Ingress) == 0 {
			return false, nil
		}
		address = svc.Status.LoadBalancer.Ingress[0].IP
		return true, nil
	}); err != nil {
		return fmt.Errorf("waiting for a LoadBalancer address: %w", err)
	}

	gatewayProxy := fmt.Sprintf(gatewayProxyYaml, gateway.Name, gateway.Namespace, gateway.UID,
		address, fmt.Sprintf("http://%s.%s:9180", svc.Name, namespace), adminKey)
	if err := k8s.KubectlApplyFromStringE(GinkgoT(), k8s.NewKubectlOptions("", "", gateway.Namespace), gatewayProxy); err != nil {
		return fmt.Errorf("applying GatewayProxy: %w", err)
	}

	// A patch, because the test may have updated the Gateway in the meantime.
	patch := fmt.Sprintf(`{"spec":{"infrastructure":{"parametersRef":{"group":"apisix.apache.org","kind":"GatewayProxy","name":%q}}}}`, gateway.Name)
	if err := k8sClient.Patch(ctx, gateway.DeepCopy(), client.RawPatch(k8stypes.MergePatchType, []byte(patch))); err != nil {
		return fmt.Errorf("binding Gateway to its GatewayProxy: %w", err)
	}
	GinkgoT().Logf("Gateway %s/%s is served by the data plane in %s at %s", gateway.Namespace, gateway.Name, namespace, address)
	return nil
}

// dataplanePorts returns the ports the data plane Service has to expose for the
// Gateway's listeners, and the APISIX port the TLS one is forwarded to. No Gateway
// in the suite needs more than one port of either sort to carry traffic.
func dataplanePorts(gateway *gatewayv1.Gateway) (httpPort, tlsPort, tlsTargetPort int) {
	for _, listener := range gateway.Spec.Listeners {
		port := int(listener.Port)
		switch listener.Protocol {
		case gatewayv1.HTTPProtocolType:
			if httpPort == 0 {
				httpPort = port
			}
		case gatewayv1.HTTPSProtocolType, gatewayv1.TLSProtocolType:
			if tlsPort == 0 {
				tlsPort, tlsTargetPort = port, tlsTargetPortFor(listener)
			}
		}
	}
	if httpPort == 0 {
		httpPort = 80
	}
	if tlsPort == 0 {
		tlsPort, tlsTargetPort = 443, apisixHTTPSPort
	}
	return httpPort, tlsPort, tlsTargetPort
}

func tlsTargetPortFor(listener gatewayv1.Listener) int {
	if listener.Protocol == gatewayv1.HTTPSProtocolType {
		return apisixHTTPSPort
	}
	if listener.TLS != nil && listener.TLS.Mode != nil && *listener.TLS.Mode == gatewayv1.TLSModePassthrough {
		return apisixTLSPassthroughPort
	}
	return apisixTLSTerminatePort
}

func dataplaneNamespace(gatewayUID k8stypes.UID) string {
	return "conformance-dataplane-" + string(gatewayUID)
}

// deleteGatewayDataplanes removes the data planes that outlived their Gateway,
// including those of an earlier interrupted run.
func deleteGatewayDataplanes(wait bool) {
	if err := k8s.RunKubectlE(GinkgoT(), k8s.NewKubectlOptions("", "", ""), "delete", "namespace",
		"-l", dataplaneNamespaceLabel, "--ignore-not-found", fmt.Sprintf("--wait=%t", wait)); err != nil {
		GinkgoT().Logf("Failed to delete data plane namespaces: %v", err)
	}
}
