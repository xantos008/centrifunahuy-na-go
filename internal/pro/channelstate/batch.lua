-- Sweep and claim share the partition slot with the presence updates.
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local due = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now, 'WITHSCORES', 'LIMIT', 0, ARGV[3])
for i=1,#due,2 do
    redis.call('XADD', KEYS[2], 'MAXLEN', ARGV[4], '*', 'channel', due[i], 'type', 'vacated', 'ms', due[i+1])
    redis.call('ZREM', KEYS[1], due[i])
end
-- A busy partition still has a visible backlog. Inspect just its head while
-- another worker owns the lease or the retry timer is active.
local busy = redis.call('EXISTS', KEYS[3], KEYS[4]) > 0
local batch = redis.call('XRANGE', KEYS[2], '-', '+', 'COUNT', busy and 1 or ARGV[3])
if #batch == 0 then return {0, {}} end
-- Redis assigns stream IDs when events enter this queue. Scheduled vacancies
-- can carry an earlier logical timestamp in their event payload.
local head = tonumber(string.match(batch[1][1], '^%d+'))
local lag = math.max(0, now - head)
if busy then return {lag, {}} end
redis.call('SET', KEYS[3], ARGV[1], 'PX', ARGV[2])
return {lag, batch}
