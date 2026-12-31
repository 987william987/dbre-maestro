-- A change plan an agent account submitted in someone's name. The submitter stays the person.
ALTER TABLE change_plans
  ADD COLUMN submitted_via_agent_id BIGINT UNSIGNED NULL AFTER submitter_id;
