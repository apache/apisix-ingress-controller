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

package indexer

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/apache/apisix-ingress-controller/api/v1alpha1"
)

// recordingIndexer records the indexes registered on it and, like the
// manager's cache, refuses to register the same index twice.
type recordingIndexer struct {
	indexes map[string]bool
}

func indexName(obj client.Object, field string) string {
	return fmt.Sprintf("%T/%s", obj, field)
}

func (r *recordingIndexer) IndexField(_ context.Context, obj client.Object, field string, _ client.IndexerFunc) error {
	name := indexName(obj, field)
	if r.indexes[name] {
		return fmt.Errorf("index %s already exists", name)
	}
	r.indexes[name] = true
	return nil
}

type indexerOnlyManager struct {
	ctrl.Manager
	indexer *recordingIndexer
}

func (m indexerOnlyManager) GetFieldIndexer() client.FieldIndexer {
	return m.indexer
}

func TestHTTPRoutePolicyTargetRefsIndexDoesNotNeedHTTPRoute(t *testing.T) {
	policyIndex := indexName(&v1alpha1.HTTPRoutePolicy{}, PolicyTargetRefs)

	// Without HTTPRoute only the HTTPRoutePolicy setup runs, and the Ingress
	// reconciler still finds the index it lists policies by.
	mgr := indexerOnlyManager{indexer: &recordingIndexer{indexes: map[string]bool{}}}
	require.NoError(t, setupHTTPRoutePolicyIndexer(mgr))
	assert.True(t, mgr.indexer.indexes[policyIndex])

	// With both APIs installed, both setups run without registering the
	// index twice.
	mgr = indexerOnlyManager{indexer: &recordingIndexer{indexes: map[string]bool{}}}
	require.NoError(t, setupHTTPRoutePolicyIndexer(mgr))
	require.NoError(t, setupHTTPRouteIndexer(mgr))
	assert.True(t, mgr.indexer.indexes[policyIndex])
}
