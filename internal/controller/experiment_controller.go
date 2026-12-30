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
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	expometrics "github.com/saleyn/expo/internal/metrics"
)

const (
	experimentLabelKey       = "experiment"
	experimentNameLabelKey   = "experiment-name"
	experimentSourceLabelKey = "experiment-source"
)

// errHostBudget reports that the split traffic already routed to the
// experiment's host, with this experiment's share, would exceed the per-host
// budget. The experiment status is already set to Failed when it is returned,
// so Reconcile must stop without updating the status again.
var errHostBudget = errors.New("canary host traffic budget exceeded")

// errNotTargeted reports that targetClusters does not list this cluster, unlike
// a failure to learn the cluster's name.
var errNotTargeted = errors.New("experiment does not target this cluster")

// errNoBaselinePods reports that baselineSelector matches no pod, which is a
// spec error, unlike a failed list.
var errNoBaselinePods = errors.New("no pods found matching baseline selector")

// ExperimentReconciler reconciles a Experiment object
type ExperimentReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// APIReader reads baseline pods straight from the API server, so the
	// controller keeps no cluster-wide Pod cache. Falls back to Client when nil.
	APIReader client.Reader
	// TrafficBackend names the data plane for split mode, as resolved at
	// startup by ResolveTrafficBackend: nginx (the default when empty) or gateway.
	TrafficBackend string
	// Router overrides the router that TrafficBackend selects. Tests set it.
	Router TrafficRouter
	// Recorder emits an Event when the TrafficRouted condition changes. No
	// Events are emitted when it is nil.
	Recorder events.EventRecorder

	// GroupEdgeIsolation is the --group-edge-isolation setting. Without it a
	// grouped experiment is a configuration error, since no edge strips an
	// inbound tag.
	GroupEdgeIsolation bool

	// HostTrafficPercent is the --default-host-traffic-percent setting: the
	// traffic budget of a host whose production object sets none. Nil means
	// DefaultHostTrafficPercent. It cannot exceed MaxDefaultHostTrafficPercent.
	HostTrafficPercent *int32
	// ImageRepository is the repository of experiments that set no spec.image.
	// Empty means DefaultExperimentImageRepository.
	ImageRepository string
	// DropBaselineServiceAccount is the --drop-baseline-service-account
	// setting: pods copied from a baseline run under the namespace's
	// default service account, with no token mounted.
	DropBaselineServiceAccount bool
	// AllowBaselineClaims lets an experiment copied from a baseline mount
	// the baseline pod's writable persistent volume claims.
	AllowBaselineClaims bool

	// applied records the last apply of each owned object, so unchanged objects
	// are not applied again on every pass.
	applied appliedTracker
	// ExternalRouterDrain is the --external-router-drain setting: how long the
	// pods of an experiment with router: external stay after its share became
	// 0. Nil means DefaultExternalRouterDrain.
	ExternalRouterDrain *time.Duration
	// now overrides the clock of the drain time. Tests set it.
	now func() time.Time
	// podsReady overrides the check that the experiment has a ready pod.
	// Router tests that run no workload set it.
	podsReady func(context.Context, *experimentalv1.Experiment) bool
}

// The objects an experiment owns are named from the experiment name plus a
// suffix. Experiment names already start with experiment-dyn-, so no further
// prefix is added.
func configMapNameFor(exp *experimentalv1.Experiment) string { return exp.Name + "-config" }
func serviceNameFor(exp *experimentalv1.Experiment) string   { return exp.Name + "-svc" }
func headlessNameFor(exp *experimentalv1.Experiment) string  { return exp.Name + "-headless" }
func ingressNameFor(exp *experimentalv1.Experiment) string   { return exp.Name + "-canary" }

// routingFinalizer holds a split experiment's deletion until its routing is
// undone. Kubernetes deletes the experiment Service with the experiment, and
// the production HTTPRoute is not owned, so without the finalizer the route
// would send the experiment's share to a deleted Service until the next pass.
const routingFinalizer = "expo.aleynikov.org/routing"

// legacyNamePrefix is the prefix that earlier releases put in front of the
// experiment name, which doubled it, as in experiment-experiment-dyn-x-svc.
const legacyNamePrefix = "experiment-"

// DefaultExperimentImageRepository is the image repository of an experiment that
// sets no spec.image, unless the manager sets another with
// --experiment-image-repository.
const DefaultExperimentImageRepository = "ghcr.io/saleyn/expo"

// imageForBranch returns the image of an experiment that sets no spec.image:
// the repository tagged with the branch, in the form that ImageTagFromBranch
// gives it.
func imageForBranch(repository, branch string) string {
	return repository + ":" + experimentalv1.ImageTagFromBranch(branch)
}

// experimentImage returns the image of an experiment: its spec.image, or the
// image for its branch in the reconciler's repository.
func (r *ExperimentReconciler) experimentImage(exp *experimentalv1.Experiment) string {
	if exp.Spec.Image != nil {
		return *exp.Spec.Image
	}
	repository := r.ImageRepository
	if repository == "" {
		repository = DefaultExperimentImageRepository
	}
	return imageForBranch(repository, exp.Spec.Branch)
}

// reader returns the client for reads of objects the cache does not hold, such as
// the cluster-info ConfigMap. It uses APIReader when set and otherwise Client.
func (r *ExperimentReconciler) reader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// +kubebuilder:rbac:groups=expo.aleynikov.org,resources=experiments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=expo.aleynikov.org,resources=experiments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=expo.aleynikov.org,resources=experiments/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=gateways,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile implements the reconciliation loop for Experiment resources.
//
// Ownership Guard: This controller only processes Experiment CRs (dynamic
// mode). Synced-mode experiments are rendered by Helm as plain Kubernetes
// objects (Deployment, Service, Ingress) with labels
// app.kubernetes.io/managed-by: gitops. By design, the controller does not
// watch or process these resources:
// - Only Experiment CRs are watched by this controller
// - Synced-mode plain resources cannot trigger Experiment reconciliation
// - GitOps tools (ArgoCD, Flux, Kargo) own and manage synced-mode resources
//
// This natural separation prevents interference: each mode is managed by its
// owner. No additional ownership checks are needed since synced-mode resources
// are never Experiment CRs.
func (r *ExperimentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	exp := &experimentalv1.Experiment{}
	if err := r.Get(ctx, req.NamespacedName, exp); err != nil {
		if apierrors.IsNotFound(err) {
			log.V(1).Info("Experiment deleted", "experiment", req.NamespacedName)
			r.applied.forget(req.NamespacedName)
			// Owner references remove the objects the experiment owned, but the
			// gateway router changes a production route it does not own, so that
			// is undone here. The router needs only the name and namespace. If the
			// controller was down at the deletion, the route watch enqueues the
			// experiment its split record names, and this runs then.
			gone := &experimentalv1.Experiment{ObjectMeta: metav1.ObjectMeta{
				Name: req.Name, Namespace: req.Namespace,
			}}
			router := r.trafficRouter()
			if err := router.CleanupSplit(ctx, gone); err != nil {
				log.Error(err, "Failed to remove split routing of deleted Experiment",
					"experiment", req.NamespacedName, "backend", router.Name())
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Experiment", "experiment", req.NamespacedName)
		return ctrl.Result{}, err
	}

	if !exp.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, exp)
	}
	// The finalizer is added before the status is copied, because the patch
	// returns the stored object, status included.
	if err := r.ensureFinalizer(ctx, exp); err != nil {
		return ctrl.Result{}, err
	}

	// The reconcile computes the status in memory, and the status is written once
	// here, so a pass costs at most one status write.
	before := exp.Status.DeepCopy()
	result, err := r.reconcileExperiment(ctx, exp)
	// A pass that stops at a failed prerequisite never reaches the end, where
	// Ready becomes True, so Ready is lowered here for every way it can stop. A
	// stopped experiment keeps the conditions of its last enabled pass.
	if isRunning(exp) && !r.isExperimentReady(exp) {
		r.lowerReady(ctx, exp)
	}
	statusResult, statusErr := r.persistStatus(ctx, exp, before)
	if err != nil {
		if statusErr != nil {
			log.Error(statusErr, "Failed to update Experiment status", "experiment", exp.Name)
		}
		return result, err
	}
	if statusErr != nil {
		return ctrl.Result{}, statusErr
	}
	if !statusResult.IsZero() {
		return statusResult, nil
	}
	return result, nil
}

// ensureFinalizer adds routingFinalizer to a running split experiment before
// any routing is written for it. Other experiments route nothing that owner
// references cannot remove, so they get none. The finalizer stays when the
// spec changes later: it costs nothing, and finalize removes it.
func (r *ExperimentReconciler) ensureFinalizer(ctx context.Context, exp *experimentalv1.Experiment) error {
	if !isRunning(exp) || exp.Spec.Traffic != experimentalv1.TrafficModeSplit ||
		controllerutil.ContainsFinalizer(exp, routingFinalizer) {
		return nil
	}
	patch := client.MergeFrom(exp.DeepCopy())
	controllerutil.AddFinalizer(exp, routingFinalizer)
	if err := r.Patch(ctx, exp, patch); err != nil {
		return fmt.Errorf("failed to add finalizer: %w", err)
	}
	return nil
}

// finalize undoes the split routing of an experiment that is being deleted,
// then removes routingFinalizer so Kubernetes deletes the experiment and the
// objects it owns. The routing goes first, so no route sends traffic to the
// experiment Service once it is gone. An external router gets the drain time to
// leave.
func (r *ExperimentReconciler) finalize(ctx context.Context, exp *experimentalv1.Experiment) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	r.applied.forget(client.ObjectKeyFromObject(exp))
	if !controllerutil.ContainsFinalizer(exp, routingFinalizer) {
		return ctrl.Result{}, nil
	}
	drain, err := r.withdrawRouting(ctx, exp)
	if err != nil {
		log.Error(err, "Failed to remove split routing of deleted Experiment", "experiment", exp.Name)
		return ctrl.Result{}, err
	}
	if drain > 0 {
		log.Info("Waiting for the external router to leave deleted Experiment", "experiment", exp.Name, "wait", drain)
		return ctrl.Result{RequeueAfter: drain}, nil
	}
	patch := client.MergeFrom(exp.DeepCopy())
	controllerutil.RemoveFinalizer(exp, routingFinalizer)
	if err := r.Patch(ctx, exp, patch); err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("failed to remove finalizer: %w", err)
	}
	log.Info("Removed split routing of deleted Experiment", "experiment", exp.Name)
	return ctrl.Result{}, nil
}

// persistStatus writes the status only when it differs from the copy taken
// before the reconcile. A status conflict requeues quickly instead of failing
// the pass. A TrafficRouted change is announced only after it is stored, so a
// pass that is retried does not emit its Event twice.
func (r *ExperimentReconciler) persistStatus(ctx context.Context, exp *experimentalv1.Experiment, before *experimentalv1.ExperimentStatus) (ctrl.Result, error) {
	keepTransitionTimes(exp.Status.Conditions, before.Conditions)
	if equality.Semantic.DeepEqual(before, &exp.Status) {
		return ctrl.Result{}, nil
	}
	if err := r.Status().Update(ctx, exp); err != nil {
		if apierrors.IsConflict(err) {
			logf.FromContext(ctx).V(1).Info("Conflict updating status, will retry", "experiment", exp.Name)
			if err := r.keepRestoreSkipped(ctx, exp, before); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, err
	}
	r.emitTrafficEvent(exp, before)
	return ctrl.Result{}, nil
}

// reportRestoreSkipped says in the status of exp, in an Event and in the log
// which parts of a production route were not put back. Nothing in skipped means
// that all were, and changes nothing. The Event is not left to persistStatus,
// since only this pass knows: the next one finds a route without the experiment.
// An experiment that is gone from the API server has only the log.
func (r *ExperimentReconciler) reportRestoreSkipped(ctx context.Context, exp *experimentalv1.Experiment, skipped []string) {
	if len(skipped) == 0 {
		return
	}
	message := strings.Join(skipped, "; ")
	logf.FromContext(ctx).Info("Did not restore all of the production route", "experiment", exp.Name,
		"details", message)
	setCondition(&exp.Status, experimentalv1.ConditionRestoreSkipped, metav1.ConditionTrue, reasonRouteChanged, message)
	if r.Recorder != nil && exp.UID != "" {
		r.Recorder.Eventf(exp, nil, corev1.EventTypeWarning, experimentalv1.ConditionRestoreSkipped, "RestoreRoute",
			"%s", eventNote(message))
	}
}

// keepRestoreSkipped stores a RestoreSkipped condition that is new since before
// on the latest version of exp, after a conflict made the pass lose its status.
// Every other field is computed again by the next pass, but not this one.
func (r *ExperimentReconciler) keepRestoreSkipped(ctx context.Context, exp *experimentalv1.Experiment,
	before *experimentalv1.ExperimentStatus) error {
	now := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionRestoreSkipped)
	old := meta.FindStatusCondition(before.Conditions, experimentalv1.ConditionRestoreSkipped)
	if now == nil || (old != nil && old.Message == now.Message) {
		return nil
	}
	return client.IgnoreNotFound(retry.RetryOnConflict(retry.DefaultRetry, func() error {
		latest := &experimentalv1.Experiment{}
		if err := r.reader().Get(ctx, client.ObjectKeyFromObject(exp), latest); err != nil {
			return err
		}
		meta.SetStatusCondition(&latest.Status.Conditions, *now)
		return r.Status().Update(ctx, latest)
	}))
}

// eventNote shortens message to what the API server takes as an Event note.
func eventNote(message string) string {
	if len(message) > maxEventNote {
		return strings.ToValidUTF8(message[:maxEventNote], "")
	}
	return message
}

// keepTransitionTimes gives each condition in after its transition time from
// before when its status is the same in both. A pass can set a condition to
// False and back to True, as with ResourcesCreated, which is no transition for
// a reader and must not cause a status write.
func keepTransitionTimes(after, before []metav1.Condition) {
	for i := range after {
		old := meta.FindStatusCondition(before, after[i].Type)
		if old != nil && old.Status == after[i].Status {
			after[i].LastTransitionTime = old.LastTransitionTime
		}
	}
}

// maxEventNote is the API server's limit on the length of an Event note.
const maxEventNote = 1024

// emitTrafficEvent emits an Event when the status or reason of TrafficRouted
// differs from the one in before. A change of the message alone emits nothing.
func (r *ExperimentReconciler) emitTrafficEvent(exp *experimentalv1.Experiment, before *experimentalv1.ExperimentStatus) {
	if r.Recorder == nil {
		return
	}
	now := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if now == nil {
		return
	}
	old := meta.FindStatusCondition(before.Conditions, experimentalv1.ConditionTrafficRouted)
	if old != nil && old.Status == now.Status && old.Reason == now.Reason {
		return
	}
	eventType := corev1.EventTypeNormal
	if now.Status != metav1.ConditionTrue {
		eventType = corev1.EventTypeWarning
	}
	r.Recorder.Eventf(exp, nil, eventType, now.Reason, "RouteTraffic", "%s", eventNote(now.Message))
}

// recordTrafficBackend records the backend in effect in the status. It drops a
// route recorded earlier when the experiment no longer weights one.
func (r *ExperimentReconciler) recordTrafficBackend(exp *experimentalv1.Experiment) {
	backend := r.routerFor(exp).Name()
	if exp.Status.Traffic == nil {
		exp.Status.Traffic = &experimentalv1.TrafficStatus{}
	}
	exp.Status.Traffic.Backend = backend
	if !isRunning(exp) || exp.Spec.Traffic != experimentalv1.TrafficModeSplit || backend != TrafficBackendGateway {
		exp.Status.Traffic.Route = nil
	}
}

// reconcileExperiment computes the desired state and updates the status in exp.
// It does not write the status itself; Reconcile does that once per pass.
func (r *ExperimentReconciler) reconcileExperiment(ctx context.Context, exp *experimentalv1.Experiment) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	log.Info("Reconciling Experiment",
		"experiment", exp.Name,
		"branch", exp.Spec.Branch,
		"workloadType", exp.Spec.WorkloadType,
		"traffic", exp.Spec.Traffic,
	)

	// A record that no longer stops the experiment is removed, so an event
	// from before a restart cannot count again, for example when
	// spec.branch returns to the merged branch. A user's enabled: false
	// replaces the record too: setting it back to true then restarts the
	// experiment, which is how it is done from Git, where the restart
	// annotation cannot be set by expo enable.
	if !isEnabled(exp) || !exp.AutoDisabledInForce() {
		exp.Status.AutoDisabled = nil
	}
	if !isRunning(exp) {
		if _, err := r.handleTTLExpiration(ctx, exp); err != nil {
			return ctrl.Result{}, err
		}
		return r.stop(ctx, exp)
	}
	// One that is no longer split by user gives up its buckets. A running one
	// keeps them otherwise, so its users stay the same.
	if !experimentalv1.SplitsByUser(&exp.Spec) {
		exp.Status.Buckets = nil
	}
	if exp.Status.Phase == experimentalv1.PhaseDisabled {
		// The experiment runs again, so why it was stopped no longer
		// holds.
		exp.Status.Phase = ""
		exp.Status.Message = ""
		meta.RemoveStatusCondition(&exp.Status.Conditions, experimentalv1.ConditionRestoreSkipped)
	}

	// Recorded for every pass, not only a successful one: a tool that waits
	// for the generation must also learn that a new spec was seen and
	// failed.
	exp.Status.ObservedGeneration = exp.Generation
	initializeStatus(exp)
	r.recordTrafficBackend(exp)

	// Set ControllerActive condition to indicate the controller is actively
	// reconciling
	setCondition(&exp.Status, experimentalv1.ConditionControllerActive, metav1.ConditionTrue, "Reconciling", "Controller is actively reconciling this experiment")

	// A TTL that does not parse would never expire, so it is a spec error
	// rather than an experiment that runs forever.
	if msg := experimentalv1.TTLInvalid(&exp.Spec); msg != "" {
		return r.failSpec(ctx, exp, "TTLError", "TTL", errors.New(msg))
	}
	// Unknown cluster names are a spec error, so they are reported before the
	// experiment is skipped for not targeting this cluster.
	if err := validateClusterNames(exp); err != nil {
		return r.failSpec(ctx, exp, "ClusterTargetingError", "Cluster targeting", err)
	}

	skip, err := r.validateTargetCluster(ctx, exp)
	if err != nil {
		return ctrl.Result{}, err
	}
	if skip {
		// An experiment that no longer targets this cluster stops
		// running here. Nothing is left to remove when it never did.
		exp.Status.Buckets = nil
		return r.drainAndCleanup(ctx, exp)
	}

	if msg := experimentalv1.NameTooLong(exp.Name, exp.Spec.WorkloadType); msg != "" {
		return r.failSpec(ctx, exp, "NameError", "Name", errors.New(msg))
	}

	if msg := experimentalv1.ImageNotAllowed(&exp.Spec, experimentalv1.GetAllowedImageRegistries()); msg != "" {
		return r.failSpec(ctx, exp, "ImagePolicyError", "Image policy", errors.New(msg))
	}
	if msg := experimentalv1.TrafficPercentOverLimit(&exp.Spec, experimentalv1.GetMaxTrafficPercent()); msg != "" {
		return r.failSpec(ctx, exp, "TrafficLimitError", "Traffic limit", errors.New(msg))
	}

	baselinePods, err := r.validateBaselineSelector(ctx, exp)
	if err != nil {
		if !errors.Is(err, errNoBaselinePods) {
			// A failed list says nothing about the spec, so the
			// experiment keeps running and the pass is retried.
			log.Error(err, "Failed to list baseline pods", "experiment", exp.Name)
			return ctrl.Result{}, err
		}
		return r.failBaseline(ctx, exp, "BaselineSelectorError", "Baseline selector", err)
	}
	if len(exp.Spec.Config) > 0 && len(baselinePods) > 0 {
		if volume := volumeAtConfigPath(&baselinePods[0]); volume != "" {
			return r.failBaseline(ctx, exp, "BaselineVolumeError", "Baseline volume", fmt.Errorf(
				"baseline pod %s mounts volume %s at %s, where spec.config is mounted; remove config or use another baseline",
				baselinePods[0].Name, volume, configMountPath))
		}
	}
	if !r.AllowBaselineClaims && len(baselinePods) > 0 {
		if claims := writableClaims(&baselinePods[0].Spec); len(claims) > 0 {
			return r.failBaseline(ctx, exp, "BaselineVolumeError", "Baseline volume", fmt.Errorf(
				"baseline pod %s mounts persistent volume claims %s, which the experiment would share with production; "+
					"the manager flag --allow-baseline-claims permits it",
				baselinePods[0].Name, strings.Join(claims, ", ")))
		}
	}

	// All validations passed, set SpecValid=true
	setCondition(&exp.Status, experimentalv1.ConditionSpecValid, metav1.ConditionTrue, "Valid", "Experiment specification is valid")

	drain, err := r.drainBeforeReplacing(ctx, exp)
	if err != nil {
		return ctrl.Result{}, err
	}
	if drain > 0 {
		result, err := r.requeueIfTTLSet(ctx, exp)
		return within(result, drain), err
	}

	if err := r.reconcileResources(ctx, exp, baselinePods); err != nil {
		if errors.Is(err, errHostBudget) {
			// The Experiment watch reconciles this one when the
			// holder of the host changes or goes. The operator can
			// also raise the budget, on an object that is not
			// watched under the nginx backend.
			return r.nextCheck(ctx, exp)
		}
		if cfgErr, ok := errors.AsType[*trafficConfigError](err); ok && cfgErr.Reason() == reasonNoMatchingIngress {
			// Production Ingresses are not watched, so the host is
			// looked up again at the usual interval, not after an
			// error backoff that grows beyond it.
			return r.nextCheck(ctx, exp)
		}
		return ctrl.Result{}, err
	}

	r.updateReconcilationStatus(ctx, exp)

	log.Info("Reconciliation complete", "experiment", exp.Name)

	return r.nextCheck(ctx, exp)
}

// baselineRecheckInterval is how often an experiment whose baseline selector
// failed is reconciled while nothing else changes. The controller does not
// watch the baseline pods, so this is how it learns that they came back.
const baselineRecheckInterval = 30 * time.Second

// ingressRecheckInterval is how often a split experiment on the nginx backend
// is reconciled while nothing else changes. Its canary copies the class and
// paths of the production Ingresses, which the controller does not watch, so
// this is how the canary follows a change to them.
const ingressRecheckInterval = 30 * time.Second

// nextCheck schedules the next pass: at TTL expiry, and sooner for an
// experiment that depends on objects the controller does not watch.
func (r *ExperimentReconciler) nextCheck(ctx context.Context, exp *experimentalv1.Experiment) (ctrl.Result, error) {
	result, err := r.requeueIfTTLSet(ctx, exp)
	if exp.Spec.Traffic == experimentalv1.TrafficModeSplit && r.trafficRouter().Name() == TrafficBackendNginx {
		result = within(result, ingressRecheckInterval)
	}
	return result, err
}

// maxRetryDelay caps the delay between retries of a failing pass. The default
// cap of controller-runtime is about 17 minutes. A failing or waiting experiment
// is stopped at the end of its TTL by such a retry, since a pass that returns an
// error cannot also ask for a later one, so the cap is how late that can be.
const maxRetryDelay = time.Minute

// newRetryLimiter returns the rate limiter for failing passes: exponential from
// controller-runtime's first delay, up to maxRetryDelay.
func newRetryLimiter() workqueue.TypedRateLimiter[reconcile.Request] {
	return workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](5*time.Millisecond, maxRetryDelay)
}

// within returns result with a requeue no later than d.
func within(result ctrl.Result, d time.Duration) ctrl.Result {
	if result.RequeueAfter == 0 || result.RequeueAfter > d {
		result.RequeueAfter = d
	}
	return result
}

// failSpec records a spec error and takes the experiment out of production
// traffic with withdrawTraffic. An experiment that was running when its spec
// became invalid, such as one whose baseline pods are gone, must not keep its
// share of production traffic while it reads Failed. The Experiment stays,
// and the next change to it is checked again.
func (r *ExperimentReconciler) failSpec(ctx context.Context, exp *experimentalv1.Experiment,
	reason, what string, err error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(err, what+" validation failed", "experiment", exp.Name)
	exp.Status.Phase = experimentalv1.PhaseFailed
	exp.Status.Message = fmt.Sprintf("%s validation failed: %v", what, err)
	setCondition(&exp.Status, experimentalv1.ConditionSpecValid, metav1.ConditionFalse, reason, err.Error())
	if err := r.withdrawTraffic(ctx, exp); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to withdraw invalid experiment from traffic: %w", err)
	}
	stopServing(exp)
	if exp.Spec.Traffic != experimentalv1.TrafficModeNone &&
		meta.IsStatusConditionTrue(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted) {
		setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, "SpecInvalid",
			"The experiment gets no traffic until its spec is valid")
	}
	return r.requeueIfTTLSet(ctx, exp)
}

// failBaseline is failSpec for an error in the baseline pods. They change
// without a change to the Experiment, such as in a rollout or a scale-up, and
// they are not watched, so the experiment is checked again soon.
func (r *ExperimentReconciler) failBaseline(ctx context.Context, exp *experimentalv1.Experiment,
	reason, what string, err error) (ctrl.Result, error) {
	result, err := r.failSpec(ctx, exp, reason, what, err)
	if err != nil {
		return result, err
	}
	return within(result, baselineRecheckInterval), nil
}

// withdrawTraffic undoes the experiment's split routing. Its pods keep running
// without traffic, so a spec error does not throw away a running workload that
// someone may be inspecting.
func (r *ExperimentReconciler) withdrawTraffic(ctx context.Context, exp *experimentalv1.Experiment) error {
	_, err := r.withdrawRouting(ctx, exp)
	return err
}

// workloadTemplate returns the experiment's workload and its pod template from
// the cache, or nil when it is not there.
func (r *ExperimentReconciler) workloadTemplate(ctx context.Context,
	exp *experimentalv1.Experiment) (client.Object, *corev1.PodTemplateSpec) {
	var obj client.Object
	var template *corev1.PodTemplateSpec
	switch exp.Spec.WorkloadType {
	case experimentalv1.WorkloadTypeStatefulSet:
		sts := &appsv1.StatefulSet{}
		obj, template = sts, &sts.Spec.Template
	default:
		dep := &appsv1.Deployment{}
		obj, template = dep, &dep.Spec.Template
	}
	if err := r.Get(ctx, client.ObjectKeyFromObject(exp), obj); err != nil {
		return nil, nil
	}
	return obj, template
}

// defaultContainerPort is the port the experiment Service targets when the
// container that runs the experiment's image declares none.
const defaultContainerPort = 8080

// httpPortName is the container port name that the experiment Service prefers.
const httpPortName = "http"

// servicePort returns the container port that the experiment Service targets:
// the port named http of the main container, else its first TCP port, else
// defaultContainerPort. A workload copied from a baseline listens where the
// baseline does. The workload watch reconciles again once a new workload is in
// the cache, and no traffic is split before then.
func (r *ExperimentReconciler) servicePort(ctx context.Context, exp *experimentalv1.Experiment) int32 {
	_, template := r.workloadTemplate(ctx, exp)
	if template == nil || len(template.Spec.Containers) == 0 {
		return defaultContainerPort
	}
	port := int32(0)
	main := mainContainer(template.Annotations, template.Spec.Containers)
	for _, p := range template.Spec.Containers[main].Ports {
		if p.Protocol != "" && p.Protocol != corev1.ProtocolTCP {
			continue
		}
		if p.Name == httpPortName {
			return p.ContainerPort
		}
		if port == 0 {
			port = p.ContainerPort
		}
	}
	if port == 0 {
		return defaultContainerPort
	}
	return port
}

// initializeStatus marks a new Experiment as Pending. Reconcile writes the
// status.
func initializeStatus(exp *experimentalv1.Experiment) {
	if exp.Status.Phase != "" {
		return
	}

	exp.Status.Phase = experimentalv1.PhasePending
	setCondition(&exp.Status, "Reconciling", metav1.ConditionTrue, "Starting", "Experiment reconciliation started")
}

// handleTTLExpiration records in the status that the TTL ended, and reports
// whether it stops the experiment. spec.enabled is not written: a GitOps tool
// would set it back to true and Expo would clear it again, without end.
func (r *ExperimentReconciler) handleTTLExpiration(ctx context.Context, exp *experimentalv1.Experiment) (bool, error) {
	if exp.StopCause(time.Now()) != experimentalv1.StopTTL {
		return false, nil
	}
	logf.FromContext(ctx).Info("TTL expired, disabling experiment", "experiment", exp.Name, "ttl", *exp.Spec.TTL)
	stopped, err := r.recordDisabled(ctx, exp, fmt.Sprintf("Experiment auto-disabled after TTL: %s", *exp.Spec.TTL))
	if err != nil {
		return true, err
	}
	// Every later pass comes here too, since the TTL stays expired. Only
	// the one that moved the phase to Disabled is counted.
	if stopped {
		expometrics.AutoDisables.WithLabelValues(expometrics.ReasonTTL, "").Inc()
	}
	return true, nil
}

// stop records the Disabled phase of an experiment that must not run and
// removes its resources.
func (r *ExperimentReconciler) stop(ctx context.Context, exp *experimentalv1.Experiment) (ctrl.Result, error) {
	logf.FromContext(ctx).Info("Experiment is disabled, cleaning up resources", "experiment", exp.Name)
	message := exp.Status.Message
	switch {
	case exp.AutoDisabledInForce():
		message = exp.Status.AutoDisabled.Message()
	case exp.Status.Phase != experimentalv1.PhaseDisabled:
		// The message is about the run that ends here, such as a wait
		// for a ready pod. One already stored with the Disabled phase
		// says why the experiment stopped, so it stays.
		message = ""
	}
	if _, err := r.recordDisabled(ctx, exp, message); err != nil {
		return ctrl.Result{}, err
	}
	exp.Status.ObservedGeneration = exp.Generation
	// After recordDisabled, whose answer holds the stored buckets.
	exp.Status.Buckets = nil
	r.recordTrafficBackend(exp)
	return r.drainAndCleanup(ctx, exp)
}

// drainAndCleanup takes the experiment out of traffic and removes its
// resources. When an external router may still send requests, the resources
// stay, and the result asks for another pass at the end of the drain time.
func (r *ExperimentReconciler) drainAndCleanup(ctx context.Context, exp *experimentalv1.Experiment) (ctrl.Result, error) {
	drain, err := r.withdrawShare(ctx, exp)
	if err != nil {
		return ctrl.Result{}, err
	}
	if drain == 0 {
		return ctrl.Result{}, r.cleanupResources(ctx, exp)
	}
	if err := r.withdrawTraffic(ctx, exp); err != nil {
		return ctrl.Result{}, err
	}
	stopServing(exp)
	logf.FromContext(ctx).Info("Waiting for the external router to leave Experiment",
		"experiment", exp.Name, "wait", drain)
	return ctrl.Result{RequeueAfter: drain}, nil
}

// recordDisabled stores the Disabled phase with message, and reports whether
// the phase was another one before. It is written ahead of the removal of the
// resources, so the status is already final when they are gone. The write fails
// when exp is not the latest version: the cache can lag behind this very write,
// and the same stop would be counted twice.
func (r *ExperimentReconciler) recordDisabled(ctx context.Context, exp *experimentalv1.Experiment,
	message string) (bool, error) {
	before := exp.DeepCopy()
	if before.Status.Phase == experimentalv1.PhaseDisabled {
		exp.Status.Message = message
		return false, nil
	}
	exp.Status.Phase = experimentalv1.PhaseDisabled
	exp.Status.Message = message
	exp.Status.ObservedGeneration = exp.Generation
	patch := client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
	if err := r.Status().Patch(ctx, exp, patch); err != nil {
		before.Status.DeepCopyInto(&exp.Status)
		return false, fmt.Errorf("failed to record the disabled phase: %w", err)
	}
	// The answer holds the stored status, with a record that this pass has
	// dropped but not written yet.
	exp.Status.AutoDisabled = before.Status.AutoDisabled
	return true, nil
}

// validateClusterNames rejects targetClusters entries that are not configured
// cluster names. When no cluster names are configured, every name is accepted.
func validateClusterNames(exp *experimentalv1.Experiment) error {
	for _, name := range exp.Spec.TargetClusters {
		if !experimentalv1.IsValidClusterName(name) {
			return fmt.Errorf("invalid cluster name '%s'; valid clusters: %s",
				name, strings.Join(experimentalv1.GetValidClusterNames(), ", "))
		}
	}
	return nil
}

// validateTargetCluster reports whether the experiment does not target this
// cluster. A failure to read the cluster name is returned, not taken as "not
// targeted", since the caller removes an untargeted experiment.
func (r *ExperimentReconciler) validateTargetCluster(ctx context.Context, exp *experimentalv1.Experiment) (bool, error) {
	err := r.validateClusterTargeting(ctx, exp)
	if errors.Is(err, errNotTargeted) {
		logf.FromContext(ctx).V(1).Info("Skipping experiment", "experiment", exp.Name, "reason", err.Error())
		return true, nil
	}
	return false, err
}

func (r *ExperimentReconciler) reconcileResources(ctx context.Context, exp *experimentalv1.Experiment, baselinePods []corev1.Pod) error {
	log := logf.FromContext(ctx)

	// Set ResourcesCreated=false initially to indicate we're working on creating
	// resources
	setCondition(&exp.Status, experimentalv1.ConditionResourcesCreated, metav1.ConditionFalse, "CreatingResources", "Waiting for workload creation")

	// Remove objects left under the doubled prefix by earlier releases first, so
	// an old canary Ingress never routes the same host next to the new one. On
	// failure the reconcile stops here and is retried, before anything new is applied.
	if err := r.deleteLegacyObjects(ctx, exp); err != nil {
		log.Error(err, "Failed to delete objects with legacy names")
		return fmt.Errorf("failed to delete objects with legacy names: %w", err)
	}

	if err := r.reconcileConfigMap(ctx, exp); err != nil {
		log.Error(err, "Failed to reconcile ConfigMap")
		exp.Status.Phase = experimentalv1.PhaseFailed
		exp.Status.Message = fmt.Sprintf("Failed to reconcile ConfigMap: %v", err)
		setCondition(&exp.Status, "ConfigValid", metav1.ConditionFalse, "ConfigMapError", fmt.Sprintf("Failed to reconcile ConfigMap: %v", err))
		setCondition(&exp.Status, experimentalv1.ConditionResourcesCreated, metav1.ConditionFalse, "ConfigError", fmt.Sprintf("Failed to create ConfigMap: %v", err))
		return err
	}
	setCondition(&exp.Status, "ConfigValid", metav1.ConditionTrue, "ConfigReady", "Configuration is valid")

	if err := r.reconcileWorkload(ctx, exp, baselinePods); err != nil {
		log.Error(err, "Failed to reconcile workload")
		exp.Status.Phase = experimentalv1.PhaseFailed
		exp.Status.Message = fmt.Sprintf("Failed to reconcile workload: %v", err)
		setCondition(&exp.Status, experimentalv1.ConditionResourcesCreated, metav1.ConditionFalse, "WorkloadError", fmt.Sprintf("Failed to create workload: %v", err))
		return err
	}

	// ResourcesCreated means the objects exist. Whether their pods are
	// ready is the Ready condition's part, and split traffic waits for a
	// ready pod.
	setCondition(&exp.Status, experimentalv1.ConditionResourcesCreated, metav1.ConditionTrue, "DeploymentReady", "Workload created")

	// Keep status.podsReady current, so the fleet metrics and expo list show the
	// pods that are ready. An unset value is kept while the workload is not in the
	// cache yet.
	if w, ok := r.workloadPods(ctx, exp); ok {
		exp.Status.PodsReady = fmt.Sprintf("%d/%d", w.ready, w.desired)
	}

	traffic := experimentalv1.TrafficModeNone
	if exp.Spec.Traffic != "" {
		traffic = exp.Spec.Traffic
	}

	// The router records the route it examines, so a route from an earlier pass
	// does not outlive a host that no longer matches one.
	r.recordTrafficBackend(exp)
	exp.Status.Traffic.Route = nil

	// Outside split mode, undo any split routing left from an earlier spec, so
	// switching to none stops weighting the host.
	if traffic != experimentalv1.TrafficModeSplit {
		if err := r.leaveSplitMode(ctx, exp); err != nil {
			log.Error(err, "Failed to remove split routing")
			setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, reasonTrafficError,
				fmt.Sprintf("Failed to remove split routing: %v", err))
			return err
		}
	}

	// For traffic: none, no routing is needed, so TrafficRouted is immediately
	// true
	if traffic == experimentalv1.TrafficModeNone {
		setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionTrue, "NoTrafficMode", "No traffic routing needed for none mode")
		exp.Status.TrafficServing = "0%"
		return nil
	}

	// For split mode, traffic routing is required
	if traffic == experimentalv1.TrafficModeSplit && exp.Spec.Host != nil {
		used, err := r.checkHostBudget(ctx, exp)
		if err != nil {
			setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, reasonTrafficError, err.Error())
			return err
		}
		limit, err := r.hostLimitFor(ctx, exp)
		if err != nil {
			setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, reasonTrafficError, err.Error())
			return err
		}
		if limit.invalid != "" {
			log.Info("Ignored invalid traffic budget of host", "host", *exp.Spec.Host, "problem", limit.invalid)
		}
		if used+trafficShare(exp) > limit.percent {
			// A split written before the host ran out of budget must not
			// stay beside the routing of the others.
			if err := r.refuseTraffic(ctx, exp); err != nil {
				return fmt.Errorf("failed to remove split routing over the host budget: %w", err)
			}
			stopServing(exp)
			msg := fmt.Sprintf("Host %s has %d%% of its %d%% traffic budget in use; this experiment needs %d%%",
				*exp.Spec.Host, used, limit.percent, trafficShare(exp))
			if limit.invalid != "" {
				msg += "; " + limit.invalid
			}
			log.Error(nil, "Host traffic budget exceeded", "experiment", exp.Name, "host", *exp.Spec.Host, "inUse", used)
			exp.Status.Phase = experimentalv1.PhaseFailed
			exp.Status.Message = msg
			setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, reasonHostBudgetExceeded, msg)
			return errHostBudget
		}
	}

	if err := r.reconcileTraffic(ctx, exp, traffic); err != nil {
		// A configuration error (no route for the host, a field the
		// backend cannot honor) carries its own reason, so it reads apart
		// from API failures.
		reason := reasonTrafficError
		phase := experimentalv1.PhaseFailed
		if cfgErr, ok := errors.AsType[*trafficConfigError](err); ok {
			reason = cfgErr.Reason()
			if waitingReasons[reason] {
				// Weights wait for a ready pod and an accepting
				// parent, so the experiment waits instead of
				// failing.
				phase = experimentalv1.PhasePending
			}
			// The router has undone the routing of a split that waits.
			// Any other configuration error can leave the routing of
			// an earlier pass in place, for example when a second
			// route starts to list the host. A Failed experiment must
			// not keep taking traffic, so that is undone here.
			if !waitingReasons[reason] && !nothingToUndoReasons[reason] {
				if undoErr := r.withdrawTraffic(ctx, exp); undoErr != nil {
					err = errors.Join(err, fmt.Errorf("failed to remove split routing: %w", undoErr))
				} else {
					stopServing(exp)
				}
			} else {
				stopServing(exp)
			}
		}
		exp.Status.Phase = phase
		switch {
		case reason == reasonWorkloadNotReady:
			log.Info("Traffic routing waits for a ready pod", "mode", traffic, "reason", err.Error())
			exp.Status.Message = fmt.Sprintf("Traffic routing waits for a ready pod: %v", err)
		case reason == reasonSplitterNotReady:
			log.Info("Traffic routing waits for the splitter of the host", "mode", traffic, "reason", err.Error())
			exp.Status.Message = fmt.Sprintf("Traffic routing waits for the splitter of the host: %v", err)
		case phase == experimentalv1.PhasePending:
			log.Info("Traffic routing waits for a parent Gateway to accept the route", "mode", traffic, "reason", err.Error())
			exp.Status.Message = fmt.Sprintf("Traffic routing waits for a parent Gateway to accept the route: %v", err)
		default:
			log.Error(err, "Failed to reconcile traffic", "mode", traffic)
			exp.Status.Message = fmt.Sprintf("Failed to reconcile traffic: %v", err)
		}
		condMessage := fmt.Sprintf("Failed to configure traffic routing: %v", err)
		if phase == experimentalv1.PhasePending {
			condMessage = fmt.Sprintf("Traffic routing is waiting: %v", err)
		}
		setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, reason, condMessage)
		return err
	}
	reason, message := r.describeRouting(exp)
	setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionTrue, reason, message)

	return nil
}

// updateReconcilationStatus marks the Experiment as Running. Reconcile writes
// the status.
func (r *ExperimentReconciler) updateReconcilationStatus(ctx context.Context, exp *experimentalv1.Experiment) {
	exp.Status.Phase = experimentalv1.PhaseRunning
	// The message explains a phase other than Running, so one from a pass
	// that waited or failed ends with it.
	exp.Status.Message = ""
	setCondition(&exp.Status, "Reconciling", metav1.ConditionFalse, "Complete", "Experiment reconciliation complete")

	// Set Ready condition based on all prerequisites
	if !r.isExperimentReady(exp) {
		setNotReady(&exp.Status)
		return
	}
	if healthy, message := r.podHealth(ctx, exp); !healthy {
		setCondition(&exp.Status, experimentalv1.ConditionReady, metav1.ConditionFalse, "PodsNotReady", message)
		return
	}
	setCondition(&exp.Status, experimentalv1.ConditionReady, metav1.ConditionTrue, "Ready", "Experiment is ready and running")
}

// lowerReady sets Ready to False. When split traffic waits only for a ready
// pod, the reason is PodsNotReady with what the pods lack, as it is once the
// routing is in place; otherwise it is PrerequisitesPending.
func (r *ExperimentReconciler) lowerReady(ctx context.Context, exp *experimentalv1.Experiment) {
	traffic := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if traffic != nil && traffic.Reason == reasonWorkloadNotReady &&
		meta.IsStatusConditionTrue(exp.Status.Conditions, experimentalv1.ConditionSpecValid) &&
		meta.IsStatusConditionTrue(exp.Status.Conditions, experimentalv1.ConditionResourcesCreated) {
		if healthy, message := r.podHealth(ctx, exp); !healthy {
			setCondition(&exp.Status, experimentalv1.ConditionReady, metav1.ConditionFalse, "PodsNotReady", message)
			return
		}
	}
	setNotReady(&exp.Status)
}

// setNotReady sets the Ready condition to False.
func setNotReady(status *experimentalv1.ExperimentStatus) {
	setCondition(status, experimentalv1.ConditionReady, metav1.ConditionFalse, "PrerequisitesPending", "Waiting for all prerequisites (validation, resources, traffic) to be ready")
}

func (r *ExperimentReconciler) requeueIfTTLSet(ctx context.Context, exp *experimentalv1.Experiment) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	if exp.Spec.TTL == nil || !isRunning(exp) {
		return ctrl.Result{}, nil
	}

	ttlStr := *exp.Spec.TTL
	duration, err := experimentalv1.ParseTTL(ttlStr)
	if err != nil {
		return ctrl.Result{}, nil
	}

	creationTime := exp.CreationTimestamp.Time
	expirationTime := creationTime.Add(duration)
	timeUntilExpiry := time.Until(expirationTime)
	if timeUntilExpiry <= 0 {
		return ctrl.Result{}, nil
	}

	requeueAfter := timeUntilExpiry + 100*time.Millisecond
	log.V(1).Info("Requeuing to check TTL expiration", "experiment", exp.Name, "requeueAfter", requeueAfter)
	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// isEnabled reports whether spec.enabled is true or unset, which is what the
// user asked for. Whether the experiment runs is isRunning.
func isEnabled(exp *experimentalv1.Experiment) bool {
	return exp.Spec.Enabled == nil || *exp.Spec.Enabled
}

// isRunning reports whether nothing stops the experiment: not spec.enabled, nor
// the end of its TTL, nor a merge or deletion of its branch.
func isRunning(exp *experimentalv1.Experiment) bool {
	return exp.StopCause(time.Now()) == ""
}

// shouldDisableDueToTTL checks if the experiment TTL has expired
func shouldDisableDueToTTL(exp *experimentalv1.Experiment) bool {
	return exp.TTLExpired(time.Now())
}

// defaultClusterName is the cluster name when neither CLUSTER_NAME nor the
// cluster-info ConfigMap names one.
const defaultClusterName = "default-cluster"

// clusterInfoConfigMap is the ConfigMap in expo-system whose cluster-name key
// names the cluster.
const clusterInfoConfigMap = "cluster-info"

// clusterNameOf returns the name of the current cluster: the CLUSTER_NAME
// environment variable, else the cluster-name key of the
// expo-system/cluster-info ConfigMap, else defaultClusterName. A missing
// ConfigMap or key gives the default; any other read error is returned, so a
// transient failure is not mistaken for another cluster's name.
func clusterNameOf(ctx context.Context, c client.Reader) (string, error) {
	if clusterName := os.Getenv("CLUSTER_NAME"); clusterName != "" {
		return clusterName, nil
	}

	configMap := &corev1.ConfigMap{}
	err := c.Get(ctx, client.ObjectKey{Namespace: "expo-system", Name: clusterInfoConfigMap}, configMap)
	switch {
	case apierrors.IsNotFound(err):
		return defaultClusterName, nil
	case err != nil:
		return "", fmt.Errorf("failed to read the cluster name: %w", err)
	}
	if name, exists := configMap.Data["cluster-name"]; exists {
		return name, nil
	}
	return defaultClusterName, nil
}

// isTargetCluster checks if the given cluster name is in the target list
func isTargetCluster(clusterName string, targetClusters []string) bool {
	return slices.Contains(targetClusters, clusterName)
}

// fieldOwner names this controller in the managed fields of the objects it
// applies.
const fieldOwner = "expo-controller"

// applyOwned server-side applies obj with exp as its controller owner. The
// apply writes only when the object differs from the desired state, so an
// unchanged workload costs no write. The owner reference lets Kubernetes
// garbage-collect the object when the Experiment is deleted, and lets the
// controller watch it.
func (r *ExperimentReconciler) applyOwned(ctx context.Context, exp *experimentalv1.Experiment, obj client.Object) error {
	if err := controllerutil.SetControllerReference(exp, obj, r.Scheme); err != nil {
		return fmt.Errorf("failed to set owner reference: %w", err)
	}
	gvks, _, err := r.Scheme.ObjectKinds(obj)
	if err != nil {
		return fmt.Errorf("failed to resolve object kind: %w", err)
	}
	obj.GetObjectKind().SetGroupVersionKind(gvks[0])

	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return fmt.Errorf("failed to convert object for apply: %w", err)
	}
	u := &unstructured.Unstructured{Object: content}
	// A typed object carries an empty status and a null creationTimestamp.
	// Neither belongs in the applied configuration.
	unstructured.RemoveNestedField(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")

	key := appliedKey(client.ObjectKeyFromObject(exp), gvks[0], obj.GetName())
	hash, err := hashApplied(u.Object)
	if err != nil {
		return fmt.Errorf("failed to hash object for apply: %w", err)
	}
	if r.unchangedSinceApply(ctx, key, hash, obj) {
		return nil
	}

	if err := r.checkOwnership(ctx, exp, obj); err != nil {
		return err
	}
	if err := r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(fieldOwner), client.ForceOwnership); err != nil {
		return err
	}
	// The apply decodes the server's response into u, so u now holds the
	// object's resourceVersion after the apply.
	r.applied.set(key, appliedState{hash: hash, resourceVersion: u.GetResourceVersion()})
	return nil
}

// unchangedSinceApply reports whether obj's desired state matches the last
// apply and nothing has written the object since. The read comes from the
// cache, so a skipped apply costs no API call.
func (r *ExperimentReconciler) unchangedSinceApply(ctx context.Context, key, hash string, obj client.Object) bool {
	state, ok := r.applied.get(key)
	if !ok || state.hash != hash {
		return false
	}
	current, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return false
	}
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
		return false
	}
	return current.GetResourceVersion() == state.resourceVersion
}

// setCondition updates or adds a condition to the status. LastTransitionTime
// changes only when the condition's Status changes, as the Kubernetes condition
// convention requires. Rewriting it on every pass would make each reconcile
// produce a status write even when nothing changed.
func setCondition(status *experimentalv1.ExperimentStatus, condType string, condStatus metav1.ConditionStatus, reason, message string) {
	for i, cond := range status.Conditions {
		if cond.Type != condType {
			continue
		}
		transitionTime := cond.LastTransitionTime
		if cond.Status != condStatus || transitionTime.IsZero() {
			transitionTime = metav1.Now()
		}
		status.Conditions[i] = metav1.Condition{
			Type:               condType,
			Status:             condStatus,
			ObservedGeneration: status.ObservedGeneration,
			Reason:             reason,
			Message:            message,
			LastTransitionTime: transitionTime,
		}
		return
	}

	status.Conditions = append(status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             condStatus,
		ObservedGeneration: status.ObservedGeneration,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: metav1.Now(),
	})
}

// trafficShare is the share of traffic a split experiment asks for, the same
// value the canary weight takes.
func trafficShare(exp *experimentalv1.Experiment) int32 {
	if exp.Spec.TrafficPercent != nil {
		return *exp.Spec.TrafficPercent
	}
	return experimentalv1.DefaultTrafficPercent
}

// holdsShare reports whether exp takes a share of its host's traffic. A routed
// experiment does. So does one that waits for the host's splitter, since it has
// passed the budget and joins as soon as the splitter is ready, and one whose
// last routing call failed, since its earlier routing may still be in place. One
// whose host no production Ingress serves has its canary in place, which takes
// traffic as soon as such an Ingress appears.
func holdsShare(exp *experimentalv1.Experiment) bool {
	cond := meta.FindStatusCondition(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
	if cond == nil {
		return false
	}
	return cond.Status == metav1.ConditionTrue ||
		cond.Reason == reasonSplitterNotReady || cond.Reason == reasonTrafficError ||
		cond.Reason == reasonNoMatchingIngress
}

// heldShare is the share of its host's traffic that a member of the host takes.
// For a routed experiment it is the share in effect, not the one its spec asks
// for: a raise that its own pass has not checked against the budget yet must
// not push out the others. A status that is not a percentage is ignored, so it
// cannot free budget that is in use.
func heldShare(exp *experimentalv1.Experiment) int32 {
	if meta.IsStatusConditionTrue(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted) {
		if pct, ok := parseTrafficServing(exp.Status.TrafficServing); ok && pct >= 0 && pct <= 100 {
			return pct
		}
	}
	return trafficShare(exp)
}

// hostMembers returns the other split experiments that count against the budget
// of exp's host. A peer counts when it is running, is not being deleted, has no
// spec error and targets this cluster, and either holds a share now or is older
// and was not examined yet. An older one has precedence, so the newer one is
// refused rather than the one about to start. One that was refused, or that
// waits for its own pods, does not count. It compares Experiments only, never
// the routing objects. A failed list is an error, not an empty host.
func (r *ExperimentReconciler) hostMembers(ctx context.Context,
	exp *experimentalv1.Experiment) ([]*experimentalv1.Experiment, error) {
	peers, err := r.hostPeers(ctx, exp)
	if err != nil {
		return nil, err
	}
	var members []*experimentalv1.Experiment
	for i := range peers {
		peer := &peers[i]
		if !isRunning(peer) || !peer.DeletionTimestamp.IsZero() || specRejected(peer) {
			continue
		}
		examined := meta.FindStatusCondition(peer.Status.Conditions, experimentalv1.ConditionTrafficRouted) != nil
		if !holdsShare(peer) && (examined || !holdsHostOver(peer, exp)) {
			continue
		}
		// An experiment for other clusters routes nothing here, so it
		// takes none of the host. The same Experiments are often synced
		// to several clusters, each with its own targetClusters.
		elsewhere, err := r.validateTargetCluster(ctx, peer)
		if err != nil {
			return nil, err
		}
		if !elsewhere {
			members = append(members, peer)
		}
	}
	return members, nil
}

// checkHostBudget returns the traffic share that the other split experiments on
// exp's host take, which exp's own share is added to.
func (r *ExperimentReconciler) checkHostBudget(ctx context.Context,
	exp *experimentalv1.Experiment) (int32, error) {
	members, err := r.hostMembers(ctx, exp)
	if err != nil {
		return 0, err
	}
	var used int32
	for _, m := range members {
		used += heldShare(m)
	}
	return used, nil
}

// hostShare is an experiment and the share of its host's traffic to give it.
type hostShare struct {
	exp   *experimentalv1.Experiment
	share int32
}

// hostShares returns the shares to route for members, the other experiments on
// a host, and for exp when it is not nil, in order of name. exp has passed the
// budget with the members, so everything fits then. Without it a member whose
// host changed since its last pass may not, so the older members come first and
// one that would take the total over limit is left to its own pass.
func hostShares(members []*experimentalv1.Experiment, exp *experimentalv1.Experiment, limit int32) []hostShare {
	members = slices.Clone(members)
	slices.SortFunc(members, func(a, b *experimentalv1.Experiment) int {
		if holdsHostOver(a, b) {
			return -1
		}
		return 1
	})
	var shares []hostShare
	var total int32
	if exp != nil {
		shares, total = append(shares, hostShare{exp, trafficShare(exp)}), trafficShare(exp)
	}
	for _, m := range members {
		if share := heldShare(m); total+share <= limit {
			shares, total = append(shares, hostShare{m, share}), total+share
		}
	}
	slices.SortFunc(shares, func(a, b hostShare) int { return strings.Compare(a.exp.Name, b.exp.Name) })
	return shares
}

// specRejected reports whether the controller found a spec error in the current
// spec of exp. Such an experiment is out of traffic, so it does not hold its
// host. One whose spec was not checked yet does: it may well be valid.
func specRejected(exp *experimentalv1.Experiment) bool {
	return exp.Status.ObservedGeneration == exp.Generation &&
		meta.IsStatusConditionFalse(exp.Status.Conditions, experimentalv1.ConditionSpecValid)
}

// hostClaimChanged passes the updates of an Experiment after which another one
// on the same host may gain or lose it: a new spec, a spec found invalid or
// valid again, a share of the host or a user bucket taken, changed or given up,
// another router, or an automatic stop or its end. All but the first change
// only the status, which no generation shows.
var hostClaimChanged = predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	if e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() {
		return true
	}
	before, ok1 := e.ObjectOld.(*experimentalv1.Experiment)
	after, ok2 := e.ObjectNew.(*experimentalv1.Experiment)
	return ok1 && ok2 && (!slices.Equal(before.Status.Buckets, after.Status.Buckets) ||
		specRejected(before) != specRejected(after) ||
		holdsShare(before) != holdsShare(after) || heldShare(before) != heldShare(after) ||
		routedExternally(before) != routedExternally(after) ||
		(before.Status.Phase == experimentalv1.PhaseDisabled) != (after.Status.Phase == experimentalv1.PhaseDisabled))
}}

// stopChanged passes the updates that stop or restart an experiment without a
// change to its spec: the git webhook server's record of a merge or deletion,
// and the restart annotation. The generation shows neither.
var stopChanged = predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	before, ok1 := e.ObjectOld.(*experimentalv1.Experiment)
	after, ok2 := e.ObjectNew.(*experimentalv1.Experiment)
	return ok1 && ok2 && (!equality.Semantic.DeepEqual(before.Status.AutoDisabled, after.Status.AutoDisabled) ||
		before.Annotations[experimentalv1.AnnotationRestartedAt] != after.Annotations[experimentalv1.AnnotationRestartedAt])
}}

// hostPeers returns the other split experiments in exp's namespace that name
// exp's host. The list goes to the API server: the budget counts what the status
// of a peer says it takes, and the cache may not show yet what the pass just
// before this one wrote there.
func (r *ExperimentReconciler) hostPeers(ctx context.Context,
	exp *experimentalv1.Experiment) ([]experimentalv1.Experiment, error) {
	if exp.Spec.Host == nil || exp.Spec.Traffic != experimentalv1.TrafficModeSplit {
		return nil, nil
	}
	list := &experimentalv1.ExperimentList{}
	if err := r.reader().List(ctx, list, client.InNamespace(exp.Namespace)); err != nil {
		return nil, fmt.Errorf("failed to list experiments for conflict detection: %w", err)
	}
	return slices.DeleteFunc(list.Items, func(other experimentalv1.Experiment) bool {
		return other.Name == exp.Name || other.Spec.Traffic != experimentalv1.TrafficModeSplit ||
			other.Spec.Host == nil || *other.Spec.Host != *exp.Spec.Host
	}), nil
}

// holdsHostOver reports whether other takes precedence over exp on the host
// they share: the older one does, and of two created in the same second, the
// one whose name sorts first. An experiment that is not stored yet holds
// nothing.
func holdsHostOver(other, exp *experimentalv1.Experiment) bool {
	if exp.CreationTimestamp.IsZero() {
		return true
	}
	if !other.CreationTimestamp.Equal(&exp.CreationTimestamp) {
		return other.CreationTimestamp.Before(&exp.CreationTimestamp)
	}
	return other.Name < exp.Name
}

// experimentsForHost maps an Experiment to the others that name its host. A
// change that frees the host, or claims it, reconciles them.
func (r *ExperimentReconciler) experimentsForHost(ctx context.Context, obj client.Object) []reconcile.Request {
	exp, ok := obj.(*experimentalv1.Experiment)
	if !ok {
		return nil
	}
	peers, err := r.hostPeers(ctx, exp)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to find experiments that share a host", "experiment", exp.Name)
		return nil
	}
	requests := make([]reconcile.Request, 0, len(peers))
	for i := range peers {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&peers[i])})
	}
	return requests
}

// reconcileConfigMap creates or updates the ConfigMap for the experiment
func (r *ExperimentReconciler) reconcileConfigMap(ctx context.Context, exp *experimentalv1.Experiment) error {
	log := logf.FromContext(ctx)

	if len(exp.Spec.Config) == 0 {
		// The ConfigMap of an earlier spec is no longer used.
		if err := r.deleteOwned(ctx, exp, &corev1.ConfigMap{}, configMapNameFor(exp)); err != nil {
			return fmt.Errorf("failed to delete unused ConfigMap: %w", err)
		}
		log.V(1).Info("No config specified, skipping ConfigMap creation", "experiment", exp.Name)
		return nil
	}

	configMapName := configMapNameFor(exp)
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      configMapName,
			Namespace: exp.Namespace,
			Labels:    ownedLabels(exp),
		},
		Data: exp.Spec.Config,
	}

	if err := r.applyOwned(ctx, exp, configMap); err != nil {
		return fmt.Errorf("failed to apply ConfigMap: %w", err)
	}

	log.Info("ConfigMap reconciled", "configmap", configMapName)
	return nil
}

// podHealth reports whether the experiment's pods run the current spec, and
// otherwise a message that says what is missing.
func (r *ExperimentReconciler) podHealth(ctx context.Context, exp *experimentalv1.Experiment) (bool, string) {
	w, ok := r.workloadPods(ctx, exp)
	switch {
	case !ok:
		return false, "Waiting for the workload to report its pods"
	case w.ready < w.desired:
		return false, fmt.Sprintf("%d of %d pods are ready", w.ready, w.desired)
	case !w.rolledOut:
		return false, fmt.Sprintf("Rollout is not complete: %d of %d pods are ready, some from an earlier revision",
			w.ready, w.desired)
	}
	return true, ""
}

// podsServe reports whether a pod of exp's workload is ready, so that its
// Service can answer requests. A Service without a ready pod fails every
// request it gets, so the routers write a split only when this holds. The
// workload watch reconciles the experiment when its pods change.
func (r *ExperimentReconciler) podsServe(ctx context.Context, exp *experimentalv1.Experiment) bool {
	if r.podsReady != nil {
		return r.podsReady(ctx, exp)
	}
	w, ok := r.workloadPods(ctx, exp)
	return ok && w.ready > 0
}

// workloadNotReady is the error of a split that waits for a ready pod.
func workloadNotReady(exp *experimentalv1.Experiment) error {
	return configErrorWithReason(reasonWorkloadNotReady,
		"no pod of %s is ready, so the split waits for one", exp.Name)
}

// workloadPods describes the pods of an experiment's workload.
type workloadPods struct {
	ready, desired int32
	// rolledOut is true when every pod runs the workload's current spec. The
	// ready count includes pods of earlier revisions, which keep running when a
	// new revision fails to start.
	rolledOut bool
}

// workloadPods returns the pod state of the experiment's workload. The workload
// is read from the cache, which Owns keeps current. ok is false when the
// workload is not in the cache. The rollout checks are those of kubectl rollout
// status.
func (r *ExperimentReconciler) workloadPods(ctx context.Context, exp *experimentalv1.Experiment) (w workloadPods, ok bool) {
	// A workload without spec.replicas runs one pod.
	w.desired = 1
	key := client.ObjectKey{Namespace: exp.Namespace, Name: exp.Name}
	switch exp.Spec.WorkloadType {
	case experimentalv1.WorkloadTypeDeployment:
		var dep appsv1.Deployment
		if err := r.Get(ctx, key, &dep); err != nil {
			return workloadPods{}, false
		}
		if dep.Spec.Replicas != nil {
			w.desired = *dep.Spec.Replicas
		}
		w.ready = dep.Status.ReadyReplicas
		w.rolledOut = dep.Status.ObservedGeneration >= dep.Generation &&
			dep.Status.UpdatedReplicas >= w.desired && dep.Status.Replicas <= dep.Status.UpdatedReplicas
		return w, true
	case experimentalv1.WorkloadTypeStatefulSet:
		var sts appsv1.StatefulSet
		if err := r.Get(ctx, key, &sts); err != nil {
			return workloadPods{}, false
		}
		if sts.Spec.Replicas != nil {
			w.desired = *sts.Spec.Replicas
		}
		w.ready = sts.Status.ReadyReplicas
		w.rolledOut = sts.Status.ObservedGeneration >= sts.Generation &&
			sts.Status.CurrentRevision == sts.Status.UpdateRevision
		return w, true
	}
	return workloadPods{}, false
}

// reconcileWorkload creates or updates the Deployment or StatefulSet
func (r *ExperimentReconciler) reconcileWorkload(ctx context.Context, exp *experimentalv1.Experiment, baselinePods []corev1.Pod) error {
	// After a change of workloadType, the workload of the other kind goes
	// first: its pods carry the labels that the experiment Service selects.
	switch exp.Spec.WorkloadType {
	case experimentalv1.WorkloadTypeDeployment:
		if err := r.withdrawBeforeReplacing(ctx, exp, &appsv1.StatefulSet{}); err != nil {
			return err
		}
		if err := r.deleteStatefulSet(ctx, exp); err != nil {
			return err
		}
		return r.reconcileDeployment(ctx, exp, baselinePods)
	case experimentalv1.WorkloadTypeStatefulSet:
		if err := r.withdrawBeforeReplacing(ctx, exp, &appsv1.Deployment{}); err != nil {
			return err
		}
		if err := r.deleteOwned(ctx, exp, &appsv1.Deployment{}, exp.Name); err != nil {
			return fmt.Errorf("failed to delete Deployment: %w", err)
		}
		if err := r.reconcileHeadlessService(ctx, exp); err != nil {
			return err
		}
		return r.reconcileStatefulSet(ctx, exp, baselinePods)
	default:
		return fmt.Errorf("unsupported workload type: %s", exp.Spec.WorkloadType)
	}
}

// drainBeforeReplacing withdraws the published share of exp when its workload
// of the former type still exists. It returns how long that workload must stay,
// since an external router may still send requests to it.
func (r *ExperimentReconciler) drainBeforeReplacing(ctx context.Context,
	exp *experimentalv1.Experiment) (time.Duration, error) {
	var old client.Object = &appsv1.StatefulSet{}
	if exp.Spec.WorkloadType == experimentalv1.WorkloadTypeStatefulSet {
		old = &appsv1.Deployment{}
	}
	if err := r.Get(ctx, client.ObjectKeyFromObject(exp), old); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	if !ownsObject(exp, old) {
		return 0, nil
	}
	drain, err := r.withdrawShare(ctx, exp)
	if err != nil || drain == 0 {
		return 0, err
	}
	logf.FromContext(ctx).Info("Waiting for the external router to leave the former workload of Experiment",
		"experiment", exp.Name, "wait", drain)
	stopServing(exp)
	exp.Status.Phase = experimentalv1.PhasePending
	exp.Status.Message = "The workload is replaced once the external router had time to leave it"
	setCondition(&exp.Status, experimentalv1.ConditionTrafficRouted, metav1.ConditionFalse, reasonWorkloadNotReady,
		exp.Status.Message)
	return drain, nil
}

// withdrawBeforeReplacing undoes exp's split routing when old, its workload of
// the former type, still exists. The new workload has no ready pod yet, so the
// routing would send requests to a Service without pods. It is written again
// once a pod is ready.
func (r *ExperimentReconciler) withdrawBeforeReplacing(ctx context.Context, exp *experimentalv1.Experiment,
	old client.Object) error {
	if err := r.Get(ctx, client.ObjectKeyFromObject(exp), old); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !ownsObject(exp, old) {
		return nil
	}
	if err := r.withdrawTraffic(ctx, exp); err != nil {
		return fmt.Errorf("failed to remove split routing before replacing the workload: %w", err)
	}
	return nil
}

// deleteStatefulSet deletes the experiment's StatefulSet and the headless
// Service that names its pods.
func (r *ExperimentReconciler) deleteStatefulSet(ctx context.Context, exp *experimentalv1.Experiment) error {
	if err := r.deleteOwned(ctx, exp, &appsv1.StatefulSet{}, exp.Name); err != nil {
		return fmt.Errorf("failed to delete StatefulSet: %w", err)
	}
	if err := r.deleteOwned(ctx, exp, &corev1.Service{}, headlessNameFor(exp)); err != nil {
		return fmt.Errorf("failed to delete headless Service: %w", err)
	}
	return nil
}

// reconcileHeadlessService applies the Service that the StatefulSet's
// serviceName refers to, which gives each pod its DNS name. Pods are published
// before they are ready, so the members of a clustered application can find
// each other while they start.
func (r *ExperimentReconciler) reconcileHeadlessService(ctx context.Context, exp *experimentalv1.Experiment) error {
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      headlessNameFor(exp),
			Namespace: exp.Namespace,
			Labels:    ownedLabels(exp),
		},
		Spec: corev1.ServiceSpec{
			ClusterIP:                corev1.ClusterIPNone,
			PublishNotReadyAddresses: true,
			Selector:                 map[string]string{experimentNameLabelKey: exp.Name},
		},
	}
	if err := r.applyOwned(ctx, exp, service); err != nil {
		return fmt.Errorf("failed to apply headless Service: %w", err)
	}
	return nil
}

// baselineCandidates is how many baseline pods listBaselinePods reads to find
// one that is serving.
const baselineCandidates = 20

// listBaselinePods returns a baseline pod from the experiment's namespace that
// matches its baselineSelector. It returns nil when no selector is set.
// The reconcile needs only one pod (to validate the selector and to copy its
// template), so the list reads a few candidates instead of the whole
// baseline, and pickBaselinePod chooses among them.
func (r *ExperimentReconciler) listBaselinePods(ctx context.Context, exp *experimentalv1.Experiment) ([]corev1.Pod, error) {
	if len(exp.Spec.BaselineSelector) == 0 {
		return nil, nil
	}

	selector, err := baselineLabelSelector(exp)
	if err != nil {
		return nil, err
	}
	podList := &corev1.PodList{}
	if err := r.reader().List(ctx, podList, client.InNamespace(exp.Namespace), client.MatchingLabelsSelector{Selector: selector}, client.Limit(baselineCandidates)); err != nil {
		return nil, fmt.Errorf("failed to query baseline pods: %w", err)
	}
	return pickBaselinePod(podList.Items), nil
}

// pickBaselinePod returns the pod whose template the experiment copies, as a
// one-item slice, or nil when there is none. During a rollout the baseline
// holds terminating pods and pods of the old version, so a running, ready pod
// that is not being deleted comes first, then any pod not being deleted.
func pickBaselinePod(pods []corev1.Pod) []corev1.Pod {
	if len(pods) == 0 {
		return nil
	}
	best := -1
	for i := range pods {
		p := &pods[i]
		if p.DeletionTimestamp != nil {
			continue
		}
		if p.Status.Phase == corev1.PodRunning && podReady(p) {
			return pods[i : i+1]
		}
		if best < 0 {
			best = i
		}
	}
	if best < 0 {
		best = 0
	}
	return pods[best : best+1]
}

// podReady reports whether the pod's Ready condition is True.
func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// getPodTemplateFromBaseline returns the pod template of the first baseline pod
func (r *ExperimentReconciler) getPodTemplateFromBaseline(ctx context.Context, exp *experimentalv1.Experiment, pods []corev1.Pod) (*corev1.PodSpec, error) {
	if len(exp.Spec.BaselineSelector) == 0 {
		return nil, nil
	}

	if len(pods) == 0 {
		return nil, fmt.Errorf("no baseline pods found matching selector %v", exp.Spec.BaselineSelector)
	}

	baselinePod := &pods[0]
	log := logf.FromContext(ctx)
	log.Info("Using baseline pod template", "pod", baselinePod.Name, "selector", exp.Spec.BaselineSelector)

	podSpec := baselinePod.Spec.DeepCopy()
	sanitizeBaselinePodSpec(podSpec)
	if r.DropBaselineServiceAccount {
		dropServiceAccount(podSpec)
	}
	// The experiment runs its own image in the production template. Without an
	// explicit image the baseline image is kept: the derived default names an
	// image that the baseline application does not publish.
	if exp.Spec.Image != nil && len(podSpec.Containers) > 0 {
		main := mainContainer(baselinePod.Annotations, podSpec.Containers)
		podSpec.Containers[main].Image = *exp.Spec.Image
		log.V(1).Info("Applied experiment image to baseline template", "container", podSpec.Containers[main].Name, "image", *exp.Spec.Image)
	}
	return podSpec, nil
}

// podTemplate returns the pod template of the experiment's workload: a copy of
// the baseline pod's spec when baselineSelector is set, else a single container
// with the experiment's image. The keys of spec.config are mounted into its
// main container.
func (r *ExperimentReconciler) podTemplate(ctx context.Context, exp *experimentalv1.Experiment,
	baselinePods []corev1.Pod) (corev1.PodTemplateSpec, error) {
	template := corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: ownedLabels(exp)}}
	spec, err := r.getPodTemplateFromBaseline(ctx, exp, baselinePods)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to get baseline pod template")
		return template, err
	}
	if spec != nil {
		template.Spec = *spec
		// The annotation tells servicePort, and kubectl, which
		// container is the application, as on the baseline pod.
		if name := baselinePods[0].Annotations[defaultContainerAnnotation]; name != "" {
			template.Annotations = map[string]string{defaultContainerAnnotation: name}
		}
	} else {
		template.Spec.Containers = []corev1.Container{{
			Name:  labelValueExperiment,
			Image: r.experimentImage(exp),
			Ports: []corev1.ContainerPort{{Name: httpPortName, ContainerPort: defaultContainerPort}},
		}}
	}
	if len(exp.Spec.Config) > 0 {
		main := mainContainer(template.Annotations, template.Spec.Containers)
		mountConfig(&template.Spec, main, configMapNameFor(exp))
	}
	return template, nil
}

// replicasOf returns the number of pods the experiment asks for.
func replicasOf(exp *experimentalv1.Experiment) int32 {
	if exp.Spec.Replicas == nil {
		return 1
	}
	return *exp.Spec.Replicas
}

// reconcileDeployment creates or updates the experiment Deployment
func (r *ExperimentReconciler) reconcileDeployment(ctx context.Context, exp *experimentalv1.Experiment, baselinePods []corev1.Pod) error {
	template, err := r.podTemplate(ctx, exp, baselinePods)
	if err != nil {
		return err
	}
	replicas := replicasOf(exp)
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: exp.Name, Namespace: exp.Namespace, Labels: ownedLabels(exp)},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{experimentNameLabelKey: exp.Name}},
			Template: template,
		},
	}
	if err := r.applyOwned(ctx, exp, deployment); err != nil {
		return fmt.Errorf("failed to apply Deployment: %w", err)
	}
	logf.FromContext(ctx).Info("Deployment reconciled", "deployment", exp.Name, "replicas", replicas)
	return nil
}

// reconcileStatefulSet creates or updates the experiment StatefulSet
func (r *ExperimentReconciler) reconcileStatefulSet(ctx context.Context, exp *experimentalv1.Experiment, baselinePods []corev1.Pod) error {
	template, err := r.podTemplate(ctx, exp, baselinePods)
	if err != nil {
		return err
	}
	replicas := replicasOf(exp)
	statefulSet := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: exp.Name, Namespace: exp.Namespace, Labels: ownedLabels(exp)},
		Spec: appsv1.StatefulSetSpec{
			Replicas:    &replicas,
			ServiceName: headlessNameFor(exp),
			Selector:    &metav1.LabelSelector{MatchLabels: map[string]string{experimentNameLabelKey: exp.Name}},
			Template:    template,
		},
	}
	if err := r.applyOwned(ctx, exp, statefulSet); err != nil {
		return fmt.Errorf("failed to apply StatefulSet: %w", err)
	}
	logf.FromContext(ctx).Info("StatefulSet reconciled", "statefulset", exp.Name, "replicas", replicas)
	return nil
}

// stopServing records that the experiment gets no traffic any more. A share
// that was never recorded stays unset.
func stopServing(exp *experimentalv1.Experiment) {
	if exp.Status.TrafficServing != "" {
		exp.Status.TrafficServing = "0%"
	}
}

// cleanupResources removes all resources associated with the experiment.
// Objects that do not belong to it are left alone.
func (r *ExperimentReconciler) cleanupResources(ctx context.Context, exp *experimentalv1.Experiment) error {
	log := logf.FromContext(ctx)
	r.applied.forget(client.ObjectKeyFromObject(exp))

	// The routing goes first. While it is in place the data plane sends the
	// experiment's share of requests here, so pods deleted before it would
	// fail them, for as long as removing the routing keeps failing.
	if err := r.withdrawTraffic(ctx, exp); err != nil {
		log.Error(err, "Failed to delete split routing")
		return err
	}
	stopServing(exp)
	// The pods go below, and nothing counts them again while the experiment
	// is stopped, so a count kept here would report pods that are gone.
	exp.Status.PodsReady = ""

	// Both workload kinds are deleted, since workloadType can change in the
	// same update that disables the experiment.
	if err := r.deleteOwned(ctx, exp, &appsv1.Deployment{}, exp.Name); err != nil {
		log.Error(err, "Failed to delete Deployment", "deployment", exp.Name)
		return err
	}
	if err := r.deleteStatefulSet(ctx, exp); err != nil {
		log.Error(err, "Failed to delete StatefulSet", "statefulset", exp.Name)
		return err
	}
	if err := r.deleteOwned(ctx, exp, &corev1.ConfigMap{}, configMapNameFor(exp)); err != nil {
		log.Error(err, "Failed to delete ConfigMap", "configmap", configMapNameFor(exp))
		return err
	}

	if err := r.deleteOwned(ctx, exp, &corev1.Service{}, serviceNameFor(exp)); err != nil {
		log.Error(err, "Failed to delete Service", "service", serviceNameFor(exp))
		return err
	}
	if err := r.deleteLegacyObjects(ctx, exp); err != nil {
		log.Error(err, "Failed to delete objects with legacy names")
		return err
	}

	log.V(1).Info("Cleaned up resources for experiment", "experiment", exp.Name)
	return nil
}

// deleteLegacyObjects removes the ConfigMap, canary Ingress and Service that
// earlier releases created under the doubled prefix. It deletes an object only
// when this experiment controls it, so an unrelated object with a matching name
// is left alone. The objects are owned, so they are read from the cache, and a
// pass with nothing to remove makes no API calls.
func (r *ExperimentReconciler) deleteLegacyObjects(ctx context.Context, exp *experimentalv1.Experiment) error {
	log := logf.FromContext(ctx)
	legacy := []struct {
		kind string
		obj  client.Object
	}{
		{"ConfigMap", &corev1.ConfigMap{}},
		{"Ingress", &networkingv1.Ingress{}},
		{"Service", &corev1.Service{}},
	}
	names := []string{configMapNameFor(exp), ingressNameFor(exp), serviceNameFor(exp)}
	for i, item := range legacy {
		key := types.NamespacedName{Name: legacyNamePrefix + names[i], Namespace: exp.Namespace}
		if err := r.Get(ctx, key, item.obj); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return err
		}
		if !metav1.IsControlledBy(item.obj, exp) {
			continue
		}
		if err := r.Delete(ctx, item.obj); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		log.Info("Deleted "+item.kind+" with the legacy name", "name", key.Name)
	}
	return nil
}

// reconcileTraffic handles traffic routing based on the traffic mode
func (r *ExperimentReconciler) reconcileTraffic(ctx context.Context, exp *experimentalv1.Experiment, traffic experimentalv1.TrafficMode) error {
	log := logf.FromContext(ctx)

	switch traffic {
	case experimentalv1.TrafficModeNone:
		log.V(1).Info("Traffic mode: none (experiment pods isolated)", "experiment", exp.Name)
		exp.Status.TrafficServing = "0%"
		return nil

	case experimentalv1.TrafficModeSplit:
		log.Info("Traffic mode: split (manual canary)", "experiment", exp.Name)
		if err := r.reconcileSplitMode(ctx, exp); err != nil {
			return fmt.Errorf("failed to reconcile split mode: %w", err)
		}
		trafficPercent := experimentalv1.DefaultTrafficPercent
		if exp.Spec.TrafficPercent != nil {
			trafficPercent = *exp.Spec.TrafficPercent
		}
		exp.Status.TrafficServing = fmt.Sprintf("%d%%", trafficPercent)
		return nil

	default:
		return fmt.Errorf("unknown traffic mode: %s", traffic)
	}
}

// reconcileSplitMode creates the experiment Service and hands the weighted
// routing for its host to the configured traffic router
func (r *ExperimentReconciler) reconcileSplitMode(ctx context.Context, exp *experimentalv1.Experiment) error {
	log := logf.FromContext(ctx)

	// Refuse fields the backend cannot honor before changing anything, so the
	// same file never silently means something else on this cluster. Admission
	// rejects them too, when the webhook is installed.
	router := r.routerFor(exp)
	if msgs := experimentalv1.UnsupportedSplitFields(&exp.Spec, router.Name()); len(msgs) > 0 {
		return configErrorf("%s", strings.Join(msgs, "; "))
	}

	// The external router applies the Service itself, with the share on it. For
	// any other, the apply also removes a share left from an earlier spec.
	if router.Name() != TrafficBackendExternal {
		if err := r.checkRouterConflict(ctx, exp); err != nil {
			return err
		}
		service := experimentService(exp, intstr.FromInt32(r.servicePort(ctx, exp)))
		if err := r.applyOwned(ctx, exp, service); err != nil {
			return fmt.Errorf("failed to apply Service: %w", err)
		}
		log.Info("Service reconciled", "service", service.Name)
	}

	if err := router.ReconcileSplit(ctx, exp); err != nil {
		return fmt.Errorf("%s backend: %w", router.Name(), err)
	}
	return nil
}

// validateBaselineSelector checks that baselineSelector matches at least one
// pod and returns the matching pods, so the caller can reuse them without a
// second list.
func (r *ExperimentReconciler) validateBaselineSelector(ctx context.Context, exp *experimentalv1.Experiment) ([]corev1.Pod, error) {
	log := logf.FromContext(ctx)

	// If no baselineSelector is specified, validation passes (selector is
	// optional)
	if len(exp.Spec.BaselineSelector) == 0 {
		return nil, nil
	}

	pods, err := r.listBaselinePods(ctx, exp)
	if err != nil {
		return nil, err
	}

	if len(pods) == 0 {
		log.Info("No baseline pods found", "experiment", exp.Name, "selector", exp.Spec.BaselineSelector)
		return nil, fmt.Errorf("%w: %v", errNoBaselinePods, exp.Spec.BaselineSelector)
	}

	log.V(1).Info("Baseline selector validation passed", "experiment", exp.Name, "pod", pods[0].Name)
	return pods, nil
}

// validateClusterTargeting returns errNotTargeted when targetClusters does not
// list this cluster. Any other error means that the cluster's name could not be
// read, which says nothing about the experiment.
func (r *ExperimentReconciler) validateClusterTargeting(ctx context.Context, exp *experimentalv1.Experiment) error {
	if len(exp.Spec.TargetClusters) == 0 {
		return nil
	}

	clusterName, err := clusterNameOf(ctx, r.reader())
	if err != nil {
		return err
	}
	if !isTargetCluster(clusterName, exp.Spec.TargetClusters) {
		return fmt.Errorf("%w '%s'; targeted clusters: %v", errNotTargeted, clusterName, exp.Spec.TargetClusters)
	}
	return nil
}

// isExperimentReady checks if the conditions that Ready depends on are met. Pod
// health, the other prerequisite, is checked by podHealth.
func (r *ExperimentReconciler) isExperimentReady(exp *experimentalv1.Experiment) bool {
	// Check if all required conditions are true
	for _, cond := range exp.Status.Conditions {
		if cond.Type == experimentalv1.ConditionSpecValid && cond.Status != metav1.ConditionTrue {
			return false
		}
		if cond.Type == experimentalv1.ConditionResourcesCreated && cond.Status != metav1.ConditionTrue {
			return false
		}
		if cond.Type == experimentalv1.ConditionTrafficRouted && cond.Status != metav1.ConditionTrue {
			return false
		}
	}
	return true
}

// SetupWithManager sets up the controller with the Manager. Under the gateway
// backend it also watches HTTPRoutes, which it does not own, so a route that
// appears for a waiting experiment's host, or a revert of an experiment's
// weights by another writer, triggers a reconcile. Under nginx nothing refers to
// HTTPRoute, so a cluster without the Gateway API CRDs never watches it.
//
// It also adds a run of sweepOtherBackend at startup, and keeps the controller
// at one worker: checkHostBudget compares Experiments, which is safe only while
// no two of them are reconciled at once.
func (r *ExperimentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.Add(manager.RunnableFunc(r.runSweep)); err != nil {
		return err
	}
	// A deletion of an experiment that holds routingFinalizer sets its
	// deletion timestamp, which must reach finalize whether or not the
	// generation changes with it.
	deleting := predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		return !e.ObjectNew.GetDeletionTimestamp().IsZero()
	}}
	b := ctrl.NewControllerManagedBy(mgr).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1, RateLimiter: newRetryLimiter()}).
		For(&experimentalv1.Experiment{}, builder.WithPredicates(
			predicate.Or[client.Object](predicate.GenerationChangedPredicate{}, deleting, stopChanged))).
		Watches(&experimentalv1.Experiment{}, handler.EnqueueRequestsFromMapFunc(r.experimentsForHost),
			builder.WithPredicates(hostClaimChanged)).
		Owns(&appsv1.Deployment{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&corev1.Service{}).
		Owns(&networkingv1.Ingress{})
	if r.TrafficBackend == TrafficBackendGateway {
		b = b.Watches(&gatewayv1.HTTPRoute{}, handler.EnqueueRequestsFromMapFunc(r.experimentsForRoute))
		// A parent Gateway that stops being Programmed holds its accepted
		// routes back, so its status changes reconcile the experiments. A
		// cluster without the Gateway kind keeps the route watch only.
		served, err := gatewayKindServed(mgr)
		if err != nil {
			return err
		}
		if served {
			b = b.Watches(&gatewayv1.Gateway{}, handler.EnqueueRequestsFromMapFunc(r.experimentsForGateway))
		}
	}
	if r.TrafficBackend != TrafficBackendGateway {
		for _, obj := range splitterKinds() {
			b = b.Watches(obj, handler.EnqueueRequestsFromMapFunc(experimentsForSplitter))
		}
	}
	return b.Named(labelValueExperiment).Complete(r)
}

// gatewayKindServed reports whether the cluster serves the Gateway kind. A
// missing kind is not an error: the manager then watches no Gateways.
func gatewayKindServed(mgr ctrl.Manager) (bool, error) {
	gk := schema.GroupKind{Group: gatewayv1.GroupName, Kind: "Gateway"}
	_, err := mgr.GetRESTMapper().RESTMapping(gk, gatewayv1.GroupVersion.Version)
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to map %s: %w", gk, err)
	}
	return true, nil
}

// experimentsForGateway maps a Gateway to the experiments whose production
// route names it as a parent, so a change to its status reconciles them.
func (r *ExperimentReconciler) experimentsForGateway(ctx context.Context, obj client.Object) []reconcile.Request {
	gw, ok := obj.(*gatewayv1.Gateway)
	if !ok {
		return nil
	}
	routes := &gatewayv1.HTTPRouteList{}
	if err := r.List(ctx, routes); err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list HTTPRoutes for Gateway", "gateway", gw.Name)
		return nil
	}
	var requests []reconcile.Request
	for i := range routes.Items {
		if routeParentsGateway(&routes.Items[i], gw) {
			requests = append(requests, r.experimentsForRoute(ctx, &routes.Items[i])...)
		}
	}
	return requests
}

// routeParentsGateway reports whether route names gw in its parentRefs. A
// parentRef without a namespace names a Gateway in the route's namespace.
func routeParentsGateway(route *gatewayv1.HTTPRoute, gw *gatewayv1.Gateway) bool {
	for _, ref := range route.Spec.ParentRefs {
		namespace := route.Namespace
		if ref.Namespace != nil {
			namespace = string(*ref.Namespace)
		}
		if string(ref.Name) == gw.Name && namespace == gw.Namespace {
			return true
		}
	}
	return false
}

// experimentsForRoute maps an HTTPRoute to the experiments it concerns: those
// its split record names, and the split experiments in its namespace whose host
// it lists.
func (r *ExperimentReconciler) experimentsForRoute(ctx context.Context, obj client.Object) []reconcile.Request {
	route, ok := obj.(*gatewayv1.HTTPRoute)
	if !ok {
		return nil
	}
	names := map[string]bool{}
	for _, name := range readSplitRecord(route).experiments() {
		names[name] = true
	}
	experiments := &experimentalv1.ExperimentList{}
	if err := r.List(ctx, experiments, client.InNamespace(route.Namespace)); err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list Experiments for HTTPRoute", "httproute", route.Name)
	} else {
		for _, exp := range experiments.Items {
			if exp.Spec.Traffic == experimentalv1.TrafficModeSplit && exp.Spec.Host != nil &&
				routeServesHost(route, *exp.Spec.Host) {
				names[exp.Name] = true
			}
		}
	}
	requests := make([]reconcile.Request, 0, len(names))
	for _, name := range slices.Sorted(maps.Keys(names)) {
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: name, Namespace: route.Namespace},
		})
	}
	return requests
}
