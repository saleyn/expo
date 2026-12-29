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
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	// bucketHeader carries the bucket of the user, "00" to "99". The edge sets
	// it and drops the value that a client sends.
	bucketHeader = "x-expo-bucket"
	bucketCount  = 100

	// annotationEdgeBuckets, with the value "true", is the platform owner's
	// statement that the edge in front of a production HTTPRoute sets
	// bucketHeader. An experiment with splitBy: user needs it.
	annotationEdgeBuckets = "expo.aleynikov.org/edge-buckets"
)

// edgeSetsBuckets reports whether the platform owner declared that the edge in
// front of route sets the bucket header.
func edgeSetsBuckets(route *gatewayv1.HTTPRoute) bool {
	return route.Annotations[annotationEdgeBuckets] == "true"
}

// firstBucket returns the bucket at which the experiment called name starts, so
// that successive experiments do not all select the same users.
func firstBucket(name string) int32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name)) // It never fails.
	return int32(h.Sum32() % bucketCount)
}

// pickBuckets returns want buckets for the experiment called name, or fewer when
// not enough are free. It keeps those in owned, in their order, and drops the
// last ones when there are too many, so a change of the percentage moves only the
// difference. New ones are the next free ones from firstBucket up. A bucket in
// routed, which another experiment has on the route, is given up; one in reserved,
// which another keeps while it is not routed, is only not taken.
func pickBuckets(name string, want int32, owned, routed, reserved []int32) []int32 {
	var picked []int32
	for _, b := range owned {
		if b >= 0 && b < bucketCount && !slices.Contains(routed, b) && !slices.Contains(picked, b) {
			picked = append(picked, b)
		}
	}
	if len(picked) > int(want) {
		picked = picked[:want]
	}
	first := firstBucket(name)
	for i := int32(0); i < bucketCount && len(picked) < int(want); i++ {
		b := (first + i) % bucketCount
		if !slices.Contains(routed, b) && !slices.Contains(reserved, b) && !slices.Contains(picked, b) {
			picked = append(picked, b)
		}
	}
	return picked
}

// bucketExtras returns the header match of the requests in buckets. The value is
// anchored, since not every gateway matches it against the whole header.
func bucketExtras(buckets []int32) []gatewayv1.HTTPHeaderMatch {
	values := make([]string, len(buckets))
	for i, b := range buckets {
		values[i] = fmt.Sprintf("%02d", b)
	}
	slices.Sort(values)
	return []gatewayv1.HTTPHeaderMatch{{
		Type: new(gatewayv1.HeaderMatchRegularExpression), Name: bucketHeader,
		Value: "^(" + strings.Join(values, "|") + ")$",
	}}
}

// reservedBuckets returns the buckets of the other sticky experiments on exp's
// host. One keeps them while its pods are not ready, so that the same users
// return to it, and gives them up when it stops.
func (r *ExperimentReconciler) reservedBuckets(ctx context.Context, exp *experimentalv1.Experiment) ([]int32, error) {
	peers, err := r.hostPeers(ctx, exp)
	if err != nil {
		return nil, err
	}
	var buckets []int32
	for i := range peers {
		if p := &peers[i]; isRunning(p) && p.DeletionTimestamp.IsZero() && experimentalv1.SplitsByUser(&p.Spec) {
			buckets = append(buckets, p.Status.Buckets...)
		}
	}
	return buckets, nil
}

// routedByUser reports whether exp divides its host by user now. For a routed
// experiment that is what its last pass wrote, not what a newer spec asks for.
func routedByUser(exp *experimentalv1.Experiment) bool {
	if meta.IsStatusConditionTrue(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted) {
		return len(exp.Status.Buckets) > 0
	}
	return experimentalv1.SplitsByUser(&exp.Spec)
}

// splitByConflict returns the member of exp's host that divides the traffic by
// user while exp divides it by request, or the other way round, or nil. Together
// they would send users that are pinned to production to an experiment at random.
// An experiment without a percentage divides nothing.
func splitByConflict(members []*experimentalv1.Experiment, exp *experimentalv1.Experiment) *experimentalv1.Experiment {
	if trafficShare(exp) == 0 {
		return nil
	}
	for _, m := range members {
		if heldShare(m) > 0 && routedByUser(m) != experimentalv1.SplitsByUser(&exp.Spec) {
			return m
		}
	}
	return nil
}

// splitByOf returns the splitBy value of an experiment, for messages.
func splitByOf(byUser bool) experimentalv1.SplitBy {
	if byUser {
		return experimentalv1.SplitByUser
	}
	return experimentalv1.SplitByRequest
}
