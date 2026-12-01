-- A timed-out worker may return after another node takes the lease.
if redis.call('GET', KEYS[2]) ~= ARGV[1] then return 0 end
if ARGV[2] == 'ok' then
    for i=4,#ARGV do redis.call('XDEL', KEYS[1], ARGV[i]) end
    redis.call('DEL', KEYS[4])
else
    local failures = redis.call('INCR', KEYS[4])
    redis.call('EXPIRE', KEYS[4], 300)
    local ceiling = math.min(30000, 250 * 2 ^ math.min(failures - 1, 7))
    redis.call('SET', KEYS[3], '1', 'PX', math.max(1, math.floor(ceiling * tonumber(ARGV[3]) / 1000)))
end
redis.call('DEL', KEYS[2])
return 1
