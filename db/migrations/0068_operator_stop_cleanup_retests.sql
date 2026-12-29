-- Retain cleanup identities independently of deletable conversation history.
ALTER TABLE tasks ADD COLUMN stop_cleanup_retests BIGINT[] NOT NULL DEFAULT '{}';
