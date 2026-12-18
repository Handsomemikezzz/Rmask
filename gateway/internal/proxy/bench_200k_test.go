package proxy

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"rmask/core/engine"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/redisstore"
	"rmask/llm/audit"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/store"
)

// TestBench200kScope measures the gateway against real Redis with a scope of
// 200,000 encrypted mappings. It is slow, so it only runs on request:
//
//	RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m
//
// Latency is measured in-process around Handler.ServeHTTP with a loopback
// upstream that echoes its input; the same requests sent straight to that
// upstream give the baseline, so "extra" is gateway time.
func TestBench200kScope(t *testing.T) {
	if os.Getenv("RMASK_BENCH_200K") != "1" {
		t.Skip("set RMASK_BENCH_200K=1 to run the 200,000-mapping Redis benchmark")
	}
	const (
		bigScope    = 200000
		smallScope  = 20000
		tenants     = 4
		perRequest  = 20
		sequential  = 300
		concurrency = 8 // goroutines per tenant
		perWorker   = 40
	)
	addr := startRedisServer(t)
	client := redisClient(t, addr)
	up := httptest.NewServer(chatEcho(t, nil))
	defer up.Close()
	cfg := benchConfig(t, up.URL, tenants)
	db := redisstore.NewRedis(client, cfg.Store)
	ctx := context.Background()

	var peakHeap atomic.Uint64
	stopSampler := sampleHeap(&peakHeap)
	defer stopSampler()

	fillStart := time.Now()
	for i := range tenants {
		n := smallScope
		if i == 0 {
			n = bigScope
		}
		fillScope(t, db, cfg, i, n)
	}
	t.Logf("fill: %d + %d x %d mappings written in %v", bigScope, tenants-1, smallScope, time.Since(fillStart).Round(time.Millisecond))
	t.Logf("redis after fill: %s", redisMemory(t, client))

	baseline := measureBaseline(t, up.URL, sequential, perRequest)
	t.Logf("baseline (loopback upstream only): %s", baseline)

	value := func(tenant, i int) string { return fmt.Sprintf("Zq%07dBenchT%dQ9", i, tenant) }
	request := func(tenant, reused, fresh int, rng *rand.Rand) (string, string) {
		var lines []string
		for range reused {
			lines = append(lines, fmt.Sprintf("token_%d=%s", len(lines), value(tenant, rng.IntN(scopeSize(tenant)))))
		}
		for range fresh {
			lines = append(lines, fmt.Sprintf("token_%d=Fresh%016xT%dQ9", len(lines), rng.Uint64(), tenant))
		}
		text := "deploy notes\n" + strings.Join(lines, "\n")
		return chatBody(text), text
	}
	run := func(h *Handler, tenant int, body, text string) time.Duration {
		req := httptest.NewRequest(http.MethodPost, routes[1].path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+benchKey(tenant))
		rec := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(rec, req)
		d := time.Since(start)
		if rec.Code != 200 || chatContent(t, rec.Body.Bytes()) != text {
			t.Fatalf("benchmark request failed: %d", rec.Code)
		}
		return d
	}
	newHandler := func() *Handler {
		h, err := New(Options{Config: cfg, Store: db, Audit: audit.New(io.Discard)})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	rng := rand.New(rand.NewPCG(1, 2))

	// 1. Cold cache: a new replica's first request loads the 200k matcher.
	var cold []time.Duration
	var coldDecrypts []int64
	var coldBytes []netBytes
	var warm *Handler
	for range 3 {
		h := newHandler()
		body, text := request(0, perRequest, 0, rng)
		d0, n0 := keys.Decryptions(), redisNet(t, client)
		cold = append(cold, run(h, 0, body, text))
		coldDecrypts = append(coldDecrypts, keys.Decryptions()-d0)
		coldBytes = append(coldBytes, redisNet(t, client).minus(n0))
		warm = h
	}
	t.Logf("cold first request on a 200k scope: latencies %v; decryptions %v; redis bytes %v", cold, coldDecrypts, coldBytes)

	phase := func(name string, reused, fresh int) {
		var lat []time.Duration
		d0, n0 := keys.Decryptions(), redisNet(t, client)
		for range sequential {
			body, text := request(0, reused, fresh, rng)
			lat = append(lat, run(warm, 0, body, text))
		}
		net := redisNet(t, client).minus(n0)
		t.Logf("%s (%d requests, %d reused + %d new values each): %s; decryptions/request %.1f; redis bytes/request in %d out %d",
			name, sequential, reused, fresh, summarize(lat), float64(keys.Decryptions()-d0)/sequential,
			net.in/sequential, net.out/sequential)
	}
	// 2. Warm cache, reuse only: no version change, so no matcher rebuild.
	phase("warm reuse-only", perRequest, 0)
	// 3. Warm cache with new values: each request adds two mappings.
	phase("warm with new values", perRequest-2, 2)

	// 4. Several tenants concurrently on one replica. Load the smaller
	// tenants' matchers first so this phase measures the warm steady state.
	for tenant := 1; tenant < tenants; tenant++ {
		body, text := request(tenant, perRequest, 0, rng)
		d0 := keys.Decryptions()
		d := run(warm, tenant, body, text)
		t.Logf("cold first request on a %d-mapping scope (tenant %d): %v; decryptions %d", smallScope, tenant, d.Round(time.Millisecond), keys.Decryptions()-d0)
	}
	var mu sync.Mutex
	var lat []time.Duration
	var wg sync.WaitGroup
	d0, n0 := keys.Decryptions(), redisNet(t, client)
	start := time.Now()
	for tenant := range tenants {
		for w := range concurrency {
			wg.Add(1)
			go func(tenant int, seed uint64) {
				defer wg.Done()
				r := rand.New(rand.NewPCG(seed, uint64(tenant)))
				for range perWorker {
					body, text := request(tenant, perRequest-1, 1, r)
					d := run(warm, tenant, body, text)
					mu.Lock()
					lat = append(lat, d)
					mu.Unlock()
				}
			}(tenant, uint64(w))
		}
	}
	wg.Wait()
	elapsed := time.Since(start)
	total := len(lat)
	net := redisNet(t, client).minus(n0)
	t.Logf("multi-tenant concurrent (%d tenants x %d workers, %d requests, %d reused + 1 new each): %s; %.0f requests/s; decryptions/request %.1f; redis bytes/request in %d out %d",
		tenants, concurrency, total, perRequest-1, summarize(lat), float64(total)/elapsed.Seconds(),
		float64(keys.Decryptions()-d0)/float64(total), net.in/int64(total), net.out/int64(total))

	stopSampler()
	var usage syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &usage)
	t.Logf("go process: peak heap in use %.1f MiB; max RSS %.1f MiB (ru_maxrss; bytes on macOS)",
		float64(peakHeap.Load())/(1<<20), float64(usage.Maxrss)/(1<<20))
	t.Logf("redis at end: %s", redisMemory(t, client))
	_ = ctx
}

func scopeSize(tenant int) int {
	if tenant == 0 {
		return 200000
	}
	return 20000
}

func benchKey(tenant int) string { return fmt.Sprintf("bench-virtual-key-%d", tenant) }

func benchConfig(t *testing.T, upstream string, tenants int) *config.Config {
	t.Helper()
	env := []byte("32bytes-of-synthetic-bench-kek!!")
	t.Setenv(keyEnv, string(env))
	t.Setenv(upstreamEnv, upstreamKey)
	provider, err := keys.NewLocalKeyProvider(env)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(aad []byte) string {
		out, err := provider.Wrap(context.Background(), env, aad)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(out)
	}
	var spec strings.Builder
	fmt.Fprintf(&spec, "kek: { env: %s }\nstorage: { backend: memory }\ntenants:\n", keyEnv)
	for i := range tenants {
		id := fmt.Sprintf("bench-%d", i)
		hash := authn.HashKey(benchKey(i))
		fmt.Fprintf(&spec, `  - id: %s
    keys:
      wrapped_hmac_root: %s
      wrapped_deks: {"1": %s}
    upstreams:
      - { id: chat, url: %s, protocol: openai-chat, credential_env: %s }
    virtual_keys:
      - { key_id: k%d, hash: %s, principal_id: bench-principal }
    limits: { concurrency: 64 }
`, id, wrap(keys.RootAAD(id)), wrap(keys.DEKAAD(id, 1)), upstream, upstreamEnv, i, hex.EncodeToString(hash[:]))
	}
	cfg, err := config.Load(context.Background(), strings.NewReader(spec.String()))
	if err != nil {
		t.Fatalf("bench config: %v", err)
	}
	return cfg
}

// fillScope writes n encrypted mappings to the tenant's default scope for the
// benchmark principal, exactly as the gateway would have committed them.
func fillScope(t *testing.T, db store.Store, cfg *config.Config, tenant, n int) {
	t.Helper()
	ctx := context.Background()
	ten := cfg.Tenants[fmt.Sprintf("bench-%d", tenant)]
	id, err := identity.ComputeScopeID(ten.Keys.TenantScopeHMACKey(), "bench-principal", "")
	if err != nil {
		t.Fatal(err)
	}
	scope := store.Scope{Tenant: ten.ID, ID: id}
	idKey, indexKey := ten.Keys.ScopeIDHMACKey(id), ten.Keys.ScopeIndexHMACKey(id)
	var meta store.ScopeMeta
	batches := 0
	batch := make([]store.Record, 0, store.MaxNew)
	flush := func() {
		batches++
		res, err := db.Commit(ctx, scope, store.CommitRequest{IdemKey: []byte(fmt.Sprintf("fill-%d-%d", tenant, batches)),
			Epoch: meta.Epoch, LeaseTTL: time.Second, New: batch})
		if err != nil {
			t.Fatalf("fill commit: %v", err)
		}
		meta, batch = res.Meta, batch[:0]
	}
	used := make(map[string]bool, n)
	for i := range n {
		v := fmt.Sprintf("Zq%07dBenchT%dQ9", i, tenant)
		var pick string
		for ctr := uint32(0); pick == ""; ctr++ {
			cand, err := keys.DeriveID(idKey, "TOKEN", v, ctr)
			if err == nil && !used[cand] {
				pick = cand
			}
		}
		used[pick] = true
		blind := keys.BlindIndex(indexKey, v)
		rec := store.Record{ID: pick, Kind: "TOKEN", BlindIndex: hex.EncodeToString(blind[:])}
		rec.Encrypted, err = ten.Keys.Encrypt(id, engine.Format("TOKEN", pick), "TOKEN", v)
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, rec)
		if len(batch) == store.MaxNew {
			flush()
		}
	}
	if len(batch) != 0 {
		flush()
	}
	if m, ok, err := db.Meta(ctx, scope); err != nil || !ok || m.Version != uint64(batches) {
		t.Fatalf("fill did not commit every batch: %v", err)
	}
}

func measureBaseline(t *testing.T, upstream string, n, values int) string {
	t.Helper()
	var lines []string
	for i := range values {
		lines = append(lines, fmt.Sprintf("token_%d=Zq%07dBenchT0Q9", i, i))
	}
	body := chatBody("deploy notes\n" + strings.Join(lines, "\n"))
	var lat []time.Duration
	for range n {
		start := time.Now()
		res, err := http.Post(upstream+routes[1].path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		lat = append(lat, time.Since(start))
	}
	return summarize(lat)
}

func summarize(lat []time.Duration) string {
	sorted := append([]time.Duration(nil), lat...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	at := func(q float64) time.Duration {
		return sorted[min(len(sorted)-1, int(q*float64(len(sorted))))].Round(10 * time.Microsecond)
	}
	return fmt.Sprintf("p50 %v p95 %v p99 %v max %v", at(0.50), at(0.95), at(0.99), sorted[len(sorted)-1].Round(10*time.Microsecond))
}

type netBytes struct{ in, out int64 }

func (a netBytes) minus(b netBytes) netBytes { return netBytes{a.in - b.in, a.out - b.out} }
func (a netBytes) String() string            { return fmt.Sprintf("in %d out %d", a.in, a.out) }

// redisNet reads the server's network counters: "in" is what the gateway
// wrote to Redis, "out" what it read back (each INFO call adds a little).
func redisNet(t *testing.T, client *redis.Client) netBytes {
	t.Helper()
	info := redisInfo(t, client, "stats")
	in, _ := strconv.ParseInt(info["total_net_input_bytes"], 10, 64)
	out, _ := strconv.ParseInt(info["total_net_output_bytes"], 10, 64)
	return netBytes{in, out}
}

func redisMemory(t *testing.T, client *redis.Client) string {
	info := redisInfo(t, client, "memory")
	return fmt.Sprintf("used_memory %s (%s), used_memory_peak %s", info["used_memory"], info["used_memory_human"], info["used_memory_peak_human"])
}

func redisInfo(t *testing.T, client *redis.Client, section string) map[string]string {
	t.Helper()
	raw, err := client.Info(context.Background(), section).Result()
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string)
	for _, line := range strings.Split(raw, "\r\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			out[k] = v
		}
	}
	return out
}

func sampleHeap(peak *atomic.Uint64) func() {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapInuse > peak.Load() {
				peak.Store(m.HeapInuse)
			}
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}
