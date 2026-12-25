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
	"os"
	"path/filepath"
	"strings"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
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

// nolint:gocyclo
func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var webhookPort int
	var gitWebhookAddr string
	var validClusterNames string
	var trafficBackend string
	var groupEdgeIsolation bool
	var experimentImageRepository string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.IntVar(&webhookPort, "webhook-port", 9443, "Port the webhook server listens on. "+
		"Defaults to 9443. Set -1 to disable the webhook server.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.StringVar(&gitWebhookAddr, "git-webhook-addr", "",
		"Address for the git provider webhook server (for example :8443). Empty disables it. "+
			"Secrets come from GITHUB_WEBHOOK_SECRET, GITLAB_WEBHOOK_SECRET and GITEA_WEBHOOK_SECRET.")
	flag.StringVar(&validClusterNames, "valid-cluster-names", "",
		"Comma-separated names of the clusters Experiments may target. Empty accepts any name.")
	flag.StringVar(&trafficBackend, "traffic-backend", controller.TrafficBackendNginx,
		"Data plane for split traffic: nginx (canary Ingress), gateway (weights on the production "+
			"Gateway API HTTPRoute for the host) or auto (gateway when the cluster serves HTTPRoute, else nginx).")
	flag.StringVar(&experimentImageRepository, "experiment-image-repository", controller.DefaultExperimentImageRepository,
		"Image repository of experiments that set no spec.image; the branch is the tag, with each / as -.")
	flag.BoolVar(&groupEdgeIsolation, "group-edge-isolation", false,
		"Declare that the edge route strips inbound experiment tags, which experimentGroup needs. "+
			"Each route that serves a grouped experiment must carry the annotation "+
			"expo.aleynikov.org/tag-role: edge and a strip on every rule.")
	flag.Parse()

	if validClusterNames != "" {
		names := strings.Split(validClusterNames, ",")
		for i := range names {
			names[i] = strings.TrimSpace(names[i])
		}
		experimentalv1.SetValidClusterNames(names)
	}

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and Rapid
	// Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("Disabling HTTP/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
		Port:    webhookPort,
	}

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookServerOptions.CertDir = webhookCertPath
		webhookServerOptions.CertName = webhookCertName
		webhookServerOptions.KeyName = webhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	// Serve the admission validator on the webhook server, so the API server
	// rejects an invalid Experiment before it is stored. A
	// ValidatingWebhookConfiguration routes requests here; see config/webhook.
	if webhookPort != -1 {
		webhookServer.Register("/validate-experiment", &ctrladmission.Webhook{
			Handler: &gitwebhook.ExperimentAdmissionHandler{
				Validator: gitwebhook.NewAdmissionValidator(experimentalv1.GetValidClusterNames()),
			},
		})
	}

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The
	// Metrics options configure the server. More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service
		// accounts can access the metrics endpoint. The RBAC are configured in
		// 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient
	// for development and testing, this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and
	//   use certificates managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS
	//   certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	restConfig := ctrl.GetConfigOrDie()

	// The backend decides what the manager watches, so it is resolved once,
	// before the manager is built.
	disc, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		setupLog.Error(err, "Failed to create discovery client")
		os.Exit(1)
	}
	backend, err := controller.ResolveTrafficBackend(trafficBackend, disc)
	if err != nil {
		setupLog.Error(err, "Failed to resolve traffic backend", "requested", trafficBackend)
		os.Exit(1)
	}
	experimentalv1.SetTrafficBackend(backend)
	experimentalv1.SetGroupEdgeIsolation(groupEdgeIsolation)
	expometrics.TrafficBackendInfo.WithLabelValues(backend).Set(1)
	setupLog.Info("Resolved traffic backend", "requested", trafficBackend, "backend", backend)

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                 scheme,
		Cache:                  controller.CacheOptions(),
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "1c790434.experimental.k8s.io",
		// Release the lease when the manager stops, so the standby replica takes
		// over at once instead of waiting out the lease (about 15 seconds). This is
		// safe only because main exits as soon as mgr.Start returns and does no
		// cleanup after it; keep it that way, or turn this off.
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "Failed to start manager")
		os.Exit(1)
	}

	// The manager starts the webhook server only when it is requested, and no
	// controller-runtime webhook builder requests it here. Request it so the
	// admission handler is served on the webhook port. The server cannot start
	// without a serving certificate, so without one admission stays off.
	if webhookPort != -1 {
		if webhookCertsPresent(webhookCertPath, webhookCertName, webhookCertKey) {
			mgr.GetWebhookServer()
		} else {
			setupLog.Info("Admission webhook is off: no serving certificate", "certPath", webhookCertPath)
		}
	}

	if err := (&controller.ExperimentReconciler{
		Client:             mgr.GetClient(),
		Scheme:             mgr.GetScheme(),
		APIReader:          mgr.GetAPIReader(),
		TrafficBackend:     backend,
		ImageRepository:    experimentImageRepository,
		GroupEdgeIsolation: groupEdgeIsolation,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "experiment")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}

	// The fleet-state collector reads Experiments from the manager cache on each
	// scrape. Registering it here, after the controller, keeps its series off
	// the API server. Only the elected replica exports them, so each
	// Experiment has one series however many replicas run.
	metrics.Registry.MustRegister(&controller.ExperimentCollector{Reader: mgr.GetCache(), Elected: mgr.Elected()})
	buildInfo.WithLabelValues(version).Set(1)
	setupLog.Info("Starting manager", "version", version)
	if gitWebhookAddr != "" {
		setupGitWebhookServer(mgr, gitWebhookAddr)
	}

	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "Failed to run manager")
		os.Exit(1)
	}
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

	if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
		return server.Serve(ctx, addr)
	})); err != nil {
		setupLog.Error(err, "Unable to add git webhook server to manager")
		os.Exit(1)
	}
}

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
