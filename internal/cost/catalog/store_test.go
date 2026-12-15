/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ardikabs/hibernator/internal/cost"
)

func newStore(t *testing.T) Store {
	t.Helper()
	return Store{Dir: filepath.Join(t.TempDir(), "cost-model")}
}

func writeSliceFile(t *testing.T, store Store, region string, data []byte) {
	t.Helper()
	dir := filepath.Join(store.Dir, providerDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, region+sliceExt), data, 0o644); err != nil {
		t.Fatalf("write slice %s: %v", region, err)
	}
}

func writeManifestFile(t *testing.T, store Store, data []byte) {
	t.Helper()
	if err := os.MkdirAll(store.Dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", store.Dir, err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, manifestFile), data, 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func marshalJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent: %v", err)
	}
	return b
}

func TestStore_LoadManifest(t *testing.T) {
	t.Run("valid v1 manifest", func(t *testing.T) {
		store := newStore(t)
		want := cost.Manifest{
			SchemaVersion: cost.CostModelSchemaVersion,
			Version:       "2026-12-15",
			GeneratedAt:   "2026-12-15T12:00:00Z",
			Providers: map[string]cost.ProviderManifest{
				"aws": {
					Regions: []string{"eu-west-1", "us-east-1"},
					Sources: []cost.SourceEntry{
						{Offer: OfferEC2, URL: "https://pricing.example/ec2", Version: "v1", PublishedAt: "2026-12-15T00:00:00Z"},
					},
				},
			},
		}
		writeManifestFile(t, store, marshalJSON(t, want))

		got, ok, err := store.LoadManifest()
		if err != nil || !ok {
			t.Fatalf("LoadManifest = ok %v, err %v, want true, nil", ok, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("LoadManifest mismatch:\n got %+v\nwant %+v", got, want)
		}
	})

	t.Run("missing manifest is not an error", func(t *testing.T) {
		store := newStore(t)
		got, ok, err := store.LoadManifest()
		if err != nil || ok {
			t.Fatalf("LoadManifest = ok %v, err %v, want false, nil", ok, err)
		}
		if !reflect.DeepEqual(got, cost.Manifest{}) {
			t.Errorf("got %+v, want zero manifest", got)
		}
	})

	t.Run("empty dir returns error", func(t *testing.T) {
		_, ok, err := Store{}.LoadManifest()
		if ok || err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("LoadManifest = ok %v, err %v, want directory error", ok, err)
		}
	})

	t.Run("invalid json returns error", func(t *testing.T) {
		store := newStore(t)
		writeManifestFile(t, store, []byte(`{"schemaVersion":`))

		_, ok, err := store.LoadManifest()
		if ok || err == nil {
			t.Fatalf("LoadManifest = ok %v, err %v, want error", ok, err)
		}
	})

	t.Run("unsupported schemaVersion returns error", func(t *testing.T) {
		for _, ver := range []string{"", "v2", "v0"} {
			store := newStore(t)
			m := cost.Manifest{
				SchemaVersion: ver,
				Version:       "2026-12-15",
				GeneratedAt:   "2026-12-15T12:00:00Z",
			}
			writeManifestFile(t, store, marshalJSON(t, m))

			_, ok, err := store.LoadManifest()
			if ok || err == nil || !strings.Contains(err.Error(), "schemaVersion") {
				t.Fatalf("ver=%q: LoadManifest = ok %v, err %v, want schemaVersion error", ver, ok, err)
			}
		}
	})

	t.Run("oversized manifest returns error", func(t *testing.T) {
		store := newStore(t)
		pad := strings.Repeat(" ", maxManifestBytes+1)
		writeManifestFile(t, store, []byte(`{"schemaVersion":"v1"}`+pad))

		_, ok, err := store.LoadManifest()
		if ok || err == nil || !strings.Contains(err.Error(), "too large") {
			t.Fatalf("LoadManifest = ok %v, err %v, want too large error", ok, err)
		}
	})
}

func TestStore_Load(t *testing.T) {
	t.Run("valid v1 slice", func(t *testing.T) {
		store := newStore(t)
		want := mustSlice(t, "eu-west-1", 0.2, 5)
		writeSliceFile(t, store, "eu-west-1", marshalJSON(t, want))

		got, ok, err := store.Load("eu-west-1")
		if err != nil || !ok {
			t.Fatalf("Load = ok %v, err %v, want true, nil", ok, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round trip changed the slice:\n got %+v\nwant %+v", got, want)
		}
	})

	t.Run("backward compat slice without schemaVersion", func(t *testing.T) {
		store := newStore(t)
		want := mustSlice(t, "us-east-1", 0.1, 3)
		want.SchemaVersion = ""
		writeSliceFile(t, store, "us-east-1", marshalJSON(t, want))

		got, ok, err := store.Load("us-east-1")
		if err != nil || !ok {
			t.Fatalf("Load = ok %v, err %v, want true, nil", ok, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round trip changed the slice:\n got %+v\nwant %+v", got, want)
		}
	})

	t.Run("unsupported schemaVersion rejected", func(t *testing.T) {
		store := newStore(t)
		bad := mustSlice(t, "us-east-1", 0.1, 3)
		bad.SchemaVersion = "v2"
		writeSliceFile(t, store, "us-east-1", marshalJSON(t, bad))

		_, ok, err := store.Load("us-east-1")
		if ok || err == nil || !strings.Contains(err.Error(), "schemaVersion") {
			t.Fatalf("Load = ok %v, err %v, want schemaVersion error", ok, err)
		}
	})

	t.Run("missing file is not an error", func(t *testing.T) {
		store := newStore(t)
		got, ok, err := store.Load("us-east-1")
		if err != nil || ok {
			t.Fatalf("Load = ok %v, err %v, want false, nil", ok, err)
		}
		if !reflect.DeepEqual(got, cost.RateCard{}) {
			t.Errorf("got %+v, want zero card", got)
		}
	})

	t.Run("empty dir returns error", func(t *testing.T) {
		_, ok, err := Store{}.Load("us-east-1")
		if ok || err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("Load = ok %v, err %v, want directory error", ok, err)
		}
	})

	t.Run("rejects invalid region", func(t *testing.T) {
		store := newStore(t)
		cases := []string{
			"",
			"../evil",
			"us-east-1/../../evil",
			"us-east-1/x",
			"US-EAST-1",
			"us-east-1.json",
			"us-east-1\x00",
			strings.Repeat("a", 40) + "-east-1",
		}
		for _, region := range cases {
			if _, ok, err := store.Load(region); ok || err == nil || !strings.Contains(err.Error(), "invalid region") {
				t.Errorf("Load(%q) = ok %v, err %v, want invalid region error", region, ok, err)
			}
		}
	})

	t.Run("corrupt and mismatched files return error", func(t *testing.T) {
		otherJSON := marshalJSON(t, mustSlice(t, "eu-west-1", 0.2, 3))

		spotMismatch := mustSlice(t, "us-east-1", 0.1, 3)
		ec2 := spotMismatch.Services["ec2"]
		ec2.SpotDiscountPct = map[string]map[string]map[string]float64{
			"us-east-1":  ec2.SpotDiscountPct["us-east-1"],
			"ap-south-1": {"linux": {"m5.large": 80}},
		}
		spotMismatch.Services["ec2"] = ec2

		cases := map[string]struct {
			content []byte
			want    string
		}{
			"empty file":         {[]byte(""), "us-east-1"},
			"truncated":          {[]byte(`{"provider":"aws","services":{"ec2":{"variants":{"os=li`), "us-east-1"},
			"not json":           {[]byte("\x00\x01garbage"), "us-east-1"},
			"wrong json type":    {[]byte(`[1,2,3]`), "us-east-1"},
			"null":               {[]byte(`null`), "no data for region us-east-1"},
			"empty object":       {[]byte(`{}`), "no data for region us-east-1"},
			"wrong field type":   {[]byte(`{"services":{"ec2":{"variants":{"os=linux":{"us-east-1":{"m5.large":"x"}}}}}}`), "us-east-1"},
			"other region data":  {otherJSON, "eu-west-1"},
			"other region spot":  {marshalJSON(t, spotMismatch), "ap-south-1"},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				store := newStore(t)
				writeSliceFile(t, store, "us-east-1", tc.content)

				_, ok, err := store.Load("us-east-1")
				if ok || err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Load = ok %v, err %v, want error containing %q", ok, err, tc.want)
				}
			})
		}
	})

	t.Run("rejects oversized file and accepts exact limit", func(t *testing.T) {
		store := newStore(t)
		pad := strings.Repeat(" ", maxSliceBytes+maxSliceSlackBytes+1)
		writeSliceFile(t, store, "us-east-1", []byte(`{}`+pad))

		_, ok, err := store.Load("us-east-1")
		if ok || err == nil || !strings.Contains(err.Error(), "too large") || !strings.Contains(err.Error(), "us-east-1") {
			t.Fatalf("Load = ok %v, err %v, want too large error naming us-east-1", ok, err)
		}

		valid := marshalJSON(t, mustSlice(t, "us-east-1", 0.1, 3))
		atLimit := append(append([]byte{}, valid...), []byte(strings.Repeat(" ", maxSliceBytes+maxSliceSlackBytes-len(valid)))...)
		writeSliceFile(t, store, "us-east-1", atLimit)

		if _, ok, err := store.Load("us-east-1"); err != nil || !ok {
			t.Fatalf("Load at exact limit = ok %v, err %v, want true, nil", ok, err)
		}
	})
}

func TestStore_Regions(t *testing.T) {
	t.Run("empty dir returns error", func(t *testing.T) {
		if _, err := (Store{}).Regions(); err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("Regions err = %v, want directory error", err)
		}
	})

	t.Run("lists only valid slice files sorted", func(t *testing.T) {
		store := newStore(t)

		got, err := store.Regions()
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("missing dir: Regions = %#v, %v, want empty non-nil slice", got, err)
		}

		dir := filepath.Join(store.Dir, providerDir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{
			"us-east-1.json", "eu-west-1.json", "ap-south-1.json",
			"notes.txt", "bad.json", "US-EAST-1.json", "us-east-1.json.tmp", ".us-east-2-123.tmp", "us-east-1",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(dir, "eu-central-1.json"), 0o755); err != nil {
			t.Fatal(err)
		}

		got, err = store.Regions()
		if err != nil {
			t.Fatalf("Regions: %v", err)
		}
		if want := []string{"ap-south-1", "eu-west-1", "us-east-1"}; !reflect.DeepEqual(got, want) {
			t.Errorf("Regions = %v, want %v", got, want)
		}
	})
}
