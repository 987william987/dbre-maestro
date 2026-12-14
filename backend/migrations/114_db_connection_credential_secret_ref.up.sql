-- 連線憑證可改由 AWS Secrets Manager 提供：secret_ref 填 secret 名稱或 ARN，
-- 有值時 username / password_encrypted 留空，連線時才從 secret 讀 {"username", "password"}。
ALTER TABLE db_connection_credentials
    ADD COLUMN secret_ref VARCHAR(2048) NULL COMMENT 'AWS Secrets Manager secret name or ARN; when set, username/password come from the secret' AFTER encryption_key_version;
