/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package catalog

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ardikabs/hibernator/internal/cost"
	"github.com/ardikabs/hibernator/internal/cost/ratesgen"
)

func newStore(t *testing.T) (Store, string) {
	t.Helper()
	root := t.TempDir()
	return Store{Dir: filepath.Join(root, "rates")}, root
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestStore_SaveLoadRoundTrip(t *testing.T) {
	store, _ := newStore(t)
	want := mustSlice(t, "eu-west-1", 0.2, 5)

	if err := store.Save("eu-west-1", want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, ok, err := store.Load("eu-west-1")
	if err != nil || !ok {
		t.Fatalf("Load = ok %v, err %v", ok, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip changed the slice:\n got %+v\nwant %+v", got, want)
	}

	path := filepath.Join(store.Dir, "aws", "eu-west-1.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, want 0644", info.Mode().Perm())
	}
	if names := dirNames(t, filepath.Dir(path)); !reflect.DeepEqual(names, []string{"eu-west-1.json"}) {
		t.Errorf("directory holds %v, want only the slice (no temp leftovers)", names)
	}
}

func TestStore_SaveReplacesExistingSlice(t *testing.T) {
	store, _ := newStore(t)
	if err := store.Save("us-east-1", mustSlice(t, "us-east-1", 0.1, 3)); err != nil {
		t.Fatal(err)
	}
	next := mustSlice(t, "us-east-1", 0.5, 3)
	if err := store.Save("us-east-1", next); err != nil {
		t.Fatal(err)
	}
	got, _, err := store.Load("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	if rate := got.Services["ec2"].Variants[keyLinux]["us-east-1"]["m5.large"]; rate != 0.5 {
		t.Errorf("m5.large = %v, want the replacement 0.5", rate)
	}
}

func TestStore_RejectsInvalidRegion(t *testing.T) {
	slice := mustSlice(t, "us-east-1", 0.1, 3)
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
		t.Run(region, func(t *testing.T) {
			store, root := newStore(t)

			if err := store.Save(region, slice); err == nil || !strings.Contains(err.Error(), "invalid region") {
				t.Errorf("Save err = %v, want an invalid region error", err)
			}
			if _, ok, err := store.Load(region); ok || err == nil || !strings.Contains(err.Error(), "invalid region") {
				t.Errorf("Load = ok %v, err %v, want an invalid region error", ok, err)
			}

			// Nothing may be created, inside or outside the store directory.
			if names := dirNames(t, root); len(names) != 0 {
				t.Errorf("created %v under %s", names, root)
			}
		})
	}
}

func TestStore_RejectsEmptyDir(t *testing.T) {
	err := Store{}.Save("us-east-1", mustSlice(t, "us-east-1", 0.1, 3))
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("err = %v", err)
	}
}

func TestStore_SaveRejectsSliceOfAnotherRegion(t *testing.T) {
	store, _ := newStore(t)

	err := store.Save("us-east-1", mustSlice(t, "eu-west-1", 0.2, 3))
	if err == nil || !strings.Contains(err.Error(), "eu-west-1") || !strings.Contains(err.Error(), "us-east-1") {
		t.Fatalf("err = %v, want both regions named", err)
	}
	if _, statErr := os.Stat(filepath.Join(store.Dir, "aws", "us-east-1.json")); !os.IsNotExist(statErr) {
		t.Errorf("a mismatched slice was written: %v", statErr)
	}
}

func TestStore_SaveRejectsSliceWithNoDataForRegion(t *testing.T) {
	store, _ := newStore(t)
	err := store.Save("us-east-1", cost.RateCard{Provider: "aws", DefaultRegion: "us-east-1"})
	if err == nil || !strings.Contains(err.Error(), "no data for region us-east-1") {
		t.Fatalf("err = %v", err)
	}
}

func TestStore_SaveRejectsSpotDataOfAnotherRegion(t *testing.T) {
	store, _ := newStore(t)
	slice := mustSlice(t, "us-east-1", 0.1, 3)
	ec2 := slice.Services["ec2"]
	ec2.SpotDiscountPct = map[string]map[string]map[string]float64{
		"us-east-1":  ec2.SpotDiscountPct["us-east-1"],
		"ap-south-1": {"linux": {"m5.large": 80}},
	}
	slice.Services["ec2"] = ec2

	err := store.Save("us-east-1", slice)
	if err == nil || !strings.Contains(err.Error(), "ap-south-1") {
		t.Fatalf("err = %v, want it to name ap-south-1", err)
	}
}

func TestStore_SaveIsAtomic(t *testing.T) {
	store, _ := newStore(t)
	path := filepath.Join(store.Dir, "aws", "us-east-1.json")
	if err := store.Save("us-east-1", mustSlice(t, "us-east-1", 0.1, 3)); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("marshal failure", func(t *testing.T) {
		bad := mustSlice(t, "us-east-1", 0.1, 3)
		bad.Services["ec2"].Variants[keyLinux]["us-east-1"]["m5.large"] = math.NaN()

		if err := store.Save("us-east-1", bad); err == nil {
			t.Fatal("Save accepted a slice that cannot be marshalled")
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(before) {
			t.Error("a failed save changed the previous file")
		}
		if names := dirNames(t, filepath.Dir(path)); !reflect.DeepEqual(names, []string{"us-east-1.json"}) {
			t.Errorf("directory holds %v after a failed save", names)
		}
	})

	t.Run("over the slice budget", func(t *testing.T) {
		big := mustSlice(t, "us-east-1", 0.1, 3)
		linux := big.Services["ec2"].Variants[keyLinux]["us-east-1"]
		for i := 0; i < 100000; i++ {
			linux[fmt.Sprintf("m5.big%d", i)] = 0.1
		}

		err := store.Save("us-east-1", big)
		if err == nil || !strings.Contains(err.Error(), "byte limit") {
			t.Fatalf("err = %v, want the byte limit error", err)
		}
		after, _ := os.ReadFile(path)
		if string(after) != string(before) {
			t.Error("an over-budget save changed the previous file")
		}
	})
}

func TestStore_SaveFailureCleansUpTempFile(t *testing.T) {
	store, _ := newStore(t)
	// A non-empty directory squats on the target name, so the final rename fails
	// after the temp file was fully written.
	target := filepath.Join(store.Dir, "aws", "us-east-1.json")
	if err := os.MkdirAll(filepath.Join(target, "keep"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := store.Save("us-east-1", mustSlice(t, "us-east-1", 0.1, 3)); err == nil {
		t.Fatal("Save succeeded over a directory")
	}
	if names := dirNames(t, filepath.Dir(target)); !reflect.DeepEqual(names, []string{"us-east-1.json"}) {
		t.Errorf("directory holds %v, want the temp file removed", names)
	}
}

func TestStore_LoadMissingFileIsNotAnError(t *testing.T) {
	store, _ := newStore(t)

	got, ok, err := store.Load("us-east-1")
	if err != nil || ok {
		t.Fatalf("Load = ok %v, err %v, want false, nil", ok, err)
	}
	if !reflect.DeepEqual(got, cost.RateCard{}) {
		t.Errorf("got %+v, want the zero card", got)
	}
}

func TestStore_LoadCorruptFileReturnsErrorNotPanic(t *testing.T) {
	otherJSON, err := ratesgen.MarshalCard(mustSlice(t, "eu-west-1", 0.2, 3), 0)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		content string
		want    string
	}{
		"empty file":        {"", "us-east-1"},
		"truncated":         {`{"provider":"aws","services":{"ec2":{"variants":{"os=li`, "us-east-1"},
		"not json":          {"\x00\x01garbage", "us-east-1"},
		"wrong json type":   {`[1,2,3]`, "us-east-1"},
		"null":              {`null`, "no data for region us-east-1"},
		"empty object":      {`{}`, "no data for region us-east-1"},
		"wrong field type":  {`{"services":{"ec2":{"variants":{"os=linux":{"us-east-1":{"m5.large":"x"}}}}}}`, "us-east-1"},
		"other region data": {string(otherJSON), "eu-west-1"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store, _ := newStore(t)
			dir := filepath.Join(store.Dir, "aws")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "us-east-1.json"), []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}

			_, ok, err := store.Load("us-east-1")
			if ok || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load = ok %v, err %v, want an error containing %q", ok, err, tc.want)
			}
		})
	}
}

func TestStore_RegionsListsOnlyValidSliceFiles(t *testing.T) {
	store, _ := newStore(t)

	got, err := store.Regions()
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("missing dir: Regions = %#v, %v, want an empty slice", got, err)
	}

	dir := filepath.Join(store.Dir, "aws")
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

	got, err = store.Regions()
	if err != nil {
		t.Fatalf("Regions: %v", err)
	}
	if want := []string{"ap-south-1", "eu-west-1", "us-east-1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Regions = %v, want %v", got, want)
	}
}

func TestStore_LoadRejectsOversizedFile(t *testing.T) {
	store, _ := newStore(t)
	dir := filepath.Join(store.Dir, "aws")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "us-east-1.json")

	// A file this size is valid JSON padded with spaces, so only the size check
	// can be what rejects it.
	pad := strings.Repeat(" ", maxSliceBytes+maxSliceSlackBytes+1)
	if err := os.WriteFile(path, []byte(`{}`+pad), 0o644); err != nil {
		t.Fatal(err)
	}

	_, ok, err := store.Load("us-east-1")
	if ok || err == nil || !strings.Contains(err.Error(), "too large") || !strings.Contains(err.Error(), "us-east-1") {
		t.Fatalf("Load = ok %v, err %v, want a too-large error naming the region", ok, err)
	}

	// Exactly at the limit still loads: the bound is a ceiling, not an off-by-one.
	valid, err := ratesgen.MarshalCard(mustSlice(t, "us-east-1", 0.1, 3), 0)
	if err != nil {
		t.Fatal(err)
	}
	atLimit := append(append([]byte{}, valid...), []byte(strings.Repeat(" ", maxSliceBytes+maxSliceSlackBytes-len(valid)))...)
	if err := os.WriteFile(path, atLimit, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.Load("us-east-1"); err != nil || !ok {
		t.Fatalf("Load of a file exactly at the limit = ok %v, err %v", ok, err)
	}
}

func TestStore_Has(t *testing.T) {
	store, _ := newStore(t)
	if err := store.Save("eu-west-1", mustSlice(t, "eu-west-1", 0.2, 5)); err != nil {
		t.Fatal(err)
	}

	t.Run("exists", func(t *testing.T) {
		ok, err := store.Has("eu-west-1")
		if err != nil || !ok {
			t.Errorf("Has = %v, %v; want true, nil", ok, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		ok, err := store.Has("us-east-1")
		if err != nil || ok {
			t.Errorf("Has = %v, %v; want false, nil", ok, err)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		empty, _ := newStore(t)
		ok, err := empty.Has("eu-west-1")
		if err != nil || ok {
			t.Errorf("Has = %v, %v; want false, nil", ok, err)
		}
	})
	t.Run("invalid region", func(t *testing.T) {
		for _, region := range []string{"", "../x", "eu-west-1/..", "EU-WEST-1"} {
			if ok, err := store.Has(region); err == nil || ok {
				t.Errorf("Has(%q) = %v, %v; want false and an error", region, ok, err)
			}
		}
	})
	t.Run("stat error", func(t *testing.T) {
		// A regular file in place of the aws directory: stat fails with ENOTDIR,
		// which is an error, not "missing".
		broken, _ := newStore(t)
		if err := os.MkdirAll(broken.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(broken.Dir, "aws"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if ok, err := broken.Has("eu-west-1"); err == nil || ok {
			t.Errorf("Has = %v, %v; want false and an error", ok, err)
		}
	})
}
