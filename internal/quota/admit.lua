local windows, requests, inflight, global = unpack(KEYS)
-- Request IDs are unique within a tenant. Namespace shared leases by tenant key.
local member = inflight .. ':' .. ARGV[1]
local id = ARGV[1]
local rpm_limit, tpm_limit, inflight_limit = tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
local estimate = tonumber(ARGV[5])
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local watermark = redis.call('HGET', windows, 'clock')
if watermark and now < tonumber(watermark) then
    return -1
end
redis.call('HSETEX', windows, 'EX', 300, 'FIELDS', 1, 'clock', now)

if redis.call('HEXISTS', requests, id) == 1 then
    return -2
end
local function reclaim(key)
    local expired = redis.call('ZRANGEBYSCORE', key, '-inf', now, 'LIMIT', 0, 64)
    if #expired > 0 then
        redis.call('ZREM', key, unpack(expired))
    end
end
reclaim(global)
-- A large cluster may have more expired members than one cleanup batch.
if redis.call('ZCOUNT', global, now + 1, '+inf') >= tonumber(ARGV[6]) then
    return -3
end
reclaim(inflight)
local window = tostring(math.floor(now / 60000))
local counters = redis.call('HGET', windows, window)
local rpm, tpm = 0, 0
if counters then
    rpm, tpm = string.match(counters, '^(%d+):(%d+)$')
    rpm, tpm = tonumber(rpm), tonumber(tpm)
end
if rpm >= rpm_limit or tpm + estimate > tpm_limit or redis.call('ZCARD', inflight) >= inflight_limit then
    return 0
end

redis.call('HSETEX', windows, 'EX', 300, 'FIELDS', 1, window, (rpm + 1) .. ':' .. (tpm + estimate))
redis.call('HSETEX', requests, 'EX', 240, 'FIELDS', 1, id, window .. ':' .. estimate)
redis.call('ZADD', inflight, now + 180000, id)
redis.call('PEXPIRE', inflight, 180000)
redis.call('ZADD', global, now + 180000, member)
redis.call('PEXPIRE', global, 180000)
return 1
