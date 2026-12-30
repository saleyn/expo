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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	experimentalv1 "github.com/saleyn/expo/api/v1"
)

const (
	// labelSplitHost marks the objects of a host's splitter, and holds the
	// hash of the host. They have no owner, since several experiments share
	// them, so the label is what the controller finds and checks them by.
	labelSplitHost = "expo.aleynikov.org/split-host"
	// annotationSplitHost holds the host itself, and annotationSplitMembers
	// the names of the experiments that the splitter divides its traffic
	// among, separated by commas. An experiment whose spec names another
	// host by now is still found here.
	annotationSplitHost    = "expo.aleynikov.org/split-host"
	annotationSplitMembers = "expo.aleynikov.org/split-members"
	// annotationSplitterConfig holds the hash of the splitter's nginx
	// configuration on its pod template, so a changed configuration rolls
	// the pods. A ConfigMap mounted as a file does not reach running pods.
	annotationSplitterConfig = "expo.aleynikov.org/splitter-config"

	splitterImage     = "nginx:stable-alpine"
	splitterConfigKey = "nginx.conf"
	splitterPort      = 8080
	// The health check has a port of its own, so its path hides none of the
	// application's.
	splitterHealthPort = 8081
	// nginxUserID is the nginx user of the splitter's image.
	nginxUserID = 101
)

// splitterNameFor names the objects of the splitter for host.
func splitterNameFor(host string) string {
	return "expo-split-" + hostHash(host)
}

func hostHash(host string) string {
	sum := sha256.Sum256([]byte(host))
	return hex.EncodeToString(sum[:])[:10]
}

// splitterPodLabels are the labels of the splitter's pods. They leave out the
// experiment label, which dashboards and queries select experiment pods by.
func splitterPodLabels(host string) map[string]string {
	return map[string]string{
		labelAppName:   "expo-splitter",
		labelManagedBy: labelValueExpo,
		labelSplitHost: hostHash(host),
	}
}

// splitterMeta is the metadata of the splitter's objects. The experiment label
// puts them in the controller's cache, so their changes are watched.
func splitterMeta(namespace, host string, group []splitBackend) metav1.ObjectMeta {
	labels := splitterPodLabels(host)
	labels[experimentLabelKey] = labelValueTrue
	names := make([]string, len(group))
	for i, b := range group {
		names[i] = b.exp.Name
	}
	return metav1.ObjectMeta{
		Name: splitterNameFor(host), Namespace: namespace, Labels: labels,
		Annotations: map[string]string{
			annotationSplitHost:    host,
			annotationSplitMembers: strings.Join(names, ","),
		},
	}
}

// splitterMembers returns the names of the experiments on a splitter.
func splitterMembers(obj client.Object) []string {
	members := obj.GetAnnotations()[annotationSplitMembers]
	if members == "" {
		return nil
	}
	return strings.Split(members, ",")
}

// experimentsForSplitter maps an object of a splitter to the experiments on it.
// The splitter has no owner, so this is what makes them follow its pods and
// repair it. A deleted experiment that is still listed is reconciled too, which
// takes it off.
func experimentsForSplitter(_ context.Context, obj client.Object) []reconcile.Request {
	if obj.GetLabels()[labelSplitHost] == "" {
		return nil
	}
	var requests []reconcile.Request
	for _, name := range splitterMembers(obj) {
		requests = append(requests, reconcile.Request{
			NamespacedName: types.NamespacedName{Name: name, Namespace: obj.GetNamespace()},
		})
	}
	return requests
}

// splitBackend is one experiment on a shared host: its share of the host's
// traffic, the rule that selects requests for it, and its Service's address.
type splitBackend struct {
	hostShare
	match   *experimentalv1.TrafficMatch
	address string
}

// nginxQuote returns s as a quoted string of an nginx configuration.
func nginxQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// splitterConfig returns the nginx configuration that divides a host's canary
// traffic among backends in proportion to their shares. ingress-nginx already
// sends only the sum of the shares to the splitter, so each backend's part here
// is its share of that sum. The last one takes the rest, which keeps the parts
// adding up to all of it.
//
// ingress-nginx also sends every request that a match rule selects, so the rule
// is checked again here, and those requests go to its experiment. The others
// follow the shares.
//
// Each upstream has the other experiments as backups. While the pods roll to a
// configuration without an experiment that has left, its Service may be gone,
// and a request that cannot connect to it goes to another one.
func splitterConfig(backends []splitBackend) string {
	var weighted []int
	var total int32
	for i, b := range backends {
		if b.share > 0 {
			weighted = append(weighted, i)
			total += b.share
		}
	}

	var c strings.Builder
	c.WriteString(`worker_processes 2;
pid /tmp/nginx.pid;
error_log /dev/stderr warn;
events { worker_connections 4096; }
http {
  access_log off;
  server_tokens off;
  client_body_temp_path /tmp/client_body;
  proxy_temp_path /tmp/proxy;
  fastcgi_temp_path /tmp/fastcgi;
  uwsgi_temp_path /tmp/uwsgi;
  scgi_temp_path /tmp/scgi;
  client_max_body_size 0;
  large_client_header_buffers 4 32k;
  underscores_in_headers on;
  ignore_invalid_headers off;
  map $http_upgrade $connection_upgrade { default upgrade; "" ""; }
`)
	for i, b := range backends {
		fmt.Fprintf(&c, "  upstream expo_%d {\n    server %s:%d;\n", i, b.address, experimentServicePort)
		for j, other := range backends {
			if j != i {
				fmt.Fprintf(&c, "    server %s:%d backup;\n", other.address, experimentServicePort)
			}
		}
		c.WriteString("  }\n")
	}

	target := "expo_0"
	if len(weighted) > 0 {
		c.WriteString("  split_clients $request_id $expo_weighted {\n")
		last := len(weighted) - 1
		for _, i := range weighted[:last] {
			fmt.Fprintf(&c, "    %.2f%% expo_%d;\n", float64(backends[i].share)*100/float64(total), i)
		}
		fmt.Fprintf(&c, "    * expo_%d;\n  }\n", weighted[last])
		target = "$expo_weighted"
	}
	for i, b := range backends {
		if b.match == nil {
			continue
		}
		if h := b.match.Header; h != nil {
			// A pattern, because nginx compares plain map values without
			// regard to case and ingress-nginx compares them exactly.
			name := strings.ReplaceAll(strings.ToLower(h.Name), "-", "_")
			fmt.Fprintf(&c, "  map $http_%s $expo_by_header { default %s; %s expo_%d; }\n",
				name, target, nginxQuote("~^"+regexp.QuoteMeta(h.Value)+"$"), i)
			target = "$expo_by_header"
		}
		if b.match.Cookie != nil {
			fmt.Fprintf(&c, "  map $http_cookie $expo_by_cookie { default %s; %s expo_%d; }\n",
				target, nginxQuote(`~(^|;\s*)`+regexp.QuoteMeta(*b.match.Cookie)+`=always\s*(;|$)`), i)
			target = "$expo_by_cookie"
		}
	}

	// The read timeout is long because ingress-nginx, in front, has its own,
	// which the platform may have set per host.
	fmt.Fprintf(&c, `  server {
    listen %d;
    location / {
      proxy_pass http://%s;
      proxy_http_version 1.1;
      proxy_set_header Host $http_host;
      proxy_set_header Upgrade $http_upgrade;
      proxy_set_header Connection $connection_upgrade;
      proxy_connect_timeout 1s;
      proxy_read_timeout 1h;
      proxy_send_timeout 1h;
      proxy_buffering off;
      proxy_request_buffering off;
    }
  }
  server {
    listen %d;
    location / { return 200; }
  }
}
`, splitterPort, target, splitterHealthPort)
	return c.String()
}

// sharedBackends returns the experiments that share host, among which its canary
// traffic is divided: exp when it is not nil, and the members that hold a share
// and can serve it. An experiment with a share of 0 and no match gets no
// requests, so it is left out.
//
// A canary Ingress holds one match rule, so one experiment on a host can have
// one. A member's match counts once its own pass has accepted it, and exp is
// refused when another has one already.
func (n *nginxRouter) sharedBackends(ctx context.Context, namespace, host string,
	members []*experimentalv1.Experiment, exp *experimentalv1.Experiment) ([]splitBackend, error) {
	members = slices.DeleteFunc(slices.Clone(members), func(m *experimentalv1.Experiment) bool {
		return !holdsShare(m) || !n.r.podsServe(ctx, m)
	})
	limit, err := n.hostLimit(ctx, namespace, host)
	if err != nil {
		return nil, err
	}
	var backends []splitBackend
	var matched string
	for _, s := range hostShares(members, exp, limit.percent) {
		b := splitBackend{hostShare: s}
		if s.exp == exp || s.exp.Status.ObservedGeneration == s.exp.Generation {
			b.match = s.exp.Spec.Match
		}
		if b.match != nil {
			if exp != nil && exp.Spec.Match != nil && matched != "" {
				other := matched
				if other == exp.Name {
					other = s.exp.Name
				}
				return nil, configErrorf("experiment %s already sets match on host %s; "+
					"the nginx backend supports it for one experiment per host", other, host)
			}
			matched = s.exp.Name
		}
		if b.share == 0 && b.match == nil {
			continue
		}

		svc := &corev1.Service{}
		key := types.NamespacedName{Name: serviceNameFor(s.exp), Namespace: s.exp.Namespace}
		if err := n.r.reader().Get(ctx, key, svc); err != nil {
			if apierrors.IsNotFound(err) && s.exp != exp {
				continue // Its own pass creates the Service again.
			}
			return nil, fmt.Errorf("failed to read Service %s: %w", key.Name, err)
		}
		b.address = svc.Spec.ClusterIP
		if strings.Contains(b.address, ":") {
			b.address = "[" + b.address + "]"
		}
		backends = append(backends, b)
	}
	return backends, nil
}

// reconcileHost writes the canary routing of host for backends. One of them is
// routed by a canary Ingress of its own. Several are routed by one canary
// Ingress to the splitter, since ingress-nginx sends canary traffic to only one
// canary per host, and its admission webhook rejects a second one. So the canary
// that goes is always deleted before the one that replaces it is written.
//
// While no pod of the splitter is ready, the canary Ingress would send the
// traffic to nothing, so one experiment is routed directly: one that has traffic
// already, else the oldest. The others wait. direct is the experiment that has
// the canary Ingress of its own, or nil.
//
// While the splitter rolls out a new configuration, its old pods divide what
// they get among the experiments that they know. More traffic would then give
// those more than their shares, so the weight of the canary Ingress can fall but
// not rise until no old pod is left, which rolling reports.
func (n *nginxRouter) reconcileHost(ctx context.Context, namespace, host string,
	backends []splitBackend) (direct *experimentalv1.Experiment, rolling bool, err error) {
	switch len(backends) {
	case 0:
		if err := n.deleteShared(ctx, namespace, host); err != nil {
			return nil, false, err
		}
		return nil, false, n.removeCanaries(ctx, namespace, host, nil)
	case 1:
		if err := n.deleteShared(ctx, namespace, host); err != nil {
			return nil, false, err
		}
		b := backends[0]
		if err := n.removeCanaries(ctx, namespace, host, b.exp); err != nil {
			return nil, false, err
		}
		return b.exp, false, n.applyCanary(ctx, b.exp, b.match, b.share)
	}

	for _, b := range backends {
		if b.address == "" || b.address == corev1.ClusterIPNone {
			return nil, false, configErrorf("Service %s has no cluster IP for the splitter to send to", serviceNameFor(b.exp))
		}
	}
	ready, rolling, err := n.applySplitter(ctx, namespace, host, backends)
	if err != nil {
		return nil, false, err
	}
	weight := totalShare(backends)
	if ready && rolling {
		current, exists, err := n.sharedWeight(ctx, namespace, host)
		if err != nil {
			return nil, false, err
		}
		// Without a shared canary yet, none is made for the old pods.
		ready, weight = exists, min(weight, current)
	}
	var holder splitBackend
	if !ready {
		holder = slices.MinFunc(backends, func(a, b splitBackend) int {
			aServes, bServes := routed(a.exp), routed(b.exp)
			if aServes != bServes {
				if aServes {
					return -1
				}
				return 1
			}
			if holdsHostOver(a.exp, b.exp) {
				return -1
			}
			return 1
		})
		if err := n.deleteSharedObject(ctx, namespace, host, &networkingv1.Ingress{}); err != nil {
			return nil, false, err
		}
	}
	if err := n.removeCanaries(ctx, namespace, host, holder.exp); err != nil {
		return nil, false, err
	}
	if !ready {
		return holder.exp, rolling, n.applyCanary(ctx, holder.exp, holder.match, holder.share)
	}
	return nil, rolling, n.applySharedCanary(ctx, namespace, host, backends, weight)
}

// totalShare returns the sum of the shares of backends.
func totalShare(backends []splitBackend) int32 {
	var total int32
	for _, b := range backends {
		total += b.share
	}
	return total
}

// sharedWeight returns the weight of host's shared canary Ingress, and whether
// there is one. It is read live, since the cache may lag the last pass.
func (n *nginxRouter) sharedWeight(ctx context.Context, namespace, host string) (int32, bool, error) {
	ing := &networkingv1.Ingress{}
	key := types.NamespacedName{Name: splitterNameFor(host), Namespace: namespace}
	if err := n.r.reader().Get(ctx, key, ing); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("failed to read Ingress %s: %w", key.Name, err)
	}
	weight, err := strconv.ParseInt(ing.Annotations[annotationCanaryWeight], 10, 32)
	if err != nil {
		weight = 0 // Someone else changed it; the next rise restores it.
	}
	return int32(weight), true, nil
}

// removeCanaries deletes the canary Ingresses that experiments have of their own
// for host, except that of keep, which can be nil. It goes by the Ingresses and
// not by the experiments on the host, since one that has just stopped or lost its
// pods may still have its canary when another one is reconciled first. A canary
// of synced mode has no Experiment as its owner, so it is left alone.
func (n *nginxRouter) removeCanaries(ctx context.Context, namespace, host string, keep *experimentalv1.Experiment) error {
	list := &networkingv1.IngressList{}
	if err := n.r.List(ctx, list, client.InNamespace(namespace),
		client.MatchingLabels{experimentLabelKey: labelValueTrue}); err != nil {
		return fmt.Errorf("failed to list canary Ingresses: %w", err)
	}
	for i := range list.Items {
		ing := &list.Items[i]
		owner, ok := canaryOwner(ing)
		if !ok || (keep != nil && owner == keep.Name) ||
			len(ing.Spec.Rules) != 1 || ing.Spec.Rules[0].Host != host {
			continue
		}
		if err := n.r.Delete(ctx, ing); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("failed to delete Ingress %s: %w", ing.Name, err)
		}
		// See deleteCanary.
		n.r.applied.forget(types.NamespacedName{Name: owner, Namespace: namespace})
	}
	return nil
}

// routed reports whether exp's last pass put its routing in place.
func routed(exp *experimentalv1.Experiment) bool {
	return meta.IsStatusConditionTrue(exp.Status.Conditions, experimentalv1.ConditionTrafficRouted)
}

// leaveShared takes exp off the splitters that list it, except that of
// keepHost, and leaves each to the experiments that remain. They come from the
// splitters and not from exp, whose spec may name another host by now, or which
// may be deleted.
func (n *nginxRouter) leaveShared(ctx context.Context, exp *experimentalv1.Experiment, keepHost string) error {
	list := &appsv1.DeploymentList{}
	if err := n.r.List(ctx, list, client.InNamespace(exp.Namespace), client.HasLabels{labelSplitHost}); err != nil {
		return fmt.Errorf("failed to list splitters: %w", err)
	}
	for i := range list.Items {
		splitter := &list.Items[i]
		host := splitter.Annotations[annotationSplitHost]
		if host == keepHost || !isSplitterObject(host, splitter) ||
			!slices.Contains(splitterMembers(splitter), exp.Name) {
			continue
		}
		// The members of a host are those that share it with an experiment.
		// This one stands for exp on the host it leaves.
		leaving := &experimentalv1.Experiment{
			ObjectMeta: metav1.ObjectMeta{Name: exp.Name, Namespace: exp.Namespace},
			Spec:       experimentalv1.ExperimentSpec{Traffic: experimentalv1.TrafficModeSplit, Host: &host},
		}
		members, err := n.r.hostMembers(ctx, leaving)
		if err != nil {
			return err
		}
		members = clusterMembers(members)
		backends, err := n.sharedBackends(ctx, exp.Namespace, host, members, nil)
		if err != nil {
			return err
		}
		_, _, err = n.reconcileHost(ctx, exp.Namespace, host, backends)
		// A configuration error is that of the experiments that remain, and
		// their own passes report it. It must not keep exp from leaving.
		if _, ok := errors.AsType[*trafficConfigError](err); err != nil && !ok {
			return err
		}
		logf.FromContext(ctx).Info("Removed Experiment from the splitter of a host",
			"experiment", exp.Name, "host", host, "remaining", len(backends))
	}
	return nil
}

// applySplitter applies the splitter's ConfigMap, Service and Deployment, and
// reports whether a pod of it is ready, and whether pods with an earlier
// configuration may still be running.
func (n *nginxRouter) applySplitter(ctx context.Context, namespace, host string,
	backends []splitBackend) (ready, rolling bool, err error) {
	config := splitterConfig(backends)
	objectMeta := splitterMeta(namespace, host, backends)
	for _, obj := range []client.Object{
		&corev1.ConfigMap{ObjectMeta: *objectMeta.DeepCopy(), Data: map[string]string{splitterConfigKey: config}},
		&corev1.Service{ObjectMeta: *objectMeta.DeepCopy(), Spec: corev1.ServiceSpec{
			Selector: map[string]string{labelSplitHost: hostHash(host)},
			Ports: []corev1.ServicePort{{
				Port: experimentServicePort, TargetPort: intstr.FromInt32(splitterPort), Protocol: corev1.ProtocolTCP,
			}},
		}},
		splitterDeployment(objectMeta, host, config),
	} {
		if err := n.applySharedObject(ctx, host, obj); err != nil {
			return false, false, err
		}
	}

	current := &appsv1.Deployment{}
	key := types.NamespacedName{Name: objectMeta.Name, Namespace: namespace}
	if err := n.r.reader().Get(ctx, key, current); err != nil {
		return false, false, fmt.Errorf("failed to read Deployment %s: %w", key.Name, err)
	}
	rolling = current.Status.ObservedGeneration < current.Generation ||
		current.Status.UpdatedReplicas < current.Status.Replicas
	return current.Status.ReadyReplicas > 0, rolling, nil
}

// splitterDeployment returns the splitter's Deployment. It runs nginx itself
// and not the image's entry point, which edits files under /etc, so the root
// file system can be read-only.
func splitterDeployment(objectMeta metav1.ObjectMeta, host, config string) *appsv1.Deployment {
	sum := sha256.Sum256([]byte(config))
	selector := &metav1.LabelSelector{MatchLabels: map[string]string{labelSplitHost: hostHash(host)}}
	return &appsv1.Deployment{
		ObjectMeta: objectMeta,
		Spec: appsv1.DeploymentSpec{
			Replicas: new(int32(2)),
			Selector: selector,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      splitterPodLabels(host),
					Annotations: map[string]string{annotationSplitterConfig: hex.EncodeToString(sum[:])},
				},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: new(false),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   new(true),
						RunAsUser:      new(int64(nginxUserID)),
						RunAsGroup:     new(int64(nginxUserID)),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					TopologySpreadConstraints: []corev1.TopologySpreadConstraint{{
						MaxSkew: 1, TopologyKey: corev1.LabelHostname,
						WhenUnsatisfiable: corev1.ScheduleAnyway, LabelSelector: selector,
					}},
					Containers: []corev1.Container{{
						Name:    "splitter",
						Image:   splitterImage,
						Command: []string{"nginx", "-e", "/dev/stderr", "-c", "/etc/expo/" + splitterConfigKey, "-g", "daemon off;"},
						Ports: []corev1.ContainerPort{
							{Name: "http", ContainerPort: splitterPort, Protocol: corev1.ProtocolTCP},
							{Name: "health", ContainerPort: splitterHealthPort, Protocol: corev1.ProtocolTCP},
						},
						Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("10m"),
							corev1.ResourceMemory: resource.MustParse("32Mi"),
						}},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: new(false),
							ReadOnlyRootFilesystem:   new(true),
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
						ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{
							HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(splitterHealthPort)},
						}},
						// ingress-nginx learns with a delay that a pod goes.
						Lifecycle: &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{
							Exec: &corev1.ExecAction{Command: []string{"sleep", "5"}},
						}},
						VolumeMounts: []corev1.VolumeMount{
							{Name: "config", MountPath: "/etc/expo", ReadOnly: true},
							{Name: "tmp", MountPath: "/tmp"},
						},
					}},
					Volumes: []corev1.Volume{
						{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: objectMeta.Name},
						}}},
						{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					},
				},
			},
		},
	}
}

// applySharedCanary applies the one canary Ingress of a shared host. It sends
// weight percent of the requests to the splitter, and those that a match selects.
func (n *nginxRouter) applySharedCanary(ctx context.Context, namespace, host string,
	backends []splitBackend, weight int32) error {
	var match *experimentalv1.TrafficMatch
	for _, b := range backends {
		if b.match != nil {
			match = b.match
		}
	}
	ingress, served, err := n.canaryIngress(ctx, namespace, host, splitterNameFor(host), canaryAnnotations(match, weight))
	if err != nil {
		return err
	}
	routing := ingress.Annotations
	ingress.ObjectMeta = splitterMeta(namespace, host, backends)
	maps.Copy(ingress.Annotations, routing)
	if err := n.applySharedObject(ctx, host, ingress); err != nil {
		return err
	}
	if !served {
		return noMatchingIngress(host)
	}
	logf.FromContext(ctx).Info("Shared canary Ingress reconciled", "ingress", ingress.Name, "host", host,
		"experiments", len(backends), "weight", weight)
	return nil
}

// applySharedObject applies an object of host's splitter. It refuses to take
// over an object of the same name that is not the splitter's.
func (n *nginxRouter) applySharedObject(ctx context.Context, host string, obj client.Object) error {
	gvks, _, err := n.r.Scheme.ObjectKinds(obj)
	if err != nil {
		return fmt.Errorf("failed to resolve object kind: %w", err)
	}
	obj.GetObjectKind().SetGroupVersionKind(gvks[0])

	current, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("%T is not an API object", obj)
	}
	err = n.r.reader().Get(ctx, client.ObjectKeyFromObject(obj), current)
	switch {
	case apierrors.IsNotFound(err):
	case err != nil:
		return fmt.Errorf("failed to read %s %s: %w", gvks[0].Kind, obj.GetName(), err)
	case !isSplitterObject(host, current):
		return fmt.Errorf("%s %s exists and is not the splitter of host %s", gvks[0].Kind, obj.GetName(), host)
	}

	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return fmt.Errorf("failed to convert %s for apply: %w", gvks[0].Kind, err)
	}
	u := &unstructured.Unstructured{Object: content}
	unstructured.RemoveNestedField(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")
	if err := n.r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u),
		client.FieldOwner(fieldOwner), client.ForceOwnership); err != nil {
		return fmt.Errorf("failed to apply %s %s: %w", gvks[0].Kind, obj.GetName(), err)
	}
	return nil
}

func isSplitterObject(host string, obj client.Object) bool {
	labels := obj.GetLabels()
	return labels[labelManagedBy] == labelValueExpo && labels[labelSplitHost] == hostHash(host)
}

// splitterKinds returns an empty object of each kind a splitter consists of, the
// canary Ingress first.
func splitterKinds() []client.Object {
	return []client.Object{&networkingv1.Ingress{}, &appsv1.Deployment{}, &corev1.Service{}, &corev1.ConfigMap{}}
}

// deleteShared deletes the canary Ingress and the splitter of host, the Ingress
// first, so traffic stops before its backend goes.
func (n *nginxRouter) deleteShared(ctx context.Context, namespace, host string) error {
	for _, obj := range splitterKinds() {
		if err := n.deleteSharedObject(ctx, namespace, host, obj); err != nil {
			return err
		}
	}
	return nil
}

// deleteSharedObject deletes the object of obj's kind of host's splitter. It is
// looked up in the cache, so a host without a splitter costs no API call. An
// object the cache does not show yet is found by the watch on it.
func (n *nginxRouter) deleteSharedObject(ctx context.Context, namespace, host string, obj client.Object) error {
	key := types.NamespacedName{Name: splitterNameFor(host), Namespace: namespace}
	if err := n.r.Get(ctx, key, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to read %T %s: %w", obj, key.Name, err)
	}
	if !isSplitterObject(host, obj) {
		return nil
	}
	if err := n.r.Delete(ctx, obj, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("failed to delete %T %s: %w", obj, key.Name, err)
	}
	return nil
}
