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

package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	ctrladmission "sigs.k8s.io/controller-runtime/pkg/webhook/admission"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	experimentalv1 "github.com/saleyn/expo/api/v1"
	"github.com/saleyn/expo/internal/controller"
	expometrics "github.com/saleyn/expo/internal/metrics"
	gitwebhook "github.com/saleyn/expo/internal/webhook"
	// +kubebuilder:scaffold:imports
)

// version is the manager version. Release and make builds set it with -ldflags
// from VERSION.
var version = "dev"

// buildInfo is the expo_build_info gauge: always 1, with the version in its
// label.
var buildInfo = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "expo_build_info",
	Help: "Build information of the Expo controller. Always 1; the version label holds the version.",
}, []string{"version"})

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	metrics.Registry.MustRegister(buildInfo)
}

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(experimentalv1.AddToScheme(scheme))
	// Registering the type costs nothing when the cluster lacks the CRD; only
	// the gateway backend reads or watches HTTPRoutes.
	utilruntime.Must(gatewayv1.Install(scheme))
	// +kubebuilder:scaffold:scheme
}

// flags holds the manager's command-line settings.
type flags struct {
	metricsAddr               string
	metricsCertPath           string
	metricsCertName           string
	metricsCertKey            string
	webhookCertPath           string
	webhookCertName           string
	webhookCertKey            string
	webhookPort               int
	gitWebhookAddr            string
	validClusterNames         string
	trafficBackend            string
	groupEdgeIsolation        bool
	experimentImageRepository string
	allowedImageRegistries    string
	maxTrafficPercent         int
	hostTrafficPercent        int
	externalRouterDrain       time.Duration
	dropBaselineSA            bool
	allowBaselineClaims       bool
	enableLeaderElection      bool
	probeAddr                 string
	secureMetrics             bool
	enableHTTP2               bool
	zap                       zap.Options
}

// bindFlags registers the manager's flags on fs. fs.Parse fills in the
// returned settings.
func bindFlags(fs *flag.FlagSet) *flags {
	f := &flags{zap: zap.Options{Development: true}}
	fs.StringVar(&f.metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	fs.StringVar(&f.probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	fs.BoolVar(&f.enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	fs.BoolVar(&f.secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	fs.StringVar(&f.webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	fs.StringVar(&f.webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	fs.StringVar(&f.webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	fs.IntVar(&f.webhookPort, "webhook-port", 9443, "Port the webhook server listens on. "+
		"Defaults to 9443. Set -1 to disable the webhook server.")
	fs.StringVar(&f.metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	fs.StringVar(&f.metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	fs.StringVar(&f.metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	fs.BoolVar(&f.enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	f.zap.BindFlags(fs)
	fs.StringVar(&f.gitWebhookAddr, "git-webhook-addr", "",
		"Address for the git provider webhook server (for example :8443). Empty disables it. "+
			"Secrets come from GITHUB_WEBHOOK_SECRET, GITLAB_WEBHOOK_SECRET and GITEA_WEBHOOK_SECRET.")
	fs.StringVar(&f.validClusterNames, "valid-cluster-names", "",
		"Comma-separated names of the clusters Experiments may target. Empty accepts any name.")
	fs.StringVar(&f.trafficBackend, "traffic-backend", controller.TrafficBackendNginx,
		"Data plane for split traffic: nginx (canary Ingress), gateway (weights on the production "+
			"Gateway API HTTPRoute for the host) or auto (gateway when the cluster serves HTTPRoute, else nginx).")
	fs.StringVar(&f.experimentImageRepository, "experiment-image-repository", controller.DefaultExperimentImageRepository,
		"Image repository of experiments that set no spec.image; the branch is the tag, with each / as -.")
	fs.StringVar(&f.allowedImageRegistries, "allowed-image-registries", "",
		"Comma-separated registries or repository prefixes that spec.image may name, such as "+
			"ghcr.io/my-org. Empty allows any image.")
	fs.IntVar(&f.maxTrafficPercent, "max-traffic-percent", 100,
		"Largest trafficPercent a split experiment may request, from 1 to 100. 100 sets no cap.")
	fs.IntVar(&f.hostTrafficPercent, "default-host-traffic-percent", int(controller.DefaultHostTrafficPercent),
		"Largest share of a host's traffic that its split experiments may take together, from 0 to 50. "+
			"To allow one application more, annotate its production Ingress or HTTPRoute with "+
			"expo.aleynikov.org/max-traffic-percent.")
	fs.DurationVar(&f.externalRouterDrain, "external-router-drain", controller.DefaultExternalRouterDrain,
		"How long the pods of an experiment with router: external stay after its published share became 0, "+
			"so that the router can stop sending requests to them. 0 or more.")
	fs.BoolVar(&f.dropBaselineSA, "drop-baseline-service-account", false,
		"Run experiment pods copied from a baseline under the namespace's default service account, "+
			"with no token mounted, instead of the baseline's service account.")
	fs.BoolVar(&f.allowBaselineClaims, "allow-baseline-claims", false,
		"Let experiment pods copied from a baseline mount the baseline's writable persistent volume claims. "+
			"Without it such a baseline is a spec error, because the experiment would write to production's data.")
	fs.BoolVar(&f.groupEdgeIsolation, "group-edge-isolation", false,
		"Declare that the edge route strips inbound experiment tags, which experimentGroup needs. "+
			"Each route that serves a grouped experiment must carry the annotation "+
			"expo.aleynikov.org/tag-role: edge and a strip on every rule.")
	return f
}

func main() {
	f := bindFlags(flag.CommandLine)
	flag.Parse()
	if err := validateFlags(f); err != nil {
		setupLog.Error(err, "Invalid flags")
		os.Exit(2)
	}
	if err := run(ctrl.SetupSignalHandler(), f); err != nil {
		os.Exit(1)
	}
}

// validateFlags checks the values of parsed flags that their types do not
// limit.
func validateFlags(f *flags) error {
	if f.maxTrafficPercent < 1 || f.maxTrafficPercent > 100 {
		return fmt.Errorf("--max-traffic-percent must be from 1 to 100, got %d", f.maxTrafficPercent)
	}
	if f.hostTrafficPercent < 0 || f.hostTrafficPercent > int(controller.MaxDefaultHostTrafficPercent) {
		return fmt.Errorf("--default-host-traffic-percent must be from 0 to %d, got %d; to allow one application more, "+
			"annotate its production Ingress or HTTPRoute with expo.aleynikov.org/max-traffic-percent",
			controller.MaxDefaultHostTrafficPercent, f.hostTrafficPercent)
	}
	if f.externalRouterDrain < 0 {
		return fmt.Errorf("--external-router-drain must be 0 or more, got %s", f.externalRouterDrain)
	}
	return nil
}

// run starts the manager and blocks until ctx is done or the manager fails.
// Each step logs its own failure, so the caller only needs the exit status.
func run(ctx context.Context, f *flags) error {
	if names := parseClusterNames(f.validClusterNames); names != nil {
		experimentalv1.SetValidClusterNames(names)
	}

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&f.zap)))

	restConfig, err := ctrl.GetConfig()
	if err != nil {
		setupLog.Error(err, "Unable to get kubeconfig")
		return err
	}

	mgr, backend, err := newManager(restConfig, f, tlsOptions(f.enableHTTP2))
	if err != nil {
		return err
	}
	if err := setupManager(mgr, f, backend); err != nil {
		return err
	}
	if f.gitWebhookAddr != "" {
		setupGitWebhookServer(mgr, f.gitWebhookAddr)
	}

	if err := mgr.Start(ctx); err != nil {
		setupLog.Error(err, "Failed to run manager")
		return err
	}
	return nil
}

// parseClusterNames splits a comma-separated list of cluster names and trims
// each name. An empty list returns nil, which accepts any cluster name.
func parseClusterNames(raw string) []string {
	if raw == "" {
		return nil
	}
	names := strings.Split(raw, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
	}
	return names
}

// tlsOptions returns the TLS options of the metrics and webhook servers.
//
// If the enable-http2 flag is false (the default), http/2 should be disabled
// due to its vulnerabilities. More specifically, disabling http/2 will
// prevent from being vulnerable to the HTTP/2 Stream Cancellation and Rapid
// Reset CVEs. For more information see:
// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
// - https://github.com/advisories/GHSA-4374-p667-p6c8
func tlsOptions(enableHTTP2 bool) []func(*tls.Config) {
	var opts []func(*tls.Config)
	if !enableHTTP2 {
		opts = append(opts, func(c *tls.Config) {
			setupLog.Info("Disabling HTTP/2")
			c.NextProtos = []string{"http/1.1"}
		})
	}
	return opts
}

// webhookServerOptions returns the options of the admission webhook server.
// A certificate path replaces the controller-runtime default directory.
func webhookServerOptions(port int, certPath, certName, certKey string, tlsOpts []func(*tls.Config)) webhook.Options {
	opts := webhook.Options{
		TLSOpts: tlsOpts,
		Port:    port,
	}
	if len(certPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", certPath, "webhook-cert-name", certName, "webhook-cert-key", certKey)

		opts.CertDir = certPath
		opts.CertName = certName
		opts.KeyName = certKey
	}
	return opts
}

// metricsServerOptions returns the options of the metrics server.
//
// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. More info:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/server
// - https://book.kubebuilder.io/reference/metrics.html
//
// If the certificate is not specified, controller-runtime will automatically
// generate self-signed certificates for the metrics server. While convenient
// for development and testing, this setup is not recommended for production.
func metricsServerOptions(addr string, secure bool, certPath, certName, certKey string,
	tlsOpts []func(*tls.Config)) metricsserver.Options {
	opts := metricsserver.Options{
		BindAddress:   addr,
		SecureServing: secure,
		TLSOpts:       tlsOpts,
	}

	if secure {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service
		// accounts can access the metrics endpoint. The RBAC are configured in
		// 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		opts.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	if len(certPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", certPath, "metrics-cert-name", certName, "metrics-cert-key", certKey)

		opts.CertDir = certPath
		opts.CertName = certName
		opts.KeyName = certKey
	}
	return opts
}

// resolveBackend picks the traffic backend for the requested setting. The
// backend decides what the manager watches, so it is resolved before the
// manager is built.
func resolveBackend(restConfig *rest.Config, requested string) (string, error) {
	disc, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		setupLog.Error(err, "Failed to create discovery client")
		return "", err
	}
	backend, err := controller.ResolveTrafficBackend(requested, disc)
	if err != nil {
		setupLog.Error(err, "Failed to resolve traffic backend", "requested", requested)
		return "", err
	}
	setupLog.Info("Resolved traffic backend", "requested", requested, "backend", backend)
	return backend, nil
}

// newManager builds the controller manager. It returns the traffic backend in
// effect, which it also records in the API types and in the metrics.
func newManager(restConfig *rest.Config, f *flags, tlsOpts []func(*tls.Config)) (manager.Manager, string, error) {
	backend, err := resolveBackend(restConfig, f.trafficBackend)
	if err != nil {
		return nil, "", err
	}
	experimentalv1.SetTrafficBackend(backend)
	experimentalv1.SetGroupEdgeIsolation(f.groupEdgeIsolation)
	experimentalv1.SetMaxTrafficPercent(int32(f.maxTrafficPercent))
	experimentalv1.SetAllowedImageRegistries(strings.Split(f.allowedImageRegistries, ","))
	expometrics.TrafficBackendInfo.WithLabelValues(backend).Set(1)

	webhookServer := webhook.NewServer(webhookServerOptions(f.webhookPort,
		f.webhookCertPath, f.webhookCertName, f.webhookCertKey, tlsOpts))

	// Serve the admission validator on the webhook server, so the API server
	// rejects an invalid Experiment before it is stored. A
	// ValidatingWebhookConfiguration routes requests here; see config/webhook.
	if f.webhookPort != -1 {
		webhookServer.Register("/validate-experiment", &ctrladmission.Webhook{
			Handler: &gitwebhook.ExperimentAdmissionHandler{
				Validator: gitwebhook.NewAdmissionValidator(experimentalv1.GetValidClusterNames()),
			},
		})
	}

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme: scheme,
		Cache:  controller.CacheOptions(),
		Metrics: metricsServerOptions(f.metricsAddr, f.secureMetrics,
			f.metricsCertPath, f.metricsCertName, f.metricsCertKey, tlsOpts),
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: f.probeAddr,
		LeaderElection:         f.enableLeaderElection,
		LeaderElectionID:       "1c790434.experimental.k8s.io",
		// Release the lease when the manager stops, so the standby replica takes
		// over at once instead of waiting out the lease (about 15 seconds). This is
		// safe only because main exits as soon as mgr.Start returns and does no
		// cleanup after it; keep it that way, or turn this off.
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "Failed to start manager")
		return nil, "", err
	}
	return mgr, backend, nil
}

// setupManager adds the controllers, probes, metrics and webhook server to mgr.
func setupManager(mgr manager.Manager, f *flags, backend string) error {
	requestWebhookServer(mgr, f)

	if err := (&controller.ExperimentReconciler{
		Client:                     mgr.GetClient(),
		Scheme:                     mgr.GetScheme(),
		APIReader:                  mgr.GetAPIReader(),
		Recorder:                   mgr.GetEventRecorder("experiment-controller"),
		TrafficBackend:             backend,
		ImageRepository:            f.experimentImageRepository,
		GroupEdgeIsolation:         f.groupEdgeIsolation,
		HostTrafficPercent:         new(int32(f.hostTrafficPercent)),
		ExternalRouterDrain:        new(f.externalRouterDrain),
		DropBaselineServiceAccount: f.dropBaselineSA,
		AllowBaselineClaims:        f.allowBaselineClaims,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "experiment")
		return err
	}
	// +kubebuilder:scaffold:builder

	if err := registerHealthChecks(mgr); err != nil {
		return err
	}

	// The fleet-state collector reads Experiments from the manager cache on each
	// scrape. Registering it here, after the controller, keeps its series off
	// the API server. Only the elected replica exports them, so each
	// Experiment has one series however many replicas run.
	if err := registerCollector(metrics.Registry, mgr); err != nil {
		setupLog.Error(err, "Failed to register the fleet-state metrics")
		return err
	}
	buildInfo.WithLabelValues(version).Set(1)
	setupLog.Info("Starting manager", "version", version)
	return nil
}

// requestWebhookServer asks the manager to serve the admission webhook. The
// manager starts the webhook server only when it is requested, and no
// controller-runtime webhook builder requests it here. The server cannot start
// without a serving certificate, so without one admission stays off.
func requestWebhookServer(mgr manager.Manager, f *flags) {
	if f.webhookPort == -1 {
		return
	}
	if webhookCertsPresent(f.webhookCertPath, f.webhookCertName, f.webhookCertKey) {
		mgr.GetWebhookServer()
		return
	}
	setupLog.Info("Admission webhook is off: no serving certificate", "certPath", f.webhookCertPath)
}

// registerHealthChecks adds the liveness and readiness checks to mgr.
func registerHealthChecks(mgr manager.Manager) error {
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		return err
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		return err
	}
	return nil
}

// registerCollector registers the fleet-state collector with reg. It fails
// when the collector is already registered.
func registerCollector(reg prometheus.Registerer, mgr manager.Manager) error {
	return reg.Register(&controller.ExperimentCollector{Reader: mgr.GetCache(), Elected: mgr.Elected()})
}

// gitWebhookSecretEnv maps each git provider to the environment variable
// holding its webhook secret.
var gitWebhookSecretEnv = map[string]string{
	"github": "GITHUB_WEBHOOK_SECRET",
	"gitlab": "GITLAB_WEBHOOK_SECRET",
	"gitea":  "GITEA_WEBHOOK_SECRET",
}

// webhookHost is the part of the controller manager that the git webhook
// server needs. It lets the setup run against a stub in tests.
type webhookHost interface {
	GetClient() client.Client
	Add(manager.Runnable) error
}

// setupGitWebhookServer runs the git webhook server inside the manager. A
// provider whose secret is not set rejects all of its requests.
func setupGitWebhookServer(mgr webhookHost, addr string) {
	server := gitwebhook.NewServer()
	handler := gitwebhook.NewExperimentHandler(mgr.GetClient())
	for provider, envName := range gitWebhookSecretEnv {
		secret := os.Getenv(envName)
		if secret == "" {
			setupLog.Info("Webhook secret not set, rejecting requests for this provider",
				"provider", provider, "env", envName)
		}
		server.SetSecret(provider, secret)
		server.RegisterHandler(provider, handler.ForProvider(provider))
	}

	if err := mgr.Add(everyReplica(func(ctx context.Context) error {
		return server.Serve(ctx, addr)
	})); err != nil {
		setupLog.Error(err, "Unable to add git webhook server to manager")
		os.Exit(1)
	}
}

// everyReplica is a runnable that runs on every replica, not only the leader.
// The git webhook Service sends deliveries to any replica, and the handler's
// writes retry on conflict, so each replica serves them.
type everyReplica func(context.Context) error

func (f everyReplica) Start(ctx context.Context) error { return f(ctx) }

// NeedLeaderElection reports that the runnable does not wait for the lease.
func (everyReplica) NeedLeaderElection() bool { return false }

// webhookCertsPresent reports whether the webhook server finds its serving
// certificate and key. An empty dir means the controller-runtime default, the
// same directory the server reads when it is not configured.
func webhookCertsPresent(dir, certName, keyName string) bool {
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "k8s-webhook-server", "serving-certs")
	}
	_, errCert := os.Stat(filepath.Join(dir, certName))
	_, errKey := os.Stat(filepath.Join(dir, keyName))
	return errCert == nil && errKey == nil
}
