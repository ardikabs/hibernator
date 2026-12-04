/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package restore

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/ardikabs/hibernator/internal/wellknown"
)

func editEntry(ids ...string) Data {
	d := Data{
		Target:   "t",
		Executor: "rds",
		Version:  1,
		State:    map[string]any{},
		Status:   map[string]ResourceStatus{},
	}
	for _, id := range ids {
		d.State[id] = map[string]any{"id": id}
		d.Status[id] = ResourceStatus{}
	}
	return d
}

func TestSetExcludedIsAllOrNothing(t *testing.T) {
	d := editEntry("a", "b")

	err := d.SetExcluded([]string{"a", "zz"}, true)
	require.ErrorIs(t, err, ErrResourceNotFound)
	require.ErrorContains(t, err, "zz")
	require.False(t, d.Status["a"].Excluded, "nothing may change when any id is unknown")

	require.NoError(t, d.SetExcluded([]string{"a"}, true))
	require.True(t, d.Status["a"].Excluded)
	require.False(t, d.Status["b"].Excluded)

	require.NoError(t, d.SetExcluded([]string{"a"}, false))
	require.False(t, d.Status["a"].Excluded)
}

func TestSetExcludedCreatesMissingStatus(t *testing.T) {
	d := editEntry("a")
	d.Status = nil

	require.NoError(t, d.SetExcluded([]string{"a"}, true))
	require.True(t, d.Status["a"].Excluded)
}

func TestKeepOnly(t *testing.T) {
	d := editEntry("a", "b", "c")
	d.Status["c"] = ResourceStatus{Excluded: true, StaleCount: 2}

	require.NoError(t, d.KeepOnly([]string{"a", "c"}))
	require.False(t, d.Status["a"].Excluded)
	require.False(t, d.Status["c"].Excluded)
	require.Equal(t, 2, d.Status["c"].StaleCount, "other status fields are preserved")
	require.True(t, d.Status["b"].Excluded)

	before := editEntry("a", "b")
	d2 := editEntry("a", "b")
	err := d2.KeepOnly([]string{"a", "zz"})
	require.ErrorIs(t, err, ErrResourceNotFound)
	require.Equal(t, before, d2, "unknown id leaves the entry unchanged")
}

func TestReplaceStateAndDrop(t *testing.T) {
	d := editEntry("a", "b")

	require.NoError(t, d.ReplaceState("a", map[string]any{"id": "new"}))
	require.Equal(t, map[string]any{"id": "new"}, d.State["a"])
	require.ErrorIs(t, d.ReplaceState("missing", map[string]any{}), ErrResourceNotFound)
	require.NotContains(t, d.State, "missing")

	require.NoError(t, d.Drop("a"))
	require.NotContains(t, d.State, "a")
	require.NotContains(t, d.Status, "a")
	require.Contains(t, d.State, "b")

	require.ErrorIs(t, d.Drop("missing"), ErrResourceNotFound)
}

func TestParseBackupRejectsNonEntry(t *testing.T) {
	for _, raw := range []string{"[]", "{}", `{"replicas":3}`, "", "not json"} {
		_, err := ParseBackup([]byte(raw), "t")
		require.ErrorIs(t, err, ErrNotAnEntry, "input %q", raw)
	}

	_, err := ParseBackup([]byte(`{"target":"other","state":{"x":{}}}`), "t")
	require.ErrorIs(t, err, ErrCrossTarget)
	require.EqualError(t, err, `backup targets "other", not "t": refusing cross-target import`)

	want := editEntry("a")
	raw, err := json.Marshal(want)
	require.NoError(t, err)
	got, err := ParseBackup(raw, "t")
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestLoadStoreEntryRoundTrip(t *testing.T) {
	cm := &corev1.ConfigMap{}
	want := editEntry("a", "b")

	require.NoError(t, StoreEntry(cm, "t", want))
	require.Contains(t, cm.Data, "t.json")
	require.Equal(t, "t.json", EntryKey("t"))

	got, err := LoadEntry(cm, "t")
	require.NoError(t, err)
	require.Equal(t, want, got)

	_, err = LoadEntry(cm, "missing")
	require.ErrorIs(t, err, ErrTargetNotFound)
	require.EqualError(t, err, `target "missing" not found in restore point`)

	cm.Data["bad.json"] = "{not json"
	_, err = LoadEntry(cm, "bad")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrTargetNotFound)
}

func TestStampModified(t *testing.T) {
	cm := &corev1.ConfigMap{}
	at := time.Date(2026, 12, 4, 17, 30, 0, 0, time.FixedZone("WIB", 7*3600))

	StampModified(cm, "alice@example.com", at)

	require.Equal(t, "alice@example.com", cm.Annotations[wellknown.AnnotationRestoreModifiedBy])
	require.Equal(t, "2026-12-04T10:30:00Z", cm.Annotations[wellknown.AnnotationRestoreModifiedAt])
}

func TestTypedErrorsCarryIDsAndMatchSentinels(t *testing.T) {
	d := Data{Target: "db", State: map[string]any{"a": map[string]any{}}}
	var missing *ResourceNotFoundError
	require.ErrorAs(t, d.Drop("zz"), &missing)
	require.Equal(t, "zz", missing.ID)
	require.EqualError(t, d.Drop("zz"), `resource not found: "zz"`)

	_, err := ParseBackup([]byte(`{"target":"other"}`), "db")
	var cross *CrossTargetError
	require.ErrorAs(t, err, &cross)
	require.Equal(t, "other", cross.Backup)
	require.Equal(t, "db", cross.Want)
	require.ErrorIs(t, err, ErrCrossTarget)
}
