-- Revision an update was based on; '' for creates.
ALTER TABLE operations ADD COLUMN base_hash TEXT NOT NULL DEFAULT '';
