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

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	cliNamespaceOther = "production"
	cliExpName        = "experiment-dyn-checkout-v2"
	cliExpOther       = "experiment-dyn-payment"
)

func fakeCLIClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme, err := experimentScheme()
	if err != nil {
		t.Fatalf("scheme: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func cliExperiment(name, ns string, mutate func(*experimentalv1.Experiment)) *experimentalv1.Experiment {
	enabled := true
	exp := &experimentalv1.Experiment{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         ns,
			CreationTimestamp: metav1.NewTime(time.Now().Add(-49 * time.Hour)),
		},
		Spec: experimentalv1.ExperimentSpec{
			Branch:  testCheckoutBranch,
			Enabled: &enabled,
			Traffic: experimentalv1.TrafficModeNone,
		},
	}
	if mutate != nil {
		mutate(exp)
	}
	return exp
}

// getTestExperiment reads the checkout experiment used by these tests.
func getTestExperiment(t *testing.T, c client.Client) *experimentalv1.Experiment {
	t.Helper()
	exp := &experimentalv1.Experiment{}
	key := client.ObjectKey{Namespace: defaultNamespace, Name: cliExpName}
	if err := c.Get(context.Background(), key, exp); err != nil {
		t.Fatalf("get %s: %v", cliExpName, err)
	}
	return exp
}

func TestRunListTableShowsOnlyNamespaceSorted(t *testing.T) {
	c := fakeCLIClient(t,
		cliExperiment(cliExpName, defaultNamespace, nil),
		cliExperiment(cliExpOther, defaultNamespace, func(e *experimentalv1.Experiment) {
			e.Spec.Traffic = experimentalv1.TrafficModeSplit
			pct := int32(25)
			e.Spec.TrafficPercent = &pct
		}),
		cliExperiment("experiment-dyn-elsewhere", cliNamespaceOther, nil),
	)

	var out bytes.Buffer
	if err := runList(context.Background(), c, &ListOptions{Namespace: defaultNamespace, Output: outputTable},
		&out); err != nil {
		t.Fatalf("runList: %v", err)
	}
	text := out.String()
	if strings.Contains(text, "experiment-dyn-elsewhere") {
		t.Errorf("experiment from another namespace listed:\n%s", text)
	}
	if strings.Index(text, cliExpName) > strings.Index(text, cliExpOther) {
		t.Errorf("rows not sorted by name:\n%s", text)
	}
	if !strings.Contains(text, "split(25%)") {
		t.Errorf("split traffic not shown:\n%s", text)
	}
	if !strings.Contains(text, "2d") {
		t.Errorf("age not shown:\n%s", text)
	}
}

func TestRunListJSONAndBadFormat(t *testing.T) {
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, nil))

	var out bytes.Buffer
	if err := runList(context.Background(), c, &ListOptions{Namespace: defaultNamespace, Output: "json"},
		&out); err != nil {
		t.Fatalf("runList json: %v", err)
	}
	var items []experimentalv1.Experiment
	if err := json.Unmarshal(out.Bytes(), &items); err != nil {
		t.Fatalf("json output does not parse: %v\n%s", err, out.String())
	}
	if len(items) != 1 || items[0].Name != cliExpName {
		t.Errorf("json items = %+v", items)
	}

	if err := runList(context.Background(), c, &ListOptions{Namespace: defaultNamespace, Output: "xml"},
		&out); err == nil {
		t.Error("unknown output format should fail")
	}
}

func TestRunGetYAMLAndJSON(t *testing.T) {
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, nil))

	var out bytes.Buffer
	if err := runGet(context.Background(), c, cliExpName, &GetOptions{Namespace: defaultNamespace, Output: "yaml"},
		&out); err != nil {
		t.Fatalf("runGet yaml: %v", err)
	}
	for _, want := range []string{"kind: Experiment", "apiVersion: expo.aleynikov.org/v1", "name: " + cliExpName} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("yaml output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := runGet(context.Background(), c, cliExpName, &GetOptions{Namespace: defaultNamespace, Output: "json"},
		&out); err != nil {
		t.Fatalf("runGet json: %v", err)
	}
	var exp experimentalv1.Experiment
	if err := json.Unmarshal(out.Bytes(), &exp); err != nil {
		t.Fatalf("json output does not parse: %v", err)
	}
	if exp.Name != cliExpName {
		t.Errorf("json name = %q", exp.Name)
	}
}

func TestRunGetErrors(t *testing.T) {
	c := fakeCLIClient(t)
	var out bytes.Buffer
	if err := runGet(context.Background(), c, "missing", &GetOptions{Namespace: defaultNamespace, Output: "yaml"},
		&out); err == nil {
		t.Error("missing experiment should fail")
	}
	if err := runGet(context.Background(), c, "missing", &GetOptions{Namespace: defaultNamespace, Output: "table"},
		&out); err == nil {
		t.Error("unknown output format should fail")
	}
}

func TestRunDisableForce(t *testing.T) {
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, nil))

	var out bytes.Buffer
	if err := runDisable(context.Background(), c, cliExpName, &DisableOptions{Namespace: defaultNamespace,
		Force: true}, strings.NewReader(""), &out); err != nil {
		t.Fatalf("runDisable: %v", err)
	}
	if isEnabled(getTestExperiment(t, c)) {
		t.Error("experiment should be disabled")
	}
}

func TestRunDisableConfirmation(t *testing.T) {
	t.Run("declined leaves experiment enabled", func(t *testing.T) {
		c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, nil))
		var out bytes.Buffer
		if err := runDisable(context.Background(), c, cliExpName, &DisableOptions{Namespace: defaultNamespace},
			strings.NewReader("no\n"), &out); err != nil {
			t.Fatalf("runDisable: %v", err)
		}
		if !strings.Contains(out.String(), "Cancelled") {
			t.Errorf("expected cancellation message, got %q", out.String())
		}
		if !isEnabled(getTestExperiment(t, c)) {
			t.Error("declined disable must not change the experiment")
		}
	})

	t.Run("confirmed disables", func(t *testing.T) {
		c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, nil))
		var out bytes.Buffer
		if err := runDisable(context.Background(), c, cliExpName, &DisableOptions{Namespace: defaultNamespace},
			strings.NewReader("yes\n"), &out); err != nil {
			t.Fatalf("runDisable: %v", err)
		}
		if isEnabled(getTestExperiment(t, c)) {
			t.Error("confirmed disable should disable the experiment")
		}
	})
}

func TestRunDisableNotFound(t *testing.T) {
	c := fakeCLIClient(t)
	var out bytes.Buffer
	if err := runDisable(context.Background(), c, "missing", &DisableOptions{Namespace: defaultNamespace,
		Force: true}, strings.NewReader(""), &out); err == nil {
		t.Error("disabling a missing experiment should fail")
	}
}

func TestRunSetTraffic(t *testing.T) {
	host := "checkout.example.com"
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, func(e *experimentalv1.Experiment) {
		e.Spec.Host = &host
	}))

	var out bytes.Buffer
	if err := runSetTraffic(context.Background(), c, cliExpName, &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: trafficSplit, Percent: 25}, &out); err != nil {
		t.Fatalf("runSetTraffic split: %v", err)
	}
	exp := getTestExperiment(t, c)
	if exp.Spec.Traffic != experimentalv1.TrafficModeSplit {
		t.Errorf("traffic = %q, want split", exp.Spec.Traffic)
	}
	if exp.Spec.TrafficPercent == nil || *exp.Spec.TrafficPercent != 25 {
		t.Errorf("trafficPercent = %v, want 25", exp.Spec.TrafficPercent)
	}

	if err := runSetTraffic(context.Background(), c, cliExpName, &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: trafficNone}, &out); err != nil {
		t.Fatalf("runSetTraffic none: %v", err)
	}
	if got := getTestExperiment(t, c).Spec.Traffic; got != experimentalv1.TrafficModeNone {
		t.Errorf("traffic = %q, want none", got)
	}
}

// TestRunSetTrafficKeepsWeight checks that set-traffic without --percent keeps
// the weight of an experiment already in split mode, and uses the default when
// the experiment switches into split mode.
func TestRunSetTrafficKeepsWeight(t *testing.T) {
	host := "checkout.example.com"
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, func(e *experimentalv1.Experiment) {
		e.Spec.Host = &host
	}))
	var out bytes.Buffer
	keep := func() *SetTrafficOptions {
		return &SetTrafficOptions{Namespace: defaultNamespace, Mode: trafficSplit,
			Percent: experimentalv1.DefaultTrafficPercent, KeepPercent: true}
	}

	if err := runSetTraffic(context.Background(), c, cliExpName, keep(), &out); err != nil {
		t.Fatalf("switch into split: %v", err)
	}
	if p := getTestExperiment(t, c).Spec.TrafficPercent; p == nil || *p != experimentalv1.DefaultTrafficPercent {
		t.Errorf("switching into split: trafficPercent = %v, want the default %d", p, experimentalv1.DefaultTrafficPercent)
	}

	if err := runSetTraffic(context.Background(), c, cliExpName, &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: trafficSplit, Percent: 25}, &out); err != nil {
		t.Fatalf("set 25%%: %v", err)
	}
	out.Reset()
	if err := runSetTraffic(context.Background(), c, cliExpName, keep(), &out); err != nil {
		t.Fatalf("split again without --percent: %v", err)
	}
	if p := getTestExperiment(t, c).Spec.TrafficPercent; p == nil || *p != 25 {
		t.Errorf("split without --percent: trafficPercent = %v, want 25 kept", p)
	}
	if !strings.Contains(out.String(), "(25%)") {
		t.Errorf("output should report the kept weight, got %q", out.String())
	}
}

func TestRunSetTrafficRejectsInvalidInput(t *testing.T) {
	c := fakeCLIClient(t, cliExperiment(cliExpName, defaultNamespace, nil)) // no spec.host
	var out bytes.Buffer

	if err := runSetTraffic(context.Background(), c, cliExpName, &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: trafficSplit, Percent: 10}, &out); err == nil {
		t.Error("split without spec.host should fail")
	}
	if got := getTestExperiment(t, c).Spec.Traffic; got != experimentalv1.TrafficModeNone {
		t.Errorf("failed split must not change traffic, got %q", got)
	}
	if err := runSetTraffic(context.Background(), c, cliExpName, &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: "bogus"}, &out); err == nil {
		t.Error("invalid mode should fail")
	}
	if err := runSetTraffic(context.Background(), c, cliExpName, &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: trafficNone, Percent: 101}, &out); err == nil {
		t.Error("percent above 100 should fail")
	}
	if err := runSetTraffic(context.Background(), c, "missing", &SetTrafficOptions{Namespace: defaultNamespace,
		Mode: trafficNone}, &out); err == nil {
		t.Error("missing experiment should fail")
	}
}

func TestFormatExpiry(t *testing.T) {
	created := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	exp := func(ttl *string) *experimentalv1.Experiment {
		return &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(created)},
			Spec:       experimentalv1.ExperimentSpec{TTL: ttl},
		}
	}
	twoHours, bad := "2h", invalidTTL
	est := time.FixedZone("EST", -5*3600)

	tests := []struct {
		name string
		exp  *experimentalv1.Experiment
		loc  *time.Location
		want string
	}{
		{"utc", exp(&twoHours), time.UTC, "2026-12-20 12:00:00 UTC"},
		{"local zone", exp(&twoHours), est, "2026-12-20 07:00:00 EST"},
		{"compound ttl", exp(new("1h30m")), time.UTC, "2026-12-20 11:30:00 UTC"},
		{"no ttl", exp(nil), time.UTC, "-"},
		{"unparseable ttl", exp(&bad), time.UTC, "-"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatExpiry(tt.exp, tt.loc); got != tt.want {
				t.Errorf("formatExpiry = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunListShowsExpiresColumnInRequestedZone(t *testing.T) {
	// The zone is passed in explicitly, so the expected text does not depend on the
	// machine's own zone (CI runs in UTC).
	created := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	ttl := "2h"
	items := []experimentalv1.Experiment{{
		ObjectMeta: metav1.ObjectMeta{Name: cliExpName, CreationTimestamp: metav1.NewTime(created)},
		Spec:       experimentalv1.ExperimentSpec{TTL: &ttl},
	}}
	est := time.FixedZone("EST", -5*3600)

	for _, tt := range []struct {
		name string
		loc  *time.Location
		want string
	}{
		{"utc", time.UTC, "2026-12-20 12:00:00 UTC"},
		{"other zone", est, "2026-12-20 07:00:00 EST"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeListTable(&out, items, created, tt.loc); err != nil {
				t.Fatalf("writeListTable: %v", err)
			}
			text := out.String()
			if !strings.Contains(text, "EXPIRES") {
				t.Fatalf("header lacks EXPIRES:\n%s", text)
			}
			if !strings.Contains(text, tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, text)
			}
		})
	}
}

// invalidTTL is a duration that no parser accepts.
const invalidTTL = "7days"
