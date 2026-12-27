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

package webhook

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	utilnet "k8s.io/apimachinery/pkg/util/net"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

// ExperimentHandler processes git webhook events and updates experiments
type ExperimentHandler struct {
	client client.Client
	// provider labels the auto-disable metrics. It is empty until ForProvider
	// sets it.
	provider string
}

// NewExperimentHandler creates a new experiment webhook handler
func NewExperimentHandler(c client.Client) *ExperimentHandler {
	return &ExperimentHandler{client: c}
}

// ForProvider returns a copy of the handler that labels its metrics with the
// git provider that sends the events.
func (h *ExperimentHandler) ForProvider(provider string) *ExperimentHandler {
	c := *h
	c.provider = provider
	return &c
}

// metricProvider is the provider label of the auto-disable metrics.
func (h *ExperimentHandler) metricProvider() string {
	if h.provider == "" {
		return "unknown"
	}
	return h.provider
}

// handlerTimeout bounds the API calls that one event makes, so a slow API
// server cannot hold a webhook delivery open indefinitely.
const handlerTimeout = 30 * time.Second

// applies reports whether an event for branch from the repository and from
// the handler's provider concerns exp. An experiment that names a repository
// or a git provider takes events only from that one, so a branch of the same
// name elsewhere does not disable it.
func (h *ExperimentHandler) applies(exp *experimentalv1.Experiment, branch, repository string) bool {
	if exp.Spec.Branch != branch || !experimentalv1.RepositoryMatches(&exp.Spec, repository) {
		return false
	}
	want := exp.Spec.GitProvider
	return want == nil || *want == "" || h.provider == "" || strings.EqualFold(*want, h.provider)
}

// HandlePush processes push events (branch deletion/creation)
func (h *ExperimentHandler) HandlePush(event *PushEvent) error {
	logger := log.Log.WithValues(
		"repository", event.Repository.FullName,
		"ref", event.Ref,
		"deleted", event.Deleted,
	)

	branch := BranchFromRef(event.Ref)
	logger = logger.WithValues("branch", branch)

	// Handle branch deletion
	if event.Deleted {
		logger.Info("Branch deleted, disabling matching experiments")
		ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
		defer cancel()
		return h.disableExperimentsForBranch(ctx, branch, event.Repository.FullName)
	}

	logger.V(1).Info("Branch push event (not deleted)")
	return nil
}

// HandlePullRequest processes PR events (merge/close)
func (h *ExperimentHandler) HandlePullRequest(event *PullRequestEvent) error {
	logger := log.Log.WithValues(
		"repository", event.Repository.FullName,
		"action", event.Action,
		"branch", event.PullRequest.Head.Ref,
	)

	branch := event.PullRequest.Head.Ref

	// A pull request closed without merging is action closed too; only a
	// merge disables experiments with disableOnMerge.
	if event.Action == actionClosed && event.PullRequest.Merged {
		if event.PullRequest.FromFork {
			// The branch is the fork's. This repository can have
			// one of the same name, which the merge says nothing
			// about.
			logger.Info("PR from a fork merged, leaving experiments as they are")
			return nil
		}
		logger.Info("PR merged, checking if should disable experiments")
		ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
		defer cancel()
		return h.disableExperimentsOnMerge(ctx, branch, event.Repository.FullName)
	}

	logger.V(1).Info("PR event is not a merge")
	return nil
}

// disableExperimentsForBranch finds and disables all experiments for a branch
func (h *ExperimentHandler) disableExperimentsForBranch(ctx context.Context, branch, repository string) error {
	logger := log.Log.WithValues("branch", branch)

	// List all experiments across all namespaces
	experiments := &experimentalv1.ExperimentList{}
	if err := h.client.List(ctx, experiments); err != nil {
		logger.Error(err, "Failed to list experiments")
		return fmt.Errorf("failed to list experiments: %w", err)
	}

	disabled := 0
	var failures []error
	for i, exp := range experiments.Items {
		if h.applies(&experiments.Items[i], branch, repository) {
			logger.Info("Disabling experiment", "experiment", exp.Name, "namespace", exp.Namespace)

			event := experimentalv1.AutoDisabled{Reason: experimentalv1.StopBranchDelete, Branch: branch}
			transitioned, err := h.disableExperiment(ctx, client.ObjectKeyFromObject(&experiments.Items[i]), event, event.Message())
			if apierrors.IsNotFound(err) {
				continue // Deleted since the list.
			}
			if err != nil {
				logger.Error(err, "Failed to disable experiment", "experiment", exp.Name)
				failures = append(failures, fmt.Errorf("%s/%s: %w", exp.Namespace, exp.Name, err))
				continue
			}
			if transitioned {
				expometrics.AutoDisables.WithLabelValues(expometrics.ReasonBranchDelete, h.metricProvider()).Inc()
			}

			disabled++
		}
	}

	logger.Info("Disabled experiments for deleted branch", "count", disabled, "branch", branch)
	// A failure fails the delivery, so the provider shows it and it can be
	// sent again. Disabling an experiment twice is harmless.
	return errors.Join(failures...)
}

// disableRetryDelay is the wait before the first retry of a disable that failed
// for a transient reason. Each further wait is twice as long.
const disableRetryDelay = 200 * time.Millisecond

// transientError reports whether a request that failed with err can succeed
// when it is sent again: the API server was overloaded, restarting or
// unreachable.
func transientError(err error) bool {
	return apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) || apierrors.IsTooManyRequests(err) ||
		apierrors.IsServiceUnavailable(err) || apierrors.IsInternalError(err) ||
		utilnet.IsConnectionRefused(err) || utilnet.IsConnectionReset(err)
}

// disableExperiment records in the status that a git event stopped the
// experiment, with the Disabled phase and message. The controller then removes
// its resources. spec.enabled is not written, because the next expo apply, Helm
// upgrade or GitOps sync would set it back to true and restart the experiment
// of a branch that is merged or gone.
//
// It reports whether the experiment ran before, so the caller counts only the
// disable that changes it. The controller updates the same object concurrently,
// so each write re-reads the latest object and retries on conflict. It retries
// a transient failure too, after a wait, because Git providers do not send the
// delivery again by themselves.
func (h *ExperimentHandler) disableExperiment(ctx context.Context, key client.ObjectKey,
	event experimentalv1.AutoDisabled, message string) (bool, error) {
	const attempts = 5
	var err error
	// ran is read once, before the first write. A write can land although
	// its answer is an error, and the retry then finds the experiment
	// stopped. It must keep reporting the transition, or the disable would
	// go uncounted.
	var ran, read bool
	delay := disableRetryDelay
	// retry reports whether to try again after err, and waits first when the
	// failure needs time to pass.
	retry := func(err error) bool {
		if apierrors.IsConflict(err) {
			return true
		}
		if !transientError(err) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
			delay *= 2
			return true
		}
	}
	for range attempts {
		exp := &experimentalv1.Experiment{}
		if err = h.client.Get(ctx, key, exp); err != nil {
			if retry(err) {
				continue
			}
			return false, err
		}

		// Moved to another branch since the list, so the event is not
		// about it any more.
		if exp.Spec.Branch != event.Branch {
			return ran, nil
		}
		cause := exp.StopCause(time.Now())
		if !read {
			ran, read = cause == "", true
		}
		// A user's own disable needs no record: setting enabled back to
		// true is then a decision to run the experiment. A record that
		// is in force stays, so its time remains that of the first
		// event.
		if cause == experimentalv1.StopDisabled || exp.AutoDisabledInForce() {
			return ran, nil
		}
		exp.RecordAutoDisabled(event.Reason, time.Now())
		exp.Status.Phase = experimentalv1.PhaseDisabled
		exp.Status.Message = message
		if err = h.client.Status().Update(ctx, exp); err != nil {
			if retry(err) {
				continue
			}
			return false, err
		}
		return ran, nil
	}
	return false, err
}

// disableExperimentsOnMerge disables experiments with disableOnMerge flag
func (h *ExperimentHandler) disableExperimentsOnMerge(ctx context.Context, branch, repository string) error {
	logger := log.Log.WithValues("branch", branch)

	experiments := &experimentalv1.ExperimentList{}
	if err := h.client.List(ctx, experiments); err != nil {
		logger.Error(err, "Failed to list experiments")
		return fmt.Errorf("failed to list experiments: %w", err)
	}

	disabled := 0
	var failures []error
	for i, exp := range experiments.Items {
		// Check if experiment matches branch and has disableOnMerge
		if h.applies(&experiments.Items[i], branch, repository) &&
			exp.Spec.DisableOnMerge != nil && *exp.Spec.DisableOnMerge {
			logger.Info("Disabling experiment on merge", "experiment", exp.Name, "namespace", exp.Namespace)

			event := experimentalv1.AutoDisabled{Reason: experimentalv1.StopMerge, Branch: branch}
			transitioned, err := h.disableExperiment(ctx, client.ObjectKeyFromObject(&experiments.Items[i]), event, event.Message())
			if apierrors.IsNotFound(err) {
				continue // Deleted since the list.
			}
			if err != nil {
				logger.Error(err, "Failed to disable experiment", "experiment", exp.Name)
				failures = append(failures, fmt.Errorf("%s/%s: %w", exp.Namespace, exp.Name, err))
				continue
			}
			if transitioned {
				expometrics.AutoDisables.WithLabelValues(expometrics.ReasonMerge, h.metricProvider()).Inc()
			}

			disabled++
		}
	}

	logger.Info("Disabled experiments on merge", "count", disabled, "branch", branch)
	// A failure fails the delivery, so the provider shows it and it can be
	// sent again. Disabling an experiment twice is harmless.
	return errors.Join(failures...)
}

// BranchMatches checks if branch name matches experiment branch pattern
func BranchMatches(branch string, pattern string) bool {
	// Exact match
	if branch == pattern {
		return true
	}

	// Wildcard support: feature/* matches any feature branch
	if prefix, ok := strings.CutSuffix(pattern, "/*"); ok {
		return strings.HasPrefix(branch, prefix+"/")
	}

	return false
}
