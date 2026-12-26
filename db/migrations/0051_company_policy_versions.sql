-- WP-09: company policy versions
-- No mutable status column. A version with no decisions is always a draft.
CREATE TABLE IF NOT EXISTS public.company_policy_versions (
    id                BIGINT PRIMARY KEY CHECK (id > 0),
    company_id        BIGINT NOT NULL REFERENCES public.companies(id) ON DELETE RESTRICT CHECK (company_id > 0),
    revision          BIGINT NOT NULL CHECK (revision > 0),
    version_label     TEXT,
    source_type       TEXT NOT NULL CHECK (source_type ~ '[^[:space:]]'),
    source_url        TEXT,
    source_document   TEXT NOT NULL CHECK (source_document <> ''),
    normalized_policy JSONB NOT NULL CHECK (pg_catalog.jsonb_typeof(normalized_policy) = 'object'),
    ambiguities       JSONB NOT NULL DEFAULT '[]' CHECK (pg_catalog.jsonb_typeof(ambiguities) = 'array'),
    content_sha256    TEXT NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
    created_by        TEXT NOT NULL CHECK (created_by ~ '[^[:space:]]'),
    created_at        TIMESTAMPTZ NOT NULL,
    UNIQUE (company_id, id),
    UNIQUE (company_id, revision)
);

-- Allocate in the trigger, not an identity default: OVERRIDING SYSTEM
-- VALUE must not let an INSERT reserve somebody else's next identifier.
CREATE SEQUENCE IF NOT EXISTS public.company_policy_versions_id_seq
    OWNED BY public.company_policy_versions.id;

-- v1: lowercase hex SHA-256 of UTF-8 PostgreSQL jsonb array text. JSONB
-- canonicalizes object keys (also nested), not array order or document text.
-- Empty optional metadata and NULL are equivalent. Ownership, revision,
-- creator, timestamps and lifecycle are not content.
CREATE OR REPLACE FUNCTION public.company_policy_digest(v public.company_policy_versions)
RETURNS TEXT LANGUAGE sql STABLE SET search_path = pg_catalog AS $$
    SELECT encode(sha256(convert_to(jsonb_build_array(
        NULLIF(v.version_label, ''), v.source_type, NULLIF(v.source_url, ''),
        v.source_document, v.normalized_policy, v.ambiguities
    )::text, 'UTF8')), 'hex')
$$;

-- Serialize allocation per owner, including direct inserts. At READ COMMITTED
-- the MAX query gets a new snapshot after the lock wait. The unique constraint
-- also prevents duplicates under a transaction's older snapshot.
CREATE OR REPLACE FUNCTION public.assign_company_policy_revision() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    -- A native NOT NULL / CHECK failure can echo the entire row in DETAIL.
    -- Reject malformed input before PostgreSQL formats that diagnostic.
    IF NEW.company_id <= 0
       OR COALESCE(NEW.source_type, '') !~ '[^[:space:]]'
       OR COALESCE(NEW.created_by, '') !~ '[^[:space:]]'
       OR COALESCE(NEW.source_document, '') = ''
       OR jsonb_typeof(NEW.normalized_policy) IS DISTINCT FROM 'object'
       OR jsonb_typeof(NEW.ambiguities) IS DISTINCT FROM 'array' THEN
        RAISE EXCEPTION 'invalid policy draft' USING ERRCODE = '23514';
    END IF;
    PERFORM 1 FROM public.companies WHERE id = NEW.company_id FOR NO KEY UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'policy company not found' USING ERRCODE = '23503';
    END IF;
    SELECT COALESCE(MAX(revision), 0) + 1 INTO NEW.revision
    FROM public.company_policy_versions WHERE company_id = NEW.company_id;
    NEW.id := pg_catalog.nextval('public.company_policy_versions_id_seq'::pg_catalog.regclass);
    NEW.created_at := clock_timestamp();
    NEW.content_sha256 := public.company_policy_digest(NEW);
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS trg_policy_revision ON public.company_policy_versions;
CREATE TRIGGER trg_policy_revision BEFORE INSERT ON public.company_policy_versions
    FOR EACH ROW EXECUTE FUNCTION public.assign_company_policy_revision();

CREATE TABLE IF NOT EXISTS public.company_policy_decisions (
    company_id        BIGINT NOT NULL,
    policy_version_id BIGINT NOT NULL,
    status            TEXT NOT NULL CHECK (status IN ('approved', 'revoked')),
    actor_id          BIGINT NOT NULL CHECK (actor_id > 0),
    reason            TEXT NOT NULL CHECK (reason ~ '[^[:space:]]'),
    decided_at        TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (company_id, policy_version_id, status),
    FOREIGN KEY (company_id, policy_version_id)
        REFERENCES public.company_policy_versions(company_id, id) ON DELETE RESTRICT
);

-- On a fresh Open schema.sql runs before 0029 creates public.users. Migration 0051
-- runs after 0029 and installs this FK even on that first Open.
DO $$
BEGIN
    IF pg_catalog.to_regclass('public.users') IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_constraint WHERE conrelid = 'public.company_policy_decisions'::pg_catalog.regclass
        AND conname = 'policy_actor_fk'
    ) THEN
        ALTER TABLE public.company_policy_decisions ADD CONSTRAINT policy_actor_fk
            FOREIGN KEY (actor_id) REFERENCES public.users(id) ON DELETE RESTRICT;
    END IF;
END $$;

-- The append-only primary key admits at most one approval and one
-- revocation. A revocation must see the approval already recorded; neither
-- timestamp order nor a caller-supplied "current status" is authoritative.
CREATE OR REPLACE FUNCTION public.check_company_policy_decision() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    PERFORM 1 FROM public.users WHERE id = NEW.actor_id AND disabled_at IS NULL FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'active policy operator required' USING ERRCODE = '23514';
    END IF;
    IF NEW.status = 'revoked' AND NOT EXISTS (
        SELECT 1 FROM public.company_policy_decisions
        WHERE company_id = NEW.company_id AND policy_version_id = NEW.policy_version_id
          AND status = 'approved'
    ) THEN
        RAISE EXCEPTION 'policy is not approved' USING ERRCODE = '23514';
    END IF;
    NEW.decided_at := clock_timestamp();
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS trg_policy_decision ON public.company_policy_decisions;
CREATE TRIGGER trg_policy_decision BEFORE INSERT ON public.company_policy_decisions
    FOR EACH ROW EXECUTE FUNCTION public.check_company_policy_decision();

CREATE OR REPLACE FUNCTION public.reject_company_policy_mutation() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    RAISE EXCEPTION 'policy versions and decisions are append-only' USING ERRCODE = '23514';
END $$;
DROP TRIGGER IF EXISTS trg_policy_immutable ON public.company_policy_versions;
CREATE TRIGGER trg_policy_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON public.company_policy_versions
    FOR EACH STATEMENT EXECUTE FUNCTION public.reject_company_policy_mutation();
DROP TRIGGER IF EXISTS trg_policy_audit_immutable ON public.company_policy_decisions;
CREATE TRIGGER trg_policy_audit_immutable BEFORE UPDATE OR DELETE OR TRUNCATE ON public.company_policy_decisions
    FOR EACH STATEMENT EXECUTE FUNCTION public.reject_company_policy_mutation();
