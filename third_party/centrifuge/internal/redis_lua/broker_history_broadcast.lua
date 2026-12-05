-- Each destination uses the same keys and arguments as the single caller.
-- Return command errors inside the result array, including failures after
-- a metadata write. The caller must never retry those destinations.
local replies = {}
local shared = #ARGV == 9 + 2 * (#KEYS / 3)
for k = 1, #KEYS, 3 do
    local ok, reply
    if shared then
        local i = 10 + 2 * #replies
        ok, reply = pcall(add_history, KEYS[k], KEYS[k+1], KEYS[k+2],
            ARGV[1], ARGV[2], ARGV[3], ARGV[i], ARGV[4], ARGV[i+1],
            ARGV[5], ARGV[6], ARGV[7], ARGV[8], ARGV[9])
    else
        local i = #replies * 11 + 1
        ok, reply = pcall(add_history, KEYS[k], KEYS[k+1], KEYS[k+2], unpack(ARGV, i, i+10))
    end
    if not ok and type(reply) ~= "table" then
        reply = redis.error_reply(tostring(reply))
    end
    if ok and reply[3] == "0" and reply[4] == "0" then
        reply[3], reply[4] = nil, nil
    end
    replies[#replies+1] = reply
end
return replies
