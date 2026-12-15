/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/metrics"
)

const (
	regAPSE = "ap-southeast-1"

	// The runner must never ask for these; the paths exist so a test can say so.
	ec2IndexPath = "/offers/v1.0/aws/AmazonEC2/current/region_index.json"
	rdsIndexPath = "/offers/v1.0/aws/AmazonRDS/current/region_index.json"
)

func ec2Path(region string) string {
	return "/offers/v1.0/aws/AmazonEC2/current/" + region + "/index.json"
}

func rdsPath(region string) string {
	return "/offers/v1.0/aws/AmazonRDS/current/" + region + "/index.json"
}

// fakeRegions is a RegionSource whose answer the test can change between passes.
type fakeRegions struct {
	mu      sync.Mutex
	regions []string
	err     error
	calls   int
}

func (f *fakeRegions) WantedRegions(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return append([]string(nil), f.regions...), nil
}

func (f *fakeRegions) set(regions ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regions = regions
	f.err = nil
}

func (f *fakeRegions) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeRegions) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type runnerEnv struct {
	t      *testing.T
	srv    *fakeAWS
	store  Store
	clk    *clocktesting.FakeClock
	wanted *fakeRegions
	cat    *Catalog
	run    *Runner
}

func newRunnerEnv(t *testing.T, wanted ...string) *runnerEnv {
	t.Helper()
	store, _ := newStore(t)
	env := &runnerEnv{
		t:      t,
		srv:    newFakeAWS(t),
		store:  store,
		clk:    clocktesting.NewFakeClock(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)),
		wanted: &fakeRegions{regions: wanted},
	}
	env.restart(true)
	return env
}

// restart builds a fresh Runner and Catalog over the same store and server, as a
// pod restart would, and loads the stored slices the way Start does.
func (e *runnerEnv) restart(download bool) {
	e.t.Helper()
	f := e.srv.fetcher()
	f.MaxRetries = 0 // one request per fetch keeps hit counts and failures exact
	e.cat = NewCatalog(regUS)
	e.run = &Runner{
		Catalog:        e.cat,
		Store:          e.store,
		Fetcher:        f,
		Regions:        e.wanted,
		DefaultRegion:  regUS,
		Download:       download,
		Clock:          e.clk,
		DemandInterval: 5 * time.Minute,
		MinBackoff:     time.Minute,
		MaxBackoff:     3 * time.Minute,
	}
	e.run.init()
	e.run.loadStored()
}

func (e *runnerEnv) sync() {
	e.t.Helper()
	e.run.syncOnce(context.Background())
}

func (e *runnerEnv) slicePath(region string) string {
	return filepath.Join(e.store.Dir, "aws", region+".json")
}

func (e *runnerEnv) storeIsEmpty() bool {
	entries, err := os.ReadDir(filepath.Join(e.store.Dir, "aws"))
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return len(entries) == 0
}

func (e *runnerEnv) requireStatus(region string, want RegionStatus) {
	e.t.Helper()
	if got := e.cat.Status(region); got != want {
		e.t.Fatalf("Status(%s) = %q, want %q", region, got, want)
	}
}

// metricValue reads a counter or gauge directly; promhttp's testutil would pull
// in a module the project does not otherwise depend on.
func metricValue(t *testing.T, m prometheus.Metric) float64 {
	t.Helper()
	var out dto.Metric
	if err := m.Write(&out); err != nil {
		t.Fatal(err)
	}
	if out.Counter != nil {
		return out.Counter.GetValue()
	}
	return out.Gauge.GetValue()
}

func counter(t *testing.T, region, result string) float64 {
	t.Helper()
	return metricValue(t, metrics.CostRatesDownloadTotal.WithLabelValues(region, result))
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRunner_DefaultRegionDownloadedFirst(t *testing.T) {
	// The wanted list is deliberately not in download order.
	env := newRunnerEnv(t, regEU, regAPSE, regUS)

	var mu sync.Mutex
	var order []string
	inFlight, maxInFlight := 0, 0
	for _, region := range []string{regUS, regEU, regAPSE} {
		env.srv.handle(ec2Path(region), func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			order = append(order, region)
			inFlight++
			maxInFlight = max(maxInFlight, inFlight)
			mu.Unlock()
			defer func() {
				mu.Lock()
				inFlight--
				mu.Unlock()
			}()
			w.Write(env.srv.ec2)
		})
	}

	env.sync()

	mu.Lock()
	defer mu.Unlock()
	if want := []string{regUS, regAPSE, regEU}; !reflect.DeepEqual(order, want) {
		t.Errorf("download order = %v, want default first then sorted %v", order, want)
	}
	if maxInFlight != 1 {
		t.Errorf("max concurrent region downloads = %d, want 1", maxInFlight)
	}
	for _, region := range []string{regUS, regEU, regAPSE} {
		env.requireStatus(region, StatusReady)
		if _, ok, err := env.store.Load(region); err != nil || !ok {
			t.Errorf("slice for %s not saved: ok %v err %v", region, ok, err)
		}
	}
	// The Spot Advisor file covers every region, so one pass reads it once.
	if got := env.srv.hitCount("GET", spotPath); got != 1 {
		t.Errorf("spot advisor downloads = %d, want 1", got)
	}
}

func TestRunner_FailureKeepsOldDataAndBacksOff(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.sync()
	env.requireStatus(regUS, StatusReady)

	wantPrice := env.cat.PriceUnit(catEC2, regUS)
	if !wantPrice.Matched {
		t.Fatalf("seeded price did not match: %+v", wantPrice)
	}

	failuresBefore := counter(t, regUS, "failure")
	// Deleting the file is how an administrator asks for a re-download.
	if err := os.Remove(env.slicePath(regUS)); err != nil {
		t.Fatal(err)
	}
	env.srv.handle(ec2Path(regUS), func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	})

	// Backoff doubles from MinBackoff (1m) and is capped at MaxBackoff (3m, not a power-of-two multiple, so doubling alone would overshoot).
	for i, backoff := range []time.Duration{time.Minute, 2 * time.Minute, 3 * time.Minute, 3 * time.Minute} {
		env.sync()
		if got := env.run.failures[regUS]; got != i+1 {
			t.Fatalf("after failure %d: failures = %d", i+1, got)
		}
		if got, want := env.run.nextAttempt[regUS], env.clk.Now().Add(backoff); !got.Equal(want) {
			t.Fatalf("after failure %d: next attempt in %v, want %v", i+1, got.Sub(env.clk.Now()), backoff)
		}

		// The old slice keeps serving: still ready, same price, and no file is
		// written from a failed download.
		env.requireStatus(regUS, StatusReady)
		if _, err := os.Stat(env.slicePath(regUS)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("after failure %d: a file exists after a failed download: %v", i+1, err)
		}
		if got := env.cat.PriceUnit(catEC2, regUS); got != wantPrice {
			t.Fatalf("after failure %d: price = %+v, want %+v", i+1, got, wantPrice)
		}

		// While waiting, nothing is requested.
		hits := env.srv.hitCount("GET", ec2Path(regUS))
		env.clk.Step(backoff - time.Second)
		env.sync()
		if got := env.srv.hitCount("GET", ec2Path(regUS)); got != hits {
			t.Fatalf("after failure %d: region retried during its backoff", i+1)
		}
		env.clk.Step(time.Second)
	}
	if got := counter(t, regUS, "failure") - failuresBefore; got != 4 {
		t.Errorf("failure counter delta = %v, want 4", got)
	}

	// Recovery clears the backoff, takes the new data and writes the file again.
	env.srv.handle(ec2Path(regUS), nil)
	successBefore := counter(t, regUS, "success")
	env.sync()
	if env.run.failures[regUS] != 0 || !env.run.nextAttempt[regUS].IsZero() {
		t.Errorf("failure state not cleared: failures %d, next %v", env.run.failures[regUS], env.run.nextAttempt[regUS])
	}
	if got := counter(t, regUS, "success") - successBefore; got != 1 {
		t.Errorf("success counter delta = %v, want 1", got)
	}
	env.requireStatus(regUS, StatusReady)
	if _, err := os.Stat(env.slicePath(regUS)); err != nil {
		t.Errorf("the file was not written after recovery: %v", err)
	}
}

func TestRunner_DownloadFailureOnNewRegionMarksUnavailable(t *testing.T) {
	env := newRunnerEnv(t, regUS, regEU)
	env.srv.handle(ec2Path(regEU), http.NotFound)

	env.sync()

	env.requireStatus(regUS, StatusReady)
	env.requireStatus(regEU, StatusUnavailable)
	if got := env.cat.PriceUnit(catEC2, regEU); got.RegionDataStatus != "unavailable" {
		t.Errorf("price for the failed region = %+v, want RegionDataStatus unavailable", got)
	}
	if _, err := os.Stat(env.slicePath(regEU)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a slice exists for the failed region: %v", err)
	}

	// Later passes keep it unavailable (no flapping back to loading) until a
	// download works.
	env.sync()
	env.requireStatus(regEU, StatusUnavailable)

	env.srv.handle(ec2Path(regEU), nil)
	env.clk.Step(time.Minute)
	env.sync()
	env.requireStatus(regEU, StatusReady)
	if env.run.failures[regEU] != 0 {
		t.Errorf("failures after recovery = %d, want 0", env.run.failures[regEU])
	}
}

func TestRunner_SpotFailureStillShipsOnDemandRates(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.srv.handle(spotPath, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	})
	failuresBefore := counter(t, regUS, "failure")

	env.sync()

	env.requireStatus(regUS, StatusReady)
	if got := env.cat.PriceUnit(catEC2, regUS); !got.Matched || got.HourlyUSD != 0.096 {
		t.Errorf("on-demand price = %+v, want matched 0.096", got)
	}
	slice, ok, err := env.store.Load(regUS)
	if err != nil || !ok {
		t.Fatalf("Load = ok %v, err %v", ok, err)
	}
	for _, e := range slice.Source.Entries {
		if e.Offer == OfferSpot {
			t.Errorf("slice records a spot source %+v although spot failed", e)
		}
	}
	if got := counter(t, regUS, "failure") - failuresBefore; got != 0 {
		t.Errorf("a spot failure was counted as a region failure (%v)", got)
	}
	if env.run.failures[regUS] != 0 {
		t.Errorf("failures = %d, want 0", env.run.failures[regUS])
	}

	// A spot recovery alone changes nothing: the slice stays as built until its
	// file is deleted, and then the rebuild picks the discounts up.
	env.srv.handle(spotPath, nil)
	env.clk.Step(24 * time.Hour)
	env.sync()
	if hasSpotEntry(t, env, regUS) {
		t.Fatal("slice was rebuilt although nothing asked for it")
	}
	if err := os.Remove(env.slicePath(regUS)); err != nil {
		t.Fatal(err)
	}
	env.sync()
	if !hasSpotEntry(t, env, regUS) {
		t.Error("slice rebuilt after the delete has no spot data although spot is back")
	}
}

func TestRunner_CorruptSliceOnDiskIsSkipped(t *testing.T) {
	seed := func(t *testing.T, env *runnerEnv) {
		t.Helper()
		if err := env.store.Save(regUS, mustSlice(t, regUS, 0.1, 3)); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(env.slicePath(regEU), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("download off leaves it unavailable", func(t *testing.T) {
		env := newRunnerEnv(t, regUS, regEU)
		seed(t, env)

		env.restart(false)
		env.requireStatus(regUS, StatusReady)
		env.requireStatus(regEU, StatusLoading)

		env.sync()
		env.requireStatus(regUS, StatusReady)
		env.requireStatus(regEU, StatusUnavailable)
		if got := env.srv.requests(); got != 0 {
			t.Errorf("%d requests with downloads off", got)
		}
	})

	t.Run("download on replaces it", func(t *testing.T) {
		env := newRunnerEnv(t, regUS, regEU)
		seed(t, env)

		env.restart(true)
		env.requireStatus(regEU, StatusLoading)
		env.sync()

		env.requireStatus(regEU, StatusReady)
		if _, ok, err := env.store.Load(regEU); err != nil || !ok {
			t.Errorf("corrupt slice was not replaced: ok %v err %v", ok, err)
		}
	})
}

func TestRunner_DownloadDisabledEmptyDirIsUnavailable(t *testing.T) {
	env := newRunnerEnv(t, regUS, regEU)
	env.restart(false)

	env.sync()

	env.requireStatus(regUS, StatusUnavailable)
	env.requireStatus(regEU, StatusUnavailable)
	if got := env.srv.requests(); got != 0 {
		t.Errorf("%d requests reached AWS with downloads disabled", got)
	}
	if !env.storeIsEmpty() {
		t.Error("something was written to the store with downloads disabled")
	}
	if got := env.cat.PriceUnit(catEC2, regEU); got.Matched || got.RegionDataStatus != "unavailable" {
		t.Errorf("price = %+v, want unmatched and unavailable", got)
	}
}

func TestRunner_DownloadDisabledKeepsStoredSlices(t *testing.T) {
	env := newRunnerEnv(t, regUS, regEU)
	if err := env.store.Save(regUS, mustSlice(t, regUS, 0.1, 3)); err != nil {
		t.Fatal(err)
	}
	env.restart(false)

	env.sync()

	env.requireStatus(regUS, StatusReady)
	env.requireStatus(regEU, StatusUnavailable)
	if got := env.srv.requests(); got != 0 {
		t.Errorf("%d requests reached AWS with downloads disabled", got)
	}
}

func TestRunner_CancelMidDownloadLeavesNoPartialFile(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	started := make(chan struct{})
	var once sync.Once
	env.srv.handle(ec2Path(regUS), func(w http.ResponseWriter, r *http.Request) {
		// Send part of the file, then stall until the client goes away.
		w.Write(env.srv.ec2[:len(env.srv.ec2)/2])
		w.(http.Flusher).Flush()
		once.Do(func() { close(started) })
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	failuresBefore := counter(t, regUS, "failure")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		env.run.syncOnce(ctx)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download never started")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("syncOnce did not return promptly after cancellation")
	}

	if !env.storeIsEmpty() {
		entries, _ := os.ReadDir(filepath.Join(env.store.Dir, "aws"))
		t.Errorf("store is not empty after a cancelled download: %v", entries)
	}
	env.requireStatus(regUS, StatusLoading)
	if got := counter(t, regUS, "failure") - failuresBefore; got != 0 {
		t.Errorf("cancellation counted as a failure (%v)", got)
	}
	if env.run.failures[regUS] != 0 || !env.run.nextAttempt[regUS].IsZero() {
		t.Errorf("cancellation started a backoff: failures %d, next %v", env.run.failures[regUS], env.run.nextAttempt[regUS])
	}
	if got := env.cat.SupportedRegions(); len(got) != 0 {
		t.Errorf("catalog holds %v after a cancelled download", got)
	}
}

func TestRunner_NewRegionAppearsOnNextPass(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.sync()
	env.requireStatus(regUS, StatusReady)
	env.requireStatus(regEU, StatusLoading)

	env.wanted.set(regUS, regEU)
	env.sync()

	env.requireStatus(regEU, StatusReady)
	if got := env.srv.hitCount("GET", ec2Path(regEU)); got != 1 {
		t.Errorf("new region downloads = %d, want 1", got)
	}
	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != 1 {
		t.Errorf("existing region was downloaded again (%d)", got)
	}
	if got := env.cat.SupportedRegions(); !reflect.DeepEqual(got, []string{regEU, regUS}) {
		t.Errorf("SupportedRegions = %v", got)
	}
}

func TestRunner_WantedRegionsErrorReusesLastList(t *testing.T) {
	env := newRunnerEnv(t, regUS, regEU)
	env.srv.handle(ec2Path(regEU), http.NotFound)
	env.sync()
	env.requireStatus(regEU, StatusUnavailable)

	env.wanted.fail(errors.New("apiserver down"))
	env.srv.handle(ec2Path(regEU), nil)
	env.clk.Step(time.Minute)
	env.sync()

	// The list lookup failed, yet eu-west-1 was still wanted and got its retry.
	env.requireStatus(regEU, StatusReady)
}

func TestRunner_WantedRegionsAreSanitized(t *testing.T) {
	// The default region is always wanted even if the source omits it; junk the
	// source returns never reaches a URL or path.
	env := newRunnerEnv(t, "../x", "us-central1", "", regEU)

	env.sync()

	if got := env.cat.SupportedRegions(); !reflect.DeepEqual(got, []string{regEU, regUS}) {
		t.Errorf("SupportedRegions = %v, want default and the one valid region", got)
	}
	env.srv.mu.Lock()
	defer env.srv.mu.Unlock()
	for hit := range env.srv.hits {
		if strings.Contains(hit, "..") || strings.Contains(hit, "central") {
			t.Errorf("request reached the server for an invalid region: %s", hit)
		}
	}
}

func TestRunner_CountsDownloadMetrics(t *testing.T) {
	env := newRunnerEnv(t, regAPSE)
	env.run.DefaultRegion = regAPSE
	env.cat = NewCatalog(regAPSE)
	env.run.Catalog = env.cat

	bytesBefore := metricValue(t, metrics.CostRatesDownloadBytes)
	successBefore := counter(t, regAPSE, "success")

	env.sync()

	// First pass: spot advisor plus the two price lists, nothing else.
	want := float64(len(env.srv.spot) + len(env.srv.ec2) + len(env.srv.rds))
	if got := metricValue(t, metrics.CostRatesDownloadBytes) - bytesBefore; got != want {
		t.Errorf("bytes counted = %v, want %v", got, want)
	}
	if got := counter(t, regAPSE, "success") - successBefore; got != 1 {
		t.Errorf("success counter delta = %v, want 1", got)
	}
	if got := metricValue(t, metrics.CostRatesLastSuccessTimestamp.WithLabelValues(regAPSE)); got != float64(env.clk.Now().Unix()) {
		t.Errorf("last success timestamp = %v, want %v", got, env.clk.Now().Unix())
	}
}

func TestRunner_DoesNotMutateSliceHandedToCatalog(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.sync()
	first := env.run.loaded[regUS]
	snapshot, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}

	// A rebuild of the same region reads the previous slice but must not write to it.
	if err := os.Remove(env.slicePath(regUS)); err != nil {
		t.Fatal(err)
	}
	env.sync()
	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != 2 {
		t.Fatalf("the rebuild did not run (ec2 downloads %d, want 2)", got)
	}

	if after, _ := json.Marshal(first); string(after) != string(snapshot) {
		t.Error("the slice previously given to the catalog was modified")
	}
}

func TestRunner_StartLoadsStoreThenSyncsUntilCancelled(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	if err := env.store.Save(regUS, mustSlice(t, regUS, 0.1, 3)); err != nil {
		t.Fatal(err)
	}
	// Block the first demand lookup so the test can see the catalog filled from
	// disk before any pass has run.
	release := make(chan struct{})
	env.run.Regions = blockingRegions{inner: env.wanted, release: release}
	env.run.loaded = map[string]cost.RateCard{} // Start must populate it itself

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- env.run.Start(ctx) }()

	waitFor(t, "stored slice in the catalog", func() bool { return env.cat.Status(regUS) == StatusReady })
	close(release)
	waitFor(t, "first pass", func() bool { return env.wanted.callCount() == 1 && env.clk.HasWaiters() })

	env.clk.Step(5 * time.Minute)
	waitFor(t, "second pass", func() bool { return env.wanted.callCount() == 2 && env.clk.HasWaiters() })

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Start = %v, want nil on cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after cancellation")
	}
}

type blockingRegions struct {
	inner   *fakeRegions
	release chan struct{}
}

func (b blockingRegions) WantedRegions(ctx context.Context) ([]string, error) {
	select {
	case <-b.release:
	case <-ctx.Done():
	}
	return b.inner.WantedRegions(ctx)
}

func TestRunner_Defaults(t *testing.T) {
	r := &Runner{}
	r.init()
	if r.DemandInterval != 5*time.Minute || r.MinBackoff != time.Minute || r.MaxBackoff != time.Hour {
		t.Errorf("defaults = %v %v %v", r.DemandInterval, r.MinBackoff, r.MaxBackoff)
	}
	if r.Clock == nil {
		t.Error("Clock was not defaulted")
	}
	if r.NeedLeaderElection() {
		t.Error("NeedLeaderElection = true: every replica serves cost data and needs its own catalog")
	}
}

func hasSpotEntry(t *testing.T, env *runnerEnv, region string) bool {
	t.Helper()
	slice, ok, err := env.store.Load(region)
	if err != nil || !ok {
		t.Fatalf("Load(%s) = ok %v, err %v", region, ok, err)
	}
	for _, e := range slice.Source.Entries {
		if e.Offer == OfferSpot {
			return true
		}
	}
	return false
}

func TestRunner_DeletedFileWithSpotFailureRebuildsWithoutSpot(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.sync()
	if !hasSpotEntry(t, env, regUS) {
		t.Fatal("seeded slice has no spot data")
	}

	// The administrator deletes the file while the Spot Advisor is unreachable: the
	// on-demand rates are still worth rebuilding.
	if err := os.Remove(env.slicePath(regUS)); err != nil {
		t.Fatal(err)
	}
	env.srv.handle(spotPath, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	})

	env.sync()

	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != 2 {
		t.Errorf("EC2 price list downloads = %d, want 2 (first build and the rebuild)", got)
	}
	env.requireStatus(regUS, StatusReady)
	if got := env.cat.PriceUnit(catEC2, regUS); !got.Matched || got.HourlyUSD != 0.096 {
		t.Errorf("on-demand price = %+v, want matched 0.096", got)
	}
	if hasSpotEntry(t, env, regUS) {
		t.Error("slice still records spot data that was not downloaded")
	}
	if env.run.failures[regUS] != 0 {
		t.Errorf("failures = %d, want 0", env.run.failures[regUS])
	}
}

// panicOnceRegions panics on its first lookup, as a bug in a parser or in the
// demand listing would, then behaves like the wrapped source.
type panicOnceRegions struct {
	inner *fakeRegions
	mu    sync.Mutex
	calls int
}

func (p *panicOnceRegions) WantedRegions(ctx context.Context) ([]string, error) {
	p.mu.Lock()
	p.calls++
	first := p.calls == 1
	p.mu.Unlock()
	if first {
		panic("wanted regions exploded")
	}
	return p.inner.WantedRegions(ctx)
}

func (p *panicOnceRegions) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func startRunner(t *testing.T, r *Runner) (cancel func(), done <-chan error) {
	t.Helper()
	ctx, cancelCtx := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() { ch <- r.Start(ctx) }()
	t.Cleanup(cancelCtx)
	return cancelCtx, ch
}

func TestRunner_PanicInSyncDoesNotEscape(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	src := &panicOnceRegions{inner: env.wanted}
	env.run.Regions = src
	before := panicCount(t, "sync")

	cancel, done := startRunner(t, env.run)

	// First pass panics; the loop must survive and park on its timer.
	waitFor(t, "recovered panic", func() bool { return panicCount(t, "sync")-before == 1 && env.clk.HasWaiters() })
	select {
	case err := <-done:
		t.Fatalf("Start returned after a panic in a pass: %v", err)
	default:
	}
	env.requireStatus(regUS, StatusLoading)

	// A later pass works normally.
	env.clk.Step(5 * time.Minute)
	waitFor(t, "region downloaded by the later pass", func() bool { return env.cat.Status(regUS) == StatusReady })
	if got := panicCount(t, "sync") - before; got != 1 {
		t.Errorf("sync panics counter delta = %v, want 1", got)
	}
	if got := env.cat.PriceUnit(catEC2, regUS); !got.Matched {
		t.Errorf("price after recovery = %+v, want matched", got)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Start = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after cancellation")
	}
}

func TestRunner_PanicRecoveryDoesNotHotLoop(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	src := &panicOnceRegions{inner: env.wanted}
	env.run.Regions = src
	before := panicCount(t, "sync")

	startRunner(t, env.run)
	waitFor(t, "recovered panic", func() bool { return panicCount(t, "sync")-before == 1 && env.clk.HasWaiters() })

	// Real time passes and the fake clock moves almost a full interval: still no new pass.
	env.clk.Step(env.run.DemandInterval - time.Second)
	time.Sleep(50 * time.Millisecond)
	if got := src.callCount(); got != 1 {
		t.Fatalf("pass ran %d times before DemandInterval elapsed, want 1 (hot loop after panic?)", got)
	}

	env.clk.Step(time.Second)
	waitFor(t, "next pass after DemandInterval", func() bool { return src.callCount() == 2 })
}

func TestRunner_SaveFailureStillServesFromMemory(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	// A regular file where the cache directory's parent should be makes MkdirAll
	// fail, as a read-only root filesystem or a full disk would.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.store = Store{Dir: filepath.Join(blocker, "cache")}
	env.restart(true)

	failuresBefore := counter(t, regUS, "failure")
	persistBefore := counter(t, regUS, "persist_failed")

	env.sync()

	env.requireStatus(regUS, StatusReady)
	got := env.cat.PriceUnit(catEC2, regUS)
	if !got.Matched || got.HourlyUSD != 0.096 || got.RegionDataStatus != "" {
		t.Errorf("price = %+v, want matched 0.096 with no region status", got)
	}
	if d := counter(t, regUS, "failure") - failuresBefore; d != 0 {
		t.Errorf("failure counter delta = %v, want 0", d)
	}
	if d := counter(t, regUS, "persist_failed") - persistBefore; d != 1 {
		t.Errorf("persist_failed counter delta = %v, want 1", d)
	}
	if env.run.failures[regUS] != 0 || !env.run.nextAttempt[regUS].IsZero() {
		t.Errorf("backoff recorded: failures %d, next %v", env.run.failures[regUS], env.run.nextAttempt[regUS])
	}
	if _, err := os.Stat(env.store.slicePath(regUS)); err == nil {
		t.Error("a slice file exists although the directory could not be created")
	}
	if b, err := os.ReadFile(blocker); err != nil || string(b) != "x" {
		t.Errorf("the blocking file was touched: %q, %v", b, err)
	}

	// Served from memory means the next pass is a no-op, not a retry storm.
	hits := env.srv.hitCount("GET", ec2Path(regUS))
	env.clk.Step(5 * time.Minute)
	env.sync()
	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != hits {
		t.Errorf("EC2 price list fetched again (%d -> %d) although the region is ready", hits, got)
	}
}

func TestRunner_PanicInLoadStoredDoesNotStopStart(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	if err := env.store.Save(regUS, mustSlice(t, regUS, 0.1, 3)); err != nil {
		t.Fatal(err)
	}
	// Writing into a nil map panics after the catalog accepted the stored slice.
	env.run.loaded = nil
	loadBefore := panicCount(t, "load")

	_, done := startRunner(t, env.run)

	waitFor(t, "recovered load and a pass waiting on its timer", func() bool {
		return panicCount(t, "load")-loadBefore == 1 && env.clk.HasWaiters()
	})
	select {
	case err := <-done:
		t.Fatalf("Start returned after panics: %v", err)
	default:
	}
}

// seedStored writes slices into the store that have the fixtures' SKUs but price
// every EC2 rate at 0.1 (the fake AWS serves 0.096 for m5.large), so a test can tell
// stored data from a download and a rebuild still passes the SKU retention guard.
func (e *runnerEnv) seedStored(regions ...string) {
	e.t.Helper()
	// A server of its own, so seeding does not add to the request counts under test.
	f := newFakeAWS(e.t).fetcher()
	for _, region := range regions {
		data, err := f.FetchRegion(context.Background(), region, DefaultRDSEngines())
		if err != nil {
			e.t.Fatal(err)
		}
		for _, bySKU := range data.EC2 {
			for sku := range bySKU {
				bySKU[sku] = 0.1
			}
		}
		slice, err := BuildSlice(region, data, sliceSpot(), sliceSpotSource, nil)
		if err != nil {
			e.t.Fatal(err)
		}
		if err := e.store.Save(region, slice); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *runnerEnv) requirePrice(region string, want float64) {
	e.t.Helper()
	if got := e.cat.PriceUnit(catEC2, region); !got.Matched || got.HourlyUSD != want {
		e.t.Fatalf("price in %s = %+v, want matched %v", region, got, want)
	}
}

func TestRunner_ExistingSliceIsNeverRefetched(t *testing.T) {
	env := newRunnerEnv(t, regUS, regEU)
	env.seedStored(regUS, regEU)
	env.restart(true)
	bytesBefore := metricValue(t, metrics.CostRatesDownloadBytes)

	// Passes every 5 minutes for a while, then jumps of 30 days: nothing about an
	// existing slice (age, AWS publishing newer data) may trigger a request.
	for i := 0; i < 3; i++ {
		env.sync()
		env.clk.Step(5 * time.Minute)
	}
	for i := 0; i < 3; i++ {
		env.clk.Step(30 * 24 * time.Hour)
		env.sync()
	}

	if got := env.srv.requests(); got != 0 {
		t.Errorf("%d requests reached AWS for regions that already have a stored slice, want 0", got)
	}
	if got := metricValue(t, metrics.CostRatesDownloadBytes) - bytesBefore; got != 0 {
		t.Errorf("bytes read = %v, want 0", got)
	}
	for _, region := range []string{regUS, regEU} {
		env.requireStatus(region, StatusReady)
		env.requirePrice(region, 0.1)
	}
}

func TestRunner_NoFreshnessProbesAreSent(t *testing.T) {
	probes := func(env *runnerEnv) int {
		return env.srv.hitCount("GET", ec2IndexPath) + env.srv.hitCount("GET", rdsIndexPath) +
			env.srv.hitCount("HEAD", spotPath) + env.srv.hitCount("GET", spotPath)
	}

	t.Run("stored slice", func(t *testing.T) {
		env := newRunnerEnv(t, regUS)
		env.seedStored(regUS)
		env.restart(true)

		for i := 0; i < 3; i++ {
			env.clk.Step(30 * 24 * time.Hour)
			env.sync()
		}
		if got := probes(env); got != 0 {
			t.Errorf("region_index or Spot Advisor requests = %d, want 0", got)
		}
	})

	t.Run("slice built without spot is not completed later", func(t *testing.T) {
		env := newRunnerEnv(t, regUS)
		env.srv.handle(spotPath, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusServiceUnavailable)
		})
		env.sync()
		if got := env.srv.hitCount("GET", spotPath); got != 1 {
			t.Fatalf("spot attempts while building = %d, want 1", got)
		}

		env.srv.handle(spotPath, nil) // Spot Advisor is back
		for i := 0; i < 3; i++ {
			env.clk.Step(30 * 24 * time.Hour)
			env.sync()
		}
		if got := env.srv.hitCount("GET", spotPath); got != 1 {
			t.Errorf("spot requests after the build = %d, want still 1", got)
		}
		if got := env.srv.hitCount("GET", ec2IndexPath) + env.srv.hitCount("GET", rdsIndexPath) + env.srv.hitCount("HEAD", spotPath); got != 0 {
			t.Errorf("freshness probes = %d, want 0", got)
		}
		if got := env.srv.hitCount("GET", ec2Path(regUS)); got != 1 {
			t.Errorf("ec2 price list downloads = %d, want 1", got)
		}
	})
}

func TestRunner_RegionWithoutFileIsDownloadedExactlyOnce(t *testing.T) {
	env := newRunnerEnv(t, regUS, regEU)
	env.seedStored(regUS) // eu-west-1 has no file
	env.restart(true)

	for i := 0; i < 4; i++ {
		env.sync()
		env.clk.Step(30 * 24 * time.Hour)
	}

	env.requireStatus(regEU, StatusReady)
	if got := env.srv.hitCount("GET", ec2Path(regEU)); got != 1 {
		t.Errorf("ec2 downloads of the region without a file = %d, want 1", got)
	}
	if got := env.srv.hitCount("GET", rdsPath(regEU)); got != 1 {
		t.Errorf("rds downloads of the region without a file = %d, want 1", got)
	}
	if got := env.srv.hitCount("GET", spotPath); got != 1 {
		t.Errorf("spot downloads = %d, want 1", got)
	}
	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != 0 {
		t.Errorf("region with a stored slice was downloaded (%d)", got)
	}
	if got := env.srv.requests(); got != 3 {
		t.Errorf("total requests = %d, want 3 (ec2, rds, spot)", got)
	}
}

func TestRunner_DeletedFileIsRedownloadedOnNextPass(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.seedStored(regUS)
	env.restart(true)

	env.sync()
	if got := env.srv.requests(); got != 0 {
		t.Fatalf("%d requests while the file exists, want 0", got)
	}

	if err := os.Remove(env.slicePath(regUS)); err != nil {
		t.Fatal(err)
	}
	// The administrator's delete does not clear anything in memory: the old data
	// keeps answering requests, including while the new download is under way.
	env.requirePrice(regUS, 0.1)
	var servedDuringDownload float64
	env.srv.handle(ec2Path(regUS), func(w http.ResponseWriter, r *http.Request) {
		servedDuringDownload = env.cat.PriceUnit(catEC2, regUS).HourlyUSD
		w.Write(env.srv.ec2)
	})

	env.sync()

	if servedDuringDownload != 0.1 {
		t.Errorf("price served while downloading = %v, want the old 0.1", servedDuringDownload)
	}
	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != 1 {
		t.Errorf("ec2 downloads = %d, want 1", got)
	}
	if got := env.srv.hitCount("GET", rdsPath(regUS)); got != 1 {
		t.Errorf("rds downloads = %d, want 1", got)
	}
	if _, err := os.Stat(env.slicePath(regUS)); err != nil {
		t.Errorf("the file was not written again: %v", err)
	}
	env.requireStatus(regUS, StatusReady)
	env.requirePrice(regUS, 0.096)

	// Back to rest: the file is there again, so nothing more is requested.
	before := env.srv.requests()
	env.clk.Step(5 * time.Minute)
	env.sync()
	if got := env.srv.requests(); got != before {
		t.Errorf("requests after the file came back: %d -> %d", before, got)
	}
}

func TestRunner_DeletedFileRedownloadFailureKeepsServingOldData(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.seedStored(regUS)
	env.restart(true)
	failuresBefore := counter(t, regUS, "failure")

	if err := os.Remove(env.slicePath(regUS)); err != nil {
		t.Fatal(err)
	}
	env.srv.handle(ec2Path(regUS), func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusServiceUnavailable)
	})

	env.sync()

	env.requireStatus(regUS, StatusReady)
	env.requirePrice(regUS, 0.1)
	if _, err := os.Stat(env.slicePath(regUS)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file exists after a failed download: %v", err)
	}
	if env.run.failures[regUS] != 1 {
		t.Errorf("failures = %d, want 1", env.run.failures[regUS])
	}
	if got, want := env.run.nextAttempt[regUS], env.clk.Now().Add(time.Minute); !got.Equal(want) {
		t.Errorf("next attempt = %v, want %v", got, want)
	}
	if got := counter(t, regUS, "failure") - failuresBefore; got != 1 {
		t.Errorf("failure counter delta = %v, want 1", got)
	}

	// Inside the backoff nothing is sent; afterwards the retry happens and, once
	// AWS is back, the file returns.
	hits := env.srv.hitCount("GET", ec2Path(regUS))
	env.clk.Step(time.Minute - time.Second)
	env.sync()
	if got := env.srv.hitCount("GET", ec2Path(regUS)); got != hits {
		t.Errorf("retried during the backoff (%d -> %d)", hits, got)
	}
	env.srv.handle(ec2Path(regUS), nil)
	env.clk.Step(time.Second)
	env.sync()
	env.requirePrice(regUS, 0.096)
	if _, err := os.Stat(env.slicePath(regUS)); err != nil {
		t.Errorf("the file was not written after recovery: %v", err)
	}
}

func TestRunner_StatErrorDoesNotTriggerDownload(t *testing.T) {
	env := newRunnerEnv(t, regUS)
	env.seedStored(regUS)
	env.restart(true)

	// A regular file where the aws directory was makes stat fail with ENOTDIR,
	// which is not "missing": the runner cannot tell, so it must not download.
	if err := os.RemoveAll(filepath.Join(env.store.Dir, "aws")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.store.Dir, "aws"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	env.sync()

	if got := env.srv.requests(); got != 0 {
		t.Errorf("%d requests after a stat error, want 0", got)
	}
	env.requireStatus(regUS, StatusReady)
	env.requirePrice(regUS, 0.1)
	if env.run.failures[regUS] != 0 {
		t.Errorf("failures = %d, want 0", env.run.failures[regUS])
	}
}

func TestRunner_UnpersistedRegionIsNotRedownloadedEveryPass(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not stop root")
	}
	env := newRunnerEnv(t, regUS)
	// A read-only cache directory: the save fails, yet the file is simply missing
	// (not an unreadable path), exactly as after an administrator's delete.
	dir := filepath.Join(t.TempDir(), "cache")
	if err := os.Mkdir(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	env.store = Store{Dir: dir}
	env.restart(true)

	env.sync()
	env.requireStatus(regUS, StatusReady)
	hits := env.srv.requests()

	for i := 0; i < 3; i++ {
		env.clk.Step(5 * time.Minute)
		env.sync()
	}
	if got := env.srv.requests(); got != hits {
		t.Errorf("requests grew from %d to %d: a region served from memory was downloaded again because its file is missing", hits, got)
	}
}
