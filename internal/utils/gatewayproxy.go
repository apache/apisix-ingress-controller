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

package utils

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
)

// GatewayProxyTargets returns the control plane targets a GatewayProxy writes to. A
// full sync replaces everything the controller manages on a target, so two GatewayProxies
// sharing any target overwrite each other.
//
// Targets come from the declared Service and endpoints rather than resolved Pod
// addresses: Pod IPs are reused and churn during rollouts. An endpoint that is the
// cluster DNS name of a Service maps to the same target as a reference to that Service.
func GatewayProxyTargets(gp *v1alpha1.GatewayProxy) []string {
	if gp == nil || gp.Spec.Provider == nil || gp.Spec.Provider.Type != v1alpha1.ProviderTypeControlPlane {
		return nil
	}
	cp := gp.Spec.Provider.ControlPlane
	if cp == nil {
		return nil
	}

	targets := make([]string, 0, len(cp.Endpoints)+1)
	if cp.Service != nil && cp.Service.Name != "" {
		targets = append(targets, serviceTarget(gp.Namespace, cp.Service.Name, strconv.Itoa(int(cp.Service.Port))))
	}
	for _, endpoint := range cp.Endpoints {
		targets = append(targets, endpointTarget(endpoint))
	}
	slices.Sort(targets)
	return slices.Compact(targets)
}

// SharedGatewayProxyTargets returns the targets present in both sorted lists.
func SharedGatewayProxyTargets(a, b []string) []string {
	var shared []string
	for _, target := range a {
		if _, found := slices.BinarySearch(b, target); found {
			shared = append(shared, target)
		}
	}
	return shared
}

func serviceTarget(namespace, name, port string) string {
	return fmt.Sprintf("Service %s/%s:%s", namespace, name, port)
}

func endpointTarget(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return "endpoint " + endpoint
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	// <service>.<namespace>.svc[.<cluster domain>]
	if labels := strings.Split(host, "."); len(labels) >= 3 && labels[2] == "svc" {
		return serviceTarget(labels[1], labels[0], port)
	}
	return "endpoint " + net.JoinHostPort(host, port)
}
