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
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
	"github.com/apache/apisix-ingress-controller/internal/controller/label"
	"github.com/apache/apisix-ingress-controller/internal/provider"
)

func TestTranslateConsumerV1alpha1_UsesMetadataLabelsWithoutOverwritingControllerLabels(t *testing.T) {
	translator := NewTranslator(logr.Discard(), "")
	tctx := provider.NewDefaultTranslateContext(context.Background())

	consumer := &v1alpha1.Consumer{
		TypeMeta: metav1.TypeMeta{
			Kind:       "Consumer",
			APIVersion: v1alpha1.GroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
			Labels: map[string]string{
				"team":               "payments",
				label.LabelName:      "user-value",
				label.LabelManagedBy: "user-manager",
			},
		},
	}

	result, err := translator.TranslateConsumerV1alpha1(tctx, consumer)
	require.NoError(t, err)
	require.Len(t, result.Consumers, 1)

	translated := result.Consumers[0]
	require.Equal(t, "payments", translated.Labels["team"])
	require.Equal(t, consumer.Name, translated.Labels[label.LabelName])
	require.Equal(t, "apisix-ingress-controller", translated.Labels[label.LabelManagedBy])
}

// TestTranslateConsumerV1alpha1_GivesEveryCredentialAStableID covers the id a rejected
// credential is reported under: without one of our own, ADC derives an id AIC cannot
// match back to the credential.
func TestTranslateConsumerV1alpha1_GivesEveryCredentialAStableID(t *testing.T) {
	translator := NewTranslator(logr.Discard(), "")
	consumer := &v1alpha1.Consumer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec: v1alpha1.ConsumerSpec{
			Credentials: []v1alpha1.Credential{
				{Name: "key", Type: "key-auth", Config: apiextensionsv1.JSON{Raw: []byte(`{"key":"k"}`)}},
				{Name: "basic", Type: "basic-auth", Config: apiextensionsv1.JSON{Raw: []byte(`{"username":"u","password":"p"}`)}},
			},
		},
	}

	translate := func() []string {
		result, err := translator.TranslateConsumerV1alpha1(provider.NewDefaultTranslateContext(context.Background()), consumer)
		require.NoError(t, err)
		require.Len(t, result.Consumers, 1)
		var ids []string
		for _, credential := range result.Consumers[0].Credentials {
			require.NotEmpty(t, credential.ID)
			ids = append(ids, credential.ID)
		}
		return ids
	}

	ids := translate()
	require.Len(t, ids, 2)
	require.NotEqual(t, ids[0], ids[1])
	require.Equal(t, ids, translate())
}

// TestTranslateConsumerV1alpha1_RejectsInvalidConfig covers configs the translator cannot
// turn into ADC config. They must fail the translation, so the admission webhook rejects
// the Consumer, instead of being dropped while the rest of it is applied.
func TestTranslateConsumerV1alpha1_RejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		spec    v1alpha1.ConsumerSpec
		errText string
	}{
		{
			name: "credential config is not an object",
			spec: v1alpha1.ConsumerSpec{
				Credentials: []v1alpha1.Credential{
					{Name: "key", Type: "key-auth", Config: apiextensionsv1.JSON{Raw: []byte(`["not-an-object"]`)}},
				},
			},
			errText: `failed to unmarshal config of credential "key" in Consumer default/demo`,
		},
		{
			name: "credential config is null",
			spec: v1alpha1.ConsumerSpec{
				Credentials: []v1alpha1.Credential{
					{Name: "key", Type: "key-auth", Config: apiextensionsv1.JSON{Raw: []byte(`null`)}},
				},
			},
			errText: `config of credential "key" in Consumer default/demo must be a JSON object`,
		},
		{
			name: "credential has neither config nor secretRef",
			spec: v1alpha1.ConsumerSpec{
				Credentials: []v1alpha1.Credential{
					{Name: "key", Type: "key-auth"},
				},
			},
			errText: `credential "key" in Consumer default/demo must set config or secretRef`,
		},
		{
			name: "plugin config is not an object",
			spec: v1alpha1.ConsumerSpec{
				Plugins: []v1alpha1.Plugin{
					{Name: "limit-count", Config: apiextensionsv1.JSON{Raw: []byte(`["not-an-object"]`)}},
				},
			},
			errText: `failed to render plugin "limit-count" in Consumer default/demo`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			translator := NewTranslator(logr.Discard(), "")
			consumer := &v1alpha1.Consumer{
				ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
				Spec:       tc.spec,
			}

			result, err := translator.TranslateConsumerV1alpha1(provider.NewDefaultTranslateContext(context.Background()), consumer)
			require.ErrorContains(t, err, tc.errText)
			require.Nil(t, result)
		})
	}
}

// TestTranslateConsumerV1alpha1_SkipsCredentialWithMissingSecret pins the behavior for a
// secretRef whose Secret does not exist yet: the webhook only warns about it, so the
// Consumer can be applied before its Secret, and the translator skips the credential.
func TestTranslateConsumerV1alpha1_SkipsCredentialWithMissingSecret(t *testing.T) {
	translator := NewTranslator(logr.Discard(), "")
	tctx := provider.NewDefaultTranslateContext(context.Background())
	tctx.Secrets[types.NamespacedName{Namespace: "default", Name: "present"}] = &corev1.Secret{
		Data: map[string][]byte{"key": []byte("k")},
	}
	consumer := &v1alpha1.Consumer{
		ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "default"},
		Spec: v1alpha1.ConsumerSpec{
			Credentials: []v1alpha1.Credential{
				{Name: "missing", Type: "key-auth", SecretRef: &v1alpha1.SecretReference{Name: "missing"}},
				{Name: "present", Type: "key-auth", SecretRef: &v1alpha1.SecretReference{Name: "present"}},
			},
		},
	}

	result, err := translator.TranslateConsumerV1alpha1(tctx, consumer)
	require.NoError(t, err)
	require.Len(t, result.Consumers, 1)
	require.Len(t, result.Consumers[0].Credentials, 1)
	require.Equal(t, "present", result.Consumers[0].Credentials[0].Name)
	require.Equal(t, "k", result.Consumers[0].Credentials[0].Config["key"])
}
