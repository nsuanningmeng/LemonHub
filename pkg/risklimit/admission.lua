-- One hash slot per authenticated (site,user). Each lane has its own
-- expiry index, counters and per-request token identifying the lease owner.
-- Reply: 0 success, 1 rate, 2 concurrency, 3 unknown/lost (never a 429).
if redis.replicate_commands then redis.replicate_commands() end
local slots, state, holder = KEYS[1], KEYS[2], KEYS[3]
local op, id, nonce = ARGV[1], ARGV[2], ARGV[3]
local limit, rate = tonumber(ARGV[4]), tonumber(ARGV[5])
local capacity, ttl = tonumber(ARGV[6]) * 1000000, tonumber(ARGV[7])
local owner = redis.call('GET', holder)
local retention = math.max(172800, math.ceil(capacity / 1000000 / math.max(rate, 1)) + 1)

if op == 'release' then
    if owner == nonce then
        local removed = redis.call('ZREM', slots, id)
        if removed > 0 and redis.call('HEXISTS', state, 'members') ~= 0 then
            redis.call('HINCRBY', state, 'members', -removed)
        end
        if rate > 0 then
            -- Fence replay after completion. A genuine review retry, on
            -- the other hand, may acquire another slot for the same ID.
            redis.call('SET', holder, 'done', 'PX', ttl)
        else
            redis.call('DEL', holder)
        end
    end
    return {0}
end

local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000000 + tonumber(clock[2])
local ms = math.floor(now / 1000)
local day = math.floor(now / 86400000000)
local fields = redis.call('HMGET', state, 'last', 'leased', 'tokens', 'members')
local previous, leased, stored, expected = tonumber(fields[1]), tonumber(fields[2]), tonumber(fields[3]), tonumber(fields[4])
if not previous and redis.call('EXISTS', state) ~= 0 then return {3} end
if (previous and previous > now) or (leased and leased > now) then return {3} end
if previous and rate > 0 and (not stored or stored < 0) then return {3} end
-- The ZSET expires as a whole, never one member at a time. Detect a
-- missing index while a lease could still be live. Members includes stale
-- entries until bounded cleanup removes them. ZCOUNT handles live usage.
local members = redis.call('ZCARD', slots)
if leased and ms < math.floor(leased / 1000) + ttl and members ~= expected then return {3} end

if op == 'renew' or (op == 'take' and owner) then
    local expires = tonumber(redis.call('ZSCORE', slots, id))
    if not previous or not expires or expires <= ms or owner ~= nonce then return {3} end
    redis.call('ZADD', slots, ms + ttl, id)
    redis.call('PEXPIRE', slots, ttl + 1000)
    redis.call('PEXPIRE', holder, ttl)
    -- Do not advance the token refill timestamp on a heartbeat. Keep a
    -- separate clock fence for a failover between two admissions.
    redis.call('HMSET', state, 'leased', now, 'members', members)
    redis.call('EXPIRE', state, retention)
    return {0}
end

local active = redis.call('ZCOUNT', slots, '(' .. ms, '+inf')
if not previous and active > 0 then return {3} end
local tokens = capacity
if previous and rate > 0 then
    tokens = math.min(capacity, stored + math.min(now - previous, capacity) * rate)
end

local sameDay = tonumber(redis.call('HGET', state, 'day')) == day
if op == 'inspect' then
    if not sameDay then return {0, active, tokens, 0, 0, 0} end
    local stats = redis.call('HMGET', state, 'accepted', 'rate', 'concurrency')
    return {0, active, tokens, tonumber(stats[1]), tonumber(stats[2]), tonumber(stats[3])}
end

-- ZCOUNT ignores expired members even if a crash left more than one
-- cleanup batch. Bound work per admission independently of account size.
local stale = redis.call('ZRANGEBYSCORE', slots, '-inf', ms, 'LIMIT', 0, 16)
if #stale > 0 then
    members = members - redis.call('ZREM', slots, unpack(stale))
    if expected then redis.call('HSET', state, 'members', members) end
end
if redis.call('ZSCORE', slots, id) then return {3} end

if not sameDay then
    redis.call('HMSET', state, 'day', day, 'accepted', 0, 'rate', 0, 'concurrency', 0)
end
redis.call('HMSET', state, 'last', now, 'tokens', tokens)
redis.call('EXPIRE', state, retention)
if active >= limit then
    redis.call('HINCRBY', state, 'concurrency', 1)
    return {2}
end
if rate > 0 then
    if tokens < 1000000 then
        redis.call('HINCRBY', state, 'rate', 1)
        return {1}
    end
    redis.call('HINCRBY', state, 'tokens', -1000000)
end
redis.call('HINCRBY', state, 'accepted', 1)
redis.call('HMSET', state, 'leased', now, 'members', members + 1)
redis.call('SET', holder, nonce, 'PX', ttl)
redis.call('ZADD', slots, ms + ttl, id)
redis.call('PEXPIRE', slots, ttl + 1000)
return {0}
