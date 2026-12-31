/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"

	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

func sampleActivityEvent(id string, ts time.Time) v1.ActivityEvent {
	return v1.ActivityEvent{
		Id:           id,
		Timestamp:    ts.UTC(),
		Category:     v1.ActivityCategoryPlan,
		Kind:         v1.ActivityEventKindPlanPhaseChanged,
		Severity:     v1.ActivitySeverityInfo,
		ResourceKind: v1.FleetStreamResourceKindHibernatePlan,
		Namespace:    "team-a",
		Name:         "app",
		Title:        "event " + id,
	}
}

func TestMemoryActivityStoreRingBufferAndDedupe(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	store := NewMemoryActivityStore(3)
	store.now = func() time.Time { return now }

	assert.Equal(t, 3, store.Capacity())
	assert.False(t, store.Enabled())

	// Empty list returns non-nil empty slice.
	empty, err := store.List(ctx)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)

	// Record 4 events into capacity 3: oldest ("e1") evicted, newest ("e4") first.
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("e%d", i)
		inserted, err := store.Record(ctx, sampleActivityEvent(id, now.Add(time.Duration(i)*time.Second)), "key-"+id)
		require.NoError(t, err)
		assert.True(t, inserted)
	}

	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"e4", "e3", "e2"}, []string{items[0].Id, items[1].Id, items[2].Id})

	// Duplicate within 60s dedupe window is skipped.
	inserted, err := store.Record(ctx, sampleActivityEvent("e4-dup", now), "key-e4")
	require.NoError(t, err)
	assert.False(t, inserted)

	// Advancing past dedupeTTL allows re-inserting and prunes expired dedupe entries.
	now = now.Add(defaultActivityDedupeTTL + time.Second)
	inserted, err = store.Record(ctx, sampleActivityEvent("e4-again", now), "key-e4")
	require.NoError(t, err)
	assert.True(t, inserted)

	store.mu.RLock()
	assert.Len(t, store.dedupe, 1, "expired dedupe keys must be pruned opportunistically")
	store.mu.RUnlock()

	require.NoError(t, store.Close())
}

func TestMemoryActivityStoreSeedIdempotencyAndCap(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	store := NewMemoryActivityStore(2)
	seedEvents := []v1.ActivityEvent{
		sampleActivityEvent("oldest", now.Add(-3*time.Minute)),
		sampleActivityEvent("middle", now.Add(-2*time.Minute)),
		sampleActivityEvent("newest", now.Add(-1*time.Minute)),
	}
	require.NoError(t, store.Seed(ctx, seedEvents))

	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, []string{"newest", "middle"}, []string{items[0].Id, items[1].Id})

	// Seeding again when non-empty must be a no-op.
	require.NoError(t, store.Seed(ctx, []v1.ActivityEvent{sampleActivityEvent("other", now)}))
	items, err = store.List(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"newest", "middle"}, []string{items[0].Id, items[1].Id})
}

func TestMemoryActivityStoreConcurrentAccess(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryActivityStore(20)
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 25 {
				id := fmt.Sprintf("w%d-e%d", worker, i)
				_, _ = store.Record(ctx, sampleActivityEvent(id, base), id)
				_, _ = store.List(ctx)
			}
		}(g)
	}
	wg.Wait()

	items, err := store.List(ctx)
	require.NoError(t, err)
	assert.Len(t, items, 20)
}

// fakeRESPValkeyServer is a minimal in-memory RESP2 server supporting the exact
// Valkey commands used by ValkeyActivityStore (SET NX EX, LPUSH, RPUSH, DEL,
// LTRIM, LRANGE, LLEN, EXPIRE) so ValkeyActivityStore can be tested through a
// real valkey.Client.
type fakeRESPValkeyServer struct {
	ln     net.Listener
	mu     sync.Mutex
	kv     map[string]string
	lists  map[string][]string
	ttl    map[string]int64
	calls  [][]string
	onExec func(cmd string, args []string) (string, bool)
	closed bool
}

func startFakeRESPValkeyServer(t *testing.T) *fakeRESPValkeyServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &fakeRESPValkeyServer{
		ln:    ln,
		kv:    make(map[string]string),
		lists: make(map[string][]string),
		ttl:   make(map[string]int64),
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConn(conn)
		}
	}()

	t.Cleanup(func() {
		srv.mu.Lock()
		srv.closed = true
		srv.mu.Unlock()
		_ = ln.Close()
	})
	return srv
}

func (s *fakeRESPValkeyServer) addr() string { return s.ln.Addr().String() }

func (s *fakeRESPValkeyServer) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)

	for {
		args, err := readRESPArray(r)
		if err != nil {
			return
		}
		if len(args) == 0 {
			continue
		}
		resp := s.exec(args)
		if _, err := w.WriteString(resp); err != nil {
			return
		}
		if err := w.Flush(); err != nil {
			return
		}
	}
}

func readRESPArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, n)
	for range n {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimSuffix(strings.TrimSuffix(lenLine, "\n"), "\r")
		size, err := strconv.Atoi(strings.TrimPrefix(lenLine, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, size+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		out = append(out, string(buf[:size]))
	}
	return out, nil
}

func (s *fakeRESPValkeyServer) exec(args []string) string {
	cmd := strings.ToUpper(args[0])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, append([]string(nil), args...))
	if s.onExec != nil {
		if resp, handled := s.onExec(cmd, args); handled {
			return resp
		}
	}

	switch cmd {
	case "HELLO":
		return "-ERR unknown command 'HELLO'\r\n"
	case "CLIENT":
		return "+OK\r\n"
	case "PING":
		return "+PONG\r\n"
	case "SET":
		if len(args) < 3 {
			return "-ERR wrong number of arguments\r\n"
		}
		key, val := args[1], args[2]
		nx := false
		for i := 3; i < len(args); i++ {
			if strings.EqualFold(args[i], "NX") {
				nx = true
			}
			if strings.EqualFold(args[i], "EX") && i+1 < len(args) {
				if sec, err := strconv.ParseInt(args[i+1], 10, 64); err == nil {
					s.ttl[key] = sec
				}
				i++
			}
		}
		if nx {
			if _, exists := s.kv[key]; exists {
				return "$-1\r\n"
			}
		}
		s.kv[key] = val
		return "+OK\r\n"
	case "LPUSH":
		if len(args) < 3 {
			return "-ERR wrong number of arguments\r\n"
		}
		key := args[1]
		list := s.lists[key]
		for _, elem := range args[2:] {
			list = append([]string{elem}, list...)
		}
		s.lists[key] = list
		return fmt.Sprintf(":%d\r\n", len(list))
	case "RPUSH":
		if len(args) < 3 {
			return "-ERR wrong number of arguments\r\n"
		}
		key := args[1]
		s.lists[key] = append(s.lists[key], args[2:]...)
		return fmt.Sprintf(":%d\r\n", len(s.lists[key]))
	case "DEL":
		if len(args) < 2 {
			return "-ERR wrong number of arguments\r\n"
		}
		var removed int
		for _, key := range args[1:] {
			if _, ok := s.kv[key]; ok {
				delete(s.kv, key)
				removed++
			}
			if _, ok := s.lists[key]; ok {
				delete(s.lists, key)
				removed++
			}
			delete(s.ttl, key)
		}
		return fmt.Sprintf(":%d\r\n", removed)
	case "LTRIM":
		if len(args) != 4 {
			return "-ERR wrong number of arguments\r\n"
		}
		key := args[1]
		start, _ := strconv.Atoi(args[2])
		stop, _ := strconv.Atoi(args[3])
		list := s.lists[key]
		if start < 0 {
			start = 0
		}
		if stop >= len(list) {
			stop = len(list) - 1
		}
		if start > stop || start >= len(list) {
			s.lists[key] = nil
		} else {
			s.lists[key] = append([]string(nil), list[start:stop+1]...)
		}
		return "+OK\r\n"
	case "LRANGE":
		if len(args) != 4 {
			return "-ERR wrong number of arguments\r\n"
		}
		key := args[1]
		start, _ := strconv.Atoi(args[2])
		stop, _ := strconv.Atoi(args[3])
		list := s.lists[key]
		if start < 0 {
			start = 0
		}
		if stop >= len(list) {
			stop = len(list) - 1
		}
		if start > stop || start >= len(list) {
			return "*0\r\n"
		}
		slice := list[start : stop+1]
		var b strings.Builder
		fmt.Fprintf(&b, "*%d\r\n", len(slice))
		for _, item := range slice {
			fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(item), item)
		}
		return b.String()
	case "LLEN":
		if len(args) != 2 {
			return "-ERR wrong number of arguments\r\n"
		}
		return fmt.Sprintf(":%d\r\n", len(s.lists[args[1]]))
	case "EXPIRE":
		if len(args) != 3 {
			return "-ERR wrong number of arguments\r\n"
		}
		sec, _ := strconv.ParseInt(args[2], 10, 64)
		s.ttl[args[1]] = sec
		return ":1\r\n"
	default:
		return "+OK\r\n"
	}
}

func newTestValkeyClientForActivity(t *testing.T, addr string) valkey.Client {
	t.Helper()
	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:       []string{addr},
		ForceSingleClient: true,
		DisableCache:      true,
		AlwaysRESP2:       true,
	})
	require.NoError(t, err)
	t.Cleanup(client.Close)
	return client
}

func TestValkeyActivityStoreRecordDedupeTrimAndSeed(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClientForActivity(t, srv.addr())

	// Nil client rejected.
	_, err := NewValkeyActivityStore(nil)
	require.Error(t, err)

	replicaA, err := newValkeyActivityStore(client, 3)
	require.NoError(t, err)
	replicaB, err := newValkeyActivityStore(client, 3)
	require.NoError(t, err)
	assert.True(t, replicaA.Enabled())
	assert.Equal(t, 3, replicaA.Capacity())

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	// Cold-start seeding: replica A seeds empty Valkey; replica B sees LLEN > 0 and no-ops.
	require.NoError(t, replicaA.Seed(ctx, []v1.ActivityEvent{
		sampleActivityEvent("seed-1", now.Add(-2*time.Minute)),
		sampleActivityEvent("seed-2", now.Add(-1*time.Minute)),
	}))
	require.NoError(t, replicaB.Seed(ctx, []v1.ActivityEvent{
		sampleActivityEvent("seed-other", now),
	}))

	items, err := replicaA.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, []string{"seed-2", "seed-1"}, []string{items[0].Id, items[1].Id})

	// Multi-replica dedupe via SET NX: replica A wins, replica B gets inserted=false.
	insertedA, err := replicaA.Record(ctx, sampleActivityEvent("live-1", now), "plan.failed|HibernatePlan|team-a/app|10")
	require.NoError(t, err)
	assert.True(t, insertedA)

	insertedB, err := replicaB.Record(ctx, sampleActivityEvent("live-1", now), "plan.failed|HibernatePlan|team-a/app|10")
	require.NoError(t, err)
	assert.False(t, insertedB, "second replica with same dedupeKey must be deduplicated")

	// Capacity bound (LTRIM 0 2): adding live-2 evicts seed-1.
	inserted2, err := replicaB.Record(ctx, sampleActivityEvent("live-2", now.Add(time.Second)), "plan.recovered|HibernatePlan|team-a/app|11")
	require.NoError(t, err)
	assert.True(t, inserted2)

	items, err = replicaA.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"live-2", "live-1", "seed-2"}, []string{items[0].Id, items[1].Id, items[2].Id})

	// Verify 7d EXPIRE was applied to the events list.
	srv.mu.Lock()
	assert.Equal(t, int64(defaultActivityValkeyTTL.Seconds()), srv.ttl[valkeyActivityEventsKey])
	srv.mu.Unlock()

	// Closing a non-owning ValkeyActivityStore must leave the shared client usable.
	require.NoError(t, replicaA.Close())
	_, err = replicaB.List(ctx)
	require.NoError(t, err)
}

func TestValkeyActivityStoreSeedLockSkipsContendedReplica(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClientForActivity(t, srv.addr())

	// Pre-hold the seed lock as if another replica is mid-seed.
	srv.mu.Lock()
	srv.kv[valkeyActivitySeedLockKey] = "1"
	srv.mu.Unlock()

	store, err := newValkeyActivityStore(client, 5)
	require.NoError(t, err)
	require.NoError(t, store.Seed(ctx, []v1.ActivityEvent{
		sampleActivityEvent("seed-blocked", time.Now().UTC()),
	}))

	items, err := store.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, items, "replica that loses seed-lock NX must not push duplicates")
}

func TestValkeyActivityStoreSeedRPUSHPreservesConcurrentLiveEventAndReleasesLock(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClientForActivity(t, srv.addr())

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	livePayload, err := json.Marshal(sampleActivityEvent("live-concurrent", now))
	require.NoError(t, err)

	// Simulate a live Record (LPUSH) landing right between Seed's LLEN==0 check and RPUSH.
	injected := false
	srv.mu.Lock()
	srv.onExec = func(cmd string, args []string) (string, bool) {
		if cmd == "RPUSH" && !injected {
			injected = true
			srv.lists[valkeyActivityEventsKey] = append([]string{string(livePayload)}, srv.lists[valkeyActivityEventsKey]...)
		}
		return "", false
	}
	srv.mu.Unlock()

	store, err := newValkeyActivityStore(client, 3)
	require.NoError(t, err)

	require.NoError(t, store.Seed(ctx, []v1.ActivityEvent{
		sampleActivityEvent("seed-1", now.Add(-3*time.Minute)),
		sampleActivityEvent("seed-2", now.Add(-2*time.Minute)),
		sampleActivityEvent("seed-3", now.Add(-1*time.Minute)),
	}))

	// Live event must remain at index 0, followed by newest seeded events; oldest seed-1 trimmed.
	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"live-concurrent", "seed-3", "seed-2"}, []string{items[0].Id, items[1].Id, items[2].Id})

	// Seed lock must be deleted once Seed finishes.
	srv.mu.Lock()
	_, lockHeld := srv.kv[valkeyActivitySeedLockKey]
	srv.mu.Unlock()
	assert.False(t, lockHeld, "seed-lock must be released after Seed completes")
}

func TestValkeyActivityStoreSeedReleasesLockOnError(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClientForActivity(t, srv.addr())

	failOnce := true
	srv.mu.Lock()
	srv.onExec = func(cmd string, _ []string) (string, bool) {
		if cmd == "RPUSH" && failOnce {
			failOnce = false
			return "-ERR transient rpush failure\r\n", true
		}
		return "", false
	}
	srv.mu.Unlock()

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	store, err := newValkeyActivityStore(client, 5)
	require.NoError(t, err)

	seedEvents := []v1.ActivityEvent{
		sampleActivityEvent("seed-1", now.Add(-2*time.Minute)),
		sampleActivityEvent("seed-2", now.Add(-1*time.Minute)),
	}
	require.Error(t, store.Seed(ctx, seedEvents))

	// Lock must be released on failure so another replica can immediately seed.
	srv.mu.Lock()
	_, lockHeld := srv.kv[valkeyActivitySeedLockKey]
	srv.mu.Unlock()
	assert.False(t, lockHeld, "seed-lock must be released after a failed Seed")

	require.NoError(t, store.Seed(ctx, seedEvents))
	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, []string{"seed-2", "seed-1"}, []string{items[0].Id, items[1].Id})
}

func TestValkeyActivityStoreRecordRollsBackDedupeKeyOnLPUSHFailure(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClientForActivity(t, srv.addr())

	failOnce := true
	srv.mu.Lock()
	srv.onExec = func(cmd string, _ []string) (string, bool) {
		if cmd == "LPUSH" && failOnce {
			failOnce = false
			return "-ERR transient lpush failure\r\n", true
		}
		return "", false
	}
	srv.mu.Unlock()

	store, err := newValkeyActivityStore(client, 5)
	require.NoError(t, err)

	ev := sampleActivityEvent("evt-retry", time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))
	const dedupeKey = "plan.failed|HibernatePlan|team-a/app|99"

	inserted, err := store.Record(ctx, ev, dedupeKey)
	require.Error(t, err)
	assert.False(t, inserted)

	// Dedupe key must have been deleted on LPUSH failure.
	srv.mu.Lock()
	_, stillDeduped := srv.kv[valkeyActivityDedupeKey(dedupeKey)]
	srv.mu.Unlock()
	assert.False(t, stillDeduped, "dedupe key must be rolled back when LPUSH fails")

	// Retry with the same dedupeKey must now succeed.
	inserted, err = store.Record(ctx, ev, dedupeKey)
	require.NoError(t, err)
	assert.True(t, inserted)

	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "evt-retry", items[0].Id)
}
