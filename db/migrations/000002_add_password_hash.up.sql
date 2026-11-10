-- Add password_hash column to users table for native email/password authentication
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_hash TEXT;
