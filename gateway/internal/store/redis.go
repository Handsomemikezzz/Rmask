package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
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
	opts   Options
}

var _ Store = (*RedisStore)(nil)

func NewRedis(client redis.UniversalClient, o Options) *RedisStore {
	return &RedisStore{client: client, opts: o.normalized()}
}
func scopeKeys(s Scope) []string {
	root := "rmask:scope:{" + s.Tenant + ":" + s.ID + "}:"
	return []string{root + "authority", root + "lru", root + "ordered", root + "stamp", root + "changes"}
}
func ownerKey(tenant, index string) string {
	return "rmask:owner:{" + tenant + ":" + index + "}:binding"
}

type scriptInput struct {
	Values   []string `json:"values"`
	Idem     string   `json:"idem"`
	Epoch    uint64   `json:"epoch"`
	Version  uint64   `json:"version"`
	Since    uint64   `json:"since"`
	Cursor   string   `json:"cursor"`
	Limit    int      `json:"limit"`
	Reused   []string `json:"reused"`
	New      []Record `json:"new"`
	Lease    int64    `json:"lease"`
	TTL      int64    `json:"ttl"`
	Replay   int64    `json:"replay"`
	Capacity int      `json:"capacity"`
	Keep     int      `json:"keep"`
	MaxBatch int      `json:"max_batch"`
	IdemTTL  int64    `json:"idem_ttl"`
}

func (r *RedisStore) run(ctx context.Context, s Scope, op string, in scriptInput) (parts []any, found bool, err error) {
	if err := validateScope(ctx, s); err != nil {
		return nil, false, err
	}
	if in.Values == nil {
		in.Values = []string{}
	}
	if in.Reused == nil {
		in.Reused = []string{}
	}
	if in.New == nil {
		in.New = []Record{}
	}
	retention := r.opts.retention(s)
	in.TTL, in.Replay = retention.TTL.Milliseconds(), retention.ReplayTTL.Milliseconds()
	in.Capacity, in.Keep, in.MaxBatch = retention.Capacity, r.opts.ChangeLimit, maxBatch
	in.IdemTTL = IdemRetention.Milliseconds()
	arg, err := json.Marshal(in)
	if err != nil {
		return nil, false, ErrInvalid
	}
	raw, err := scopeScript.Run(ctx, r.client, scopeKeys(s), op, arg).Slice()
	if err != nil || len(raw) == 0 {
		return nil, false, ErrUnavailable
	}
	switch raw[0] {
	case "ok":
		return raw[1:], true, nil
	case "miss":
		return nil, false, nil
	case "epoch":
		return nil, false, ErrEpoch
	case "missing":
		return nil, false, ErrMissing
	case "conflict":
		return raw[1:], false, ErrConflict
	case "capacity":
		return nil, false, ErrCapacity
	case "cursor":
		return nil, false, ErrCursorTooOld
	case "invalid":
		return nil, false, ErrInvalid
	default:
		return nil, false, ErrUnavailable
	}
}
func decodePart(raw any, out any) error {
	s, ok := raw.(string)
	if !ok || json.Unmarshal([]byte(s), out) != nil {
		return ErrUnavailable
	}
	return nil
}
func query[T any](r *RedisStore, ctx context.Context, s Scope, op string, in scriptInput) (T, bool, error) {
	var out T
	parts, ok, err := r.run(ctx, s, op, in)
	if err != nil || !ok {
		return out, ok, err
	}
	if len(parts) != 1 || decodePart(parts[0], &out) != nil {
		return out, false, ErrUnavailable
	}
	return out, true, nil
}
func (r *RedisStore) Meta(ctx context.Context, s Scope) (ScopeMeta, bool, error) {
	return query[ScopeMeta](r, ctx, s, "meta", scriptInput{})
}
func (r *RedisStore) Snapshot(ctx context.Context, s Scope, version uint64, cursor string, limit int) (SnapshotPage, error) {
	if limit < 1 || limit > maxPage || (cursor != "" && !validateIDs([]string{cursor})) {
		return SnapshotPage{}, ErrInvalid
	}
	parts, _, err := r.run(ctx, s, "snapshot", scriptInput{Version: version, Cursor: cursor, Limit: limit})
	if err != nil {
		return SnapshotPage{}, err
	}
	var page SnapshotPage
	if len(parts) < 2 || decodePart(parts[0], &page.Meta) != nil {
		return SnapshotPage{}, ErrUnavailable
	}
	next, ok := parts[1].(string)
	if !ok {
		return SnapshotPage{}, ErrUnavailable
	}
	page.NextCursor = next
	for _, part := range parts[2:] {
		var rec Record
		if err := decodePart(part, &rec); err != nil {
			return SnapshotPage{}, err
		}
		page.Records = append(page.Records, rec)
	}
	return page, nil
}
func (r *RedisStore) Changes(ctx context.Context, s Scope, since uint64, limit int) (ChangeBatch, error) {
	if limit < 1 || limit > maxPage {
		return ChangeBatch{}, ErrInvalid
	}
	out, _, err := query[ChangeBatch](r, ctx, s, "changes", scriptInput{Since: since, Limit: limit})
	return out, err
}
func (r *RedisStore) Get(ctx context.Context, s Scope, ids []string) (map[string]Record, error) {
	if !validateIDs(ids) {
		return nil, ErrInvalid
	}
	out, _, err := query[map[string]Record](r, ctx, s, "get", scriptInput{Values: ids})
	return out, err
}
func (r *RedisStore) GetByValueIndex(ctx context.Context, s Scope, indices []string) (map[string]string, error) {
	if !validateIndices(indices) {
		return nil, ErrInvalid
	}
	out, _, err := query[map[string]string](r, ctx, s, "indices", scriptInput{Values: indices})
	return out, err
}
func (r *RedisStore) Commit(ctx context.Context, s Scope, c CommitRequest) (CommitResult, error) {
	if err := validateCommit(c, r.opts.MaxValueBytes); err != nil {
		return CommitResult{}, err
	}
	parts, ok, err := r.run(ctx, s, "commit", scriptInput{Epoch: c.Epoch, Idem: idempotencyKey(c.IdemKey),
		Reused: c.Reused, New: c.New, Lease: c.LeaseTTL.Milliseconds()})
	var out CommitResult
	if err == ErrConflict && len(parts) == 1 {
		if decodePart(parts[0], &out.ConflictingIDs) != nil || !validateIDs(out.ConflictingIDs) {
			return CommitResult{}, ErrUnavailable
		}
	}
	if err != nil {
		return out, err
	}
	if !ok || len(parts) != 1 || decodePart(parts[0], &out) != nil {
		return CommitResult{}, ErrUnavailable
	}
	return out, nil
}
func (r *RedisStore) CheckCommit(ctx context.Context, s Scope, key []byte) (CommitResult, bool, error) {
	if len(key) == 0 || len(key) > 256 {
		return CommitResult{}, false, ErrInvalid
	}
	return query[CommitResult](r, ctx, s, "check", scriptInput{Idem: idempotencyKey(key)})
}
func (r *RedisStore) RenewLease(ctx context.Context, s Scope, id string, ttl time.Duration) error {
	if !validIndex(id) || ttl < time.Millisecond {
		return ErrInvalid
	}
	_, _, err := r.run(ctx, s, "renew", scriptInput{Idem: id, Lease: ttl.Milliseconds()})
	return err
}
func (r *RedisStore) ReleaseLease(ctx context.Context, s Scope, id string) error {
	if !validIndex(id) {
		return ErrInvalid
	}
	_, _, err := r.run(ctx, s, "release", scriptInput{Idem: id})
	return err
}

func (r *RedisStore) MarkRestored(ctx context.Context, s Scope, ids []string) error {
	if !validateIDs(ids) || len(ids) > maxBatch {
		return ErrInvalid
	}
	if len(ids) == 0 {
		return validateScope(ctx, s)
	}
	_, _, err := r.run(ctx, s, "mark", scriptInput{Values: ids})
	return err
}
func (r *RedisStore) PutResponseOwner(ctx context.Context, tenant, index string, o Owner, ttl time.Duration) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	if !validateOwner(tenant, index, o, ttl) {
		return ErrInvalid
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return ErrInvalid
	}
	ttl = max(ttl, r.opts.retention(Scope{Tenant: tenant}).TTL)
	written, err := ownerScript.Run(ctx, r.client, []string{ownerKey(tenant, index)}, raw, ttl.Milliseconds()).Int()
	if err != nil {
		return ErrUnavailable
	}
	if written != 1 {
		return ErrConflict
	}
	return nil
}
func (r *RedisStore) GetResponseOwner(ctx context.Context, tenant, index string) (Owner, bool, error) {
	if ctx.Err() != nil {
		return Owner{}, false, ErrUnavailable
	}
	if !validOwner(tenant, index) {
		return Owner{}, false, ErrInvalid
	}
	raw, err := r.client.Get(ctx, ownerKey(tenant, index)).Bytes()
	if err == redis.Nil {
		return Owner{}, false, nil
	}
	var o Owner
	if err != nil || json.Unmarshal(raw, &o) != nil {
		return Owner{}, false, ErrUnavailable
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
