/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package audit

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valkey-io/valkey-go"
)

func sampleEntry(id string, ts time.Time) Entry {
	return Entry{
		ID:           id,
		Timestamp:    ts,
		Source:       SourceAPI,
		Outcome:      OutcomeAllowed,
		Actor:        "github:alice",
		ActorEmail:   "alice@example.com",
		ActorGroups:  []string{"team-a"},
		Action:       "plan.update",
		ResourceKind: "HibernatePlan",
		Namespace:    "team-a",
		Name:         "app",
		Summary:      "Updated HibernatePlan team-a/app",
		HTTPMethod:   "PUT",
		HTTPPath:     "/api/v1/plans/team-a/app",
	}
}

func TestMemoryStoreRingBufferAndDefaults(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	defaultStore := NewMemoryStore(0)
	assert.Equal(t, DefaultMemoryCapacity, defaultStore.Capacity())
	assert.Equal(t, BackendMemory, defaultStore.Backend())
	assert.Equal(t, 0, defaultStore.RetentionDays())

	store := NewMemoryStore(3)
	empty, err := store.List(ctx)
	require.NoError(t, err)
	assert.NotNil(t, empty)
	assert.Empty(t, empty)

	// Append 4 entries into capacity 3 -> e1 evicted, newest (e4) first.
	for i := 1; i <= 4; i++ {
		e := sampleEntry(fmt.Sprintf("e%d", i), base.Add(time.Duration(i)*time.Second))
		require.NoError(t, store.Append(ctx, e))
	}

	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"e4", "e3", "e2"}, []string{items[0].ID, items[1].ID, items[2].ID})

	// Auto-generates ID and UTC timestamp when omitted, and isolates ActorGroups.
	groups := []string{"grp-1"}
	require.NoError(t, store.Append(ctx, Entry{
		Source:      SourceKubernetes,
		Outcome:     OutcomeAllowed,
		Actor:       "alice",
		ActorGroups: groups,
		Action:      "plan.create",
		Summary:     "Created plan",
	}))
	groups[0] = "mutated"

	items, err = store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.True(t, strings.HasPrefix(items[0].ID, "aud:"), "expected generated aud: ID, got %q", items[0].ID)
	assert.False(t, items[0].Timestamp.IsZero())
	assert.Equal(t, time.UTC, items[0].Timestamp.Location())
	assert.Equal(t, []string{"grp-1"}, items[0].ActorGroups)
	require.NoError(t, store.Close())
}

func TestMemoryStoreConcurrentAccess(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore(25)
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 30 {
				e := sampleEntry(fmt.Sprintf("w%d-e%d", worker, i), base)
				require.NoError(t, store.Append(ctx, e))
				_, err := store.List(ctx)
				require.NoError(t, err)
			}
		}(g)
	}
	wg.Wait()

	items, err := store.List(ctx)
	require.NoError(t, err)
	assert.Len(t, items, 25)
}

// fakeRESPValkeyServer implements the minimal RESP2 command subset used by ValkeyStore.
type fakeRESPValkeyServer struct {
	ln     net.Listener
	mu     sync.Mutex
	lists  map[string][]string
	ttl    map[string]int64
	onExec func(cmd string, args []string) (string, bool)
}

func startFakeRESPValkeyServer(t *testing.T) *fakeRESPValkeyServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &fakeRESPValkeyServer{
		ln:    ln,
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

	t.Cleanup(func() { _ = ln.Close() })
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
	case "LPUSH":
		key := args[1]
		list := s.lists[key]
		for _, elem := range args[2:] {
			list = append([]string{elem}, list...)
		}
		s.lists[key] = list
		return fmt.Sprintf(":%d\r\n", len(list))
	case "LTRIM":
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
	case "EXPIRE":
		sec, _ := strconv.ParseInt(args[2], 10, 64)
		s.ttl[args[1]] = sec
		return ":1\r\n"
	default:
		return "+OK\r\n"
	}
}

func newTestValkeyClient(t *testing.T, addr string) valkey.Client {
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

func TestValkeyStoreAppendTrimExpireAndList(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClient(t, srv.addr())

	_, err := NewValkeyStore(nil)
	require.Error(t, err)

	defaultStore, err := NewValkeyStore(client)
	require.NoError(t, err)
	assert.Equal(t, BackendValkey, defaultStore.Backend())
	assert.Equal(t, DefaultValkeyCapacity, defaultStore.Capacity())
	assert.Equal(t, 30, defaultStore.RetentionDays())

	store, err := newValkeyStore(client, 3, DefaultValkeyTTL)
	require.NoError(t, err)

	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 4; i++ {
		require.NoError(t, store.Append(ctx, sampleEntry(fmt.Sprintf("v%d", i), base.Add(time.Duration(i)*time.Second))))
	}

	items, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, []string{"v4", "v3", "v2"}, []string{items[0].ID, items[1].ID, items[2].ID})

	srv.mu.Lock()
	assert.Equal(t, int64(DefaultValkeyTTL.Seconds()), srv.ttl[valkeyAuditEntriesKey])
	srv.mu.Unlock()

	// Closing a non-owning ValkeyStore leaves the shared client usable.
	require.NoError(t, store.Close())
	_, err = defaultStore.List(ctx)
	require.NoError(t, err)
}

func TestValkeyStoreListPropagatesError(t *testing.T) {
	ctx := context.Background()
	srv := startFakeRESPValkeyServer(t)
	client := newTestValkeyClient(t, srv.addr())

	srv.mu.Lock()
	srv.onExec = func(cmd string, _ []string) (string, bool) {
		if cmd == "LRANGE" {
			return "-ERR backend unavailable\r\n", true
		}
		return "", false
	}
	srv.mu.Unlock()

	store, err := NewValkeyStore(client)
	require.NoError(t, err)

	_, err = store.List(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "audit lrange")
}

type blockingStore struct {
	Store
	started chan struct{}
	release chan struct{}
	once    sync.Once
	err     error
}

func (b *blockingStore) Append(ctx context.Context, entry Entry) error {
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
		if b.err != nil {
			return b.err
		}
		return b.Store.Append(ctx, entry)
	case <-ctx.Done():
		return ctx.Err()
	}
}

type captureInfoSink struct {
	mu       sync.Mutex
	messages []string
	errors   []error
}

func (s *captureInfoSink) Init(logr.RuntimeInfo) {}
func (s *captureInfoSink) Enabled(int) bool      { return true }
func (s *captureInfoSink) Info(_ int, msg string, _ ...any) {
	s.mu.Lock()
	s.messages = append(s.messages, msg)
	s.mu.Unlock()
}
func (s *captureInfoSink) Error(err error, msg string, _ ...any) {
	s.mu.Lock()
	s.errors = append(s.errors, err)
	s.messages = append(s.messages, msg)
	s.mu.Unlock()
}
func (s *captureInfoSink) WithValues(...any) logr.LogSink { return s }
func (s *captureInfoSink) WithName(string) logr.LogSink   { return s }

func TestAsyncRecorderDrainAndNonBlockingOverflow(t *testing.T) {
	t.Run("drains all queued entries on Close", func(t *testing.T) {
		mem := NewMemoryStore(100)
		rec := NewAsyncRecorder(mem, logr.Discard())
		require.NotNil(t, rec)

		base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		for i := range 20 {
			rec.Record(sampleEntry(fmt.Sprintf("a%d", i), base.Add(time.Duration(i)*time.Second)))
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, rec.Close(ctx))
		// Idempotent Close and safe Record after Close.
		require.NoError(t, rec.Close(ctx))
		rec.Record(sampleEntry("after-close", base))

		items, err := mem.List(context.Background())
		require.NoError(t, err)
		assert.Len(t, items, 20)
	})

	t.Run("drops without blocking when buffer is full", func(t *testing.T) {
		mem := NewMemoryStore(10)
		bs := &blockingStore{
			Store:   mem,
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		sink := &captureInfoSink{}
		rec := newAsyncRecorder(bs, logr.New(sink), 2, 2*time.Second)

		base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
		// Entry 0 blocks the worker; entries 1 and 2 fill the 2-slot buffer; entry 3 must drop immediately.
		rec.Record(sampleEntry("b0", base))
		<-bs.started
		rec.Record(sampleEntry("b1", base))
		rec.Record(sampleEntry("b2", base))

		done := make(chan struct{})
		go func() {
			rec.Record(sampleEntry("b3-dropped", base))
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("Record blocked when buffer was full")
		}

		close(bs.release)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		require.NoError(t, rec.Close(ctx))

		items, err := mem.List(context.Background())
		require.NoError(t, err)
		assert.Len(t, items, 3, "b0, b1, b2 persisted while b3 dropped")

		sink.mu.Lock()
		assert.NotEmpty(t, sink.messages, "expected warning log on drop")
		sink.mu.Unlock()
	})

	t.Run("Close respects context deadline when store hangs", func(t *testing.T) {
		bs := &blockingStore{
			Store:   NewMemoryStore(10),
			started: make(chan struct{}),
			release: make(chan struct{}),
			err:     errors.New("unused"),
		}
		rec := newAsyncRecorder(bs, logr.Discard(), 2, 5*time.Second)
		rec.Record(sampleEntry("hang", time.Now().UTC()))
		<-bs.started

		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		err := rec.Close(ctx)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		select {
		case <-rec.done:
		default:
			t.Fatal("worker goroutine did not exit cleanly before Close returned")
		}
	})
}
