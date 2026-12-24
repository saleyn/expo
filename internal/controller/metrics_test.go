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
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// newFakeCache returns a client that stands in for the manager cache, holding
// the given Experiments.
func newFakeCache(t *testing.T, objs ...*experimentalv1.Experiment) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := experimentalv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	builder := fake.NewClientBuilder().WithScheme(scheme)
	for _, o := range objs {
		builder = builder.WithObjects(o)
	}
	return builder.Build()
}

func newCollectorExperiment(name string, traffic experimentalv1.TrafficMode) *experimentalv1.Experiment {
	return &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: experimentalv1.ExperimentSpec{
			Branch:       "feature/" + name,
			WorkloadType: experimentalv1.WorkloadTypeDeployment,
			Traffic:      traffic,
		},
	}
}

// TestExperimentCollectorFleetSeries checks the series for a mix of
// experiments: one info series each, and the condition, split percent and pod
// series only where the status supplies them.
func TestExperimentCollectorFleetSeries(t *testing.T) {
	split := newCollectorExperiment("experiment-dyn-split", experimentalv1.TrafficModeSplit)
	split.Status = experimentalv1.ExperimentStatus{
		Phase:          experimentalv1.PhaseRunning,
		TrafficServing: "10%",
		PodsReady:      "1/2",
		Conditions: []metav1.Condition{
			{Type: experimentalv1.ConditionTrafficRouted, Status: metav1.ConditionFalse, Reason: "Conflict"},
		},
	}
	failed := newCollectorExperiment("experiment-dyn-none", experimentalv1.TrafficModeNone)
	failed.Status = experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseFailed}
	all := newCollectorExperiment("experiment-dyn-all", experimentalv1.TrafficModeAll)
	all.Status = experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning, TrafficServing: "3%"}

	c := &ExperimentCollector{Reader: newFakeCache(t, split, failed, all)}

	const info = `
# HELP expo_experiment_info Experiment inventory. Always 1; the labels hold the Experiment's facts.
# TYPE expo_experiment_info gauge
expo_experiment_info{branch="feature/experiment-dyn-split",experiment="experiment-dyn-split",group="",namespace="default",phase="Running",traffic="split",workload="Deployment"} 1
expo_experiment_info{branch="feature/experiment-dyn-none",experiment="experiment-dyn-none",group="",namespace="default",phase="Failed",traffic="none",workload="Deployment"} 1
expo_experiment_info{branch="feature/experiment-dyn-all",experiment="experiment-dyn-all",group="",namespace="default",phase="Running",traffic="all",workload="Deployment"} 1
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(info), "expo_experiment_info"); err != nil {
		t.Fatal(err)
	}

	const condition = `
# HELP expo_experiment_condition Experiment status condition. Always 1; the type and status labels hold the condition.
# TYPE expo_experiment_condition gauge
expo_experiment_condition{experiment="experiment-dyn-split",namespace="default",status="false",type="TrafficRouted"} 1
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(condition), "expo_experiment_condition"); err != nil {
		t.Fatal(err)
	}

	const percent = `
# HELP expo_experiment_traffic_percent Traffic share served by a split Experiment, from 0 to 100.
# TYPE expo_experiment_traffic_percent gauge
expo_experiment_traffic_percent{experiment="experiment-dyn-split",namespace="default"} 10
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(percent), "expo_experiment_traffic_percent"); err != nil {
		t.Fatal(err)
	}

	const ready = `
# HELP expo_experiment_pods_ready Ready pods of an Experiment, from status.podsReady.
# TYPE expo_experiment_pods_ready gauge
expo_experiment_pods_ready{experiment="experiment-dyn-split",namespace="default"} 1
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(ready), "expo_experiment_pods_ready"); err != nil {
		t.Fatal(err)
	}

	const desired = `
# HELP expo_experiment_pods_desired Desired pods of an Experiment, from status.podsReady.
# TYPE expo_experiment_pods_desired gauge
expo_experiment_pods_desired{experiment="experiment-dyn-split",namespace="default"} 2
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(desired), "expo_experiment_pods_desired"); err != nil {
		t.Fatal(err)
	}
}

// TestExperimentCollectorNoTrafficPercentForNoneOrAll checks that only split
// experiments get a traffic percent series.
func TestExperimentCollectorNoTrafficPercentForNoneOrAll(t *testing.T) {
	none := newCollectorExperiment("experiment-dyn-none", experimentalv1.TrafficModeNone)
	none.Status = experimentalv1.ExperimentStatus{TrafficServing: "0%"}
	all := newCollectorExperiment("experiment-dyn-all", experimentalv1.TrafficModeAll)
	all.Status = experimentalv1.ExperimentStatus{TrafficServing: "5%"}

	c := &ExperimentCollector{Reader: newFakeCache(t, none, all)}
	if got := testutil.CollectAndCount(c, "expo_experiment_traffic_percent"); got != 0 {
		t.Fatalf("expo_experiment_traffic_percent series = %d, want 0 for none and all modes", got)
	}
}

// TestExperimentCollectorDeletedLeavesNoSeries checks that a deleted Experiment
// has no series on the next scrape.
func TestExperimentCollectorDeletedLeavesNoSeries(t *testing.T) {
	kept := newCollectorExperiment("experiment-dyn-kept", experimentalv1.TrafficModeNone)
	kept.Status = experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning}
	deleted := newCollectorExperiment("experiment-dyn-deleted", experimentalv1.TrafficModeNone)
	deleted.Status = experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning}

	cache := newFakeCache(t, kept, deleted)
	c := &ExperimentCollector{Reader: cache}
	if got := testutil.CollectAndCount(c, "expo_experiment_info"); got != 2 {
		t.Fatalf("before delete: expo_experiment_info series = %d, want 2", got)
	}

	if err := cache.Delete(context.Background(), deleted); err != nil {
		t.Fatal(err)
	}
	if got := testutil.CollectAndCount(c, "expo_experiment_info"); got != 1 {
		t.Fatalf("after delete: expo_experiment_info series = %d, want 1", got)
	}
}

// TestExperimentCollectorGroupSeries checks that a grouped experiment carries
// its group on the info series, the mapping from group to experiment.
func TestExperimentCollectorGroupSeries(t *testing.T) {
	grouped := newCollectorExperiment("experiment-dyn-checkout", experimentalv1.TrafficModeSplit)
	grouped.Spec.ExperimentGroup = new("checkout-v2")
	grouped.Status = experimentalv1.ExperimentStatus{Phase: experimentalv1.PhaseRunning}

	c := &ExperimentCollector{Reader: newFakeCache(t, grouped)}
	const info = `
# HELP expo_experiment_info Experiment inventory. Always 1; the labels hold the Experiment's facts.
# TYPE expo_experiment_info gauge
expo_experiment_info{branch="feature/experiment-dyn-checkout",experiment="experiment-dyn-checkout",group="checkout-v2",namespace="default",phase="Running",traffic="split",workload="Deployment"} 1
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(info), "expo_experiment_info"); err != nil {
		t.Fatal(err)
	}
}

// TestExperimentCollectorStandbyEmitsNothing checks that a replica that does not
// lead exports no fleet series, and exports them once it is elected, so the
// fleet is counted once however many replicas run.
func TestExperimentCollectorStandbyEmitsNothing(t *testing.T) {
	exp := newCollectorExperiment("experiment-dyn-standby", experimentalv1.TrafficModeNone)
	elected := make(chan struct{})
	c := &ExperimentCollector{Reader: newFakeCache(t, exp), Elected: elected}

	if n := testutil.CollectAndCount(c); n != 0 {
		t.Fatalf("standby replica emitted %d series, want 0", n)
	}
	close(elected)
	if n := testutil.CollectAndCount(c, "expo_experiment_info"); n != 1 {
		t.Fatalf("elected replica emitted %d info series, want 1", n)
	}
}
