DROP TABLE IF EXISTS interview_user_progress;

DROP INDEX IF EXISTS idx_interview_attempts_active_owner_question;

ALTER TABLE interview_attempts
    DROP COLUMN IF EXISTS completed_stages,
    DROP COLUMN IF EXISTS timer_mode,
    DROP COLUMN IF EXISTS active_segment_max_seconds,
    DROP COLUMN IF EXISTS last_heartbeat_at;

DROP TABLE IF EXISTS interview_question_private_content;
DROP TABLE IF EXISTS interview_question_versions;
DROP TABLE IF EXISTS interview_questions;
