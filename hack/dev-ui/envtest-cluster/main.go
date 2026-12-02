//go:build ignore

// Command envtest-cluster starts a throwaway kube-apiserver and etcd with the
// Hibernator CRDs installed, so the API server and Web UI can be tried without
// a real cluster or a container runtime.
//
//	KUBEBUILDER_ASSETS=$(bin/setup-envtest use -p path) \
//	  go run hack/dev-ui/envtest-cluster/main.go /tmp/hibernator.kubeconfig
//
// It writes an admin kubeconfig to the given path and runs until interrupted.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: envtest-cluster <kubeconfig-path>")
		os.Exit(2)
	}
	kubeconfigPath := os.Args[1]

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{"config/crd/bases"},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, "start envtest:", err)
		os.Exit(1)
	}
	defer func() { _ = env.Stop() }()

	user, err := env.AddUser(envtest.User{Name: "admin", Groups: []string{"system:masters"}}, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "add admin user:", err)
		return
	}
	kubeconfig, err := user.KubeConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "render kubeconfig:", err)
		return
	}
	if err := os.WriteFile(kubeconfigPath, kubeconfig, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "write kubeconfig:", err)
		return
	}
	// Fail early if the file is not a loadable kubeconfig.
	if _, err := clientcmd.LoadFromFile(kubeconfigPath); err != nil {
		fmt.Fprintln(os.Stderr, "kubeconfig is not loadable:", err)
		return
	}

	fmt.Println("envtest cluster ready; kubeconfig:", kubeconfigPath)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
}
