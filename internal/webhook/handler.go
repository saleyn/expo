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

package webhook

import (
	"context"
	"fmt"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

// ExperimentHandler processes git webhook events and updates experiments
type ExperimentHandler struct {
	client client.Client
}

// NewExperimentHandler creates a new experiment webhook handler
func NewExperimentHandler(c client.Client) *ExperimentHandler {
	return &ExperimentHandler{client: c}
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
		return h.disableExperimentsForBranch(context.Background(), branch)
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

	// Handle PR close/merge
	if event.Action == actionClosed {
		logger.Info("PR closed/merged, checking if should disable experiments")
		// Look for experiments with disableOnMerge: true
		return h.disableExperimentsOnMerge(context.Background(), branch)
	}

	logger.V(1).Info("PR event (action not close)")
	return nil
}

// disableExperimentsForBranch finds and disables all experiments for a branch
func (h *ExperimentHandler) disableExperimentsForBranch(ctx context.Context, branch string) error {
	logger := log.Log.WithValues("branch", branch)

	// List all experiments across all namespaces
	experiments := &experimentalv1.ExperimentList{}
	if err := h.client.List(ctx, experiments); err != nil {
		logger.Error(err, "Failed to list experiments")
		return fmt.Errorf("failed to list experiments: %w", err)
	}

	disabled := 0
	for i, exp := range experiments.Items {
		if exp.Spec.Branch == branch {
			logger.Info("Disabling experiment", "experiment", exp.Name, "namespace", exp.Namespace)

			// Set enabled to false
			enabled := false
			experiments.Items[i].Spec.Enabled = &enabled

			if err := h.client.Update(ctx, &experiments.Items[i]); err != nil {
				logger.Error(err, "Failed to disable experiment", "experiment", exp.Name)
				continue
			}

			// Update status
			experiments.Items[i].Status.Phase = experimentalv1.PhaseDisabled
			experiments.Items[i].Status.Message = fmt.Sprintf("Auto-disabled: branch '%s' was deleted", branch)
			if err := h.client.Status().Update(ctx, &experiments.Items[i]); err != nil {
				logger.Error(err, "Failed to update status after disabling experiment", "experiment", exp.Name)
				continue
			}

			disabled++
		}
	}

	logger.Info("Disabled experiments for deleted branch", "count", disabled, "branch", branch)
	return nil
}

// disableExperimentsOnMerge disables experiments with disableOnMerge flag
func (h *ExperimentHandler) disableExperimentsOnMerge(ctx context.Context, branch string) error {
	logger := log.Log.WithValues("branch", branch)

	experiments := &experimentalv1.ExperimentList{}
	if err := h.client.List(ctx, experiments); err != nil {
		logger.Error(err, "Failed to list experiments")
		return fmt.Errorf("failed to list experiments: %w", err)
	}

	disabled := 0
	for i, exp := range experiments.Items {
		// Check if experiment matches branch and has disableOnMerge
		if exp.Spec.Branch == branch && exp.Spec.DisableOnMerge != nil && *exp.Spec.DisableOnMerge {
			logger.Info("Disabling experiment on merge", "experiment", exp.Name, "namespace", exp.Namespace)

			enabled := false
			experiments.Items[i].Spec.Enabled = &enabled

			if err := h.client.Update(ctx, &experiments.Items[i]); err != nil {
				logger.Error(err, "Failed to disable experiment", "experiment", exp.Name)
				continue
			}

			// Update status
			experiments.Items[i].Status.Phase = experimentalv1.PhaseDisabled
			experiments.Items[i].Status.Message = fmt.Sprintf("Auto-disabled: branch '%s' was merged", branch)
			if err := h.client.Status().Update(ctx, &experiments.Items[i]); err != nil {
				logger.Error(err, "Failed to update status after disabling experiment", "experiment", exp.Name)
				continue
			}

			disabled++
		}
	}

	logger.Info("Disabled experiments on merge", "count", disabled, "branch", branch)
	return nil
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
