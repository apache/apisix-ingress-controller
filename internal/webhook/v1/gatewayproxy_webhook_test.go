// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements.  See the NOTICE file distributed with
// this work for additional information regarding copyright ownership.
// The ASF licenses this file to You under the Apache License, Version 2.0
// (the "License"); you may not use this file except in compliance with
// the License.  You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package v1

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "github.com/apache/apisix-ingress-controller/api/v1alpha1"
)

const (
	candidateName = "candidate"
	existingName  = "existing"
)

func buildGatewayProxyValidator(t *testing.T, objects ...runtime.Object) *GatewayProxyCustomValidator {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))

	builder := fake.NewClientBuilder().WithScheme(scheme)
	if len(objects) > 0 {
		builder = builder.WithRuntimeObjects(objects...)
	}

	return NewGatewayProxyCustomValidator(builder.Build())
}

func newGatewayProxy() *v1alpha1.GatewayProxy {
	return &v1alpha1.GatewayProxy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: v1alpha1.GatewayProxySpec{
			Provider: &v1alpha1.GatewayProxyProvider{
				Type: v1alpha1.ProviderTypeControlPlane,
				ControlPlane: &v1alpha1.ControlPlaneProvider{
					Service: &v1alpha1.ProviderService{Name: "control-plane", Port: 9180},
					Auth: v1alpha1.ControlPlaneAuth{
						Type: v1alpha1.AuthTypeAdminKey,
						AdminKey: &v1alpha1.AdminKeyAuth{
							ValueFrom: &v1alpha1.AdminKeyValueFrom{
								SecretKeyRef: &v1alpha1.SecretKeySelector{
									Name: "admin-key",
									Key:  "token",
								},
							},
						},
					},
				},
			},
		},
	}
}

func newGatewayProxyWithEndpoints(name string, endpoints []string) *v1alpha1.GatewayProxy {
	gp := newGatewayProxy()
	gp.Name = name
	gp.Spec.Provider.ControlPlane.Service = nil
	gp.Spec.Provider.ControlPlane.Endpoints = endpoints
	return gp
}

func setInlineAdminKey(gp *v1alpha1.GatewayProxy, value string) {
	if gp == nil || gp.Spec.Provider == nil || gp.Spec.Provider.ControlPlane == nil {
		return
	}
	if gp.Spec.Provider.ControlPlane.Auth.AdminKey == nil {
		gp.Spec.Provider.ControlPlane.Auth.AdminKey = &v1alpha1.AdminKeyAuth{}
	}
	gp.Spec.Provider.ControlPlane.Auth.AdminKey.Value = value
	gp.Spec.Provider.ControlPlane.Auth.AdminKey.ValueFrom = nil
}

func setSecretAdminKey(gp *v1alpha1.GatewayProxy, name, key string) {
	if gp == nil || gp.Spec.Provider == nil || gp.Spec.Provider.ControlPlane == nil {
		return
	}
	if gp.Spec.Provider.ControlPlane.Auth.AdminKey == nil {
		gp.Spec.Provider.ControlPlane.Auth.AdminKey = &v1alpha1.AdminKeyAuth{}
	}
	gp.Spec.Provider.ControlPlane.Auth.AdminKey.Value = ""
	gp.Spec.Provider.ControlPlane.Auth.AdminKey.ValueFrom = &v1alpha1.AdminKeyValueFrom{
		SecretKeyRef: &v1alpha1.SecretKeySelector{
			Name: name,
			Key:  key,
		},
	}
}

func TestGatewayProxyValidator_MissingService(t *testing.T) {
	gp := newGatewayProxy()
	gp.Spec.Provider.ControlPlane.Auth.AdminKey = nil
	validator := buildGatewayProxyValidator(t)

	warnings, err := validator.ValidateCreate(context.Background(), gp)
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "Service 'default/control-plane' not found")
}

func TestGatewayProxyValidator_MissingAdminSecret(t *testing.T) {
	gp := newGatewayProxy()
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "control-plane",
			Namespace: "default",
		},
	}
	validator := buildGatewayProxyValidator(t, service)

	warnings, err := validator.ValidateCreate(context.Background(), gp)
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "Secret 'default/admin-key' not found")
}

func TestGatewayProxyValidator_MissingAdminSecretKey(t *testing.T) {
	gp := newGatewayProxy()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "admin-key",
			Namespace: "default",
		},
		Data: map[string][]byte{
			"wrong": []byte("value"),
		},
	}

	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "control-plane",
			Namespace: "default",
		},
	}

	validator := buildGatewayProxyValidator(t, secret, service)

	warnings, err := validator.ValidateCreate(context.Background(), gp)
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "Secret key 'token' not found")
}

func TestGatewayProxyValidator_NoWarnings(t *testing.T) {
	gp := newGatewayProxy()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "admin-key",
			Namespace: "default",
		},
		Data: map[string][]byte{
			"token": []byte("value"),
		},
	}
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "control-plane",
			Namespace: "default",
		},
	}

	validator := buildGatewayProxyValidator(t, secret, service)

	warnings, err := validator.ValidateCreate(context.Background(), gp)
	require.NoError(t, err)
	require.Empty(t, warnings)
}

func newAdminKeySecret(name string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
		},
		Data: map[string][]byte{
			"token": []byte("value"),
		},
	}
}

func newControlPlaneService() *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "control-plane",
			Namespace: "default",
		},
	}
}

func TestGatewayProxyValidator_DetectsServiceConflict(t *testing.T) {
	existing := newGatewayProxy()
	existing.Name = existingName

	validator := buildGatewayProxyValidator(t, existing, newControlPlaneService(), newAdminKeySecret("admin-key"))

	candidate := newGatewayProxy()
	candidate.Name = candidateName

	warnings, err := validator.ValidateCreate(context.Background(), candidate)
	require.Error(t, err)
	require.Len(t, warnings, 0)
	require.Contains(t, err.Error(), "gateway proxy configuration conflict")
	require.Contains(t, err.Error(), "default/candidate and default/existing")
	require.Contains(t, err.Error(), "[Service default/control-plane:9180]")
}

func TestGatewayProxyValidator_DetectsEndpointConflict(t *testing.T) {
	existing := newGatewayProxyWithEndpoints(existingName, []string{"https://127.0.0.1:9443", "https://10.0.0.1:9443"})
	validator := buildGatewayProxyValidator(t, existing, newAdminKeySecret("admin-key"))

	candidate := newGatewayProxyWithEndpoints(candidateName, []string{"https://10.0.0.1:9443", "https://127.0.0.1:9443"})

	warnings, err := validator.ValidateCreate(context.Background(), candidate)
	require.Error(t, err)
	require.Len(t, warnings, 0)
	require.Contains(t, err.Error(), "gateway proxy configuration conflict")
	require.Contains(t, err.Error(), "[endpoint 10.0.0.1:9443, endpoint 127.0.0.1:9443]")
}

func TestGatewayProxyValidator_DetectsServiceDNSEndpointConflict(t *testing.T) {
	existing := newGatewayProxy()
	existing.Name = existingName
	validator := buildGatewayProxyValidator(t, existing, newControlPlaneService(), newAdminKeySecret("admin-key"))

	candidate := newGatewayProxyWithEndpoints(candidateName, []string{"http://control-plane.default.svc.cluster.local:9180"})

	_, err := validator.ValidateCreate(context.Background(), candidate)
	require.Error(t, err)
	require.Contains(t, err.Error(), "[Service default/control-plane:9180]")
}

func TestGatewayProxyValidator_AllowsDistinctTargets(t *testing.T) {
	existing := newGatewayProxyWithEndpoints(existingName, []string{"https://127.0.0.1:9443"})
	validator := buildGatewayProxyValidator(t, existing, newAdminKeySecret("admin-key"), newControlPlaneService())

	candidate := newGatewayProxy()
	candidate.Name = candidateName

	warnings, err := validator.ValidateCreate(context.Background(), candidate)
	require.NoError(t, err)
	require.Empty(t, warnings)
}

// The admin key does not identify an APISIX instance: APISIX accepts several admin keys,
// and a full sync with any of them replaces what the other GatewayProxy wrote.
func TestGatewayProxyValidator_DetectsConflictWithDifferentAdminKey(t *testing.T) {
	existing := newGatewayProxy()
	existing.Name = existingName

	candidate := newGatewayProxy()
	candidate.Name = candidateName
	setSecretAdminKey(candidate, "admin-key-alt", "token")

	validator := buildGatewayProxyValidator(t, existing, newControlPlaneService(), newAdminKeySecret("admin-key"), newAdminKeySecret("admin-key-alt"))

	_, err := validator.ValidateCreate(context.Background(), candidate)
	require.Error(t, err)
	require.Contains(t, err.Error(), "gateway proxy configuration conflict")

	inline := newGatewayProxyWithEndpoints("inline", []string{"http://control-plane.default.svc:9180"})
	setInlineAdminKey(inline, "inline-cred")
	_, err = validator.ValidateCreate(context.Background(), inline)
	require.Error(t, err)
	require.Contains(t, err.Error(), "gateway proxy configuration conflict")
}

func TestGatewayProxyValidator_UpdateRejectsNewConflict(t *testing.T) {
	existing := newGatewayProxyWithEndpoints(existingName, []string{"https://10.0.0.1:9443"})
	validator := buildGatewayProxyValidator(t, existing, newAdminKeySecret("admin-key"))

	old := newGatewayProxyWithEndpoints(candidateName, []string{"https://10.0.0.2:9443"})
	updated := newGatewayProxyWithEndpoints(candidateName, []string{"https://10.0.0.2:9443", "https://10.0.0.1:9443"})

	_, err := validator.ValidateUpdate(context.Background(), old, updated)
	require.Error(t, err)
	require.Contains(t, err.Error(), "[endpoint 10.0.0.1:9443]")
}

func TestGatewayProxyValidator_UpdateWarnsOnExistingConflict(t *testing.T) {
	existing := newGatewayProxyWithEndpoints(existingName, []string{"https://10.0.0.1:9443"})
	validator := buildGatewayProxyValidator(t, existing, newAdminKeySecret("admin-key"))

	old := newGatewayProxyWithEndpoints(candidateName, []string{"https://10.0.0.1:9443"})
	updated := old.DeepCopy()
	updated.Spec.Provider.ControlPlane.TlsVerify = ptr.To(false)

	warnings, err := validator.ValidateUpdate(context.Background(), old, updated)
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "gateway proxy configuration conflict")
}

func TestGatewayProxyValidator_UpdateRejectsNewlySharedTarget(t *testing.T) {
	existing := newGatewayProxyWithEndpoints(existingName, []string{"https://10.0.0.1:9443", "https://10.0.0.2:9443"})
	validator := buildGatewayProxyValidator(t, existing, newAdminKeySecret("admin-key"))

	old := newGatewayProxyWithEndpoints(candidateName, []string{"https://10.0.0.1:9443"})
	updated := newGatewayProxyWithEndpoints(candidateName, []string{"https://10.0.0.1:9443", "https://10.0.0.2:9443"})

	warnings, err := validator.ValidateUpdate(context.Background(), old, updated)
	require.Error(t, err)
	require.Contains(t, err.Error(), "endpoint 10.0.0.2:9443")
	require.Empty(t, warnings)
}
