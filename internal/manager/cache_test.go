// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements.  See the NOTICE file distributed with
// this work for additional information regarding copyright ownership.
// The ASF licenses this file to You under the Apache License, Version 2.0
// (the "License"); you may not use this file except in compliance with
// the License.  You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package manager

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCacheOptionsWithoutSecretNamespaces(t *testing.T) {
	opts := cacheOptions(nil)
	assert.Empty(t, opts.ByObject, "Secrets are cached cluster-wide by default")
	assert.Empty(t, opts.DefaultNamespaces)
}

func TestCacheOptionsWithSecretNamespaces(t *testing.T) {
	opts := cacheOptions([]string{"ingress-apisix", "team-a"})

	assert.Empty(t, opts.DefaultNamespaces, "only the Secret cache is limited")
	require.Len(t, opts.ByObject, 1)
	for obj, byObject := range opts.ByObject {
		assert.IsType(t, &corev1.Secret{}, obj)
		assert.Equal(t, map[string]cache.Config{
			"ingress-apisix": {},
			"team-a":         {},
		}, byObject.Namespaces)
	}
}

func TestSecretScopeClient(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	inScope := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "tls"}}
	outOfScope := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "tls"}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "team-b", Name: "web"}}
	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(inScope, outOfScope, svc).Build()

	assert.Same(t, base, newSecretScopeClient(base, nil), "no wrapping without secret_namespaces")

	c := newSecretScopeClient(base, []string{"ingress-apisix", "team-a"})
	ctx := context.Background()

	assert.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(inScope), &corev1.Secret{}))

	err := c.Get(ctx, client.ObjectKeyFromObject(outOfScope), &corev1.Secret{})
	require.Error(t, err)
	assert.Equal(t, "secret team-b/tls is outside secret_namespaces [ingress-apisix, team-a], so the controller cannot read it", err.Error())

	assert.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(svc), &corev1.Service{}), "other kinds are not limited")

	assert.NoError(t, c.List(ctx, &corev1.SecretList{}, client.InNamespace("team-a")))
	assert.Error(t, c.List(ctx, &corev1.SecretList{}, client.InNamespace("team-b")))
	assert.NoError(t, c.List(ctx, &corev1.ServiceList{}, client.InNamespace("team-b")))
}
