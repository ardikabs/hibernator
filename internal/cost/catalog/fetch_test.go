/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fixtureDir = "../ratesgen/testdata/"

	// Versions inside the fixtures.
	fixtureEC2Version = "20261214215958"
	fixtureRDSVersion = "20261214210433"

	spotPath         = "/spot-advisor-data.json"
	spotLastModified = "Fri, 20 Mar 2026 23:38:55 GMT"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(fixtureDir + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// fakeAWS stands in for the pricing host and the Spot Advisor bucket. It only
// ever serves the small fixtures, so no test can pull a real price file.
type fakeAWS struct {
	*httptest.Server

	mu       sync.Mutex
	hits     map[string]int
	total    int
	handlers map[string]http.HandlerFunc

	ec2, rds, spot []byte
	spotModified   string
}

func newFakeAWS(t *testing.T) *fakeAWS {
	t.Helper()
	f := &fakeAWS{
		hits:         map[string]int{},
		handlers:     map[string]http.HandlerFunc{},
		ec2:          readFixture(t, "ec2-excerpt.json"),
		rds:          readFixture(t, "rds-excerpt.json"),
		spot:         readFixture(t, "spot-excerpt.json"),
		spotModified: spotLastModified,
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAWS) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.Method+" "+r.URL.Path]++
	f.total++
	h := f.handlers[r.URL.Path]
	f.mu.Unlock()

	if h != nil {
		h(w, r)
		return
	}

	switch {
	case strings.HasPrefix(r.URL.Path, "/offers/v1.0/aws/AmazonEC2/current/") && strings.HasSuffix(r.URL.Path, "/index.json"):
		w.Write(f.ec2)
	case strings.HasPrefix(r.URL.Path, "/offers/v1.0/aws/AmazonRDS/current/") && strings.HasSuffix(r.URL.Path, "/index.json"):
		w.Write(f.rds)
	case r.URL.Path == spotPath:
		w.Header().Set("Last-Modified", f.spotModified)
		w.Write(f.spot)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeAWS) handle(path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = h
}

func (f *fakeAWS) hitCount(method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[method+" "+path]
}

func (f *fakeAWS) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.total
}

func (f *fakeAWS) fetcher() *Fetcher {
	return &Fetcher{
		BaseURL:    f.URL,
		SpotURL:    f.URL + spotPath,
		Client:     f.Client(),
		MaxRetries: DefaultMaxRetries,
		RetryDelay: 0,
	}
}

func TestFetchRegion_ReturnsParsedRatesAndSources(t *testing.T) {
	srv := newFakeAWS(t)

	got, err := srv.fetcher().FetchRegion(context.Background(), "eu-west-1", DefaultRDSEngines())
	if err != nil {
		t.Fatalf("FetchRegion: %v", err)
	}

	if got.Region != "eu-west-1" {
		t.Errorf("Region = %q", got.Region)
	}
	if rate := got.EC2["os=linux"]["m5.large"]; rate != 0.096 {
		t.Errorf("ec2 linux m5.large = %v, want 0.096", rate)
	}
	if len(got.RDS) == 0 {
		t.Error("RDS rates are empty")
	}

	if len(got.Sources) != 2 {
		t.Fatalf("sources = %+v, want EC2 and RDS entries", got.Sources)
	}
	byOffer := map[string]string{}
	versions := map[string]string{}
	for _, e := range got.Sources {
		byOffer[e.Offer] = e.URL
		versions[e.Offer] = e.Version
	}
	// The concrete region, not the "<region>" placeholder the generated card uses.
	for offer, want := range map[string]string{
		"AmazonEC2": srv.URL + "/offers/v1.0/aws/AmazonEC2/current/eu-west-1/index.json",
		"AmazonRDS": srv.URL + "/offers/v1.0/aws/AmazonRDS/current/eu-west-1/index.json",
	} {
		if byOffer[offer] != want {
			t.Errorf("%s url = %q, want %q", offer, byOffer[offer], want)
		}
	}
	if versions["AmazonEC2"] != fixtureEC2Version || versions["AmazonRDS"] != fixtureRDSVersion {
		t.Errorf("versions = %v", versions)
	}
}

func TestFetchRegion_RejectsInvalidRegion(t *testing.T) {
	for _, region := range []string{"", "../x", "us-east-1/..", "US-EAST-1", strings.Repeat("a", 40)} {
		t.Run(fmt.Sprintf("%q", region), func(t *testing.T) {
			srv := newFakeAWS(t)
			f := srv.fetcher()

			if _, err := f.FetchRegion(context.Background(), region, DefaultRDSEngines()); err == nil {
				t.Error("FetchRegion accepted an invalid region")
			}
			if n := srv.requests(); n != 0 {
				t.Errorf("%d requests reached the server for an invalid region", n)
			}
		})
	}
}

func TestValidRegion(t *testing.T) {
	valid := []string{"us-east-1", "eu-west-3", "ap-southeast-3", "us-gov-west-1", "ap-southeast-12"}
	invalid := []string{"", "us", "us-east", "us-east-", "US-EAST-1", "us_east_1", "us-east-1\n", "us-east-1/", "a-b-1", "us-east-1x",
		"us-" + strings.Repeat("a", 22) + "-1"}
	for _, r := range valid {
		if !ValidRegion(r) {
			t.Errorf("ValidRegion(%q) = false", r)
		}
	}
	for _, r := range invalid {
		if ValidRegion(r) {
			t.Errorf("ValidRegion(%q) = true", r)
		}
	}
}

func TestFetch_RetriesOn5xxNotOn404(t *testing.T) {
	path := "/offers/v1.0/aws/AmazonEC2/current/us-east-1/index.json"

	t.Run("5xx is retried", func(t *testing.T) {
		srv := newFakeAWS(t)
		var mu sync.Mutex
		calls := 0
		srv.handle(path, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n <= 2 {
				http.Error(w, "boom", http.StatusServiceUnavailable)
				return
			}
			w.Write(srv.ec2)
		})

		if _, err := srv.fetcher().FetchRegion(context.Background(), "us-east-1", DefaultRDSEngines()); err != nil {
			t.Fatalf("FetchRegion: %v", err)
		}
		if got := srv.hitCount("GET", path); got != 3 {
			t.Errorf("attempts = %d, want 3", got)
		}
	})

	t.Run("persistent 5xx gives up", func(t *testing.T) {
		srv := newFakeAWS(t)
		srv.handle(path, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusBadGateway)
		})
		if _, err := srv.fetcher().FetchRegion(context.Background(), "us-east-1", DefaultRDSEngines()); err == nil {
			t.Fatal("expected an error")
		}
		if got := srv.hitCount("GET", path); got != 1+DefaultMaxRetries {
			t.Errorf("attempts = %d, want %d", got, 1+DefaultMaxRetries)
		}
	})

	t.Run("404 is not retried", func(t *testing.T) {
		srv := newFakeAWS(t)
		srv.handle(path, http.NotFound)
		if _, err := srv.fetcher().FetchRegion(context.Background(), "us-east-1", DefaultRDSEngines()); err == nil {
			t.Fatal("expected an error")
		}
		if got := srv.hitCount("GET", path); got != 1 {
			t.Errorf("attempts = %d, want 1", got)
		}
	})
}

func TestFetch_TruncatedBodyErrors(t *testing.T) {
	srv := newFakeAWS(t)
	path := "/offers/v1.0/aws/AmazonRDS/current/eu-west-1/index.json"
	srv.handle(path, func(w http.ResponseWriter, r *http.Request) {
		// Promise the whole body, deliver half: the connection is cut mid-file.
		w.Header().Set("Content-Length", fmt.Sprint(len(srv.rds)))
		w.Write(srv.rds[:len(srv.rds)/2])
	})

	if _, err := srv.fetcher().FetchRegion(context.Background(), "eu-west-1", DefaultRDSEngines()); err == nil {
		t.Fatal("expected an error for a truncated body")
	}
	// A cut-off transfer is a transport failure, so it is retried before giving up.
	if got := srv.hitCount("GET", path); got != 1+DefaultMaxRetries {
		t.Errorf("attempts = %d, want %d", got, 1+DefaultMaxRetries)
	}
}

func TestFetch_StopsRetryingWhenContextCancelled(t *testing.T) {
	srv := newFakeAWS(t)
	path := "/offers/v1.0/aws/AmazonEC2/current/us-east-1/index.json"
	srv.handle(path, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	})
	f := srv.fetcher()
	f.RetryDelay = time.Hour

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := f.FetchRegion(ctx, "us-east-1", DefaultRDSEngines()); err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > 10*time.Second {
		t.Error("backoff did not honor context cancellation")
	}
}

func TestFetchSpot_ReturnsAdvisorAndSource(t *testing.T) {
	srv := newFakeAWS(t)

	spot, entry, err := srv.fetcher().FetchSpot(context.Background())
	if err != nil {
		t.Fatalf("FetchSpot: %v", err)
	}
	if len(spot) == 0 {
		t.Error("spot advisor is empty")
	}
	if entry.Offer != "SpotAdvisor" || entry.URL != srv.URL+spotPath || entry.PublishedAt != "2026-03-20" {
		t.Errorf("entry = %+v", entry)
	}
}

func TestFetchSpot_MissingLastModifiedErrors(t *testing.T) {
	srv := newFakeAWS(t)
	srv.handle(spotPath, func(w http.ResponseWriter, r *http.Request) { w.Write(srv.spot) })

	if _, _, err := srv.fetcher().FetchSpot(context.Background()); err == nil {
		t.Fatal("expected an error when the spot response has no Last-Modified")
	}
}

func TestDefaultRDSEngines_ExcludesOracleEE(t *testing.T) {
	engines := DefaultRDSEngines()

	got := map[string]bool{}
	for _, e := range engines {
		got[e.APIEngine] = true
		if strings.HasPrefix(e.APIEngine, "custom-") {
			t.Errorf("custom engine %q is mapped", e.APIEngine)
		}
	}
	if got["oracle-ee"] {
		t.Error("oracle-ee must stay unmapped: its price rows are not distinguishable")
	}
	for _, want := range []string{"mysql", "postgres", "mariadb", "aurora-mysql", "aurora-postgresql",
		"sqlserver-ex", "sqlserver-web", "sqlserver-se", "sqlserver-ee", "oracle-se2"} {
		if !got[want] {
			t.Errorf("engine %q is not mapped", want)
		}
	}
	if len(engines) != 10 {
		t.Errorf("len = %d, want 10", len(engines))
	}

	// Each call must hand out its own slice so a caller cannot edit the default.
	engines[0].APIEngine = "changed"
	if DefaultRDSEngines()[0].APIEngine == "changed" {
		t.Error("DefaultRDSEngines shares state between calls")
	}
}

func TestNewFetcher_Defaults(t *testing.T) {
	f := NewFetcher()
	if f.BaseURL != "https://pricing.us-east-1.amazonaws.com" ||
		f.SpotURL != "https://spot-bid-advisor.s3.amazonaws.com/spot-advisor-data.json" {
		t.Errorf("urls = %q, %q", f.BaseURL, f.SpotURL)
	}
	if f.MaxRetries != 3 || f.RetryDelay != 2*time.Second {
		t.Errorf("retries = %d every %v", f.MaxRetries, f.RetryDelay)
	}
	if f.Client.Timeout != 30*time.Minute {
		t.Errorf("timeout = %v", f.Client.Timeout)
	}
	tr, ok := f.Client.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Errorf("transport %T does not honor the proxy environment", f.Client.Transport)
	}
}

func TestNewFetcher_TransportClonesDefault(t *testing.T) {
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Skipf("default transport is %T", http.DefaultTransport)
	}
	tr, ok := NewFetcher().Client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T", NewFetcher().Client.Transport)
	}

	if tr == def {
		t.Fatal("transport is the shared default: changing it would change every client in the process")
	}
	// A bare Transport has none of these, which would drop the dial timeout and
	// keep-alive of the default and leave idle connections unbounded.
	if tr.DialContext == nil {
		t.Error("DialContext is nil: the default dial timeout and keep-alive are lost")
	}
	if tr.Proxy == nil {
		t.Error("Proxy is nil: egress proxies would be ignored")
	}
	if tr.IdleConnTimeout != def.IdleConnTimeout || tr.MaxIdleConns != def.MaxIdleConns {
		t.Errorf("idle limits = %v/%d, want the default's %v/%d",
			tr.IdleConnTimeout, tr.MaxIdleConns, def.IdleConnTimeout, def.MaxIdleConns)
	}
	if tr.TLSHandshakeTimeout != def.TLSHandshakeTimeout {
		t.Errorf("TLSHandshakeTimeout = %v, want %v", tr.TLSHandshakeTimeout, def.TLSHandshakeTimeout)
	}
}

func TestFetch_NegativeMaxRetriesClamped(t *testing.T) {
	srv := newFakeAWS(t)
	path := "/offers/v1.0/aws/AmazonEC2/current/us-east-1/index.json"
	srv.handle(path, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	})
	f := srv.fetcher()
	f.MaxRetries = -3

	_, err := f.FetchRegion(context.Background(), "us-east-1", DefaultRDSEngines())
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "%!") || strings.Contains(err.Error(), "<nil>") {
		t.Errorf("error is malformed: %v", err)
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("error %q does not carry the underlying status", err)
	}
	// A negative count means "no retries", not "no attempt".
	if got := srv.hitCount("GET", path); got != 1 {
		t.Errorf("attempts = %d, want 1", got)
	}
}
