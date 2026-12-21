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
	"errors"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateExternalName(t *testing.T) {
	orig := lookupIPAddr
	t.Cleanup(func() { lookupIPAddr = orig })
	lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "loop.example":
			return []net.IPAddr{{IP: net.ParseIP("10.0.0.1")}, {IP: net.ParseIP("127.0.0.1")}}, nil
		case "public.example":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return nil, errors.New("no such host")
	}

	rejected := []string{
		"127.0.0.1",
		"127.10.0.1",
		"0.0.0.0",
		"::1",
		"::",
		"169.254.169.254",
		"fe80::1",
		"localhost",
		"LocalHost.",
		"api.localhost",
		"loop.example",
	}
	for _, name := range rejected {
		assert.Error(t, ValidateExternalName(name), name)
	}

	accepted := []string{
		"10.0.0.1",
		"192.168.1.10",
		"public.example",
		"unresolved.example",
		"httpbin.default.svc.cluster.local",
	}
	for _, name := range accepted {
		assert.NoError(t, ValidateExternalName(name), name)
	}
}
