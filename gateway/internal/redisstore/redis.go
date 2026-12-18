// Package redisstore is the gateway's durable mapping store: a Redis
// implementation of rmask/llm/store.Store and store.SentStore, plus the
// deployment preflight ValidateRedis.
package redisstore

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"rmask/llm/store"
)

//go:embed scope.lua
var scopeLua string
var scopeScript = redis.NewScript(scopeLua)

var ownerScript = redis.NewScript(`
local old = redis.call('GET', KEYS[1])
if old and old ~= ARGV[1] then return 0 end
local ttl = math.max(tonumber(ARGV[2]), redis.call('PTTL', KEYS[1]))
redis.call('SET', KEYS[1], ARGV[1], 'PX', ttl)
return 1
`)

// RedisStore uses a single hash as scope authority. Cluster clients route
// every scope transaction to its shared hash tag.
type RedisStore struct {
	client redis.UniversalClient
	opts   store.Options
}

var _ store.Store = (*RedisStore)(nil)

func NewRedis(client redis.UniversalClient, o store.Options) *RedisStore {
	return &RedisStore{client: client, opts: o.Normalized()}
}
func scopeKeys(s store.Scope) []string {
	root := "rmask:scope:{" + s.Tenant + ":" + s.ID + "}:"
	return []string{root + "authority", root + "lru", root + "ordered", root + "stamp", root + "changes"}
}
func ownerKey(tenant, index string) string {
	return "rmask:owner:{" + tenant + ":" + index + "}:binding"
}

type scriptInput struct {
	Values   []string       `json:"values"`
	Idem     string         `json:"idem"`
	Epoch    uint64         `json:"epoch"`
	Version  uint64         `json:"version"`
	Since    uint64         `json:"since"`
	Cursor   string         `json:"cursor"`
	Limit    int            `json:"limit"`
	Reused   []string       `json:"reused"`
	New      []store.Record `json:"new"`
	Lease    int64          `json:"lease"`
	TTL      int64          `json:"ttl"`
	Replay   int64          `json:"replay"`
	Capacity int            `json:"capacity"`
	Keep     int            `json:"keep"`
	MaxBatch int            `json:"max_batch"`
	IdemTTL  int64          `json:"idem_ttl"`
}

func (r *RedisStore) run(ctx context.Context, s store.Scope, op string, in scriptInput) (parts []any, found bool, err error) {
	if err := store.ValidateScope(ctx, s); err != nil {
		return nil, false, err
	}
	if in.Values == nil {
		in.Values = []string{}
	}
	if in.Reused == nil {
		in.Reused = []string{}
	}
	if in.New == nil {
		in.New = []store.Record{}
	}
	retention := r.opts.RetentionFor(s)
	in.TTL, in.Replay = retention.TTL.Milliseconds(), retention.ReplayTTL.Milliseconds()
	in.Capacity, in.Keep, in.MaxBatch = retention.Capacity, r.opts.ChangeLimit, store.MaxBatch
	in.IdemTTL = store.IdemRetention.Milliseconds()
	arg, err := json.Marshal(in)
	if err != nil {
		return nil, false, store.ErrInvalid
	}
	raw, err := scopeScript.Run(ctx, r.client, scopeKeys(s), op, arg).Slice()
	if err != nil || len(raw) == 0 {
		return nil, false, store.ErrUnavailable
	}
	switch raw[0] {
	case "ok":
		return raw[1:], true, nil
	case "miss":
		return nil, false, nil
	case "epoch":
		return nil, false, store.ErrEpoch
	case "missing":
		return nil, false, store.ErrMissing
	case "conflict":
		return raw[1:], false, store.ErrConflict
	case "capacity":
		return nil, false, store.ErrCapacity
	case "cursor":
		return nil, false, store.ErrCursorTooOld
	case "invalid":
		return nil, false, store.ErrInvalid
	default:
		return nil, false, store.ErrUnavailable
	}
}
func decodePart(raw any, out any) error {
	s, ok := raw.(string)
	if !ok || json.Unmarshal([]byte(s), out) != nil {
		return store.ErrUnavailable
	}
	return nil
}
func query[T any](r *RedisStore, ctx context.Context, s store.Scope, op string, in scriptInput) (T, bool, error) {
	var out T
	parts, ok, err := r.run(ctx, s, op, in)
	if err != nil || !ok {
		return out, ok, err
	}
	if len(parts) != 1 || decodePart(parts[0], &out) != nil {
		return out, false, store.ErrUnavailable
	}
	return out, true, nil
}
func (r *RedisStore) Meta(ctx context.Context, s store.Scope) (store.ScopeMeta, bool, error) {
	return query[store.ScopeMeta](r, ctx, s, "meta", scriptInput{})
}
func (r *RedisStore) Snapshot(ctx context.Context, s store.Scope, version uint64, cursor string, limit int) (store.SnapshotPage, error) {
	if limit < 1 || limit > store.MaxPage || (cursor != "" && !store.ValidateIDs([]string{cursor})) {
		return store.SnapshotPage{}, store.ErrInvalid
	}
	parts, _, err := r.run(ctx, s, "snapshot", scriptInput{Version: version, Cursor: cursor, Limit: limit})
	if err != nil {
		return store.SnapshotPage{}, err
	}
	var page store.SnapshotPage
	if len(parts) < 2 || decodePart(parts[0], &page.Meta) != nil {
		return store.SnapshotPage{}, store.ErrUnavailable
	}
	next, ok := parts[1].(string)
	if !ok {
		return store.SnapshotPage{}, store.ErrUnavailable
	}
	page.NextCursor = next
	for _, part := range parts[2:] {
		var rec store.Record
		if err := decodePart(part, &rec); err != nil {
			return store.SnapshotPage{}, err
		}
		page.Records = append(page.Records, rec)
	}
	return page, nil
}
func (r *RedisStore) Changes(ctx context.Context, s store.Scope, since uint64, limit int) (store.ChangeBatch, error) {
	if limit < 1 || limit > store.MaxPage {
		return store.ChangeBatch{}, store.ErrInvalid
	}
	out, _, err := query[store.ChangeBatch](r, ctx, s, "changes", scriptInput{Since: since, Limit: limit})
	return out, err
}
func (r *RedisStore) Get(ctx context.Context, s store.Scope, ids []string) (map[string]store.Record, error) {
	if !store.ValidateIDs(ids) {
		return nil, store.ErrInvalid
	}
	out, _, err := query[map[string]store.Record](r, ctx, s, "get", scriptInput{Values: ids})
	return out, err
}
func (r *RedisStore) GetByValueIndex(ctx context.Context, s store.Scope, indices []string) (map[string]string, error) {
	if !store.ValidateIndices(indices) {
		return nil, store.ErrInvalid
	}
	out, _, err := query[map[string]string](r, ctx, s, "indices", scriptInput{Values: indices})
	return out, err
}
func (r *RedisStore) Commit(ctx context.Context, s store.Scope, c store.CommitRequest) (store.CommitResult, error) {
	if err := store.ValidateCommit(c, r.opts.MaxValueBytes); err != nil {
		return store.CommitResult{}, err
	}
	parts, ok, err := r.run(ctx, s, "commit", scriptInput{Epoch: c.Epoch, Idem: store.IdempotencyKey(c.IdemKey),
		Reused: c.Reused, New: c.New, Lease: c.LeaseTTL.Milliseconds()})
	var out store.CommitResult
	if err == store.ErrConflict && len(parts) == 1 {
		if decodePart(parts[0], &out.ConflictingIDs) != nil || !store.ValidateIDs(out.ConflictingIDs) {
			return store.CommitResult{}, store.ErrUnavailable
		}
	}
	if err != nil {
		return out, err
	}
	if !ok || len(parts) != 1 || decodePart(parts[0], &out) != nil {
		return store.CommitResult{}, store.ErrUnavailable
	}
	return out, nil
}
func (r *RedisStore) CheckCommit(ctx context.Context, s store.Scope, key []byte) (store.CommitResult, bool, error) {
	if len(key) == 0 || len(key) > 256 {
		return store.CommitResult{}, false, store.ErrInvalid
	}
	return query[store.CommitResult](r, ctx, s, "check", scriptInput{Idem: store.IdempotencyKey(key)})
}
func (r *RedisStore) RenewLease(ctx context.Context, s store.Scope, id string, ttl time.Duration) error {
	if !store.ValidIndex(id) || ttl < time.Millisecond {
		return store.ErrInvalid
	}
	_, _, err := r.run(ctx, s, "renew", scriptInput{Idem: id, Lease: ttl.Milliseconds()})
	return err
}
func (r *RedisStore) ReleaseLease(ctx context.Context, s store.Scope, id string) error {
	if !store.ValidIndex(id) {
		return store.ErrInvalid
	}
	_, _, err := r.run(ctx, s, "release", scriptInput{Idem: id})
	return err
}

func (r *RedisStore) MarkRestored(ctx context.Context, s store.Scope, ids []string) error {
	if !store.ValidateIDs(ids) || len(ids) > store.MaxBatch {
		return store.ErrInvalid
	}
	if len(ids) == 0 {
		return store.ValidateScope(ctx, s)
	}
	_, _, err := r.run(ctx, s, "mark", scriptInput{Values: ids})
	return err
}
func (r *RedisStore) PutResponseOwner(ctx context.Context, tenant, index string, o store.Owner, ttl time.Duration) error {
	if ctx.Err() != nil {
		return store.ErrUnavailable
	}
	if !store.ValidateOwner(tenant, index, o, ttl) {
		return store.ErrInvalid
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return store.ErrInvalid
	}
	ttl = max(ttl, r.opts.RetentionFor(store.Scope{Tenant: tenant}).TTL)
	written, err := ownerScript.Run(ctx, r.client, []string{ownerKey(tenant, index)}, raw, ttl.Milliseconds()).Int()
	if err != nil {
		return store.ErrUnavailable
	}
	if written != 1 {
		return store.ErrConflict
	}
	return nil
}
func (r *RedisStore) GetResponseOwner(ctx context.Context, tenant, index string) (store.Owner, bool, error) {
	if ctx.Err() != nil {
		return store.Owner{}, false, store.ErrUnavailable
	}
	if !store.ValidOwner(tenant, index) {
		return store.Owner{}, false, store.ErrInvalid
	}
	raw, err := r.client.Get(ctx, ownerKey(tenant, index)).Bytes()
	if err == redis.Nil {
		return store.Owner{}, false, nil
	}
	var o store.Owner
	if err != nil || json.Unmarshal(raw, &o) != nil {
		return store.Owner{}, false, store.ErrUnavailable
	}
	return o, true, nil
}

// ErrRedisDeployment is returned when Redis cannot hold mappings durably and
// without silent eviction. The message names no host, key or value.
var ErrRedisDeployment = errors.New("store: Redis must be 7.4 or later with maxmemory-policy noeviction and appendonly yes")

// ValidateRedis checks the deployment properties the mapping store relies on:
// per-field expiry (7.4+), no silent eviction of mappings or restore markers,
// and append-only persistence. It reads INFO only, so it works where CONFIG is
// disabled. Any unreadable or unexpected value fails closed.
func ValidateRedis(ctx context.Context, client redis.UniversalClient) error {
	info, err := client.Info(ctx, "server", "memory", "persistence").Result()
	if err != nil {
		return ErrRedisDeployment
	}
	return checkRedisInfo(info)
}

func checkRedisInfo(info string) error {
	values := make(map[string]string)
	for _, line := range strings.Split(info, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok {
			values[k] = v
		}
	}
	major, minor, ok := redisVersion(values["redis_version"])
	if !ok || major < 7 || major == 7 && minor < 4 ||
		values["maxmemory_policy"] != "noeviction" || values["aof_enabled"] != "1" {
		return ErrRedisDeployment
	}
	return nil
}

func redisVersion(v string) (major, minor int, ok bool) {
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}
