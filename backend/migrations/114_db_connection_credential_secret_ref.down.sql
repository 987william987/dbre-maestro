DELETE FROM db_connection_credentials WHERE secret_ref IS NOT NULL;
ALTER TABLE db_connection_credentials DROP COLUMN secret_ref;
