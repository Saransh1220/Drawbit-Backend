ALTER TABLE interview_turns
    ADD COLUMN submitted_scene JSONB,
    ADD COLUMN lease_id UUID;
