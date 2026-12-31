-- A ticket an agent account submitted in someone's name. The submitter stays the person; this records which
-- agent filed it, so the ticket page and the approval card can say so.
ALTER TABLE tickets
  ADD COLUMN submitted_via_agent_id BIGINT UNSIGNED NULL AFTER submitter_id;
