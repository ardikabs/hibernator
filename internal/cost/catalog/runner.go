/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"sort"
	"time"

	"github.com/go-logr/logr"
	"k8s.io/utils/clock"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/ratesgen"
	"github.com/ardikabs/hibernator/internal/metrics"
)

const (
	defaultDemandInterval = 5 * time.Minute
	defaultMinBackoff     = time.Minute
	defaultMaxBackoff     = time.Hour
)

// RegionSource says which regions the catalog should hold data for.
type RegionSource interface {
	WantedRegions(ctx context.Context) ([]string, error)
}

// Runner keeps a Catalog filled in the background: it loads what is on disk at
// start, then downloads the regions that managed plans need and have no data for.
// A region is downloaded once and used as stored from then on; the runner never
// asks AWS whether newer rates exist. An administrator refreshes a region by
// deleting its file, which the next pass notices and downloads again. It never
// blocks a request, because requests only ever read the Catalog.
//
// Concurrency: one goroutine (Start) drives everything, so the fields below the
// configuration need no lock; the Catalog is the only state shared with readers
// and is thread-safe on its own.
type Runner struct {
	Catalog       *Catalog
	Store         Store
	Fetcher       *Fetcher
	Regions       RegionSource
	DefaultRegion string

	// Download false turns the runner into a pure disk loader, for clusters that
	// must not reach AWS.
	Download bool

	Log   logr.Logger
	Clock clock.Clock

	// DemandInterval is how often wanted regions are re-evaluated, and
	// MinBackoff/MaxBackoff bound the wait after a failed download. Zero values
	// take the defaults.
	DemandInterval time.Duration
	MinBackoff     time.Duration
	MaxBackoff     time.Duration

	ready      bool
	fetcher    *Fetcher // Fetcher with byte counting
	lastWanted []string
	loaded     map[string]cost.RateCard // what the Catalog was last given, per region
	// onDisk marks regions whose slice file this runner read or wrote. A region
	// served from memory only (the save failed) is not in it: its file never
	// existed, so its absence is no sign of an administrator's delete and must not
	// start a download at every pass.
	onDisk      map[string]bool
	failures    map[string]int
	nextAttempt map[string]time.Time
}

// NeedLeaderElection is false: every replica serves cost projections, so each
// needs its own catalog filled.
func (r *Runner) NeedLeaderElection() bool { return false }

// Start loads stored slices, then syncs on every DemandInterval until ctx ends.
// Start never returns an error and never panics: the manager stops the whole
// process when a runnable fails, and pricing is a best-effort add-on that must
// not take scheduling down with it. A panicking pass is only logged and counted,
// and the loop waits DemandInterval before the next one so a persistent bug
// cannot spin.
func (r *Runner) Start(ctx context.Context) error {
	r.init()
	r.guard("load", r.loadStored)

	for ctx.Err() == nil {
		r.guard("sync", func() { r.syncOnce(ctx) })

		timer := r.Clock.NewTimer(r.DemandInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C():
		}
	}
	return nil
}

// guard runs fn and turns a panic into a log line and a counter increment.
// Unparseable upstream price lists or a bad slice are the realistic sources, and
// a Runner goroutine is not covered by any recover in controller-runtime.
func (r *Runner) guard(routine string, fn func()) {
	defer func() {
		if p := recover(); p != nil {
			metrics.CostRatesPanicsTotal.WithLabelValues(routine).Inc()
			r.Log.Error(fmt.Errorf("panic: %v", p), "recovered panic in cost rates runner, the pass is abandoned",
				"routine", routine, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
		}
	}()
	fn()
}

func (r *Runner) init() {
	if r.ready {
		return
	}
	r.ready = true
	if r.Clock == nil {
		r.Clock = clock.RealClock{}
	}
	if r.DemandInterval <= 0 {
		r.DemandInterval = defaultDemandInterval
	}
	if r.MinBackoff <= 0 {
		r.MinBackoff = defaultMinBackoff
	}
	if r.MaxBackoff <= 0 {
		r.MaxBackoff = defaultMaxBackoff
	}
	r.loaded = map[string]cost.RateCard{}
	r.onDisk = map[string]bool{}
	r.failures = map[string]int{}
	r.nextAttempt = map[string]time.Time{}

	if r.Fetcher != nil {
		// Counting happens at the transport so every response the fetcher reads is
		// included, without the runner re-implementing request handling. The copy
		// leaves the caller's Fetcher and Client untouched.
		f := *r.Fetcher
		client := http.Client{Timeout: 0}
		if f.Client != nil {
			client = *f.Client
		}
		client.Transport = &countingTransport{base: client.Transport}
		f.Client = &client
		r.fetcher = &f
	}
}

// loadStored hands every slice on disk to the Catalog so prices are served
// before the first download finishes (or when downloads are off).
func (r *Runner) loadStored() {
	regions, err := r.Store.Regions()
	if err != nil {
		r.Log.Error(err, "listing stored rate slices failed")
		return
	}
	for _, region := range regions {
		slice, ok, err := r.Store.Load(region)
		if err != nil {
			// The file stays on disk; a later successful download replaces it.
			r.Log.Error(err, "skipping unreadable stored rate slice", "region", region)
			continue
		}
		if !ok {
			continue
		}
		if err := r.Catalog.SetSlice(region, slice); err != nil {
			r.Log.Error(err, "skipping stored rate slice the catalog rejected", "region", region)
			continue
		}
		r.loaded[region] = slice
		r.onDisk[region] = true
	}
}

// syncOnce is one demand pass: work out the wanted regions, then download the
// ones that need it, one at a time.
func (r *Runner) syncOnce(ctx context.Context) {
	r.init()

	order := r.orderedRegions(ctx)

	for _, region := range order {
		// An unavailable region stays so until a download succeeds; flipping it back
		// to loading each pass would make the API alternate between the two states.
		if r.Catalog.Status(region) == StatusReady {
			continue
		}
		if r.Catalog.Status(region) != StatusUnavailable {
			r.Catalog.SetStatus(region, StatusLoading)
		}
	}

	if !r.Download || r.fetcher == nil {
		for _, region := range order {
			if _, have := r.loaded[region]; !have {
				r.Catalog.SetStatus(region, StatusUnavailable)
			}
		}
		return
	}

	// Decide first, so the Spot Advisor file (large, shared by every region) is
	// fetched once per pass and only when something will be built.
	var todo []string
	for _, region := range order {
		if ctx.Err() != nil {
			return
		}
		if !r.inBackoff(region) && r.needsDownload(region) {
			todo = append(todo, region)
		}
	}
	if len(todo) == 0 {
		return
	}

	spot, spotSource, err := r.fetcher.FetchSpot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		// On-demand rates are what users rely on; spot is a refinement, so a spot
		// outage must not hold back a region that has no data at all.
		r.Log.Error(err, "spot advisor download failed, building rates without spot discounts")
		spot, spotSource = nil, cost.SourceEntry{}
	}

	for _, region := range todo {
		if ctx.Err() != nil {
			return
		}
		r.download(ctx, region, spot, spotSource)
	}
}

// orderedRegions returns the wanted regions with the default first: its data
// backs every fallback price, so it must not wait behind other regions.
func (r *Runner) orderedRegions(ctx context.Context) []string {
	if r.Regions != nil {
		wanted, err := r.Regions.WantedRegions(ctx)
		if err != nil {
			if ctx.Err() == nil {
				r.Log.Error(err, "listing wanted rate regions failed, reusing the previous list")
			}
			wanted = r.lastWanted
		} else {
			r.lastWanted = wanted
		}
		return r.withDefault(wanted)
	}
	return r.withDefault(nil)
}

func (r *Runner) withDefault(wanted []string) []string {
	set := map[string]struct{}{}
	for _, region := range wanted {
		if ValidRegion(region) {
			set[region] = struct{}{}
		}
	}
	delete(set, r.DefaultRegion)

	rest := make([]string, 0, len(set))
	for region := range set {
		rest = append(rest, region)
	}
	sort.Strings(rest)

	if ValidRegion(r.DefaultRegion) {
		return append([]string{r.DefaultRegion}, rest...)
	}
	return rest
}

func (r *Runner) inBackoff(region string) bool {
	next, ok := r.nextAttempt[region]
	return ok && r.Clock.Now().Before(next)
}

// needsDownload says whether a region must be downloaded in this pass. Nothing
// about the age or upstream state of data already held counts: rates are used as
// stored until an administrator deletes the file. The reasons are no data yet, a
// download that failed earlier (the caller has already waited out its backoff), or
// a file that was removed on purpose while the old data is still in memory.
func (r *Runner) needsDownload(region string) bool {
	if _, have := r.loaded[region]; !have {
		return true
	}
	if r.failures[region] > 0 {
		return true
	}
	if !r.onDisk[region] {
		return false
	}
	present, err := r.Store.Has(region)
	if err != nil {
		// Not knowing is no reason to download hundreds of MB; the old data keeps
		// serving and the next pass looks again.
		r.Log.Error(err, "checking whether the stored rate slice still exists failed, keeping the loaded rates", "region", region)
		return false
	}
	return !present
}

// download fetches, builds, saves and publishes one region. Nothing is saved or
// published unless the fetch and the build succeeded, so a failed refresh leaves
// the previous slice on disk and in the catalog untouched. A failed save alone
// does not stop publishing; see the comment at Save.
func (r *Runner) download(ctx context.Context, region string, spot ratesgen.SpotAdvisor, spotSource cost.SourceEntry) {
	data, err := r.fetcher.FetchRegion(ctx, region, DefaultRDSEngines())
	if ctx.Err() != nil {
		// Shutdown is not a download failure: no backoff, no status change.
		return
	}
	if err != nil {
		r.fail(region, err)
		return
	}

	var previous *cost.RateCard
	if prev, ok := r.loaded[region]; ok {
		previous = &prev
	}
	slice, err := BuildSlice(region, data, spot, spotSource, previous)
	if err != nil {
		r.fail(region, err)
		return
	}
	// Persisting is best effort: serving the rates this pod just fetched matters
	// more than caching them for the next restart. An unwritable directory (a
	// read-only root filesystem without the volume, a full disk) would otherwise
	// discard every download and leave the region unavailable for good. Save runs
	// only after BuildSlice succeeded, so a bad slice never replaces a good file.
	persisted := true
	if err := r.Store.Save(region, slice); err != nil {
		persisted = false
		metrics.CostRatesDownloadTotal.WithLabelValues(region, "persist_failed").Inc()
		r.Log.Error(err, "rates were fetched but could not be persisted, serving them from memory only; they are fetched again after a restart",
			"region", region, "dir", r.Store.Dir)
	}
	if err := r.Catalog.SetSlice(region, slice); err != nil {
		r.fail(region, err)
		return
	}

	// The catalog now owns slice; it is only read from here on.
	r.loaded[region] = slice
	r.onDisk[region] = persisted

	now := r.Clock.Now()
	delete(r.failures, region)
	delete(r.nextAttempt, region)
	if persisted {
		metrics.CostRatesDownloadTotal.WithLabelValues(region, "success").Inc()
	}
	metrics.CostRatesLastSuccessTimestamp.WithLabelValues(region).Set(float64(now.Unix()))
	r.Log.Info("rate slice updated", "region", region, "withSpot", spotSource.Offer != "")
}

// fail records a failed download and schedules the retry. The previous slice, if
// any, keeps being served; only a region with nothing to serve is reported
// unavailable.
func (r *Runner) fail(region string, err error) {
	r.failures[region]++
	backoff := r.MinBackoff
	for i := 1; i < r.failures[region] && backoff < r.MaxBackoff; i++ {
		backoff *= 2
	}
	backoff = min(backoff, r.MaxBackoff)
	r.nextAttempt[region] = r.Clock.Now().Add(backoff)

	metrics.CostRatesDownloadTotal.WithLabelValues(region, "failure").Inc()
	r.Log.Error(err, "rate download failed", "region", region, "failures", r.failures[region], "retryIn", backoff.String())

	if _, have := r.loaded[region]; !have {
		r.Catalog.SetStatus(region, StatusUnavailable)
	}
}

// countingTransport feeds the response bytes read into the download metric. The
// count is of bytes after any transparent decompression, so it tracks parser
// input, not the wire size.
type countingTransport struct {
	base http.RoundTripper
}

func (t *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = &countingBody{ReadCloser: resp.Body}
	return resp, nil
}

type countingBody struct {
	io.ReadCloser
}

func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		metrics.CostRatesDownloadBytes.Add(float64(n))
	}
	return n, err
}
