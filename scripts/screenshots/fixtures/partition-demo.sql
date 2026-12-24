-- Demo partition snapshots (invented tables) for the Partitions page: tables whose partitions are about
-- to run out next to healthy ones. The scan normally writes these rows; the status and the suggested fix
-- SQL are worked out by the platform when the page is read. Dates are relative to today so the picture
-- stays the same whenever it is regenerated. @shop_id is replaced by seed.py.
DELETE FROM db_partition_snapshots;
SET @d = UTC_DATE(), @m = DATE_FORMAT(UTC_DATE(), '%Y-%m-01');
INSERT INTO db_partition_snapshots
  (snapshot_at, db_connection_id, connection_name_snapshot, cluster_name, node_name, database_name, table_name,
   partition_method, subpartition_method, partition_expression, partition_count, key_column_type,
   key_column_auto_increment, auto_increment_value, partitions_json, created_at)
VALUES
-- Daily partitions, the last one ends in five days: needs new partitions now.
(UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'payment_events',
 'RANGE', NULL, 'to_days(`created_at`)', 6, 'datetime', 0, NULL, JSON_ARRAY(
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@d - INTERVAL 1 DAY, '%Y%m%d')), 'ordinal', 1, 'description', CAST(TO_DAYS(@d) AS CHAR), 'rows', 2874000),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@d, '%Y%m%d')),                  'ordinal', 2, 'description', CAST(TO_DAYS(@d + INTERVAL 1 DAY) AS CHAR), 'rows', 1312000),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@d + INTERVAL 1 DAY, '%Y%m%d')), 'ordinal', 3, 'description', CAST(TO_DAYS(@d + INTERVAL 2 DAY) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@d + INTERVAL 2 DAY, '%Y%m%d')), 'ordinal', 4, 'description', CAST(TO_DAYS(@d + INTERVAL 3 DAY) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@d + INTERVAL 3 DAY, '%Y%m%d')), 'ordinal', 5, 'description', CAST(TO_DAYS(@d + INTERVAL 4 DAY) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@d + INTERVAL 4 DAY, '%Y%m%d')), 'ordinal', 6, 'description', CAST(TO_DAYS(@d + INTERVAL 5 DAY) AS CHAR), 'rows', 0)), UTC_TIMESTAMP(6)),
-- Monthly partitions with a MAXVALUE catch-all that already holds rows.
(UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'audit_trail',
 'RANGE COLUMNS', NULL, '`logged_on`', 4, 'date', 0, NULL, JSON_ARRAY(
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m - INTERVAL 2 MONTH, '%Y%m')), 'ordinal', 1, 'description', CONCAT('''', DATE_FORMAT(@m - INTERVAL 1 MONTH, '%Y-%m-%d'), ''''), 'rows', 5120000),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m - INTERVAL 1 MONTH, '%Y%m')), 'ordinal', 2, 'description', CONCAT('''', DATE_FORMAT(@m, '%Y-%m-%d'), ''''), 'rows', 5386000),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m, '%Y%m')),                    'ordinal', 3, 'description', CONCAT('''', DATE_FORMAT(@m + INTERVAL 1 MONTH, '%Y-%m-%d'), ''''), 'rows', 0),
  JSON_OBJECT('name', 'pmax', 'ordinal', 4, 'description', 'MAXVALUE', 'rows', 4184320)), UTC_TIMESTAMP(6)),
-- Partitioned by a plain number, and the last partition is filling up.
(UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'inventory_moves',
 'RANGE', NULL, '`warehouse_id`', 3, 'int', 0, NULL, JSON_ARRAY(
  JSON_OBJECT('name', 'p100', 'ordinal', 1, 'description', '100', 'rows', 30400000),
  JSON_OBJECT('name', 'p200', 'ordinal', 2, 'description', '200', 'rows', 12500000),
  JSON_OBJECT('name', 'p300', 'ordinal', 3, 'description', '300', 'rows', 1200000)), UTC_TIMESTAMP(6)),
-- Partitioned by an auto-increment id with plenty of room left.
(UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'orders',
 'RANGE', NULL, '`id`', 4, 'bigint', 1, 128400001, JSON_ARRAY(
  JSON_OBJECT('name', 'p100000000', 'ordinal', 1, 'description', '100000000', 'rows', 99870000),
  JSON_OBJECT('name', 'p200000000', 'ordinal', 2, 'description', '200000000', 'rows', 28530000),
  JSON_OBJECT('name', 'p300000000', 'ordinal', 3, 'description', '300000000', 'rows', 0),
  JSON_OBJECT('name', 'p400000000', 'ordinal', 4, 'description', '400000000', 'rows', 0)), UTC_TIMESTAMP(6)),
-- Monthly partitions created half a year ahead.
(UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'order_items',
 'RANGE', NULL, 'to_days(`db_created_at`)', 7, 'datetime', 0, NULL, JSON_ARRAY(
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m, '%Y%m')),                    'ordinal', 1, 'description', CAST(TO_DAYS(@m + INTERVAL 1 MONTH) AS CHAR), 'rows', 412560000),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m + INTERVAL 1 MONTH, '%Y%m')), 'ordinal', 2, 'description', CAST(TO_DAYS(@m + INTERVAL 2 MONTH) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m + INTERVAL 2 MONTH, '%Y%m')), 'ordinal', 3, 'description', CAST(TO_DAYS(@m + INTERVAL 3 MONTH) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m + INTERVAL 3 MONTH, '%Y%m')), 'ordinal', 4, 'description', CAST(TO_DAYS(@m + INTERVAL 4 MONTH) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m + INTERVAL 4 MONTH, '%Y%m')), 'ordinal', 5, 'description', CAST(TO_DAYS(@m + INTERVAL 5 MONTH) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m + INTERVAL 5 MONTH, '%Y%m')), 'ordinal', 6, 'description', CAST(TO_DAYS(@m + INTERVAL 6 MONTH) AS CHAR), 'rows', 0),
  JSON_OBJECT('name', CONCAT('p', DATE_FORMAT(@m + INTERVAL 6 MONTH, '%Y%m')), 'ordinal', 7, 'description', CAST(TO_DAYS(@m + INTERVAL 7 MONTH) AS CHAR), 'rows', 0)), UTC_TIMESTAMP(6)),
-- HASH partitions never run out; listed for completeness.
(UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'cart_sessions',
 'HASH', NULL, '`customer_id`', 4, 'bigint', 0, NULL, JSON_ARRAY(
  JSON_OBJECT('name', 'p0', 'ordinal', 1, 'description', '', 'rows', 2450000), JSON_OBJECT('name', 'p1', 'ordinal', 2, 'description', '', 'rows', 2448000),
  JSON_OBJECT('name', 'p2', 'ordinal', 3, 'description', '', 'rows', 2452000), JSON_OBJECT('name', 'p3', 'ordinal', 4, 'description', '', 'rows', 2450000)), UTC_TIMESTAMP(6));
