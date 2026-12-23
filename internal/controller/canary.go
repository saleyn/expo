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
	"fmt"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	annotationCanary            = "nginx.ingress.kubernetes.io/canary"
	annotationCanaryWeight      = "nginx.ingress.kubernetes.io/canary-weight"
	annotationCanaryByHeader    = "nginx.ingress.kubernetes.io/canary-by-header"
	annotationCanaryHeaderValue = "nginx.ingress.kubernetes.io/canary-by-header-value"
	annotationCanaryByCookie    = "nginx.ingress.kubernetes.io/canary-by-cookie"
)

// canaryAnnotations returns the ingress-nginx annotations for a split
// experiment's canary Ingress. The header and cookie rules come from the
// experiment's match block and are checked before the weight, so requests that
// match them always reach the experiment; the rest follow trafficPercent.
func canaryAnnotations(match *experimentalv1.TrafficMatch, trafficPercent int32) map[string]string {
	annotations := map[string]string{
		annotationCanary:       labelValueTrue,
		annotationCanaryWeight: fmt.Sprintf("%d", trafficPercent),
	}
	if match == nil {
		return annotations
	}
	if h := match.Header; h != nil {
		annotations[annotationCanaryByHeader] = h.Name
		annotations[annotationCanaryHeaderValue] = h.Value
	}
	if match.Cookie != nil {
		annotations[annotationCanaryByCookie] = *match.Cookie
	}
	return annotations
}
