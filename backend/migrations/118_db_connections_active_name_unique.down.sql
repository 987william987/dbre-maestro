-- Fails with a duplicate-key error once a deleted connection shares its name with another connection:
-- rename or purge those rows first.
ALTER TABLE db_connections
    ADD UNIQUE KEY uq_conn_name (name),
    DROP KEY uq_conn_active_name;
