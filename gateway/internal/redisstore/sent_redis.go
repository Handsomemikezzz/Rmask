package redisstore

import (
	"context"
	"slices"

	"github.com/redis/go-redis/v9"

	"rmask/llm/store"
)

var _ store.SentStore = (*RedisStore)(nil)

// The memo's two generations share the scope's hash tag, so RENAME and the
// scripts stay in one slot. Field "#" of a generation holds its byte count;
// memo keys are 32 hex digits and never collide with it.
func sentKeys(s store.Scope) []string {
	root := "rmask:sent:{" + s.Tenant + ":" + s.ID + "}:"
	return []string{root + "cur", root + "old"}
}

var sentGetScript = redis.NewScript(`
return {redis.call('HMGET', KEYS[1], unpack(ARGV)), redis.call('HMGET', KEYS[2], unpack(ARGV))}
`)

// sentPutScript: ARGV[1] TTL ms, ARGV[2] entries and ARGV[3] bytes per
// generation, then field/value pairs. An entry larger than a generation is
// skipped. Every check happens before the write it guards.
var sentPutScript = redis.NewScript(`
local cur, old = KEYS[1], KEYS[2]
local ttl, maxN, maxB = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3])
local n = redis.call('HLEN', cur)
if n > 0 then n = n - 1 end
local b = tonumber(redis.call('HGET', cur, '#') or '0')
for i = 4, #ARGV, 2 do
  local f, v = ARGV[i], ARGV[i + 1]
  local size = #f + #v
  if maxN >= 1 and size <= maxB then
    local prev = redis.call('HGET', cur, f)
    if prev ~= v then
      local delta, add = size, 1
      if prev then delta, add = #v - #prev, 0 end
      if n + add > maxN or b + delta > maxB then
        if redis.call('EXISTS', cur) == 1 then
          redis.call('RENAME', cur, old)
        else
          redis.call('DEL', old)
        end
        n, b, delta, add = 0, 0, size, 1
      end
      redis.call('HSET', cur, f, v, '#', b + delta)
      n, b = n + add, b + delta
    end
  end
end
for _, k in ipairs({cur, old}) do
  if redis.call('EXISTS', k) == 1 then redis.call('PEXPIRE', k, ttl) end
end
return 1
`)

func (r *RedisStore) GetSent(ctx context.Context, s store.Scope, keys []string) (map[string]store.SentEntry, error) {
	if err := store.ValidateSentKeys(ctx, s, keys); err != nil {
		return nil, err
	}
	out := make(map[string]store.SentEntry)
	if len(keys) == 0 {
		return out, nil
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	raw, err := sentGetScript.Run(ctx, r.client, sentKeys(s), args...).Slice()
	if err != nil || len(raw) != 2 {
		return nil, store.ErrUnavailable
	}
	cur, ok1 := raw[0].([]any)
	old, ok2 := raw[1].([]any)
	if !ok1 || !ok2 || len(cur) != len(keys) || len(old) != len(keys) {
		return nil, store.ErrUnavailable
	}
	for i, k := range keys {
		if v, ok := cur[i].(string); ok {
			out[k] = store.SentEntry{Value: []byte(v)}
		} else if v, ok := old[i].(string); ok {
			out[k] = store.SentEntry{Value: []byte(v), Old: true}
		}
	}
	return out, nil
}

func (r *RedisStore) PutSent(ctx context.Context, s store.Scope, entries map[string][]byte) error {
	if err := store.ValidateSentEntries(ctx, s, entries); err != nil {
		return err
	}
	maxEntries, maxBytes := r.opts.Sent.GenerationLimits()
	args := []any{r.opts.Sent.TTL.Milliseconds(), maxEntries, maxBytes}
	for _, k := range sortedKeys(entries) {
		args = append(args, k, entries[k])
	}
	if err := sentPutScript.Run(ctx, r.client, sentKeys(s), args...).Err(); err != nil {
		return store.ErrUnavailable
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	list := make([]string, 0, len(m))
	for key := range m {
		list = append(list, key)
	}
	slices.Sort(list)
	return list
}
