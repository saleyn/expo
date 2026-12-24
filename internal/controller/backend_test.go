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
	"errors"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	clienttesting "k8s.io/client-go/testing"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func discoveryWith(resources ...*metav1.APIResourceList) *fakediscovery.FakeDiscovery {
	return &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{Resources: resources}}
}

var gatewayResources = &metav1.APIResourceList{
	GroupVersion: gatewayv1.GroupVersion.String(),
	APIResources: []metav1.APIResource{{Name: "gateways"}, {Name: httpRouteResource}},
}

func TestResolveTrafficBackend(t *testing.T) {
	withoutRoutes := &metav1.APIResourceList{
		GroupVersion: gatewayv1.GroupVersion.String(),
		APIResources: []metav1.APIResource{{Name: "gateways"}},
	}
	cases := []struct {
		name, requested string
		resources       []*metav1.APIResourceList
		want, wantErr   string
	}{
		{"unset selects nginx", "", nil, TrafficBackendNginx, ""},
		{"nginx stays nginx with Gateway API present", TrafficBackendNginx, []*metav1.APIResourceList{gatewayResources}, TrafficBackendNginx, ""},
		{"auto resolves to gateway", TrafficBackendAuto, []*metav1.APIResourceList{gatewayResources}, TrafficBackendGateway, ""},
		{"auto falls back to nginx without the group", TrafficBackendAuto, nil, TrafficBackendNginx, ""},
		{"auto falls back to nginx without HTTPRoute", TrafficBackendAuto, []*metav1.APIResourceList{withoutRoutes}, TrafficBackendNginx, ""},
		{"gateway with HTTPRoute", TrafficBackendGateway, []*metav1.APIResourceList{gatewayResources}, TrafficBackendGateway, ""},
		{"gateway without HTTPRoute fails", TrafficBackendGateway, nil, "", "needs the HTTPRoute kind"},
		{"unknown backend fails", "istio", nil, "", `unknown traffic backend "istio"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveTrafficBackend(tc.requested, discoveryWith(tc.resources...))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestResolveTrafficBackendDiscoveryFailure(t *testing.T) {
	disc := discoveryWith(gatewayResources)
	disc.AddReactor("get", "resource", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	if _, err := ResolveTrafficBackend(TrafficBackendAuto, disc); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("a discovery failure must not silently pick a backend, got %v", err)
	}
}
