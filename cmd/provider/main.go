// package main implements the provider-cloudnative-pg provider.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"k8s.io/client-go/discovery"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/provider-runtime/preflight"
	"github.com/openeverest/openeverest/v2/provider-runtime/reconciler"

	"github.com/openeverest/provider-cloudnative-pg/internal/operatorcrds"
	"github.com/openeverest/provider-cloudnative-pg/internal/provider"
)

func main() {
	var admission bool
	var preflightSpec string
	var applyOperatorCRDs bool
	flag.BoolVar(&admission, "admission", true, "Serve the Instance admission webhook, with the serving certificate the chart mounts.")
	flag.StringVar(&preflightSpec, "preflight-spec", "", "Run the upgrade preflight against the target Provider spec at this path and exit.")
	flag.BoolVar(&applyOperatorCRDs, "apply-operator-crds", false, "Apply the bundled CloudNativePG CRDs after a successful preflight.")
	flag.Parse()

	l := ctrl.Log.WithName("setup")
	ctx := ctrl.SetupSignalHandler()

	p := provider.New()

	if preflightSpec != "" {
		if err := preflight.Run(ctx, p, preflight.Options{TargetSpecFile: preflightSpec}); err != nil {
			if !errors.Is(err, preflight.ErrUpgradeBlocked) {
				fmt.Fprintln(os.Stderr, "upgrade preflight could not run:", err)
			}
			os.Exit(1)
		}
		if applyOperatorCRDs {
			if err := applyBundledOperatorCRDs(ctx); err != nil {
				fmt.Fprintln(os.Stderr, "upgrade preflight could not apply the operator CRDs:", err)
				os.Exit(1)
			}
		}
		return
	}

	discoveryClient, err := discovery.NewDiscoveryClientForConfig(ctrl.GetConfigOrDie())
	if err != nil {
		l.Error(err, "unable to create discovery client")
		os.Exit(1)
	}
	objectStoresServed, err := p.WatchObjectStores(discoveryClient)
	if err != nil {
		l.Error(err, "unable to look for the ObjectStore CRD")
		os.Exit(1)
	}

	opts := []reconciler.ReconcilerOption{
		// Serve the health and readiness probes.
		reconciler.WithServer(reconciler.ServerConfig{Port: 8082}),
	}
	if admission {
		opts = append(opts, reconciler.WithAdmission())
	}

	r, err := reconciler.New(ctx, p, opts...)
	if err != nil {
		l.Error(err, "unable to create reconciler")
		os.Exit(1)
	}
	p.SetClient(r.GetManager().GetClient())
	if !objectStoresServed {
		l.Info("The Barman Cloud plugin is not installed; backups are unavailable until it is")
		if err := r.GetManager().Add(provider.ObjectStoreCRDWaiter(discoveryClient)); err != nil {
			l.Error(err, "unable to wait for the ObjectStore CRD")
			os.Exit(1)
		}
	}

	if err := r.Start(ctx); errors.Is(err, provider.ErrObjectStoreInstalled) {
		l.Info(err.Error())
	} else if err != nil {
		l.Error(err, "unable to start reconciler")
		os.Exit(1)
	}
}

func applyBundledOperatorCRDs(ctx context.Context) error {
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("get kubeconfig: %w", err)
	}
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		return fmt.Errorf("create client: %w", err)
	}
	if err := operatorcrds.Apply(ctx, c); err != nil {
		return err
	}
	fmt.Println("operator CRDs applied")
	return nil
}
