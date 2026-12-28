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
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// The creation time is one series per Experiment, in Unix seconds, so a
// dashboard can rank Experiments by age without the ranking changing.
func TestExperimentCollectorCreatedTimestamp(t *testing.T) {
	created := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	exp := newCollectorExperiment("experiment-dyn-created", experimentalv1.TrafficModeNone)
	exp.CreationTimestamp = metav1.NewTime(created)
	c := &ExperimentCollector{Reader: newFakeCache(t, exp)}

	const want = `
# HELP expo_experiment_created_timestamp_seconds Creation time of an Experiment, in Unix seconds. Always set once the Experiment exists.
# TYPE expo_experiment_created_timestamp_seconds gauge
expo_experiment_created_timestamp_seconds{experiment="experiment-dyn-created",namespace="default"} 1798452000
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(want),
		"expo_experiment_created_timestamp_seconds"); err != nil {
		t.Fatal(err)
	}
}
