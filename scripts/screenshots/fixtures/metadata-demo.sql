-- Demo DB Metadata object snapshots (invented sizes) so the Objects page shows production-scale figures,
-- including tables whose fragmentation is worth acting on. @shop_id / @analytics_id are replaced by seed.py.
DELETE FROM db_object_snapshots;
INSERT INTO db_object_snapshots
  (snapshot_at, db_connection_id, connection_name_snapshot, engine, cluster_name, node_name, database_name, schema_name, table_name,
   row_count, data_size_bytes, index_size_bytes, instant_row_versions, fragmentation_bytes, index_fragmentation_bytes, created_at)
VALUES
  (UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'shop', 'order_items',     412560000, 61203283968, 23622320128,  2, 51539607552, NULL, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'shop', 'orders',          128400000, 38654705664, 12884901888, 54, 30064771072, NULL, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'shop', 'payment_events',   86200000, 27917287424,  6442450944,  0,  1073741824, NULL, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'shop', 'customers',         9800000,  3221225472,  1610612736, 60,   268435456, NULL, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'shop', 'inventory_moves',  44100000,  9663676416,  4294967296,  1,  6442450944, NULL, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @shop_id, 'demo-shop-mysql', 'mysql', 'demo-shop-mysql', 'demo-shop-mysql-1', 'shop', 'shop', 'products',           310000,   104857600,    52428800,  3,    94371840, NULL, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @analytics_id, 'demo-analytics-pg', 'postgres', 'demo-analytics-pg', 'demo-analytics-pg-1', 'analytics', 'public', 'page_views',    950300000, 96636764160, 34359738368, NULL, 72155660288, 20615843021, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @analytics_id, 'demo-analytics-pg', 'postgres', 'demo-analytics-pg', 'demo-analytics-pg-1', 'analytics', 'public', 'session_events', 310700000, 45097156608, 15032385536, NULL, 21474836480,  6442450944, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @analytics_id, 'demo-analytics-pg', 'postgres', 'demo-analytics-pg', 'demo-analytics-pg-1', 'analytics', 'public', 'daily_metrics',     1460000,   268435456,   134217728, NULL,    16777216,     8388608, UTC_TIMESTAMP(6)),
  (UTC_TIMESTAMP(6), @analytics_id, 'demo-analytics-pg', 'postgres', 'demo-analytics-pg', 'demo-analytics-pg-1', 'analytics', 'public', 'funnel_steps',     22400000,  5368709120,  2147483648, NULL,   751619276,   322122547, UTC_TIMESTAMP(6));
