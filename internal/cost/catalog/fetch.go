/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package catalog downloads official AWS rates (the Price List bulk files and
// the Spot Advisor data) one region at a time, retrying transient failures and
// validating each response before anything is built from it.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/ratesgen"
)

const (
	DefaultBaseURL = "https://pricing.us-east-1.amazonaws.com"
	DefaultSpotURL = "https://spot-bid-advisor.s3.amazonaws.com/spot-advisor-data.json"

	// The us-east-1 EC2 file alone is ~485 MB, so a per-request cap that suits a
	// normal API call would abort a healthy download on a slow link.
	DefaultRequestTimeout = 30 * time.Minute

	DefaultMaxRetries = 3

	// DefaultRetryDelay is the base backoff; attempt n waits n times this.
	DefaultRetryDelay = 2 * time.Second

	OfferEC2  = "AmazonEC2"
	OfferRDS  = "AmazonRDS"
	OfferSpot = "SpotAdvisor"

	// maxRegionLen bounds the longest real region name with headroom; anything
	// longer is not a region and is rejected before it can reach a URL or path.
	maxRegionLen = 25
)

// regionPattern is the shape of every AWS region code. Region strings come from
// user-controlled CRD fields, so this is the gate that keeps path separators,
// dots and query characters out of URLs and file paths.
var regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

// ValidRegion reports whether region is safe to use in a URL or file path.
func ValidRegion(region string) bool {
	return len(region) <= maxRegionLen && regionPattern.MatchString(region)
}

// RegionData is everything one region contributes to the catalog.
type RegionData struct {
	Region  string
	EC2     ratesgen.VariantRates
	RDS     ratesgen.VariantRates
	Sources []cost.SourceEntry
}

// Fetcher downloads from AWS. The zero value is not usable; start from
// NewFetcher and override fields (tests point BaseURL and SpotURL at httptest).
type Fetcher struct {
	BaseURL string
	SpotURL string
	Client  *http.Client

	MaxRetries int
	RetryDelay time.Duration
}

// NewFetcher returns a Fetcher with production endpoints and timeouts.
func NewFetcher() *Fetcher {
	return &Fetcher{
		BaseURL: DefaultBaseURL,
		SpotURL: DefaultSpotURL,
		Client: &http.Client{
			Timeout:   DefaultRequestTimeout,
			Transport: newTransport(),
		},
		MaxRetries: DefaultMaxRetries,
		RetryDelay: DefaultRetryDelay,
	}
}

// newTransport starts from the default transport so the proxy setting, dial
// timeout, keep-alive and idle-connection limits are kept; a bare Transport would
// silently lose all of them. It is a clone so this client never shares (or
// mutates) the process-wide default.
func newTransport() http.RoundTripper {
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		// Something replaced the default with a non-standard round tripper; there is
		// nothing to clone, so build the minimum that still honors an egress proxy.
		return &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			ForceAttemptHTTP2:   true,
			TLSHandshakeTimeout: 10 * time.Second,
		}
	}
	return def.Clone()
}

func (f *Fetcher) offerURL(offer, tail string) string {
	return strings.TrimRight(f.BaseURL, "/") + "/offers/v1.0/aws/" + offer + "/current/" + tail
}

func (f *Fetcher) priceListURL(offer, region string) string {
	return f.offerURL(offer, region+"/index.json")
}

// FetchRegion downloads and parses the EC2 and RDS price lists of one region.
// Bodies stream straight into the parsers: the EC2 files are far too large to
// hold in memory.
func (f *Fetcher) FetchRegion(ctx context.Context, region string, engines []ratesgen.EngineMapping) (RegionData, error) {
	if !ValidRegion(region) {
		return RegionData{}, fmt.Errorf("invalid region %q", region)
	}
	data := RegionData{Region: region}

	for _, offer := range []string{OfferEC2, OfferRDS} {
		url := f.priceListURL(offer, region)
		var (
			rates ratesgen.VariantRates
			entry cost.SourceEntry
		)
		err := f.fetch(ctx, http.MethodGet, url, func(_ http.Header, body io.Reader) error {
			var err error
			if offer == OfferEC2 {
				rates, entry, err = ratesgen.ParseEC2PriceList(body)
			} else {
				rates, entry, err = ratesgen.ParseRDSPriceList(body, engines)
			}
			return err
		})
		if err != nil {
			return RegionData{}, fmt.Errorf("%s %s: %w", offer, region, err)
		}

		entry.URL = url
		data.Sources = append(data.Sources, entry)
		if offer == OfferEC2 {
			data.EC2 = rates
		} else {
			data.RDS = rates
		}
	}
	return data, nil
}

// FetchSpot downloads and parses the Spot Advisor file, which covers all regions.
func (f *Fetcher) FetchSpot(ctx context.Context) (ratesgen.SpotAdvisor, cost.SourceEntry, error) {
	var (
		spot  ratesgen.SpotAdvisor
		entry cost.SourceEntry
	)
	err := f.fetch(ctx, http.MethodGet, f.SpotURL, func(h http.Header, body io.Reader) error {
		modified, err := lastModified(h)
		if err != nil {
			return err
		}
		spot, entry, err = ratesgen.ParseSpotAdvisor(body, modified)
		return err
	})
	if err != nil {
		return nil, cost.SourceEntry{}, fmt.Errorf("%s: %w", OfferSpot, err)
	}
	entry.URL = f.SpotURL
	return spot, entry, nil
}

func lastModified(h http.Header) (time.Time, error) {
	raw := h.Get("Last-Modified")
	if raw == "" {
		// The Spot Advisor file has no date of its own, so without this header
		// the card could not record when its data is from.
		return time.Time{}, errors.New("spot advisor response has no Last-Modified header")
	}
	t, err := http.ParseTime(raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("spot advisor Last-Modified %q: %w", raw, err)
	}
	return t, nil
}

// fetch runs one request with retries. Network errors, 5xx responses and a body
// cut off mid-transfer are retried; anything else (404, a parse or guard
// failure) is deterministic and returned at once.
func (f *Fetcher) fetch(ctx context.Context, method, url string, consume func(http.Header, io.Reader) error) error {
	// A negative count would skip the loop and leave lastErr nil, reporting an
	// attempt that never happened.
	maxRetries := max(f.MaxRetries, 0)
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 && f.RetryDelay > 0 {
			select {
			case <-time.After(f.RetryDelay * time.Duration(attempt)):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		retry, err := f.attempt(ctx, method, url, consume)
		if err == nil {
			return nil
		}
		if !retry {
			return err
		}
		lastErr = err
	}
	return fmt.Errorf("giving up after %d attempts: %w", maxRetries+1, lastErr)
}

func (f *Fetcher) attempt(ctx context.Context, method, url string, consume func(http.Header, io.Reader) error) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return false, err
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		return ctx.Err() == nil, fmt.Errorf("%s %s: %w", method, url, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 500:
		return true, fmt.Errorf("%s %s: %s", method, url, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return false, fmt.Errorf("%s %s: %s", method, url, resp.Status)
	}

	body := &trackedReader{r: resp.Body}
	if err := consume(resp.Header, body); err != nil {
		// A parser reports a cut-off file as a generic decode error; the
		// transport error underneath is what says it was only a flaky transfer.
		return body.err != nil && !errors.Is(body.err, io.EOF), fmt.Errorf("%s %s: %w", method, url, err)
	}
	return false, nil
}

// trackedReader remembers the first non-EOF read error so attempt can tell a
// transfer failure from a genuinely malformed file.
type trackedReader struct {
	r   io.Reader
	err error
}

func (t *trackedReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && t.err == nil {
		t.err = err
	}
	return n, err
}
