-- All keys are in the scope's Redis Cluster slot.
local hash, lru, ordered, stamp, journal = unpack(KEYS)
local input = cjson.decode(ARGV[2])
local op = ARGV[1]
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local fields = redis.call('HMGET', hash, 'epoch', 'version', 'expires', 'count', 'lru_version')
local epoch = tonumber(fields[1]) or 0
local version = tonumber(fields[2]) or 0
local expires = tonumber(fields[3]) or 0
local count = tonumber(fields[4]) or 0
local lruVersion = tonumber(fields[5]) or 0
local live = expires > now

local function get(field)
    local raw = redis.call('HGET', hash, field)
    if raw and raw ~= '' then return cjson.decode(raw) end
end

local function record(id)
    local r = get('r:' .. id)
    if r and r.epoch == epoch then return r end
end

local function result(v)
    return {'ok', cjson.encode(v)}
end

local function meta()
    return {epoch = epoch, version = version}
end

local function indexed()
    local marker = redis.call('GET', stamp)
    return marker == tostring(epoch) .. ':' .. tostring(lruVersion)
        and redis.call('ZCARD', lru) == count and redis.call('ZCARD', ordered) == count
end

local function allRecords()
    local raw = redis.call('HGETALL', hash)
    local records = {}
    for i = 1, #raw, 2 do
        if string.sub(raw[i], 1, 2) == 'r:' and raw[i+1] ~= '' then
            local r = cjson.decode(raw[i+1])
            if r.epoch == epoch then table.insert(records, r) end
        end
    end
    return records
end

local function oldTomb(id)
    local t = get('t:' .. id)
    if t and t.until_ms > now then return t.index end
    local old = get('r:' .. id)
    if not old then return nil end
    local untilMS = 0
    if not live and old.epoch == epoch then
        untilMS = expires + input.replay
    elseif old.epoch ~= epoch then
        untilMS = tonumber(redis.call('HGET', hash, 'x:' .. tostring(old.epoch))) or 0
    end
    if untilMS > now then return old.blind_index end
end

local function readableIndex(idx)
    local id = redis.call('HGET', hash, 'i:' .. idx)
    if id and id ~= '' then
        local r = record(id)
        if r and r.blind_index == idx then return id end
    end
end

local function expire(at)
    for _, key in ipairs(KEYS) do redis.pcall('PEXPIREAT', key, at) end
end

-- Per-field expiry is opportunistic housekeeping on Redis versions that
-- support it. Logical expiry is enforced by the values in the authority.
local function expireField(field, at)
    redis.pcall('HPEXPIREAT', hash, at, 'FIELDS', 1, field)
end

-- Lua's unpack is bounded, so long argument lists are written in chunks.
-- Every chunk targets a hash and cannot fail once validation has passed.
local function hset(args)
    for i = 1, #args, 2000 do
        local chunk = {}
        for j = i, math.min(#args, i + 1999) do chunk[#chunk + 1] = args[j] end
        redis.call('HSET', hash, unpack(chunk))
    end
end

-- A compact digest of the committed (id, kind, blind index) set. It lets a
-- caller confirm a result without the store retaining record copies.
local function digest(refs)
    local ids = {}
    for id, _ in pairs(refs) do ids[#ids + 1] = id end
    table.sort(ids)
    local parts = {}
    for _, id in ipairs(ids) do
        local r = refs[id]
        parts[#parts + 1] = id .. '\0' .. r.kind .. '\0' .. r.blind_index .. '\n'
    end
    return redis.sha1hex(table.concat(parts))
end

-- Keep per-lease expirations so releasing one request does not unpin another.
-- Preexisting aggregate pins without a lease breakdown expire naturally.
local function pin(id, lease, untilMS)
    local p = (live and get('q:' .. id)) or {until_ms = 0, leases = {}}
    local aggregate = (live and tonumber(redis.call('HGET', hash, 'p:' .. id))) or 0
    if aggregate > p.until_ms then
        p.leases.legacy = aggregate
    end
    p.leases[lease] = untilMS
    p.until_ms = 0
    for key, expiry in pairs(p.leases) do
        if expiry <= now then p.leases[key] = nil
        else p.until_ms = math.max(p.until_ms, expiry) end
    end
    return p
end

if op == 'meta' then
    if not live then return {'miss'} end
    return result(meta())
end

if op == 'get' or op == 'indices' then
    local found = {}
    if live then
        for _, k in ipairs(input.values) do
            if op == 'get' then found[k] = record(k)
            else found[k] = readableIndex(k) end
        end
    end
    return result(found)
end

if op == 'snapshot' then
    if not live or input.version ~= version then return {'epoch'} end
    local ids = {}
    if indexed() then
        local lower = '-'
        if input.cursor ~= '' then lower = '(' .. input.cursor end
        ids = redis.call('ZRANGEBYLEX', ordered, lower, '+', 'LIMIT', 0, input.limit + 1)
    else
        for _, r in ipairs(allRecords()) do
            if r.id > input.cursor then table.insert(ids, r.id) end
        end
        table.sort(ids)
    end
    local page = {'ok', cjson.encode(meta()), ''}
    if #ids > input.limit then page[3] = ids[input.limit] end
    for i = 1, math.min(#ids, input.limit) do
        local raw = redis.call('HGET', hash, 'r:' .. ids[i])
        if not raw or raw == '' then return {'unavailable'} end
        table.insert(page, raw)
    end
    return page
end

if op == 'changes' then
    if not live or input.since > version then return {'epoch'} end
    if version-input.since > input.limit then return {'cursor'} end
    local touched, n = {}, 0
    local out = {meta = meta(), upserts = {}, deleted = {}}
    local function touch(ids)
        for id, _ in pairs(ids) do
            if not touched[id] then touched[id] = true; n = n + 1 end
        end
    end
    for v = input.since + 1, version do
        local raw = redis.call('HGET', journal, tostring(v))
        if not raw then return {'cursor'} end
        local entry = cjson.decode(raw)
        if entry.epoch ~= epoch then return {'cursor'} end
        touch(entry.upserts)
        touch(entry.deleted)
        if n > input.limit then return {'cursor'} end
    end
    for id, _ in pairs(touched) do
        local r = record(id)
        if r then out.upserts[id] = r else out.deleted[id] = true end
    end
    return result(out)
end

if op == 'check' then
    local o = live and get('o:' .. input.idem)
    if o and o.epoch == epoch and o.until_ms > now then return result(o.result) end
    return {'miss'}
end

if op == 'renew' then
    local l = live and get('l:' .. input.idem)
    if not l or l.epoch ~= epoch or l.until_ms <= now then return {'missing'} end
    l.until_ms = math.max(l.until_ms, now + input.lease)
    expires = math.max(expires, l.until_ms, now + input.ttl)
    local args = {'expires', expires, 'l:' .. input.idem, cjson.encode(l)}
    local o = get('o:' .. input.idem)
    local extendResult = o and o.until_ms > now and o.until_ms < l.until_ms
    if extendResult then
        o.until_ms = l.until_ms
        table.insert(args,'o:' .. input.idem)
        table.insert(args,cjson.encode(o))
    end
    local renewed = {}
    for id, _ in pairs(l.ids) do
        local p = pin(id, input.idem, l.until_ms)
        table.insert(args, 'p:' .. id)
        table.insert(args, p.until_ms)
        table.insert(args, 'q:' .. id)
        table.insert(args, cjson.encode(p))
        renewed[id] = p.until_ms
    end
    hset(args)
    expireField('l:' .. input.idem,l.until_ms)
    if extendResult then expireField('o:' .. input.idem, o.until_ms) end
    for id, untilMS in pairs(renewed) do
        expireField('p:' .. id, untilMS)
        expireField('q:' .. id, untilMS)
    end
    expire(expires + input.replay)
    return {'ok'}
end

if op == 'release' then
    local field = 'l:' .. input.idem
    local l = live and get(field)
    if not l or l.epoch ~= epoch or l.until_ms <= now then return {'ok'} end
    local args, expiresByID = {field, ''}, {}
    for id, _ in pairs(l.ids) do
        local p = pin(id, input.idem, 0)
        table.insert(args, 'p:' .. id)
        table.insert(args, p.until_ms)
        table.insert(args, 'q:' .. id)
        table.insert(args, cjson.encode(p))
        expiresByID[id] = p.until_ms
    end
    hset(args)
    expireField(field, now)
    for id, untilMS in pairs(expiresByID) do
        expireField('p:' .. id, math.max(now, untilMS))
        expireField('q:' .. id, math.max(now, untilMS))
    end
    return {'ok'}
end

local function writeLog(v, upserts, deleted)
    redis.pcall('HSET', journal, tostring(v), cjson.encode({epoch = epoch, upserts = upserts, deleted = deleted}))
    if v > input.keep then redis.pcall('HDEL', journal, tostring(v - input.keep)) end
end

if op == 'mark' then
    if not live then return {'missing'} end
    -- Validate every id first; then only records not yet marked change. A
    -- call that marks nothing new writes nothing and keeps the version, so
    -- steady restores cannot fill the change log.
    local rows = {}
    for _, id in ipairs(input.values) do
        local r = record(id)
        if not r then return {'missing'} end
        rows[id] = r
    end
    local updates, marked, changed = {'version', version + 1}, {}, false
    for id, r in pairs(rows) do
        if not r.restored_at or r.restored_at == cjson.null or r.restored_at == 0 then
            r.restored_at = now
            table.insert(updates, 'r:' .. id)
            table.insert(updates, cjson.encode(r))
            marked[id] = true
            changed = true
        end
    end
    if not changed then return {'ok'} end
    hset(updates)
    writeLog(version + 1, marked, {})
    expire(expires + input.replay)
    return {'ok'}
end

if op ~= 'commit' then return {'invalid'} end

-- Authority is unchanged until every check, encoding and eviction selection
-- succeeds. Redis Lua has no rollback after a command has written.
if live then
    local old = get('o:' .. input.idem)
    if old and old.epoch == epoch and old.until_ms > now then return result(old.result) end
    if input.epoch ~= epoch then return {'epoch'} end
elseif input.epoch ~= 0 then return {'epoch'} end

local refs, new, staged, newCount = {}, {}, {}, 0
local conflicts, indexConflict = {}, false
for _, id in ipairs(input.reused) do
    local r = live and record(id)
    if not r then return {'missing'} end
    refs[id] = r
end
for _, r in ipairs(input.new) do
    local old = live and record(r.id)
    local idx = live and readableIndex(r.blind_index)
    local tomb = oldTomb(r.id)
    local earlier = new[r.id]
    if (old and (old.blind_index ~= r.blind_index or old.kind ~= r.kind))
        or (tomb and tomb ~= r.blind_index)
        or (earlier and (earlier.blind_index ~= r.blind_index or earlier.kind ~= r.kind)) then
        table.insert(conflicts, r.id)
    end
    if (idx and idx ~= r.id) or (staged[r.blind_index] and staged[r.blind_index] ~= r.id) then
        indexConflict = true
    end
    if not old and not earlier then new[r.id] = r; newCount = newCount + 1 end
    staged[r.blind_index] = r.id
    refs[r.id] = old or earlier or r
end
if #conflicts > 0 then return {'conflict', cjson.encode(conflicts)} end
if indexConflict then return {'conflict'} end

local healthy = live and indexed()
local prior = live and count or 0
local evict = math.max(0, prior + newCount - input.capacity)
-- The external limit is persisted by config. Reject a hot limit reduction
-- that would require more than a bounded batch of atomic edits.
if evict > input.max_batch or (not live and evict > 0) then return {'capacity'} end
local victims = {}
local function tryVictim(r)
    if r and not refs[r.id] then
        local pinned = tonumber(redis.call('HGET', hash, 'p:' .. r.id)) or 0
        if pinned <= now then table.insert(victims, r) end
    end
end
if evict > 0 then
    if healthy then
        for offset = 0, count - 1, 128 do
            local ids = redis.call('ZRANGE', lru, offset, offset + 127)
            for _, id in ipairs(ids) do
                tryVictim(record(id))
                if #victims == evict then break end
            end
            if #victims == evict then break end
        end
    else
        local rows = allRecords()
        table.sort(rows, function(a, b)
            if a.last == b.last then return a.id < b.id end
            return a.last < b.last
        end)
        for _, r in ipairs(rows) do
            tryVictim(r)
            if #victims == evict then break end
        end
    end
    if #victims ~= evict then return {'capacity'} end
end

local oldEpoch, oldExpires = epoch, expires
-- Only an inserted or evicted mapping (or a new epoch) changes what a matcher
-- must contain. Reuse-only commits refresh LRU order, pins and TTL without a
-- version or journal entry, so cached matchers stay valid.
local changed = (not live) or newCount > 0 or #victims > 0
if not live then epoch, version, expires, lruVersion = math.max(now, epoch + 1), 0, 0, 0 end
if changed then version = version + 1 end
lruVersion = lruVersion + 1
local untilMS = now + input.lease
expires = math.max(expires, untilMS, now + input.ttl)
local fields = {'epoch', epoch, 'version', version, 'expires', expires,
    'count', prior + newCount - evict, 'lru_version', lruVersion}
local expiry = {}
local function field(k,v) table.insert(fields,k); table.insert(fields,v) end
if not live and oldEpoch > 0 then
    local untilOld = oldExpires + input.replay
    local k = 'x:' .. tostring(oldEpoch)
    field(k, untilOld)
    expiry[k] = untilOld
end
local inserted, deleted = {}, {}
for _, r in ipairs(victims) do
    field('r:' .. r.id, '')
    field('i:' .. r.blind_index, '')
    field('t:' .. r.id, cjson.encode({index = r.blind_index, until_ms = now + input.replay}))
    expiry['t:' .. r.id] = now + input.replay
    deleted[r.id] = true
end
local leaseIDs = {}
for id, r in pairs(refs) do
    if new[id] then
        r.epoch, r.last = epoch, lruVersion
        field('r:' .. id, cjson.encode(r))
        field('i:' .. r.blind_index, id)
        inserted[id] = true
    end
    leaseIDs[id] = true
    local p = pin(id, input.idem, untilMS)
    field('p:' .. id, p.until_ms)
    field('q:' .. id, cjson.encode(p))
    expiry['p:' .. id] = p.until_ms
    expiry['q:' .. id] = p.until_ms
end
local out = {meta = meta(), lease_id = input.idem, digest = digest(refs), count = 0}
for _ in pairs(refs) do out.count = out.count + 1 end
local leaseField = 'l:' .. input.idem
field(leaseField,cjson.encode({epoch = epoch, ids = leaseIDs, until_ms = untilMS}))
expiry[leaseField] = untilMS
local encodedResult = cjson.encode(out)
-- The idempotency record is compact (no record copies) and short-lived: it
-- only has to outlast a lost acknowledgement, not the scope.
local idemField = 'o:' .. input.idem
local idemUntil = math.max(untilMS, now + math.min(input.idem_ttl, input.ttl))
field(idemField,cjson.encode({epoch = epoch, until_ms = idemUntil, result = out}))
expiry[idemField] = idemUntil

-- Publishing writes. Validation is complete, so these hash writes cannot fail
-- part-way; all further commands are recoverable or best-effort.
hset(fields)
if not live then redis.pcall('DEL', journal) end
if changed then writeLog(version, inserted, deleted) end

local indexedOK = true
local function indexWrite(...)
    local res = redis.pcall(...)
    if type(res) == 'table' and res.err then indexedOK = false end
end
if not healthy then
    indexWrite('DEL', lru, ordered, stamp)
    local raw = redis.pcall('HGETALL', hash)
    if raw.err then indexedOK = false
    elseif live then
        for i = 1, #raw, 2 do
            if string.sub(raw[i],1,2) == 'r:' and raw[i+1] ~= '' then
                local r = cjson.decode(raw[i+1])
                if r.epoch == epoch then
                    indexWrite('ZADD', lru, r.last, r.id)
                    indexWrite('ZADD', ordered, 0, r.id)
                end
            end
        end
    else
        for id, _ in pairs(refs) do
            indexWrite('ZADD', lru, lruVersion, id)
            indexWrite('ZADD', ordered, 0, id)
        end
        -- Age previous-epoch records out after their tombstone window.
        for i = 1, #raw, 2 do
            if string.sub(raw[i],1,2) == 'r:' and raw[i+1] ~= '' then
                local r = cjson.decode(raw[i+1])
                if r.epoch == oldEpoch and r.epoch ~= epoch then
                    expireField(raw[i], oldExpires + input.replay)
                    local key = 'i:' .. r.blind_index
                    if redis.call('HGET', hash, key) == r.id then expireField(key, oldExpires + input.replay) end
                end
            end
        end
    end
else
    for id, _ in pairs(deleted) do
        indexWrite('ZREM', lru, id)
        indexWrite('ZREM', ordered, id)
    end
    for id, _ in pairs(refs) do
        indexWrite('ZADD', lru, lruVersion, id)
        if new[id] then indexWrite('ZADD', ordered, 0, id) end
    end
end
if indexedOK then indexWrite('SET', stamp, tostring(epoch) .. ':' .. tostring(lruVersion)) end
for k, at in pairs(expiry) do expireField(k, at) end
-- Evicted fields were invalidated in the authoritative HSET before cleanup.
for _, r in ipairs(victims) do redis.pcall('HDEL', hash, 'r:' .. r.id, 'i:' .. r.blind_index, 'p:' .. r.id) end
expire(expires + input.replay)
return {'ok', encodedResult}

