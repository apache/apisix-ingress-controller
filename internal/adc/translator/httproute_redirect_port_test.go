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

package translator

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	adctypes "github.com/apache/apisix-ingress-controller/api/adc"
	"github.com/apache/apisix-ingress-controller/internal/provider"
)

// A redirect that sets neither scheme nor port has to use the listener's port,
// per the Gateway API HTTPRouteRedirectPortAndScheme conformance test.
func TestTranslateHTTPRouteRedirectListenerPort(t *testing.T) {
	const withoutPort = "$scheme://$host$request_uri"

	http := func(port gatewayv1.PortNumber) gatewayv1.Listener {
		return gatewayv1.Listener{Protocol: gatewayv1.HTTPProtocolType, Port: port}
	}
	https := func(port gatewayv1.PortNumber) gatewayv1.Listener {
		return gatewayv1.Listener{Protocol: gatewayv1.HTTPSProtocolType, Port: port}
	}

	for _, tc := range []struct {
		name      string
		listeners []gatewayv1.Listener
		redirect  gatewayv1.HTTPRequestRedirectFilter
		wantURI   string
	}{
		{
			name:      "HTTP listener on 80 leaves the port out",
			listeners: []gatewayv1.Listener{http(80)},
			wantURI:   withoutPort,
		},
		{
			name:      "HTTPS listener on 443 leaves the port out",
			listeners: []gatewayv1.Listener{https(443)},
			wantURI:   withoutPort,
		},
		{
			name:      "HTTP listener on 8080 keeps its port",
			listeners: []gatewayv1.Listener{http(8080)},
			wantURI:   "$scheme://$host:8080$request_uri",
		},
		{
			name:      "HTTPS listener on 8443 keeps its port",
			listeners: []gatewayv1.Listener{https(8443)},
			wantURI:   "$scheme://$host:8443$request_uri",
		},
		{
			name:      "HTTP listener on 443 keeps its port",
			listeners: []gatewayv1.Listener{http(443)},
			wantURI:   "$scheme://$host:443$request_uri",
		},
		{
			name:      "listeners that share a port keep it",
			listeners: []gatewayv1.Listener{http(8080), http(8080)},
			wantURI:   "$scheme://$host:8080$request_uri",
		},
		{
			name:      "listeners on 80 and 443 leave the port out",
			listeners: []gatewayv1.Listener{http(80), https(443)},
			wantURI:   withoutPort,
		},
		{
			name:      "listeners on 8080 and 80 leave the port out",
			listeners: []gatewayv1.Listener{http(8080), http(80)},
			wantURI:   withoutPort,
		},
		{
			name:      "listeners on 8080 and 8081 leave the port out",
			listeners: []gatewayv1.Listener{http(8080), http(8081)},
			wantURI:   withoutPort,
		},
		{
			name:    "no listeners leave the port out",
			wantURI: withoutPort,
		},
		{
			name:      "port of the filter wins",
			listeners: []gatewayv1.Listener{http(8080)},
			redirect:  gatewayv1.HTTPRequestRedirectFilter{Port: ptr.To(gatewayv1.PortNumber(9000))},
			wantURI:   "$scheme://$host:9000$request_uri",
		},
		{
			name:      "scheme of the filter implies its own port",
			listeners: []gatewayv1.Listener{http(8080)},
			redirect:  gatewayv1.HTTPRequestRedirectFilter{Scheme: ptr.To("https")},
			wantURI:   "https://$host$request_uri",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tctx := provider.NewDefaultTranslateContext(context.Background())
			tctx.Listeners = tc.listeners

			route := &gatewayv1.HTTPRoute{
				ObjectMeta: metav1.ObjectMeta{Name: "redirect", Namespace: "default"},
				Spec: gatewayv1.HTTPRouteSpec{
					Rules: []gatewayv1.HTTPRouteRule{{
						Filters: []gatewayv1.HTTPRouteFilter{{
							Type:            gatewayv1.HTTPRouteFilterRequestRedirect,
							RequestRedirect: &tc.redirect,
						}},
					}},
				},
			}

			result, err := NewTranslator(logr.Discard(), "").TranslateHTTPRoute(tctx, route)
			require.NoError(t, err)
			require.Len(t, result.Services, 1)

			redirect, ok := result.Services[0].Plugins[adctypes.PluginRedirect].(*adctypes.RedirectConfig)
			require.True(t, ok, "expected redirect plugin")
			assert.Equal(t, tc.wantURI, redirect.URI)
		})
	}
}
