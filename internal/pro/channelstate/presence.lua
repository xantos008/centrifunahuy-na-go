-- All keys for a partition are in one Redis hash slot. The due score is
-- the time at which this occupancy period must emit its vacated event.
local operation, channel, client = ARGV[1], ARGV[2], ARGV[3]
local ttl, delay = tonumber(ARGV[4]), tonumber(ARGV[5])
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local due = tonumber(redis.call('ZSCORE', KEYS[3], channel))
local function event(kind, at)
    redis.call('XADD', KEYS[4], 'MAXLEN', ARGV[7], '*', 'channel', channel, 'type', kind, 'ms', at)
end
if due and due <= now then
    event('vacated', due)
    redis.call('ZREM', KEYS[3], channel)
    due = nil
end
if operation == 'read' then
    local ids = redis.call('ZRANGEBYSCORE', KEYS[2], '(' .. now, '+inf')
    local rows = {}
    for _, id in ipairs(ids) do
        local info = redis.call('HGET', KEYS[1], id)
        if info then
            table.insert(rows, id)
            table.insert(rows, info)
        end
    end
    return rows
end

-- Bound cleanup per write. Reads always use the live score range.
for _, id in ipairs(redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', now, 'LIMIT', 0, 64)) do
    redis.call('HDEL', KEYS[1], id)
    redis.call('ZREM', KEYS[2], id)
end
if operation == 'add' then
    if not due then event('occupied', now) end
    redis.call('HSET', KEYS[1], client, ARGV[6])
    redis.call('ZADD', KEYS[2], now + ttl, client)
    redis.call('PEXPIRE', KEYS[1], ttl)
    redis.call('PEXPIRE', KEYS[2], ttl)
    redis.call('ZADD', KEYS[3], now + ttl + delay, channel)
elseif operation == 'remove' and due then
    redis.call('HDEL', KEYS[1], client)
    local score = tonumber(redis.call('ZSCORE', KEYS[2], client))
    redis.call('ZREM', KEYS[2], client)
    if score and score > now then
        local last = redis.call('ZREVRANGE', KEYS[2], 0, 0, 'WITHSCORES')
        local at = math.max(now, tonumber(last[2]) or now) + delay
        if at <= now then
            event('vacated', now)
            redis.call('ZREM', KEYS[3], channel)
        else
            redis.call('ZADD', KEYS[3], at, channel)
        end
    end
end
return 1
