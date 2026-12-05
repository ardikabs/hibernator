/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package restore

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ardikabs/hibernator/internal/wellknown"
)

// Errors returned by the restore-entry edit helpers. Callers match them with
// errors.Is; the wrapped messages carry the offending target or resource.
var (
	// ErrTargetNotFound means the restore ConfigMap has no entry for the target.
	ErrTargetNotFound = errors.New("not found in restore point")

	// ErrResourceNotFound means a resource ID is not present in the entry's state.
	ErrResourceNotFound = errors.New("resource not found")

	// ErrCrossTarget means a backup belongs to a different target than the one being edited.
	ErrCrossTarget = errors.New("refusing cross-target import")

	// ErrNotAnEntry means a backup is not a restore entry (not a JSON object, or no target).
	ErrNotAnEntry = errors.New("not a restore entry")
)

// ResourceNotFoundError names the resource ID that is not in an entry's state. It matches
// ErrResourceNotFound with errors.Is.
type ResourceNotFoundError struct{ ID string }

func (e *ResourceNotFoundError) Error() string {
	return fmt.Sprintf("%s: %q", ErrResourceNotFound, e.ID)
}

func (e *ResourceNotFoundError) Is(target error) bool { return target == ErrResourceNotFound }

// CrossTargetError names the two targets of a refused cross-target import. It matches
// ErrCrossTarget with errors.Is.
type CrossTargetError struct{ Backup, Want string }

func (e *CrossTargetError) Error() string {
	return fmt.Sprintf("backup targets %q, not %q: %s", e.Backup, e.Want, ErrCrossTarget)
}

func (e *CrossTargetError) Is(target error) bool { return target == ErrCrossTarget }

// EntryKey returns the restore ConfigMap data key that holds a target's entry.
func EntryKey(target string) string {
	return target + ".json"
}

// LoadEntry decodes a target's entry from the restore ConfigMap.
func LoadEntry(cm *corev1.ConfigMap, target string) (Data, error) {
	raw, ok := cm.Data[EntryKey(target)]
	if !ok {
		return Data{}, fmt.Errorf("target %q %w", target, ErrTargetNotFound)
	}
	var d Data
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return Data{}, fmt.Errorf("decode restore entry for target %q: %w", target, err)
	}
	return d, nil
}

// StoreEntry encodes d into the restore ConfigMap under the target's key.
func StoreEntry(cm *corev1.ConfigMap, target string, d Data) error {
	raw, err := json.Marshal(&d)
	if err != nil {
		return fmt.Errorf("marshal restore data: %w", err)
	}
	if cm.Data == nil {
		cm.Data = make(map[string]string)
	}
	cm.Data[EntryKey(target)] = string(raw)
	return nil
}

// SetExcluded marks the given resources excluded (or included again). It is
// all-or-nothing: if any id is unknown, nothing changes.
func (d *Data) SetExcluded(ids []string, excluded bool) error {
	for _, id := range ids {
		if err := d.requireResource(id); err != nil {
			return err
		}
	}
	for _, id := range ids {
		d.setExcluded(id, excluded)
	}
	return nil
}

// KeepOnly includes the given resources and excludes every other one. If any
// id is unknown, nothing changes.
func (d *Data) KeepOnly(ids []string) error {
	keep := make(map[string]bool, len(ids))
	for _, id := range ids {
		if err := d.requireResource(id); err != nil {
			return err
		}
		keep[id] = true
	}
	for id := range d.State {
		d.setExcluded(id, !keep[id])
	}
	return nil
}

// ReplaceState overwrites the state of an existing resource.
func (d *Data) ReplaceState(id string, state map[string]any) error {
	if err := d.requireResource(id); err != nil {
		return err
	}
	d.State[id] = state
	return nil
}

// Drop removes a resource from State and Status.
func (d *Data) Drop(id string) error {
	if err := d.requireResource(id); err != nil {
		return err
	}
	delete(d.State, id)
	delete(d.Status, id)
	return nil
}

func (d *Data) requireResource(id string) error {
	if _, ok := d.State[id]; !ok {
		return &ResourceNotFoundError{ID: id}
	}
	return nil
}

func (d *Data) setExcluded(id string, excluded bool) {
	if d.Status == nil {
		d.Status = make(map[string]ResourceStatus)
	}
	st := d.Status[id]
	st.Excluded = excluded
	d.Status[id] = st
}

// ParseBackup decodes a whole-target backup file and checks that it belongs
// to target.
func ParseBackup(raw []byte, target string) (Data, error) {
	var d Data
	if err := json.Unmarshal(raw, &d); err != nil {
		return Data{}, fmt.Errorf("%w: %v", ErrNotAnEntry, err)
	}
	if d.Target == "" {
		return Data{}, fmt.Errorf("%w: missing target field", ErrNotAnEntry)
	}
	if d.Target != target {
		return Data{}, &CrossTargetError{Backup: d.Target, Want: target}
	}
	return d, nil
}

// DiffResourceIDs partitions the incoming resource set against the current
// one into added/removed/changed ID lists (sorted for stable output).
// Maps marshal with sorted keys, so byte comparison is deterministic.
func DiffResourceIDs(current, incoming Data) (added, removed, changed []string) {
	oldBytes := map[string][]byte{}
	for id, val := range current.State {
		raw, err := json.Marshal(val)
		if err != nil {
			continue
		}
		oldBytes[id] = raw
	}
	for id, val := range incoming.State {
		raw, err := json.Marshal(val)
		if err != nil {
			added = append(added, id)
			continue
		}
		old, ok := oldBytes[id]
		if !ok {
			added = append(added, id)
		} else if string(old) != string(raw) {
			changed = append(changed, id)
		}
	}
	for id := range current.State {
		if _, ok := incoming.State[id]; !ok {
			removed = append(removed, id)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	return added, removed, changed
}

// StampModified records who edited the restore ConfigMap by hand, and when.
func StampModified(cm *corev1.ConfigMap, by string, at time.Time) {
	if cm.Annotations == nil {
		cm.Annotations = make(map[string]string)
	}
	cm.Annotations[wellknown.AnnotationRestoreModifiedBy] = by
	cm.Annotations[wellknown.AnnotationRestoreModifiedAt] = at.UTC().Format(time.RFC3339)
}
