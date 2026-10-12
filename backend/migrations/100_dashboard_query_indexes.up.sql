ALTER TABLE tickets
    ADD KEY idx_tickets_submitter_status_updated (submitter_id, status, updated_at),
    ADD KEY idx_tickets_status_updated (status, updated_at);

ALTER TABLE ticket_executions
    ADD KEY idx_ticket_executions_completed_status (completed_at, status);
