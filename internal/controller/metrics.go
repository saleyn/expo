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
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// labelNamespace is the namespace label of the fleet-state series.
const labelNamespace = "namespace"

// listTimeout bounds the cache list made on each scrape. The cache is in
// memory, so a list that takes this long means the cache is not ready.
const listTimeout = 10 * time.Second

// ExperimentCollector exposes the fleet state of Experiments as
// expo_experiment_* gauges. It lists Experiments from the manager cache on each
// scrape. So a deleted Experiment leaves no series behind, and a scrape makes no
// API-server request.
type ExperimentCollector struct {
	// Reader is the manager's cache reader.
	Reader client.Reader
	// Elected, when set, is closed once this replica leads. Until then the
	// collector emits nothing. Every replica has a cache, so without this
	// each one would export the whole fleet and a query that counts
	// Experiments would count each one once per replica. Nil collects always.
	Elected <-chan struct{}
}

var (
	experimentInfoDesc = prometheus.NewDesc(
		"expo_experiment_info",
		"Experiment inventory. Always 1; the labels hold the Experiment's facts.",
		[]string{labelValueExperiment, labelNamespace, "branch", "workload", "traffic", "phase", "group"}, nil)

	experimentConditionDesc = prometheus.NewDesc(
		"expo_experiment_condition",
		"Experiment status condition. Always 1; the type and status labels hold the condition.",
		[]string{labelValueExperiment, labelNamespace, "type", "status"}, nil)

	// experimentConditionReasonDesc carries the reason of each condition in
	// its own series. The reason is one of a fixed set of values the controller
	// sets, so it does not grow the number of series with the experiments.
	experimentConditionReasonDesc = prometheus.NewDesc(
		"expo_experiment_condition_reason",
		"Reason of an Experiment status condition. Always 1; the type, status and reason labels hold the condition.",
		[]string{labelValueExperiment, labelNamespace, "type", "status", "reason"}, nil)

	// experimentCreatedDesc gives the creation time of each Experiment. It is
	// stable for the Experiment's life, so dashboards can rank Experiments by
	// it without the ranking changing on every scrape.
	experimentCreatedDesc = prometheus.NewDesc(
		"expo_experiment_created_timestamp_seconds",
		"Creation time of an Experiment, in Unix seconds. Always set once the Experiment exists.",
		[]string{labelValueExperiment, labelNamespace}, nil)

	experimentTrafficPercentDesc = prometheus.NewDesc(
		"expo_experiment_traffic_percent",
		"Traffic share served by a split Experiment, from 0 to 100.",
		[]string{labelValueExperiment, labelNamespace}, nil)

	experimentPodsReadyDesc = prometheus.NewDesc(
		"expo_experiment_pods_ready",
		"Ready pods of an Experiment, from status.podsReady.",
		[]string{labelValueExperiment, labelNamespace}, nil)

	experimentPodsDesiredDesc = prometheus.NewDesc(
		"expo_experiment_pods_desired",
		"Desired pods of an Experiment, from status.podsReady.",
		[]string{labelValueExperiment, labelNamespace}, nil)
)

// Describe sends the descriptors of every metric the collector emits.
func (c *ExperimentCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- experimentInfoDesc
	ch <- experimentConditionDesc
	ch <- experimentConditionReasonDesc
	ch <- experimentCreatedDesc
	ch <- experimentTrafficPercentDesc
	ch <- experimentPodsReadyDesc
	ch <- experimentPodsDesiredDesc
}

// Collect lists the Experiments and emits their series. When the list fails,
// it emits nothing for this scrape and logs the error.
func (c *ExperimentCollector) Collect(ch chan<- prometheus.Metric) {
	if c.Elected != nil {
		select {
		case <-c.Elected:
		default:
			return // A standby replica; the leader exports the fleet.
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()

	var list experimentalv1.ExperimentList
	if err := c.Reader.List(ctx, &list); err != nil {
		logf.Log.Error(err, "Failed to list Experiments for metrics")
		return
	}

	for i := range list.Items {
		collectExperiment(ch, &list.Items[i])
	}
}

// collectExperiment emits the series of one Experiment. A status field that is
// not set yet emits no series, rather than a misleading zero.
func collectExperiment(ch chan<- prometheus.Metric, exp *experimentalv1.Experiment) {
	name, ns := exp.Name, exp.Namespace
	traffic := string(exp.Spec.Traffic)

	// group is empty for an experiment without an experimentGroup. It maps each
	// experiment to the membership tag its service shares with the group.
	group := ""
	if exp.Spec.ExperimentGroup != nil {
		group = *exp.Spec.ExperimentGroup
	}
	ch <- prometheus.MustNewConstMetric(experimentInfoDesc, prometheus.GaugeValue, 1,
		name, ns, exp.Spec.Branch, string(exp.Spec.WorkloadType), traffic, string(exp.Status.Phase), group)
	ch <- prometheus.MustNewConstMetric(experimentCreatedDesc, prometheus.GaugeValue,
		float64(exp.CreationTimestamp.Unix()), name, ns)

	for _, cond := range exp.Status.Conditions {
		status := strings.ToLower(string(cond.Status))
		ch <- prometheus.MustNewConstMetric(experimentConditionDesc, prometheus.GaugeValue, 1,
			name, ns, cond.Type, status)
		ch <- prometheus.MustNewConstMetric(experimentConditionReasonDesc, prometheus.GaugeValue, 1,
			name, ns, cond.Type, status, cond.Reason)
	}

	if exp.Spec.Traffic == experimentalv1.TrafficModeSplit {
		if pct, ok := parseTrafficServing(exp.Status.TrafficServing); ok {
			ch <- prometheus.MustNewConstMetric(experimentTrafficPercentDesc, prometheus.GaugeValue,
				float64(pct), name, ns)
		}
	}

	if ready, desired, ok := parsePodsReady(exp.Status.PodsReady); ok {
		ch <- prometheus.MustNewConstMetric(experimentPodsReadyDesc, prometheus.GaugeValue,
			ready, name, ns)
		ch <- prometheus.MustNewConstMetric(experimentPodsDesiredDesc, prometheus.GaugeValue,
			desired, name, ns)
	}
}

// parseTrafficServing reads a status.trafficServing value such as "10%".
func parseTrafficServing(s string) (int32, bool) {
	pct, ok := strings.CutSuffix(s, "%")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(pct, 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(n), true
}

// parsePodsReady reads a status.podsReady value such as "1/2".
func parsePodsReady(s string) (ready, desired float64, ok bool) {
	r, d, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, false
	}
	rn, err1 := strconv.Atoi(strings.TrimSpace(r))
	dn, err2 := strconv.Atoi(strings.TrimSpace(d))
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return float64(rn), float64(dn), true
}
