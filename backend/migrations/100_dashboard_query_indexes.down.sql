ALTER TABLE ticket_executions
    DROP KEY idx_ticket_executions_completed_status;

ALTER TABLE tickets
    DROP KEY idx_tickets_status_updated,
    DROP KEY idx_tickets_submitter_status_updated;
