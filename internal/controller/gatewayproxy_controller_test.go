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

package controller

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
	"github.com/apache/apisix-ingress-controller/internal/provider"
	internaltypes "github.com/apache/apisix-ingress-controller/internal/types"
	"github.com/apache/apisix-ingress-controller/internal/utils"
)

type gatewayProxyUpdateRecorder struct {
	recordingProvider
	updatedKeys []internaltypes.NamespacedNameKind
}

func (p *gatewayProxyUpdateRecorder) Update(_ context.Context, _ *provider.TranslateContext, obj client.Object) error {
	p.updatedKeys = append(p.updatedKeys, utils.NamespacedNameKind(obj))
	return nil
}

// The provider keys a GatewayProxy's config by kind, so the deleted GatewayProxy it is
// handed must carry the kind or its config is never removed.
func TestGatewayProxyReconcile_DeletedGatewayProxyKeepsItsKind(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	p := &gatewayProxyUpdateRecorder{}
	r := &GatewayProxyController{
		Client:   fake.NewClientBuilder().WithScheme(scheme).Build(),
		Scheme:   scheme,
		Log:      logr.Discard(),
		Provider: p,
	}

	key := types.NamespacedName{Namespace: "gateway-proxies", Name: "deleted"}
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	require.Equal(t, []internaltypes.NamespacedNameKind{
		{Namespace: key.Namespace, Name: key.Name, Kind: internaltypes.KindGatewayProxy},
	}, p.updatedKeys)
}
