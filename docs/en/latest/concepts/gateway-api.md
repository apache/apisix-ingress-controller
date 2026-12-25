---
title: Kubernetes Gateway API Support
keywords:
  - APISIX Ingress
  - Apache APISIX
  - Kubernetes Ingress
  - Kubernetes Gateway API
  - K8s Gateway API
description: Learn which Kubernetes Gateway API resources, API versions, and fields are supported by the APISIX Ingress Controller.
---
<!--
#
# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements. See the NOTICE file distributed with
# this work for additional information regarding copyright ownership.
# The ASF licenses this file to You under the Apache License, Version 2.0
# (the "License"); you may not use this file except in compliance with
# the License. You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#
-->

Kubernetes Gateway API provides portable, role-oriented resources for managing L4 and L7 traffic in Kubernetes. APISIX Ingress Controller watches supported Gateway API resources and translates them into Apache APISIX configuration.

This page summarizes the resources, API versions, and fields that APISIX Ingress Controller supports. To create a route with Gateway API, follow [Configure Routes](../getting-started/configure-routes.md).

## Concepts

- **GatewayClass**: Defines a class of Gateways with a shared configuration and behavior. Each GatewayClass is managed by a single controller, although a controller may support multiple GatewayClasses.
- **Gateway**: Represents a request for network traffic handling within the cluster. A Gateway specifies how traffic enters the cluster and is directed to backend Services, typically by binding to one or more listeners.
- **HTTPRoute**: Configures routing for HTTP traffic.
- **GRPCRoute**: Configures routing for gRPC traffic.
- **ReferenceGrant**: Grants permission to reference resources across namespaces.
- **TLSRoute**: Defines routing rules for terminating or passing through TLS traffic.
- **TCPRoute**: Configures routing for TCP traffic.
- **UDPRoute**: Configures routing for UDP traffic.
- **BackendTLSPolicy**: Specifies how a Gateway should validate TLS connections to its backends, including trusted certificate authorities and verification modes.

## Supported Kubernetes Gateway API Resources

| Resource         | Core Support Level  | Extended Support Level | Implementation-Specific Support Level | API Version |
| ---------------- | ------------------- | ---------------------- | ------------------------------------- | ----------- |
| GatewayClass     | Supported           | N/A                    | Not supported                         | v1          |
| Gateway          | Partially supported | Partially supported    | Not supported                         | v1          |
| HTTPRoute        | Supported           | Partially supported    | Not supported                         | v1          |
| GRPCRoute        | Supported           | Supported              | Not supported                         | v1          |
| ReferenceGrant   | Supported           | Not supported          | Not supported                         | v1          |
| TLSRoute         | Supported           | Supported              | Not supported                         | v1          |
| TCPRoute         | Supported           | Supported              | Not supported                         | v1          |
| UDPRoute         | Supported           | Supported              | Not supported                         | v1          |
| BackendTLSPolicy | Not supported       | Not supported          | Not supported                         | v1alpha3    |

TLSRoute, TCPRoute, and UDPRoute are read as `v1`, which Gateway API promoted them to in 1.6. Gateway API 1.6 or later is therefore required for L4 routing: the `v1alpha2` versions of these resources are deprecated everywhere and are not even served by the standard channel CRDs. ReferenceGrant is read as `v1` for the same reason, although its `v1beta1` version is not deprecated and remains the storage version.

Existing manifests that still declare an older version keep working as long as the installed CRDs serve it, because the API server converts them before they reach the controller. They should still be updated to `v1`.

## Examples

For configuration examples, see the Gateway API tabs in [Configuration Examples](../reference/example.md). For APISIX-specific extensions to Gateway API, see [APISIX Ingress Controller Resources](./resources.md#gateway-api-extensions).

For a complete list of configuration options, refer to the [Gateway API Reference](https://gateway-api.sigs.k8s.io/reference/api-spec/1.6/spec/). Be aware that some fields are not supported, or partially supported.

## Unsupported / Partially Supported Fields

The fields below are specified in the Gateway API specification but are either partially implemented or not yet supported in the APISIX Ingress Controller.

### HTTPRoute

| Fields                         | Status                 | Notes                                                                                   |
|--------------------------------|------------------------|-----------------------------------------------------------------------------------------|
| `spec.timeouts`                | Not supported          | The field is unsupported because ADC provides finer-grained timeout configuration (connect, read, write), whereas `spec.timeouts` only allows a general total timeout and upstream timeout, so it cannot be directly mapped. To configure route timeouts, you can use [BackendTrafficPolicy](../reference/api-reference.md#backendtrafficpolicyspec).  |
| `spec.retries`                 | Not supported          | The field is unsupported because APISIX does not support the features in retries. To configure route retries, you can use [BackendTrafficPolicy](../reference/api-reference.md#backendtrafficpolicyspec).  |
| `spec.sessionPersistence`      | Not supported          | APISIX does not support the configuration of cookie lifetimes. As an alternative, you can use [`chash` load balancer](../reference/api-reference.md#loadbalancer). |
| `spec.rules[].backendRefs[].filters[]` | Not supported | BackendRef-level filters are not implemented as data plane does not support filtering at this level; only rule-level filters (`spec.rules[].filters[]`) are supported. |

### Gateway

| Fields                                               | Status               | Notes                                                                                          |
|------------------------------------------------------|----------------------|------------------------------------------------------------------------------------------------|
| `spec.listeners[].port`               | Partially supported | Controls `server_port` route-var injection; off by default and enabled via [`listener_port_match_mode`](../reference/configuration-file.md) (`auto` / `explicit`). Also used in the `Location` header of a `RequestRedirect` filter that sets neither `scheme` nor `port`, unless the route is attached to listeners with different ports. The controller cannot dynamically open data plane ports, so APISIX must already listen on the specified port. |
| `spec.listeners[].tls.certificateRefs[].group` | Partially supported | Only `""` is supported; other group values cause validation failure. |
| `spec.listeners[].tls.certificateRefs[].kind`        | Partially supported  | Only `Secret` is supported.                                                                    |
| `spec.listeners[].tls.mode`                          | Partially supported  | `Terminate` and `Passthrough` are both implemented. A `Passthrough` listener needs APISIX to be listening on that port with [`tls_passthrough`](https://apisix.apache.org/docs/apisix/stream-proxy/); the controller cannot open data plane ports itself. A single port cannot mix the two modes. Within one Gateway, listeners that disagree on `tls.mode` for one port are reported `Accepted=False` with `ProtocolConflict` and carry no routes, and a route attached to two Gateways that disagree about the same port falls back to `Terminate`, because a physical stream listen has a single mode. Two Gateways that disagree are each valid on their own, so when different routes attach to each of them no conflict is reported and every route is translated for the mode its own listener declares — only one of which the listen can honour. The controller does not configure the stream listen, so it cannot detect or resolve that: declare one `tls.mode` per port across Gateways that share a data plane. |
| `spec.listeners[].tls.frontendValidation`            | Partially supported  | Enables downstream (client) mTLS. `caCertificateRefs` may reference a `ConfigMap` (Gateway API Core support) or a `Secret` (implementation-specific) holding the CA certificate under the `ca.crt` key; clients are then required to present a certificate signed by one of the referenced CAs. |
| `spec.addresses`                                     | Not supported        | Controller does not read or act on `spec.addresses`.                                           |

## Binding a Gateway to a data plane

The controller does not deploy APISIX. A Gateway names the APISIX deployment it belongs to through `spec.infrastructure.parametersRef`, which references a [GatewayProxy](./resources.md#gateway-api-extensions) in the same namespace.

Gateways that resolve to the same APISIX deployment share its addresses, ports and routing table. A route attached to one of them can therefore answer traffic sent to another, for example when both listen on the same port without a hostname, or when a wildcard hostname on one covers hostnames the other should reject. The controller does not report such overlaps between Gateways.

- To isolate Gateways from each other, give each one its own GatewayProxy that points to its own APISIX deployment.
- To share one APISIX deployment, reference the same GatewayProxy from each Gateway and make sure that listeners on the same port use the same protocol and TLS mode and have hostnames that do not overlap.

In both cases the Service in front of APISIX has to expose the listener ports and forward each of them to the APISIX port that handles its protocol.

## Listener protocol and the request scheme

A route answers only the schemes its listeners accept. When every listener a route attached to is `HTTPS`, the route is pinned to the `https` scheme, so a plaintext request for the same hostname and path does not match it. When they are all `HTTP`, it is pinned to `http`. A route attached to both is pinned to neither, because it is meant to serve both.

The predicate is evaluated against the connection APISIX accepted, so it holds regardless of the port mapping in front of the data plane. That is what distinguishes it from [`listener_port_match_mode`](../reference/configuration-file.md#listener-port-matching), which pins a route to a listener port and can only isolate protocols when the Gateway's declared ports are the ports APISIX listens on.

`TLS`, `TCP` and `UDP` listeners carry the L4 route kinds, which have no request scheme. A route is left unpinned if any of its listeners uses one of these.

The one deployment this does not fit is TLS terminated in front of APISIX, where the connection APISIX accepts is plaintext even though the client used HTTPS. Declare those listeners as `HTTP`, since the Gateway is not terminating TLS in that topology and the listener's `certificateRefs` would go unused.

This narrows which requests reach a route but does not amount to full Listener Isolation, an Extended Gateway API feature that also covers hostname overlap between listeners on the same port. `GatewayHTTPListenerIsolation` is not claimed.
