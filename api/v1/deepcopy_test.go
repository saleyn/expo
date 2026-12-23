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

package v1

import (
	"reflect"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// changedValue replaces copied values in the mutation checks.
const changedValue = "changed"

// fullExperiment returns an Experiment with every optional field set, so the
// generated DeepCopy code takes each non-nil branch.
func fullExperiment() *Experiment {
	return &Experiment{
		ObjectMeta: metav1.ObjectMeta{Name: "experiment-dyn-copy", Namespace: "default"},
		Spec: ExperimentSpec{
			Branch:           "feature/copy",
			WorkloadType:     WorkloadTypeDeployment,
			Image:            new("ghcr.io/example/app:copy"),
			Replicas:         new(int32(3)),
			Traffic:          TrafficModeSplit,
			TrafficPercent:   new(int32(5)),
			BaselineSelector: map[string]string{"tier": "checkout"},
			Config:           map[string]string{"LOG_LEVEL": "debug"},
			Enabled:          new(true),
			TTL:              new("7d"),
			TargetClusters:   []string{"prod", "stage"},
			Host:             new("api.example.com"),
			GitWebhookSecret: new("secret-ref"),
			GitProvider:      new("github"),
			DisableOnMerge:   new(true),
			Match: &TrafficMatch{
				Header: &HeaderMatch{Name: "X-Experiment", Value: "copy"},
				Cookie: new("exp-copy"),
			},
		},
		Status: ExperimentStatus{
			Phase:          PhaseRunning,
			PodsReady:      "3/3",
			TrafficServing: "5%",
			Conditions: []metav1.Condition{
				{Type: ConditionSpecValid, Status: metav1.ConditionTrue, Reason: "Valid"},
			},
			ObservedGeneration: 2,
			Message:            "running",
		},
	}
}

func TestDeepCopyIsIndependent(t *testing.T) {
	orig := fullExperiment()
	cp := orig.DeepCopy()
	if !reflect.DeepEqual(orig, cp) {
		t.Fatalf("DeepCopy differs from the original")
	}

	// Mutate every reference-typed field of the copy; the original must not change.
	*cp.Spec.Replicas = 9
	*cp.Spec.Image = changedValue
	cp.Spec.BaselineSelector["tier"] = changedValue
	cp.Spec.Config["LOG_LEVEL"] = changedValue
	cp.Spec.TargetClusters[0] = changedValue
	*cp.Spec.Enabled = false
	cp.Spec.Match.Header.Value = changedValue
	*cp.Spec.Match.Cookie = changedValue
	cp.Status.Conditions[0].Reason = changedValue

	if !reflect.DeepEqual(orig, fullExperiment()) {
		t.Errorf("mutating the copy changed the original: %+v", orig.Spec)
	}
}

func TestDeepCopyObjectReturnsExperiment(t *testing.T) {
	orig := fullExperiment()
	obj := orig.DeepCopyObject()
	cp, ok := obj.(*Experiment)
	if !ok {
		t.Fatalf("DeepCopyObject returned %T, want *Experiment", obj)
	}
	if !reflect.DeepEqual(orig, cp) {
		t.Errorf("DeepCopyObject differs from the original")
	}
}

func TestDeepCopyNilOptionalFields(t *testing.T) {
	exp := &Experiment{}
	cp := exp.DeepCopy()
	if !reflect.DeepEqual(exp, cp) {
		t.Errorf("DeepCopy of an empty Experiment differs from the original")
	}
	if cp.Spec.Match != nil || cp.Spec.Replicas != nil || cp.Status.Conditions != nil {
		t.Errorf("empty optional fields should stay nil in the copy")
	}

	match := &TrafficMatch{}
	if got := match.DeepCopy(); !reflect.DeepEqual(match, got) {
		t.Errorf("TrafficMatch.DeepCopy() = %+v, want %+v", got, match)
	}
	header := &HeaderMatch{Name: "X", Value: "y"}
	if got := header.DeepCopy(); !reflect.DeepEqual(header, got) {
		t.Errorf("HeaderMatch.DeepCopy() = %+v, want %+v", got, header)
	}
}

func TestExperimentListDeepCopy(t *testing.T) {
	list := &ExperimentList{
		ListMeta: metav1.ListMeta{ResourceVersion: "42"},
		Items:    []Experiment{*fullExperiment(), *fullExperiment()},
	}
	cp := list.DeepCopy()
	if !reflect.DeepEqual(list, cp) {
		t.Fatalf("ExperimentList.DeepCopy differs from the original")
	}
	cp.Items[0].Spec.Branch = changedValue
	if list.Items[0].Spec.Branch == changedValue {
		t.Errorf("mutating a copied item changed the original list")
	}

	obj := list.DeepCopyObject()
	if got := obj.(*ExperimentList); !reflect.DeepEqual(list.ListMeta, got.ListMeta) {
		t.Errorf("DeepCopyObject lost list metadata")
	}

	empty := &ExperimentList{}
	if got := empty.DeepCopy(); got.Items != nil {
		t.Errorf("empty list copy should keep nil Items, got %v", got.Items)
	}
}
