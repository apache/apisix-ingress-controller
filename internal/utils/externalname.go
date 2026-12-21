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
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

const externalNameLookupTimeout = 2 * time.Second

// lookupIPAddr is replaced in tests.
var lookupIPAddr = net.DefaultResolver.LookupIPAddr

// ValidateExternalName rejects an ExternalName Service target that points at
// the gateway's own loopback, an unspecified address, or a link-local address.
// A name that does not resolve here is accepted.
func ValidateExternalName(name string) error {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("ExternalName %q points at a local address", name)
	}
	if ip := net.ParseIP(host); ip != nil {
		if isLocalIP(ip) {
			return fmt.Errorf("ExternalName %q points at a local address", name)
		}
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), externalNameLookupTimeout)
	defer cancel()
	addrs, err := lookupIPAddr(ctx, host)
	if err != nil {
		return nil
	}
	for _, addr := range addrs {
		if isLocalIP(addr.IP) {
			return fmt.Errorf("ExternalName %q resolves to local address %s", name, addr.IP)
		}
	}
	return nil
}

func isLocalIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast()
}
