/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License"); you may not use
this file except in compliance with the License. You may obtain a copy of the
License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software distributed
under the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR
CONDITIONS OF ANY KIND, either express or implied. See the License for the
specific language governing permissions and limitations under the License.
*/
package controller

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

// getClusterName returns the name of the current cluster, or the default when
// it cannot be read. The controller itself never falls back on a failed read.
func getClusterName(ctx context.Context, c client.Reader) string {
	name, err := clusterNameOf(ctx, c)
	if err != nil {
		return defaultClusterName
	}
	return name
}
