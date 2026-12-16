-- Demo slow-query data for documentation screenshots (the platform normally reads these tables from the
-- monitoring schema that the slow-log collector fills). Every statement, cluster and account is invented.
CREATE DATABASE IF NOT EXISTS demo_dbms CHARACTER SET utf8mb4;
GRANT ALL ON demo_dbms.* TO 'maestro_app'@'%';
USE demo_dbms;

CREATE TABLE slow_queries (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  log_time DATETIME(3) NOT NULL,
  cluster_identifier VARCHAR(128) NOT NULL,
  db_instance VARCHAR(128) NOT NULL,
  dbname VARCHAR(128) NOT NULL,
  db_user VARCHAR(64) NOT NULL,
  engine VARCHAR(32) NOT NULL,
  pattern_hash VARCHAR(64) NOT NULL DEFAULT '',
  query_pattern TEXT NOT NULL,
  slow_query TEXT NOT NULL,
  duration_ms DOUBLE NOT NULL,
  KEY idx_log_time (log_time)
);

CREATE TABLE slow_query_patterns (
  pattern_hash VARCHAR(64) NOT NULL PRIMARY KEY,
  engine VARCHAR(32) NOT NULL,
  query_pattern TEXT NOT NULL,
  sample_query TEXT NOT NULL,
  first_seen DATETIME(3) NOT NULL,
  last_seen DATETIME(3) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'new',
  owner VARCHAR(64) NOT NULL DEFAULT '',
  ticket_url VARCHAR(512) NOT NULL DEFAULT '',
  note TEXT NULL,
  mute_until DATETIME(3) NULL,
  resolved_at DATETIME(3) NULL,
  status_updated_at DATETIME(3) NULL,
  status_updated_by VARCHAR(64) NOT NULL DEFAULT ''
);

CREATE TABLE slow_query_hourly (
  bucket_hour DATETIME NOT NULL,
  cluster_identifier VARCHAR(128) NOT NULL,
  db_instance VARCHAR(128) NOT NULL,
  dbname VARCHAR(128) NOT NULL,
  db_user VARCHAR(64) NOT NULL,
  pattern_hash VARCHAR(64) NOT NULL,
  engine VARCHAR(32) NOT NULL,
  cnt BIGINT NOT NULL,
  sum_duration_ms DOUBLE NOT NULL,
  max_duration_ms DOUBLE NOT NULL,
  PRIMARY KEY (bucket_hour, cluster_identifier, db_instance, dbname, db_user, pattern_hash)
);

INSERT INTO slow_query_patterns (pattern_hash, engine, query_pattern, sample_query, first_seen, last_seen, status, owner, ticket_url, note, resolved_at, status_updated_at, status_updated_by) VALUES
('a1f0c3d2e4b5', 'mysql', 'SELECT * FROM orders WHERE customer_id = ? ORDER BY placed_at DESC LIMIT ?', 'SELECT * FROM orders WHERE customer_id = 1204 ORDER BY placed_at DESC LIMIT 20', NOW() - INTERVAL 6 DAY, NOW() - INTERVAL 20 MINUTE, 'new', '', '', NULL, NULL, NULL, ''),
('b27e91aa03cd', 'mysql', 'SELECT COUNT(*) FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE o.status = ? AND o.placed_at >= ?', 'SELECT COUNT(*) FROM order_items oi JOIN orders o ON o.id = oi.order_id WHERE o.status = ''paid'' AND o.placed_at >= ''2026-12-01''', NOW() - INTERVAL 12 DAY, NOW() - INTERVAL 1 HOUR, 'optimizing', 'alice.chen', '', 'Adding a composite index on orders (status, placed_at).', NULL, NOW() - INTERVAL 1 DAY, 'alice.chen'),
('c93b5f7716ee', 'mysql', 'UPDATE products SET stock = stock - ? WHERE id = ?', 'UPDATE products SET stock = stock - 1 WHERE id = 42', NOW() - INTERVAL 30 DAY, NOW() - INTERVAL 3 HOUR, 'known', 'ben.lin', '', 'Row lock waits during flash sales; accepted.', NULL, NOW() - INTERVAL 9 DAY, 'alice.chen'),
('d40a6c2b98f1', 'mysql', 'SELECT c.id, c.email, SUM(o.total_cents) FROM customers c JOIN orders o ON o.customer_id = c.id GROUP BY c.id ORDER BY ? DESC LIMIT ?', 'SELECT c.id, c.email, SUM(o.total_cents) FROM customers c JOIN orders o ON o.customer_id = c.id GROUP BY c.id ORDER BY 3 DESC LIMIT 100', NOW() - INTERVAL 20 DAY, NOW() - INTERVAL 2 DAY, 'resolved', 'alice.chen', '', 'Moved to the nightly report table.', NOW() - INTERVAL 2 DAY, NOW() - INTERVAL 2 DAY, 'alice.chen'),
('e5d18a40c7b2', 'mysql', 'DELETE FROM order_items WHERE db_created_at < ? LIMIT ?', 'DELETE FROM order_items WHERE db_created_at < ''2026-06-01'' LIMIT 5000', NOW() - INTERVAL 15 DAY, NOW() - INTERVAL 5 HOUR, 'regressed', 'alice.chen', '', 'Fixed once with a smaller batch; slow again after the table grew.', NOW() - INTERVAL 8 DAY, NOW() - INTERVAL 5 HOUR, 'system'),
('f6e2b3a1d0c4', 'postgres', 'SELECT path, count(*) FROM page_views WHERE viewed_at >= $1 GROUP BY path ORDER BY count(*) DESC LIMIT $2', 'SELECT path, count(*) FROM page_views WHERE viewed_at >= now() - interval ''7 days'' GROUP BY path ORDER BY count(*) DESC LIMIT 50', NOW() - INTERVAL 4 DAY, NOW() - INTERVAL 40 MINUTE, 'new', '', '', NULL, NULL, NULL, ''),
('07c4d9e8f1a3', 'postgres', 'SELECT metric_date, value FROM daily_metrics WHERE metric = $1 ORDER BY metric_date', 'SELECT metric_date, value FROM daily_metrics WHERE metric = ''revenue_usd'' ORDER BY metric_date', NOW() - INTERVAL 9 DAY, NOW() - INTERVAL 6 HOUR, 'known', 'olivia.wang', '', 'Dashboard query, runs once an hour.', NULL, NOW() - INTERVAL 3 DAY, 'alice.chen');

-- Seven days of hourly counts with a daytime peak, so the trend chart has a shape.
INSERT INTO slow_query_hourly (bucket_hour, cluster_identifier, db_instance, dbname, db_user, pattern_hash, engine, cnt, sum_duration_ms, max_duration_ms)
WITH RECURSIVE hours(n) AS (SELECT 0 UNION ALL SELECT n + 1 FROM hours WHERE n < 167),
patterns AS (
  SELECT 'a1f0c3d2e4b5' AS pattern_hash, 'mysql' AS engine, 'demo-shop-mysql' AS cluster_identifier, 'shop' AS dbname, 'shop_app' AS db_user, 9 AS weight, 2300 AS avg_ms UNION ALL
  SELECT 'b27e91aa03cd', 'mysql', 'demo-shop-mysql', 'shop', 'report_ro', 5, 6100 UNION ALL
  SELECT 'c93b5f7716ee', 'mysql', 'demo-shop-mysql', 'shop', 'shop_app', 3, 1400 UNION ALL
  SELECT 'd40a6c2b98f1', 'mysql', 'demo-shop-mysql', 'shop', 'report_ro', 2, 9800 UNION ALL
  SELECT 'e5d18a40c7b2', 'mysql', 'demo-shop-mysql', 'shop', 'cleanup_job', 2, 4200 UNION ALL
  SELECT 'f6e2b3a1d0c4', 'postgres', 'demo-analytics-pg', 'analytics', 'bi_reader', 6, 3500 UNION ALL
  SELECT '07c4d9e8f1a3', 'postgres', 'demo-analytics-pg', 'analytics', 'dashboard', 1, 1200
)
SELECT DATE_FORMAT(NOW() - INTERVAL h.n HOUR, '%Y-%m-%d %H:00:00'), p.cluster_identifier, CONCAT(p.cluster_identifier, '-1'), p.dbname, p.db_user, p.pattern_hash, p.engine,
       GREATEST(1, ROUND(p.weight * (1 + 2 * (HOUR(NOW() - INTERVAL h.n HOUR) BETWEEN 9 AND 20)) * (0.6 + (CRC32(CONCAT(p.pattern_hash, h.n)) % 80) / 100))) AS cnt,
       0, p.avg_ms * 2.4
FROM hours h CROSS JOIN patterns p
WHERE NOT (p.pattern_hash = 'd40a6c2b98f1' AND h.n < 48)
  AND NOT (p.pattern_hash = 'e5d18a40c7b2' AND h.n BETWEEN 6 AND 190 AND h.n > 120);
UPDATE slow_query_hourly h JOIN (
  SELECT 'a1f0c3d2e4b5' AS pattern_hash, 2300 AS avg_ms UNION ALL SELECT 'b27e91aa03cd', 6100 UNION ALL SELECT 'c93b5f7716ee', 1400 UNION ALL
  SELECT 'd40a6c2b98f1', 9800 UNION ALL SELECT 'e5d18a40c7b2', 4200 UNION ALL SELECT 'f6e2b3a1d0c4', 3500 UNION ALL SELECT '07c4d9e8f1a3', 1200
) p USING (pattern_hash) SET h.sum_duration_ms = h.cnt * p.avg_ms;
