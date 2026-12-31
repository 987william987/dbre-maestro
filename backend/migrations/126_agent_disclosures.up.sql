-- Sensitive data an agent account was given unmasked to pass on in a private chat. Once sent, the data sits in
-- the chat; the agent is told by when to recall its message and reports back when it has. This table is what
-- the platform knows about each such hand-over: who it was for, when it has to be recalled, whether it was.
CREATE TABLE IF NOT EXISTS agent_disclosures (
    id                BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    agent_id          BIGINT UNSIGNED NOT NULL,
    requester_id      BIGINT UNSIGNED NOT NULL,
    -- 'query' (a query result) or 'export' (a downloaded export file).
    kind              VARCHAR(16)     NOT NULL,
    db_connection_id  BIGINT UNSIGNED NULL,
    export_id         BIGINT UNSIGNED NULL,
    sensitive_columns INT UNSIGNED    NOT NULL DEFAULT 0,
    -- The conversation and the message that asked, as the agent reported them.
    chat_id           VARCHAR(128)    NOT NULL DEFAULT '',
    message_id        VARCHAR(128)    NOT NULL DEFAULT '',
    recall_due_at     DATETIME(6)     NOT NULL,
    recalled_at       DATETIME(6)     NULL,
    -- Set when the platform has written the "not recalled in time" audit entry, so it is written once.
    overdue_logged_at DATETIME(6)     NULL,
    created_at        DATETIME(6)     NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
    PRIMARY KEY (id),
    KEY idx_agent_disclosures_pending (agent_id, recalled_at, recall_due_at),
    KEY idx_agent_disclosures_overdue (recalled_at, overdue_logged_at, recall_due_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
