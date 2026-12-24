-- A deleted connection is kept (deleted_at set) because tickets, audit entries and history still refer to it,
-- but the unique key on name counted deleted rows too, so a name used once could never be used again.
-- Only connections in use have to be unique by name: the functional key part is NULL for a deleted row, and
-- a unique index does not compare NULLs. Needs MySQL 8.0.13 or later.
ALTER TABLE db_connections
    ADD UNIQUE KEY uq_conn_active_name ((IF(deleted_at IS NULL, name, NULL))),
    DROP KEY uq_conn_name;
