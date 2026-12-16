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
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// secretScopeClient wraps the manager client when secret_namespaces is set. Reading a Secret
// outside those namespaces fails in the cache with a generic "unknown namespace" error; this
// client fails first, with an error that names the Secret and the setting, so the status of the
// resource referencing it says why.
type secretScopeClient struct {
	client.Client
	namespaces []string
}

func newSecretScopeClient(c client.Client, namespaces []string) client.Client {
	if len(namespaces) == 0 {
		return c
	}
	return &secretScopeClient{Client: c, namespaces: slices.Clone(namespaces)}
}

// newClientFunc builds the manager client, scoped to secretNamespaces when they are set.
func newClientFunc(secretNamespaces []string) func(*rest.Config, client.Options) (client.Client, error) {
	return func(config *rest.Config, options client.Options) (client.Client, error) {
		c, err := client.New(config, options)
		if err != nil {
			return nil, err
		}
		return newSecretScopeClient(c, secretNamespaces), nil
	}
}

func (c *secretScopeClient) checkNamespace(namespace, name string) error {
	if slices.Contains(c.namespaces, namespace) {
		return nil
	}
	return fmt.Errorf("secret %s/%s is outside secret_namespaces [%s], so the controller cannot read it",
		namespace, name, strings.Join(c.namespaces, ", "))
}

func (c *secretScopeClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Secret); ok {
		if err := c.checkNamespace(key.Namespace, key.Name); err != nil {
			return err
		}
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func (c *secretScopeClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.SecretList); ok {
		listOpts := (&client.ListOptions{}).ApplyOptions(opts)
		if listOpts.Namespace != "" {
			if err := c.checkNamespace(listOpts.Namespace, "*"); err != nil {
				return err
			}
		}
	}
	return c.Client.List(ctx, list, opts...)
}
