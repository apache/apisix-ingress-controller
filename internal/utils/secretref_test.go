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
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHasSecretRef(t *testing.T) {
	cases := map[string]bool{
		"":                              false,
		"plain-value":                   false,
		"$1 per request":                false,
		"$env://APISIX_ADMIN_KEY":       true,
		"$ENV://APISIX_ADMIN_KEY":       true,
		"$secret://vault/1/key":         true,
		"X-Key:$env://APISIX_ADMIN_KEY": true,
		"a, $secret://vault/1/key":      true,
	}
	for in, want := range cases {
		assert.Equal(t, want, HasSecretRef(in), in)
	}
}

func TestObjectHasSecretRef(t *testing.T) {
	type header struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	assert.False(t, ObjectHasSecretRef([]header{{Name: "X-A", Value: "b"}}))
	assert.True(t, ObjectHasSecretRef([]header{{Name: "X-A", Value: "$env://APISIX_ADMIN_KEY"}}))
	assert.True(t, ObjectHasSecretRef(map[string]any{"a": []string{"$secret://vault/1/key"}}))
}

func TestFilterSecretRefError(t *testing.T) {
	assert.NoError(t, FilterSecretRefError("URLRewrite", map[string]string{"path": "/v1"}))
	err := FilterSecretRefError("URLRewrite", map[string]string{"path": "$ENV://HOME"})
	assert.EqualError(t, err, "URLRewrite filter must not hold a $secret:// or $env:// reference")
}
