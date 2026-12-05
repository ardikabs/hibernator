/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package scheduler

import (
	"sync"
	"time"
)

// locations caches time.LoadLocation results by name. LoadLocation reads the tz
// database from disk on every call, and the schedule is evaluated on every
// reconcile, so repeated lookups of the same zone are pure file I/O. A
// *time.Location is immutable and safe to share.
var locations sync.Map // string -> *time.Location

// loadLocation is time.LoadLocation with a process-wide cache. Failed lookups are
// not cached, so a bad name keeps returning its error.
func loadLocation(name string) (*time.Location, error) {
	if loc, ok := locations.Load(name); ok {
		return loc.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	locations.Store(name, loc)
	return loc, nil
}
