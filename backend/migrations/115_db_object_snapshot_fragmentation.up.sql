-- Space a table could give back after OPTIMIZE TABLE (MySQL) or pg_repack / VACUUM FULL (PostgreSQL).
-- fragmentation_bytes: MySQL DATA_FREE (free extents of the table's tablespace, data and indexes together);
--   PostgreSQL the estimated bloat of the table plus its B-tree indexes (from planner statistics).
-- index_fragmentation_bytes: the index part of that estimate; PostgreSQL only.
-- NULL means not measured (table never analyzed, estimate query failed, or collected before this column existed).
ALTER TABLE db_object_snapshots
    ADD COLUMN fragmentation_bytes BIGINT NULL AFTER instant_row_versions,
    ADD COLUMN index_fragmentation_bytes BIGINT NULL AFTER fragmentation_bytes;
