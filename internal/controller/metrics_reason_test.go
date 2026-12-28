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

	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// The reason of a failing condition is its own series, so Grafana can show it
// next to the condition. Each condition has one reason at a time.
func TestExperimentCollectorConditionReason(t *testing.T) {
	exp := newCollectorExperiment("experiment-dyn-split", experimentalv1.TrafficModeSplit)
	exp.Status = experimentalv1.ExperimentStatus{
		Phase: experimentalv1.PhaseFailed,
		Conditions: []metav1.Condition{
			{Type: experimentalv1.ConditionTrafficRouted, Status: metav1.ConditionFalse,
				Reason: "NoMatchingIngress"},
			{Type: experimentalv1.ConditionReady, Status: metav1.ConditionFalse,
				Reason: "PrerequisitesPending"},
		},
	}
	c := &ExperimentCollector{Reader: newFakeCache(t, exp)}

	const want = `
# HELP expo_experiment_condition_reason Reason of an Experiment status condition. Always 1; the type, status and reason labels hold the condition.
# TYPE expo_experiment_condition_reason gauge
expo_experiment_condition_reason{experiment="experiment-dyn-split",namespace="default",reason="NoMatchingIngress",status="false",type="TrafficRouted"} 1
expo_experiment_condition_reason{experiment="experiment-dyn-split",namespace="default",reason="PrerequisitesPending",status="false",type="Ready"} 1
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(want),
		"expo_experiment_condition_reason"); err != nil {
		t.Fatal(err)
	}
}
