-- db/queries/location.sql

-- name: FindLocationByID :one
SELECT id, name, latitude, longitude, region, prefecture, location_type, port_id, created_at, updated_at
FROM locations WHERE id = $1 LIMIT 1;

-- name: ListPorts :many
-- 空の prefecture_code は絞り込まない（Next と同じ）。
SELECT id, name, prefecture_code, port_code, latitude, longitude, created_at, prefecture_name
FROM ports
WHERE @prefecture_code::text = '' OR prefecture_code = @prefecture_code::text
ORDER BY prefecture_code, port_code;
