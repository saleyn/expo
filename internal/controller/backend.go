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
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/discovery"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// Traffic backends that the manager's --traffic-backend flag accepts.
const (
	// TrafficBackendGateway weights the production Gateway API HTTPRoute.
	TrafficBackendGateway = "gateway"
	// TrafficBackendAuto picks gateway when the cluster serves HTTPRoute, and
	// nginx otherwise.
	TrafficBackendAuto = "auto"

	httpRouteResource = "httproutes"
)

// ResolveTrafficBackend turns the --traffic-backend value into the backend the
// manager runs with. It is called once at startup, before the manager is built,
// because the backend decides what the manager caches and watches. auto checks
// discovery for the HTTPRoute resource of gateway.networking.k8s.io/v1; an
// explicit gateway without that resource is an error, so the manager fails at
// startup instead of on every split experiment.
func ResolveTrafficBackend(requested string, disc discovery.ServerResourcesInterface) (string, error) {
	switch requested {
	case "", TrafficBackendNginx:
		return TrafficBackendNginx, nil
	case TrafficBackendGateway, TrafficBackendAuto:
	default:
		return "", fmt.Errorf("unknown traffic backend %q: use %s, %s or %s",
			requested, TrafficBackendNginx, TrafficBackendGateway, TrafficBackendAuto)
	}

	served, err := servesHTTPRoute(disc)
	if err != nil {
		return "", err
	}
	switch {
	case served:
		return TrafficBackendGateway, nil
	case requested == TrafficBackendAuto:
		return TrafficBackendNginx, nil
	default:
		return "", fmt.Errorf("traffic backend %q needs the HTTPRoute kind of %s, which the cluster does not serve; "+
			"install the Gateway API CRDs or use --traffic-backend=%s",
			TrafficBackendGateway, gatewayv1.GroupVersion, TrafficBackendNginx)
	}
}

// servesHTTPRoute reports whether the API server serves HTTPRoute in
// gateway.networking.k8s.io/v1. A missing group version is a plain no.
func servesHTTPRoute(disc discovery.ServerResourcesInterface) (bool, error) {
	list, err := disc.ServerResourcesForGroupVersion(gatewayv1.GroupVersion.String())
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to discover %s: %w", gatewayv1.GroupVersion, err)
	}
	for _, res := range list.APIResources {
		if res.Name == httpRouteResource {
			return true, nil
		}
	}
	return false, nil
}
