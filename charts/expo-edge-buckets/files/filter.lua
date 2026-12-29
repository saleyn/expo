-- Sets x-expo-bucket, "00" to "99", which the route rules of Expo match. The
-- chart puts USER_ID_HEADER and COOKIE_ATTRIBUTES in front of this file.
local BUCKET_HEADER = "x-expo-bucket"
local COOKIE = "expo-bucket"
local METADATA = "expo.edge"

local function bucket_from_cookie(header)
  if header == nil then return nil end
  for pair in string.gmatch(header, "[^;]+") do
    local name, value = string.match(pair, "^%s*([^=]-)%s*=%s*(.-)%s*$")
    if name == COOKIE and string.match(value, "^%d%d$") ~= nil then return value end
  end
  return nil
end

-- Every step stays below 2^53, so it is exact in the numbers of Lua.
local function bucket_of(id)
  if id == nil then return nil end
  id = string.lower(string.match(id, "^%s*(.-)%s*$"))
  if id == "" then return nil end
  local h = 7
  for i = 1, #id do h = (h * 131 + string.byte(id, i)) % 2147483647 end
  h = (h * 48271) % 2147483647
  return string.format("%02d", math.floor(h / 7) % 100)
end

-- Makes Envoy pick the route again with the changed headers. The validator of
-- Envoy Gateway does not know the function.
local function pick_route_again(handle)
  if handle.clearRouteCache ~= nil then handle:clearRouteCache() end
end

function envoy_on_request(handle)
  local headers = handle:headers()
  -- First of all, so that a client's own value has no effect even when the rest
  -- of this function fails.
  headers:remove(BUCKET_HEADER)
  pick_route_again(handle)

  local bucket = bucket_from_cookie(headers:get("cookie"))
  if bucket == nil then
    if USER_ID_HEADER ~= "" then bucket = bucket_of(headers:get(USER_ID_HEADER)) end
    -- Only a page load gets a random bucket and the cookie: a client that keeps
    -- no cookies would change its bucket with every request. The request ID is
    -- random, and math.random is not seeded for each worker.
    if headers:get("sec-fetch-mode") == "navigate" then
      if bucket == nil then bucket = bucket_of(headers:get("x-request-id")) end
      if bucket ~= nil then handle:streamInfo():dynamicMetadata():set(METADATA, "bucket", bucket) end
    end
  end
  if bucket ~= nil then
    headers:add(BUCKET_HEADER, bucket)
    pick_route_again(handle)
  end
end

function envoy_on_response(handle)
  local metadata = handle:streamInfo():dynamicMetadata():get(METADATA)
  if metadata ~= nil and metadata["bucket"] ~= nil then
    handle:headers():add("set-cookie", COOKIE .. "=" .. metadata["bucket"] .. COOKIE_ATTRIBUTES)
  end
end
