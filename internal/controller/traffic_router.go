/*
Copyright (c) 2026 Serge Aleynikov.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"fmt"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// TrafficRouter is the data plane behind split mode. The reconciler creates the
// experiment Service itself, since every backend routes to it; a router owns
// only the object that weights a host's traffic between production and that
// Service. The operator picks one router for the whole manager, so the
// experiment file never names a backend.
type TrafficRouter interface {
	// Name identifies the backend in logs and status messages.
	Name() string
	// ReconcileSplit creates or updates the weighted routing for exp, from its
	// host, trafficPercent and match fields. It must be idempotent.
	ReconcileSplit(ctx context.Context, exp *experimentalv1.Experiment) error
	// CleanupSplit removes the routing that ReconcileSplit created. It is called
	// before the experiment Service is deleted, so traffic stops reaching the
	// experiment before its backend goes, and it succeeds when nothing is left.
	CleanupSplit(ctx context.Context, exp *experimentalv1.Experiment) error
}

// trafficConfigError is a split-mode error that the cluster's configuration or
// the experiment's spec causes, rather than a failed API call: no route for the
// host, or a field the backend cannot honor. The reconciler reports it with its
// own condition reason.
type trafficConfigError struct{ msg string }

func (e *trafficConfigError) Error() string { return e.msg }

func configErrorf(format string, args ...any) error {
	return &trafficConfigError{msg: fmt.Sprintf(format, args...)}
}

// trafficRouter returns the router for the reconciler's backend: Router when a
// test sets it, the gateway router for the gateway backend, and the ingress-nginx
// router otherwise, which is the default.
func (r *ExperimentReconciler) trafficRouter() TrafficRouter {
	switch {
	case r.Router != nil:
		return r.Router
	case r.TrafficBackend == TrafficBackendGateway:
		return &gatewayRouter{r: r}
	default:
		return &nginxRouter{r: r}
	}
}
