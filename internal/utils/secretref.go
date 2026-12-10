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
	"encoding/json"
	"fmt"
	"strings"
)

// HasSecretRef reports whether s holds a $secret:// or $env:// reference,
// which APISIX resolves inside plugin configuration.
func HasSecretRef(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "$secret://") || strings.Contains(s, "$env://")
}

// ObjectHasSecretRef reports whether any string in v holds a secret reference.
func ObjectHasSecretRef(v any) bool {
	data, err := json.Marshal(v)
	if err != nil {
		return true
	}
	return HasSecretRef(string(data))
}

// FilterSecretRefError returns an error when a route filter holds a secret
// reference.
func FilterSecretRefError(filterType string, filter any) error {
	if !ObjectHasSecretRef(filter) {
		return nil
	}
	return fmt.Errorf("%s filter must not hold a $secret:// or $env:// reference", filterType)
}
