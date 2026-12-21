local windows, requests, inflight, global = unpack(KEYS)
-- Request IDs are unique within a tenant. Namespace shared leases by tenant key.
local member = inflight .. ':' .. ARGV[1]
local id, actual = ARGV[1], tonumber(ARGV[2])
local record = redis.call('HGET', requests, id)
if not record or record == 'done' then
    return 0
end
local window, estimate = string.match(record, '^(%d+):(%d+)$')
if actual >= 0 then
    local counters = redis.call('HGET', windows, window)
    if counters then
        local rpm, tpm = string.match(counters, '^(%d+):(%d+)$')
        redis.call('HSETEX', windows, 'KEEPTTL', 'FIELDS', 1, window, rpm .. ':' .. (tonumber(tpm) - tonumber(estimate) + actual))
    end
end
redis.call('HSETEX', requests, 'KEEPTTL', 'FIELDS', 1, id, 'done')
redis.call('ZREM', inflight, id)
redis.call('ZREM', global, member)
return 1
