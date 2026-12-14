// Licensed to the Apache Software Foundation (ASF) under one
// or more contributor license agreements.  See the NOTICE file
// distributed with this work for additional information
// regarding copyright ownership.  The ASF licenses this file
// to you under the Apache License, Version 2.0 (the
// "License"); you may not use this file except in compliance
// with the License.  You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfigManagerListReferenced(t *testing.T) {
	const gateway, route, oldGateway = "Gateway/gw", "HTTPRoute/route", "Gateway/old"
	const referenced, routeOnly, unreferenced = "referenced", "route-only", "unreferenced"

	m := NewConfigManager[string, int]()
	m.Update(gateway, map[string]int{referenced: 1})
	m.Update(route, map[string]int{referenced: 1, routeOnly: 2})
	m.Update(oldGateway, map[string]int{unreferenced: 3})
	m.Update(oldGateway, nil)

	configs, refs := m.ListReferenced(func(key string) bool { return strings.HasPrefix(key, "Gateway/") })
	assert.Equal(t, map[string]int{referenced: 1, routeOnly: 2, unreferenced: 3}, configs)
	assert.Equal(t, map[string]bool{referenced: true}, refs)
}
