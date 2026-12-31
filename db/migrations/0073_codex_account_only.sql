-- Retire only AI connection settings. Keep profiles as historical foreign-key
-- targets, and preserve programs, rules, documents, conversations and traffic.
UPDATE llm_profiles SET is_default=false,api_key='',api_key_hint='',base_url='',proxy='',custom_headers='',extra_body='{}';
UPDATE agents SET llm_profile_id=NULL WHERE llm_profile_id IS NOT NULL;
UPDATE conversations SET llm_profile_id=NULL WHERE llm_profile_id IS NOT NULL;
UPDATE tasks SET llm_profile_id=NULL,active_llm_profile_id=NULL,llm_rotate=false,llm_chain_revision=llm_chain_revision+1
WHERE llm_profile_id IS NOT NULL OR active_llm_profile_id IS NOT NULL;
DELETE FROM task_llm_profiles;
DELETE FROM settings WHERE key IN ('llm_pool_enabled','llm_pool_bind_fallback','llm_pool_min_profiles','triage_profile_id');
