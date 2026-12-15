/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package main

import (
	"context"
	"os"

	_ "time/tzdata"

	"github.com/go-logr/logr"

	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/cli"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/output"
	"github.com/ardikabs/hibernator/pkg/httpclient"
)

func main() {
	out := output.NewFormatter(os.Stdout, os.Stderr)
	ctx := output.WithFormatter(context.Background(), out)
	// CLI commands write human output via output.Formatter, not controller logs;
	// logr.Discard() keeps retry chatter off stdout/stderr.
	httpClients := httpclient.NewFactory(logr.Discard(), httpclient.Config{})
	if cmd, err := cli.NewRootCommand(httpClients).ExecuteContextC(ctx); err != nil {
		out.Error("%v", err)
		out.Hint("See '%s --help' for usage.", cmd.CommandPath())
		os.Exit(1)
	}
}
