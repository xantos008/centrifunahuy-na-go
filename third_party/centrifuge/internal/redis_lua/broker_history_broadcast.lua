-- Each destination uses the same keys and arguments as the single caller.
-- Return command errors inside the result array, including failures after
-- a metadata write. The caller must never retry those destinations.
local replies = {}
for k = 1, #KEYS, 3 do
    local i = #replies * 11 + 1
    local ok, reply = pcall(add_history, KEYS[k], KEYS[k+1], KEYS[k+2], unpack(ARGV, i, i+10))
    if not ok and type(reply) ~= "table" then
        reply = redis.error_reply(tostring(reply))
    end
    replies[#replies+1] = reply
end
return replies
