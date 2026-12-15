/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package version

import (
	"bytes"
	"context"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/common"
	"github.com/ardikabs/hibernator/cmd/kubectl-hibernator/output"
	"github.com/ardikabs/hibernator/internal/version"
	"github.com/ardikabs/hibernator/pkg/httpclient"
)

func TestVersionJSONOutput(t *testing.T) {
	var buf bytes.Buffer
	ctx := output.WithFormatter(context.Background(), output.NewFormatter(&buf, &buf))
	ctx = output.WithWriter(ctx, &buf)

	// The --json path returns before the network update check, so this
	// test is hermetic.
	cmd := NewCommand(&common.RootOptions{JsonOutput: true})
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{})
	require.NoError(t, cmd.Execute())
	require.Contains(t, buf.String(), `"version"`)
	require.Contains(t, buf.String(), version.Version)
	require.Contains(t, buf.String(), version.CommitHash)
}

func TestVersionTextOutputWithInjectedFactory(t *testing.T) {
	var buf bytes.Buffer
	ctx := output.WithFormatter(context.Background(), output.NewFormatter(&buf, &buf))
	ctx = output.WithWriter(ctx, &buf)

	cmd := NewCommand(&common.RootOptions{
		HTTPClients: httpclient.NewFactory(logr.Discard(), httpclient.Config{}),
	})
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{})
	require.NoError(t, cmd.Execute())
	require.Contains(t, buf.String(), "kubectl-hibernator:")
}

func TestVersionTextOutputPanicsWithoutFactory(t *testing.T) {
	var buf bytes.Buffer
	ctx := output.WithFormatter(context.Background(), output.NewFormatter(&buf, &buf))
	ctx = output.WithWriter(ctx, &buf)

	cmd := NewCommand(&common.RootOptions{})
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{})
	require.Panics(t, func() {
		_ = cmd.Execute()
	})
}
