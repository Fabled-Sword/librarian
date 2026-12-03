-- The schema, whole. One baseline rather than a history: every table,
-- function, trigger and index Librarian uses, then the lookup rows the rest
-- of the schema points at.
--
-- It is numbered 0146 so a database already at that version has nothing to
-- apply. A schema change from here on is a new pair of files after it.

-- Functions come before the tables they read, so their bodies are checked
-- when they are called rather than when they are created.
SET check_function_bodies = false;

CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE FUNCTION edition_hand_edited(edition uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM field_provenance
        WHERE (field_provenance.locked OR field_provenance.source_kind = 'human')
          AND ((field_provenance.entity_kind = 'edition' AND field_provenance.entity_id = edition)
            OR (field_provenance.entity_kind = 'work' AND field_provenance.entity_id IN (
                    SELECT edition_works.work_id FROM edition_works
                    WHERE edition_works.edition_id = edition)))
    )
$$;

CREATE FUNCTION edition_holds_whole_book(edition uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $_$
    SELECT NOT EXISTS (
        SELECT 1 FROM editions
        WHERE editions.id = edition
          AND editions.part_index IS NOT NULL
          AND COALESCE(editions.part_count, 1) > 1
          AND (
              SELECT count(DISTINCT regexp_replace(media_files.current_path, '/[^/]+$', ''))
              FROM book_groupings
              JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
              JOIN media_files ON media_files.id = grouping_members.media_file_id
              WHERE book_groupings.edition_id = editions.id
          ) < editions.part_count
    )
$_$;

CREATE FUNCTION edition_on_shelf(p_edition uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT NOT EXISTS (
               SELECT 1 FROM book_groupings WHERE book_groupings.edition_id = p_edition
           )
        OR EXISTS (
               SELECT 1
                 FROM book_groupings
                 JOIN grouping_members ON grouping_members.grouping_id = book_groupings.id
                 JOIN media_files ON media_files.id = grouping_members.media_file_id
                 LEFT JOIN LATERAL (
                     SELECT scans.started_at, scans.files_seen
                       FROM scans
                      WHERE scans.root_folder_id = media_files.root_folder_id
                        AND scans.state = 'succeeded'
                      ORDER BY scans.started_at DESC
                      LIMIT 1
                 ) latest ON true
                WHERE book_groupings.edition_id = p_edition
                  AND grouping_members.role IN ('content', 'duplicate')
                  AND (latest.started_at IS NULL
                       OR latest.files_seen = 0
                       OR media_files.last_seen >= latest.started_at)
           );
$$;

COMMENT ON FUNCTION edition_on_shelf(p_edition uuid) IS 'False only when the latest successful scan of a folder that saw files missed every book file of this edition.';

CREATE FUNCTION edition_on_shelf(reader uuid, edition uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    WITH me AS (
        SELECT editions.id, editions.library_id, editions.edition_marker,
               editions.created_at, editions.part_index, ew.work_id,
               (EXISTS (SELECT 1 FROM reading_positions rp
                         WHERE rp.user_id = reader AND rp.edition_id = editions.id)
                OR EXISTS (SELECT 1 FROM finished_records f
                            WHERE f.user_id = reader AND f.edition_id = editions.id)) AS begun
        FROM editions
        JOIN edition_works ew ON ew.edition_id = editions.id AND ew.ordinal = 0
        WHERE editions.id = edition
    )
    SELECT NOT EXISTS (
        SELECT 1
        FROM me
        JOIN edition_works ow ON ow.work_id = me.work_id AND ow.ordinal = 0
                             AND ow.edition_id <> me.id
        JOIN editions other ON other.id = ow.edition_id AND other.library_id = me.library_id
        WHERE me.part_index IS NULL
          AND other.part_index IS NULL
          AND NOT EXISTS (SELECT 1 FROM edition_works x WHERE x.edition_id = me.id AND x.ordinal > 0)
          AND NOT EXISTS (SELECT 1 FROM edition_works x WHERE x.edition_id = other.id AND x.ordinal > 0)
          AND user_reads_language(reader, other.language)
          AND ROW(NOT (EXISTS (SELECT 1 FROM reading_positions rp
                                WHERE rp.user_id = reader AND rp.edition_id = other.id)
                       OR EXISTS (SELECT 1 FROM finished_records f
                                   WHERE f.user_id = reader AND f.edition_id = other.id)),
                  COALESCE(other.edition_marker, '') <> '', other.created_at, other.id)
            < ROW(NOT me.begun, COALESCE(me.edition_marker, '') <> '', me.created_at, me.id)
    )
$$;

CREATE FUNCTION edition_reading_state(reader uuid, edition uuid) RETURNS text
    LANGUAGE sql STABLE
    AS $$
    SELECT CASE
        WHEN EXISTS (SELECT 1 FROM reading_dnf
                     WHERE reading_dnf.user_id = reader AND reading_dnf.edition_id = edition)
            THEN 'gave_up'
        WHEN EXISTS (SELECT 1 FROM reading_positions
                     WHERE reading_positions.user_id = reader
                       AND reading_positions.edition_id = edition
                       AND reading_positions.progress_pct > 0
                       AND reading_positions.progress_pct < 100
                       AND NOT EXISTS (SELECT 1 FROM finished_records
                                       WHERE finished_records.user_id = reader
                                         AND finished_records.edition_id = edition
                                         AND finished_records.finished_at > reading_positions.updated_at))
            THEN 'in_progress'
        WHEN EXISTS (SELECT 1 FROM finished_records
                     WHERE finished_records.user_id = reader AND finished_records.edition_id = edition)
            THEN 'finished'
        ELSE 'unread'
    END
$$;

CREATE FUNCTION field_write_allowed(kind text, id uuid, field text, src_kind text, src_ref text) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT NOT EXISTS (
        SELECT 1 FROM field_provenance
        WHERE field_provenance.entity_kind = kind
          AND field_provenance.entity_id = id
          AND field_provenance.field_name = field
          AND (field_provenance.locked
               OR source_rank(field, field_provenance.source_kind, field_provenance.source_ref)
                  < source_rank(field, src_kind, src_ref))
    )
$$;

CREATE FUNCTION record_title_key(title text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT regexp_replace(
               regexp_replace(lower(btrim(split_part(title, ':', 1))), '^(the|a|an)\s+', ''),
               '[^[:alnum:]]+', '', 'g')
$$;

CREATE FUNCTION requeue_edition_for_filing() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE editions SET catalogue_changed_at = now() WHERE id = NEW.edition_id;
    RETURN NULL;
END $$;

CREATE FUNCTION requeue_work_editions_for_filing() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    changed uuid;
BEGIN
    -- Two statements rather than one CASE: PL/pgSQL resolves NEW's fields
    -- against the row type, and field_provenance has no `id` a works row would
    -- recognise as entity_id, so naming both in one expression fails.
    IF TG_TABLE_NAME = 'works' THEN
        changed := NEW.id;
    ELSE
        changed := NEW.entity_id;
    END IF;
    UPDATE editions SET catalogue_changed_at = now()
    WHERE id IN (SELECT edition_id FROM edition_works WHERE work_id = changed);
    RETURN NULL;
END $$;

CREATE FUNCTION source_rank(field text, kind text, ref text) RETURNS integer
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT field_priorities.rank FROM field_priorities
        WHERE field_priorities.field_name = field
          AND field_priorities.source_kind = kind
          AND field_priorities.source_ref IN (COALESCE(ref, ''), '')
        -- An exact source_ref beats the kind's catch-all row.
        ORDER BY field_priorities.source_ref = '' LIMIT 1
    ), 1000)
$$;

CREATE FUNCTION user_owned_works(reader uuid) RETURNS TABLE(work_id uuid)
    LANGUAGE sql STABLE
    AS $$
    SELECT edition_works.work_id
      FROM library_access
      JOIN editions ON editions.library_id = library_access.library_id
      JOIN edition_works ON edition_works.edition_id = editions.id
     WHERE library_access.user_id = reader
$$;

CREATE FUNCTION user_owns_work(reader uuid, work uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (SELECT 1 FROM user_owned_works(reader) o WHERE o.work_id = work)
$$;

CREATE FUNCTION user_reads_language(reader uuid, lang text) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    -- EXISTS rather than `lang = ANY((SELECT languages ...))`: Postgres reads
    -- ANY over a subquery as "any ROW equals", and compares text to text[].
    SELECT lang IS NULL OR lang = ''
        OR EXISTS (SELECT 1 FROM users
                   WHERE users.id = reader AND lang = ANY(users.languages))
$$;

CREATE FUNCTION withdraw_alerts_of_deleted() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE metadata_alerts
    SET resolved_at = now(), resolution = 'withdrawn'
    WHERE entity_kind = TG_ARGV[0]
      AND entity_id = OLD.id
      AND resolved_at IS NULL;
    RETURN OLD;
END;
$$;

CREATE FUNCTION work_author_ids(work uuid) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT array_agg(people.id::text ORDER BY work_contributors.ordinal, people.sort_name, people.id)
          FROM work_contributors
          JOIN people ON people.id = work_contributors.person_id
         WHERE work_contributors.work_id = work
           AND work_contributors.role IN ('author', 'co_author')
    ), '{}')
$$;

CREATE FUNCTION work_author_names(work uuid) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT array_agg(people.name ORDER BY work_contributors.ordinal, people.sort_name, people.id)
          FROM work_contributors
          JOIN people ON people.id = work_contributors.person_id
         WHERE work_contributors.work_id = work
           AND work_contributors.role IN ('author', 'co_author')
    ), '{}')
$$;

CREATE FUNCTION work_holds_whole_book(work uuid) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT NOT EXISTS (
        SELECT 1 FROM edition_works
        WHERE edition_works.work_id = work
          AND NOT edition_holds_whole_book(edition_works.edition_id)
    )
$$;

CREATE FUNCTION work_records_by_identifier(work uuid, provider text) RETURNS text[]
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE(array_agg(DISTINCT found.record_id ORDER BY found.record_id), '{}')
    FROM (
        SELECT bibliography_books.external_id AS record_id
        FROM edition_works
        JOIN edition_identifiers ON edition_identifiers.edition_id = edition_works.edition_id
        JOIN bibliography_books ON bibliography_books.provider_code = provider
                               AND bibliography_books.identifiers @> ARRAY[edition_identifiers.value]
        WHERE edition_works.work_id = work
          AND edition_identifiers.scheme IN ('isbn13', 'isbn10', 'asin', 'audible_asin')
        UNION
        SELECT linked.value
        FROM edition_works
        JOIN edition_identifiers ON edition_identifiers.edition_id = edition_works.edition_id
        JOIN work_identifiers AS held
          ON held.value = edition_identifiers.value
         AND held.scheme = CASE edition_identifiers.scheme WHEN 'audible_asin' THEN 'asin'
                                                           ELSE edition_identifiers.scheme END
        JOIN work_identifiers AS linked ON linked.work_id = held.work_id AND linked.scheme = provider
        WHERE edition_works.work_id = work
          AND edition_identifiers.scheme IN ('isbn13', 'isbn10', 'asin', 'audible_asin')
          AND held.work_id <> work
    ) AS found
$$;

CREATE FUNCTION work_series_name(work uuid) RETURNS text
    LANGUAGE sql STABLE
    AS $$
    SELECT COALESCE((
        SELECT series.name FROM work_series
          JOIN series ON series.id = work_series.series_id
         WHERE work_series.work_id = work
         ORDER BY series.name LIMIT 1
    ), '')
$$;

CREATE TABLE api_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    name text NOT NULL,
    token_hash bytea NOT NULL,
    scope text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone,
    expires_at timestamp with time zone,
    revoked_at timestamp with time zone,
    CONSTRAINT api_tokens_scope_check CHECK ((scope = ANY (ARRAY['read'::text, 'full'::text])))
);

CREATE TABLE assets (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    content_hash text NOT NULL,
    media_type text NOT NULL,
    byte_size bigint NOT NULL,
    width integer,
    height integer,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT assets_byte_size_check CHECK ((byte_size > 0)),
    CONSTRAINT assets_content_hash_check CHECK ((content_hash ~ '^[0-9a-f]{64}$'::text)),
    CONSTRAINT assets_height_check CHECK (((height IS NULL) OR (height > 0))),
    CONSTRAINT assets_media_type_check CHECK ((media_type = ANY (ARRAY['image/jpeg'::text, 'image/png'::text, 'image/webp'::text, 'image/gif'::text]))),
    CONSTRAINT assets_width_check CHECK (((width IS NULL) OR (width > 0)))
);

CREATE TABLE bibliography_books (
    provider_code text NOT NULL,
    external_id text NOT NULL,
    person_id uuid NOT NULL,
    title text NOT NULL,
    readers integer DEFAULT 0 NOT NULL,
    identifiers text[] DEFAULT '{}'::text[] NOT NULL
);

CREATE TABLE book_groupings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    edition_id uuid NOT NULL,
    status text NOT NULL,
    confidence numeric,
    signals jsonb DEFAULT '{}'::jsonb NOT NULL,
    decided_at timestamp with time zone DEFAULT now() NOT NULL,
    decided_by text NOT NULL,
    CONSTRAINT book_groupings_decided_by_check CHECK ((decided_by = ANY (ARRAY['auto'::text, 'human'::text]))),
    CONSTRAINT book_groupings_status_check CHECK ((status = ANY (ARRAY['confirmed'::text, 'needs_review'::text, 'quarantined'::text])))
);

CREATE TABLE bookmarks (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    position_kind text NOT NULL,
    position_value text NOT NULL,
    label text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    fraction double precision,
    excerpt text,
    automatic boolean DEFAULT false NOT NULL,
    CONSTRAINT bookmarks_fraction_check CHECK (((fraction >= (0)::double precision) AND (fraction <= (1)::double precision))),
    CONSTRAINT bookmarks_position_kind_check CHECK ((position_kind = ANY (ARRAY['seconds'::text, 'cfi'::text, 'page'::text])))
);

CREATE TABLE catalogue_facts (
    work_id uuid NOT NULL,
    provider_code text NOT NULL,
    readers integer DEFAULT 0 NOT NULL,
    compilation boolean DEFAULT false NOT NULL,
    author_credit boolean DEFAULT false NOT NULL,
    split boolean DEFAULT false NOT NULL,
    languages text[] DEFAULT '{}'::text[] NOT NULL,
    fetched_at timestamp with time zone DEFAULT now() NOT NULL,
    applied_at timestamp with time zone,
    has_audio boolean DEFAULT false NOT NULL,
    has_ebook boolean DEFAULT false NOT NULL,
    has_physical boolean DEFAULT false NOT NULL,
    audio_seconds integer,
    pages integer,
    partial boolean DEFAULT false NOT NULL,
    rating numeric,
    ratings_count integer DEFAULT 0 NOT NULL,
    cover_url text DEFAULT ''::text NOT NULL,
    cover_asset_id uuid,
    cover_checked_at timestamp with time zone,
    CONSTRAINT catalogue_facts_audio_seconds_check CHECK (((audio_seconds IS NULL) OR (audio_seconds > 0))),
    CONSTRAINT catalogue_facts_pages_check CHECK (((pages IS NULL) OR (pages > 0)))
);

CREATE TABLE chapters (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    edition_id uuid NOT NULL,
    ordinal integer NOT NULL,
    title text NOT NULL,
    start_seconds numeric NOT NULL,
    end_seconds numeric
);

CREATE TABLE contributor_roles (
    code text NOT NULL,
    label text NOT NULL,
    applies_to text NOT NULL,
    CONSTRAINT contributor_roles_applies_to_check CHECK ((applies_to = ANY (ARRAY['work'::text, 'edition'::text])))
);

CREATE TABLE data_flags (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    library_id uuid NOT NULL,
    entity_kind text NOT NULL,
    entity_id uuid NOT NULL,
    field_name text DEFAULT ''::text NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    raised_by_user_id uuid,
    raised_at timestamp with time zone DEFAULT now() NOT NULL,
    cleared_at timestamp with time zone,
    cleared_by_user_id uuid,
    CONSTRAINT data_flags_cleared_pairs CHECK ((((cleared_at IS NULL) AND (cleared_by_user_id IS NULL)) OR (cleared_at IS NOT NULL))),
    CONSTRAINT data_flags_entity_kind_check CHECK ((entity_kind = ANY (ARRAY['work'::text, 'edition'::text, 'person'::text, 'series'::text])))
);

CREATE TABLE edition_contributors (
    edition_id uuid NOT NULL,
    person_id uuid NOT NULL,
    role text NOT NULL,
    ordinal integer DEFAULT 0 NOT NULL
);

CREATE TABLE edition_identifiers (
    edition_id uuid NOT NULL,
    scheme text NOT NULL,
    value text NOT NULL
);

CREATE TABLE edition_works (
    edition_id uuid NOT NULL,
    work_id uuid NOT NULL,
    ordinal integer DEFAULT 0 NOT NULL,
    start_kind text,
    start_value text,
    CONSTRAINT edition_works_start_kind_check CHECK ((start_kind = ANY (ARRAY['seconds'::text, 'cfi'::text, 'page'::text]))),
    CONSTRAINT edition_works_start_pair CHECK (((start_kind IS NULL) = (start_value IS NULL)))
);

CREATE TABLE editions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    library_id uuid NOT NULL,
    format text NOT NULL,
    publisher text,
    release_date date,
    language text,
    abridged boolean DEFAULT false NOT NULL,
    runtime_seconds integer,
    page_count integer,
    word_count integer,
    cover_asset_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    title text,
    sort_title text,
    edition_marker text,
    part_index integer,
    part_count integer,
    auto_filed_at timestamp with time zone,
    catalogue_changed_at timestamp with time zone,
    auto_filing_tried_at timestamp with time zone,
    keep_location boolean DEFAULT false NOT NULL,
    CONSTRAINT editions_format_check CHECK ((format = ANY (ARRAY['audiobook'::text, 'ebook'::text]))),
    CONSTRAINT editions_part_pair CHECK ((((part_index IS NULL) AND (part_count IS NULL)) OR ((part_index >= 1) AND (part_count >= 1) AND (part_index <= part_count))))
);

CREATE TABLE email_deliveries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    to_address text NOT NULL,
    kind text NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT email_deliveries_completed_pairs CHECK (((status = 'pending'::text) = (completed_at IS NULL))),
    CONSTRAINT email_deliveries_kind_check CHECK ((kind = ANY (ARRAY['invite'::text, 'test'::text]))),
    CONSTRAINT email_deliveries_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'sent'::text, 'failed'::text])))
);

CREATE TABLE field_candidates (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    entity_kind text NOT NULL,
    entity_id uuid NOT NULL,
    field_name text NOT NULL,
    source_kind text NOT NULL,
    source_ref text DEFAULT ''::text NOT NULL,
    value text,
    seen_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT field_candidates_entity_kind_check CHECK ((entity_kind = ANY (ARRAY['work'::text, 'edition'::text, 'person'::text, 'series'::text]))),
    CONSTRAINT field_candidates_source_kind_check CHECK ((source_kind = ANY (ARRAY['human'::text, 'filetag'::text, 'provider'::text, 'derived'::text])))
);

CREATE TABLE field_priorities (
    field_name text NOT NULL,
    source_ref text NOT NULL,
    rank integer NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    source_kind text NOT NULL,
    CONSTRAINT field_priorities_source_kind_check CHECK ((source_kind = ANY (ARRAY['human'::text, 'filetag'::text, 'provider'::text, 'derived'::text])))
);

COMMENT ON COLUMN field_priorities.source_ref IS 'Provider code when source_kind = ''provider''; '''' meaning "any" otherwise.';

CREATE TABLE field_provenance (
    entity_kind text NOT NULL,
    entity_id uuid NOT NULL,
    field_name text NOT NULL,
    source_kind text NOT NULL,
    source_ref text,
    locked boolean DEFAULT false NOT NULL,
    set_at timestamp with time zone DEFAULT now() NOT NULL,
    set_by_user_id uuid,
    CONSTRAINT field_provenance_entity_kind_check CHECK ((entity_kind = ANY (ARRAY['work'::text, 'edition'::text, 'person'::text, 'series'::text]))),
    CONSTRAINT field_provenance_source_kind_check CHECK ((source_kind = ANY (ARRAY['human'::text, 'filetag'::text, 'provider'::text, 'derived'::text])))
);

CREATE TABLE file_fingerprints (
    media_file_id uuid NOT NULL,
    kind text NOT NULL,
    value text NOT NULL
);

CREATE TABLE filing_moves (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    edition_id uuid,
    work_id uuid,
    title text DEFAULT ''::text NOT NULL,
    author text DEFAULT ''::text NOT NULL,
    from_dir text NOT NULL,
    to_dir text NOT NULL,
    renamed integer DEFAULT 0 NOT NULL,
    gathered integer DEFAULT 0 NOT NULL,
    occasion text NOT NULL,
    filed_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT filing_moves_gathered_check CHECK ((gathered >= 0)),
    CONSTRAINT filing_moves_occasion_check CHECK ((occasion = ANY (ARRAY['arrival'::text, 'corrected'::text, 'shelf'::text, 'book'::text]))),
    CONSTRAINT filing_moves_renamed_check CHECK ((renamed >= 0))
);

CREATE TABLE fingerprint_kinds (
    code text NOT NULL,
    label text NOT NULL
);

CREATE TABLE finished_records (
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    finished_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE grouping_members (
    grouping_id uuid NOT NULL,
    media_file_id uuid NOT NULL,
    ordinal integer NOT NULL,
    role text DEFAULT 'content'::text NOT NULL,
    CONSTRAINT grouping_members_role_check CHECK ((role = ANY (ARRAY['content'::text, 'bonus'::text, 'sample'::text, 'companion'::text, 'duplicate'::text, 'alternate_format'::text, 'unplayable'::text, 'misfiled'::text])))
);

CREATE TABLE grouping_reconciliations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    left_id uuid NOT NULL,
    right_id uuid NOT NULL,
    proposed text NOT NULL,
    confidence numeric,
    evidence jsonb DEFAULT '{}'::jsonb NOT NULL,
    resolved_as text,
    resolved_by text,
    resolved_at timestamp with time zone,
    resolved_by_user_id uuid,
    raised_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT grouping_reconciliations_ordered CHECK ((left_id < right_id)),
    CONSTRAINT grouping_reconciliations_proposed_check CHECK ((proposed = ANY (ARRAY['same'::text, 'variant'::text, 'part_of'::text, 'distinct'::text]))),
    CONSTRAINT grouping_reconciliations_resolution_complete CHECK ((((resolved_at IS NULL) AND (resolved_as IS NULL) AND (resolved_by IS NULL)) OR ((resolved_at IS NOT NULL) AND (resolved_as IS NOT NULL) AND (resolved_by IS NOT NULL)))),
    CONSTRAINT grouping_reconciliations_resolved_as_check CHECK ((resolved_as = ANY (ARRAY['same'::text, 'variant'::text, 'part_of'::text, 'distinct'::text]))),
    CONSTRAINT grouping_reconciliations_resolved_by_check CHECK ((resolved_by = ANY (ARRAY['auto'::text, 'human'::text])))
);

CREATE TABLE hardcover_accounts (
    user_id uuid NOT NULL,
    method text NOT NULL,
    access_token text NOT NULL,
    refresh_token text DEFAULT ''::text NOT NULL,
    expires_at timestamp with time zone,
    hc_user_id integer NOT NULL,
    hc_username text DEFAULT ''::text NOT NULL,
    state text DEFAULT 'ok'::text NOT NULL,
    problem text DEFAULT ''::text NOT NULL,
    linked_at timestamp with time zone DEFAULT now() NOT NULL,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    sync_status boolean DEFAULT true NOT NULL,
    pull_shelves boolean DEFAULT false NOT NULL,
    pulled_at timestamp with time zone,
    pull_result text DEFAULT ''::text NOT NULL,
    pulled_books integer DEFAULT 0 NOT NULL,
    pull_due_at timestamp with time zone,
    scope text DEFAULT ''::text NOT NULL,
    CONSTRAINT hardcover_accounts_access_token_check CHECK ((access_token <> ''::text)),
    CONSTRAINT hardcover_accounts_method_check CHECK ((method = ANY (ARRAY['token'::text, 'device'::text]))),
    CONSTRAINT hardcover_accounts_state_check CHECK ((state = ANY (ARRAY['ok'::text, 'relink'::text])))
);

CREATE TABLE hardcover_device_grants (
    user_id uuid NOT NULL,
    device_code text NOT NULL,
    user_code text NOT NULL,
    verification_uri text NOT NULL,
    verification_uri_complete text DEFAULT ''::text NOT NULL,
    interval_seconds integer DEFAULT 5 NOT NULL,
    next_poll_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE hardcover_links (
    edition_id uuid NOT NULL,
    state text NOT NULL,
    book_id integer,
    edition_hc_id integer,
    how text DEFAULT ''::text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    chosen_by uuid,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT hardcover_links_linked_has_book CHECK (((state <> 'linked'::text) OR (book_id IS NOT NULL))),
    CONSTRAINT hardcover_links_state_check CHECK ((state = ANY (ARRAY['linked'::text, 'unmatched'::text, 'ambiguous'::text])))
);

CREATE TABLE hardcover_outbox (
    id bigint NOT NULL,
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    status_id integer NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    queued_at timestamp with time zone DEFAULT now() NOT NULL,
    next_at timestamp with time zone DEFAULT now() NOT NULL,
    done_at timestamp with time zone,
    hc_user_book_id integer,
    result text DEFAULT ''::text NOT NULL,
    CONSTRAINT hardcover_outbox_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'sent'::text, 'unchanged'::text, 'skipped'::text, 'failed'::text]))),
    CONSTRAINT hardcover_outbox_status_id_check CHECK ((status_id = ANY (ARRAY[2, 3, 5])))
);

CREATE SEQUENCE hardcover_outbox_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE hardcover_outbox_id_seq OWNED BY hardcover_outbox.id;

CREATE TABLE hardcover_progress (
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    due_at timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    sent_seconds integer,
    sent_pages integer,
    sent_at timestamp with time zone,
    hc_read_id integer,
    result text DEFAULT ''::text NOT NULL
);

CREATE TABLE hardcover_shelf (
    user_id uuid NOT NULL,
    hc_book_id integer NOT NULL,
    hc_edition_id integer,
    hc_user_book_id integer NOT NULL,
    status_id integer NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    pulled_at timestamp with time zone NOT NULL,
    rating numeric(2,1),
    CONSTRAINT hardcover_shelf_status_id_check CHECK ((status_id = ANY (ARRAY[1, 2, 3, 4, 5])))
);

CREATE TABLE hardcover_sync_skips (
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL
);

CREATE TABLE highlights (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    value text NOT NULL,
    excerpt text,
    note text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    kind text DEFAULT 'cfi'::text NOT NULL,
    color text DEFAULT 'yellow'::text NOT NULL,
    shared boolean DEFAULT false NOT NULL,
    fraction double precision,
    section text,
    CONSTRAINT highlights_color_check CHECK ((color = ANY (ARRAY['yellow'::text, 'green'::text, 'blue'::text, 'pink'::text]))),
    CONSTRAINT highlights_fraction_check CHECK (((fraction >= (0)::double precision) AND (fraction <= (1)::double precision))),
    CONSTRAINT highlights_kind_check CHECK ((kind = ANY (ARRAY['cfi'::text, 'page'::text])))
);

CREATE TABLE identifier_schemes (
    code text NOT NULL,
    label text NOT NULL,
    enabled boolean DEFAULT true NOT NULL
);

CREATE TABLE identifier_verdicts (
    edition_id uuid NOT NULL,
    scheme text NOT NULL,
    value text NOT NULL,
    verdict text NOT NULL,
    hardcover_book integer,
    decided_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT identifier_verdicts_verdict_check CHECK ((verdict = ANY (ARRAY['another_book'::text, 'no_book_here'::text, 'same_book'::text])))
);

CREATE TABLE invites (
    token_hash bytea NOT NULL,
    created_by_user_id uuid,
    email text DEFAULT ''::text NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone,
    used_by_user_id uuid,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    CONSTRAINT invites_use_complete CHECK (((used_at IS NULL) = (used_by_user_id IS NULL)))
);

CREATE TABLE libraries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    format text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT libraries_format_check CHECK ((format = ANY (ARRAY['audiobook'::text, 'ebook'::text])))
);

CREATE TABLE library_access (
    user_id uuid NOT NULL,
    library_id uuid NOT NULL,
    can_manage boolean DEFAULT false NOT NULL,
    granted_at timestamp with time zone DEFAULT now() NOT NULL,
    granted_by_user_id uuid
);

CREATE TABLE media_file_paths (
    media_file_id uuid NOT NULL,
    root_folder_id uuid NOT NULL,
    path text NOT NULL,
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE media_files (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    content_hash text NOT NULL,
    current_path text NOT NULL,
    root_folder_id uuid NOT NULL,
    size_bytes bigint NOT NULL,
    mtime timestamp with time zone,
    container text,
    codec text,
    duration_seconds numeric,
    bitrate integer,
    channels integer,
    sample_rate integer,
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE metadata_alerts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    library_id uuid NOT NULL,
    entity_kind text NOT NULL,
    entity_id uuid NOT NULL,
    field_name text NOT NULL,
    kind text NOT NULL,
    severity text NOT NULL,
    detail jsonb DEFAULT '{}'::jsonb NOT NULL,
    raised_at timestamp with time zone DEFAULT now() NOT NULL,
    resolved_at timestamp with time zone,
    resolved_by_user_id uuid,
    resolution text,
    CONSTRAINT metadata_alerts_entity_kind_check CHECK ((entity_kind = ANY (ARRAY['work'::text, 'edition'::text, 'person'::text, 'series'::text]))),
    CONSTRAINT metadata_alerts_resolution_check CHECK ((resolution = ANY (ARRAY['accepted'::text, 'dismissed'::text, 'edited'::text, 'withdrawn'::text]))),
    CONSTRAINT metadata_alerts_severity_check CHECK ((severity = ANY (ARRAY['info'::text, 'warning'::text, 'critical'::text])))
);

CREATE TABLE people (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    sort_name text NOT NULL,
    bio text,
    image_asset_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    bibliography_checked_at timestamp with time zone,
    portrait_checked_at timestamp with time zone
);

CREATE TABLE person_aliases (
    person_id uuid NOT NULL,
    name text NOT NULL,
    sort_name text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE person_folds (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    kept_person_id uuid NOT NULL,
    retired_name text NOT NULL,
    retired_sort_name text NOT NULL,
    claimed_by text NOT NULL,
    claimed_name text NOT NULL,
    snapshot jsonb NOT NULL,
    folded_at timestamp with time zone DEFAULT now() NOT NULL,
    undone_at timestamp with time zone,
    restored_person_id uuid
);

CREATE TABLE person_identifiers (
    person_id uuid NOT NULL,
    scheme text NOT NULL,
    value text NOT NULL
);

CREATE TABLE provider_cache (
    provider_code text NOT NULL,
    endpoint text NOT NULL,
    cache_key text NOT NULL,
    payload jsonb,
    fetched_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL
);

CREATE TABLE provider_calls (
    provider_code text NOT NULL,
    day date NOT NULL,
    endpoint text NOT NULL,
    calls integer DEFAULT 0 NOT NULL,
    refused integer DEFAULT 0 NOT NULL
);

CREATE TABLE provider_covers (
    provider_code text NOT NULL,
    external_id text NOT NULL,
    cover_url text DEFAULT ''::text NOT NULL,
    asset_id uuid,
    checked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE provider_records (
    provider_code text NOT NULL,
    kind text NOT NULL,
    external_id text NOT NULL,
    payload jsonb NOT NULL,
    fetched_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT provider_records_kind_check CHECK ((kind = ANY (ARRAY['author'::text, 'book'::text])))
);

CREATE TABLE providers (
    code text NOT NULL,
    label text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    base_url text DEFAULT ''::text NOT NULL,
    api_key text DEFAULT ''::text NOT NULL,
    requires_api_key boolean DEFAULT false NOT NULL,
    rate_limit_per_min integer DEFAULT 60 NOT NULL,
    timeout_ms integer DEFAULT 10000 NOT NULL,
    ttl_days integer DEFAULT 30 NOT NULL,
    negative_ttl_hours integer DEFAULT 24 NOT NULL,
    daily_reserve integer DEFAULT 0 NOT NULL,
    daily_remaining integer,
    daily_resets_at timestamp with time zone,
    held_until timestamp with time zone,
    CONSTRAINT providers_daily_reserve_nonnegative CHECK ((daily_reserve >= 0)),
    CONSTRAINT providers_limits_positive CHECK (((rate_limit_per_min > 0) AND (timeout_ms > 0) AND (ttl_days > 0) AND (negative_ttl_hours > 0)))
);

CREATE TABLE reading_dnf (
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    marked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE reading_positions (
    user_id uuid NOT NULL,
    edition_id uuid NOT NULL,
    position_kind text NOT NULL,
    position_value text NOT NULL,
    progress_pct numeric DEFAULT 0 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by_device_id text,
    position_label text,
    CONSTRAINT reading_positions_position_kind_check CHECK ((position_kind = ANY (ARRAY['seconds'::text, 'cfi'::text, 'page'::text])))
);

CREATE TABLE reading_set_aside (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    work_id uuid,
    title text NOT NULL,
    sort_title text NOT NULL,
    author_sort text DEFAULT ''::text NOT NULL,
    format text NOT NULL,
    identifiers text[] DEFAULT '{}'::text[] NOT NULL,
    reading jsonb NOT NULL,
    set_aside_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT reading_set_aside_format_check CHECK ((format = ANY (ARRAY['audiobook'::text, 'ebook'::text])))
);

CREATE TABLE record_aliases (
    provider text NOT NULL,
    record_id text NOT NULL,
    same_as text NOT NULL,
    aliased_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT record_aliases_check CHECK ((record_id <> same_as))
);

CREATE TABLE record_refusals (
    edition_id uuid NOT NULL,
    provider text NOT NULL,
    record_id text NOT NULL,
    refused_by uuid,
    refused_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE root_folders (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    library_id uuid,
    path text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    kind text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    drained_at timestamp with time zone,
    rescan_requested_at timestamp with time zone,
    rescan_mode text,
    CONSTRAINT root_folders_drained_only_migration CHECK (((drained_at IS NULL) OR (kind = 'migration_source'::text))),
    CONSTRAINT root_folders_kind_check CHECK ((kind = ANY (ARRAY['library'::text, 'migration_source'::text]))),
    CONSTRAINT root_folders_library_required CHECK ((library_id IS NOT NULL)),
    CONSTRAINT root_folders_rescan_mode_check CHECK ((rescan_mode = ANY (ARRAY['incremental'::text, 'full'::text])))
);

CREATE TABLE scan_targets (
    root_folder_id uuid NOT NULL,
    path text NOT NULL,
    requested_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE scans (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    root_folder_id uuid NOT NULL,
    library_id uuid NOT NULL,
    state text DEFAULT 'running'::text NOT NULL,
    directories integer DEFAULT 0 NOT NULL,
    confirmed integer DEFAULT 0 NOT NULL,
    needs_review integer DEFAULT 0 NOT NULL,
    skipped integer DEFAULT 0 NOT NULL,
    proposals integer DEFAULT 0 NOT NULL,
    errors jsonb DEFAULT '[]'::jsonb NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    requested_by_user_id uuid,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    files_seen integer DEFAULT 0 NOT NULL,
    heartbeat_at timestamp with time zone DEFAULT now() NOT NULL,
    mode text DEFAULT 'incremental'::text NOT NULL,
    vanished integer DEFAULT 0 NOT NULL,
    rederived integer DEFAULT 0 NOT NULL,
    held_by_human integer DEFAULT 0 NOT NULL,
    tidied integer DEFAULT 0 NOT NULL,
    reclaimed bigint DEFAULT 0 NOT NULL,
    paths text[],
    CONSTRAINT scans_finished_pairs CHECK (((state = 'running'::text) = (finished_at IS NULL))),
    CONSTRAINT scans_mode_check CHECK ((mode = ANY (ARRAY['incremental'::text, 'full'::text]))),
    CONSTRAINT scans_state_check CHECK ((state = ANY (ARRAY['running'::text, 'succeeded'::text, 'failed'::text, 'cancelled'::text]))),
    CONSTRAINT scans_tidy_counts_sane CHECK (((tidied >= 0) AND (reclaimed >= 0)))
);

CREATE TABLE series (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    sort_name text NOT NULL,
    description text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE series_slots (
    series_id uuid NOT NULL,
    "position" text NOT NULL,
    position_sort numeric NOT NULL,
    provider_code text NOT NULL,
    external_id text NOT NULL,
    title text NOT NULL,
    cover_url text DEFAULT ''::text NOT NULL
);

CREATE TABLE sessions (
    token_hash bytea NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    user_agent text DEFAULT ''::text NOT NULL,
    ip text DEFAULT ''::text NOT NULL,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    last_ip text DEFAULT ''::text NOT NULL
);

CREATE TABLE settings (
    key text NOT NULL,
    value text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by_user_id uuid
);

CREATE TABLE sign_in_failures (
    address text NOT NULL,
    failures integer NOT NULL,
    window_started_at timestamp with time zone NOT NULL,
    last_failed_at timestamp with time zone NOT NULL,
    usernames text[] DEFAULT '{}'::text[] NOT NULL,
    unknown_names integer DEFAULT 0 NOT NULL,
    blocked_at timestamp with time zone,
    blocked_until timestamp with time zone,
    CONSTRAINT sign_in_failures_failures_check CHECK ((failures >= 0)),
    CONSTRAINT sign_in_failures_unknown_names_check CHECK ((unknown_names >= 0))
);

CREATE TABLE signing_keys (
    name text NOT NULL,
    secret bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT signing_keys_secret_check CHECK ((octet_length(secret) >= 32))
);

CREATE TABLE subjects (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    label text NOT NULL,
    sort_label text NOT NULL,
    kind text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT subjects_kind_check CHECK ((kind = ANY (ARRAY['genre'::text, 'tag'::text])))
);

CREATE TABLE users (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    username text NOT NULL,
    display_name text NOT NULL,
    password_hash text NOT NULL,
    is_admin boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    languages text[] DEFAULT '{en}'::text[] NOT NULL,
    reader_settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT users_languages_check CHECK (((cardinality(languages) > 0) AND (array_to_string(languages, ','::text) ~ '^[a-z]{2}(,[a-z]{2})*$'::text)))
);

CREATE TABLE work_contributors (
    work_id uuid NOT NULL,
    person_id uuid NOT NULL,
    role text NOT NULL,
    ordinal integer DEFAULT 0 NOT NULL
);

CREATE TABLE work_identifiers (
    work_id uuid NOT NULL,
    scheme text NOT NULL,
    value text NOT NULL
);

CREATE TABLE work_ratings (
    user_id uuid NOT NULL,
    work_id uuid NOT NULL,
    rating numeric(2,1),
    edition_id uuid,
    rated_at timestamp with time zone DEFAULT now() NOT NULL,
    hc_due_at timestamp with time zone,
    hc_attempts integer DEFAULT 0 NOT NULL,
    hc_result text DEFAULT ''::text NOT NULL,
    hc_sent_at timestamp with time zone,
    hc_sent_rating numeric(2,1),
    review text DEFAULT ''::text NOT NULL,
    review_spoilers boolean DEFAULT false NOT NULL,
    hc_sent_review text,
    CONSTRAINT work_ratings_rating_check CHECK (((rating >= 0.5) AND (rating <= (5)::numeric) AND ((rating * (2)::numeric) = trunc((rating * (2)::numeric)))))
);

CREATE TABLE work_series (
    work_id uuid NOT NULL,
    series_id uuid NOT NULL,
    "position" text DEFAULT ''::text NOT NULL,
    position_sort numeric
);

CREATE TABLE work_subjects (
    work_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    source_kind text NOT NULL,
    CONSTRAINT work_subjects_source_kind_check CHECK ((source_kind = ANY (ARRAY['human'::text, 'filetag'::text, 'provider'::text, 'derived'::text])))
);

CREATE TABLE works (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    title text NOT NULL,
    sort_title text NOT NULL,
    subtitle text,
    description text,
    language text,
    original_publication_date date,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE ONLY hardcover_outbox ALTER COLUMN id SET DEFAULT nextval('hardcover_outbox_id_seq'::regclass);

ALTER TABLE ONLY api_tokens
    ADD CONSTRAINT api_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY api_tokens
    ADD CONSTRAINT api_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY assets
    ADD CONSTRAINT assets_content_hash_key UNIQUE (content_hash);

ALTER TABLE ONLY assets
    ADD CONSTRAINT assets_pkey PRIMARY KEY (id);

ALTER TABLE ONLY bibliography_books
    ADD CONSTRAINT bibliography_books_pkey PRIMARY KEY (provider_code, external_id, person_id);

ALTER TABLE ONLY book_groupings
    ADD CONSTRAINT book_groupings_edition_id_key UNIQUE (edition_id);

ALTER TABLE ONLY book_groupings
    ADD CONSTRAINT book_groupings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY bookmarks
    ADD CONSTRAINT bookmarks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY catalogue_facts
    ADD CONSTRAINT catalogue_facts_pkey PRIMARY KEY (work_id);

ALTER TABLE ONLY chapters
    ADD CONSTRAINT chapters_edition_id_ordinal_key UNIQUE (edition_id, ordinal);

ALTER TABLE ONLY chapters
    ADD CONSTRAINT chapters_pkey PRIMARY KEY (id);

ALTER TABLE ONLY contributor_roles
    ADD CONSTRAINT contributor_roles_pkey PRIMARY KEY (code);

ALTER TABLE ONLY data_flags
    ADD CONSTRAINT data_flags_pkey PRIMARY KEY (id);

ALTER TABLE ONLY edition_contributors
    ADD CONSTRAINT edition_contributors_pkey PRIMARY KEY (edition_id, person_id, role);

ALTER TABLE ONLY edition_identifiers
    ADD CONSTRAINT edition_identifiers_pkey PRIMARY KEY (edition_id, scheme, value);

ALTER TABLE ONLY edition_works
    ADD CONSTRAINT edition_works_pkey PRIMARY KEY (edition_id, work_id);

ALTER TABLE ONLY editions
    ADD CONSTRAINT editions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY email_deliveries
    ADD CONSTRAINT email_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY field_candidates
    ADD CONSTRAINT field_candidates_entity_kind_entity_id_field_name_source_re_key UNIQUE (entity_kind, entity_id, field_name, source_ref);

ALTER TABLE ONLY field_candidates
    ADD CONSTRAINT field_candidates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY field_priorities
    ADD CONSTRAINT field_priorities_pkey PRIMARY KEY (field_name, source_kind, source_ref);

ALTER TABLE ONLY field_provenance
    ADD CONSTRAINT field_provenance_pkey PRIMARY KEY (entity_kind, entity_id, field_name);

ALTER TABLE ONLY file_fingerprints
    ADD CONSTRAINT file_fingerprints_pkey PRIMARY KEY (media_file_id, kind);

ALTER TABLE ONLY filing_moves
    ADD CONSTRAINT filing_moves_pkey PRIMARY KEY (id);

ALTER TABLE ONLY fingerprint_kinds
    ADD CONSTRAINT fingerprint_kinds_pkey PRIMARY KEY (code);

ALTER TABLE ONLY finished_records
    ADD CONSTRAINT finished_records_pkey PRIMARY KEY (user_id, edition_id, finished_at);

ALTER TABLE ONLY grouping_members
    ADD CONSTRAINT grouping_members_pkey PRIMARY KEY (grouping_id, media_file_id);

ALTER TABLE ONLY grouping_reconciliations
    ADD CONSTRAINT grouping_reconciliations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY hardcover_accounts
    ADD CONSTRAINT hardcover_accounts_pkey PRIMARY KEY (user_id);

ALTER TABLE ONLY hardcover_device_grants
    ADD CONSTRAINT hardcover_device_grants_pkey PRIMARY KEY (user_id);

ALTER TABLE ONLY hardcover_links
    ADD CONSTRAINT hardcover_links_pkey PRIMARY KEY (edition_id);

ALTER TABLE ONLY hardcover_outbox
    ADD CONSTRAINT hardcover_outbox_pkey PRIMARY KEY (id);

ALTER TABLE ONLY hardcover_progress
    ADD CONSTRAINT hardcover_progress_pkey PRIMARY KEY (user_id, edition_id);

ALTER TABLE ONLY hardcover_shelf
    ADD CONSTRAINT hardcover_shelf_pkey PRIMARY KEY (user_id, hc_book_id);

ALTER TABLE ONLY hardcover_sync_skips
    ADD CONSTRAINT hardcover_sync_skips_pkey PRIMARY KEY (user_id, edition_id);

ALTER TABLE ONLY highlights
    ADD CONSTRAINT highlights_pkey PRIMARY KEY (id);

ALTER TABLE ONLY identifier_schemes
    ADD CONSTRAINT identifier_schemes_pkey PRIMARY KEY (code);

ALTER TABLE ONLY identifier_verdicts
    ADD CONSTRAINT identifier_verdicts_pkey PRIMARY KEY (edition_id, scheme, value);

ALTER TABLE ONLY invites
    ADD CONSTRAINT invites_pkey PRIMARY KEY (id);

ALTER TABLE ONLY invites
    ADD CONSTRAINT invites_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY libraries
    ADD CONSTRAINT libraries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY library_access
    ADD CONSTRAINT library_access_pkey PRIMARY KEY (user_id, library_id);

ALTER TABLE ONLY media_file_paths
    ADD CONSTRAINT media_file_paths_pkey PRIMARY KEY (media_file_id, path);

ALTER TABLE ONLY media_files
    ADD CONSTRAINT media_files_content_hash_key UNIQUE (content_hash);

ALTER TABLE ONLY media_files
    ADD CONSTRAINT media_files_pkey PRIMARY KEY (id);

ALTER TABLE ONLY metadata_alerts
    ADD CONSTRAINT metadata_alerts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY people
    ADD CONSTRAINT people_pkey PRIMARY KEY (id);

ALTER TABLE ONLY person_aliases
    ADD CONSTRAINT person_aliases_pkey PRIMARY KEY (person_id, sort_name);

ALTER TABLE ONLY person_folds
    ADD CONSTRAINT person_folds_pkey PRIMARY KEY (id);

ALTER TABLE ONLY person_identifiers
    ADD CONSTRAINT person_identifiers_pkey PRIMARY KEY (person_id, scheme, value);

ALTER TABLE ONLY provider_cache
    ADD CONSTRAINT provider_cache_pkey PRIMARY KEY (provider_code, endpoint, cache_key);

ALTER TABLE ONLY provider_calls
    ADD CONSTRAINT provider_calls_pkey PRIMARY KEY (provider_code, day, endpoint);

ALTER TABLE ONLY provider_covers
    ADD CONSTRAINT provider_covers_pkey PRIMARY KEY (provider_code, external_id);

ALTER TABLE ONLY provider_records
    ADD CONSTRAINT provider_records_pkey PRIMARY KEY (provider_code, kind, external_id);

ALTER TABLE ONLY providers
    ADD CONSTRAINT providers_pkey PRIMARY KEY (code);

ALTER TABLE ONLY reading_dnf
    ADD CONSTRAINT reading_dnf_pkey PRIMARY KEY (user_id, edition_id);

ALTER TABLE ONLY reading_positions
    ADD CONSTRAINT reading_positions_pkey PRIMARY KEY (user_id, edition_id);

ALTER TABLE ONLY reading_set_aside
    ADD CONSTRAINT reading_set_aside_pkey PRIMARY KEY (id);

ALTER TABLE ONLY record_aliases
    ADD CONSTRAINT record_aliases_pkey PRIMARY KEY (provider, record_id);

ALTER TABLE ONLY record_refusals
    ADD CONSTRAINT record_refusals_pkey PRIMARY KEY (edition_id, provider, record_id);

ALTER TABLE ONLY root_folders
    ADD CONSTRAINT root_folders_path_key UNIQUE (path);

ALTER TABLE ONLY root_folders
    ADD CONSTRAINT root_folders_pkey PRIMARY KEY (id);

ALTER TABLE ONLY scan_targets
    ADD CONSTRAINT scan_targets_pkey PRIMARY KEY (root_folder_id, path);

ALTER TABLE ONLY scans
    ADD CONSTRAINT scans_pkey PRIMARY KEY (id);

ALTER TABLE ONLY series
    ADD CONSTRAINT series_pkey PRIMARY KEY (id);

ALTER TABLE ONLY series_slots
    ADD CONSTRAINT series_slots_pkey PRIMARY KEY (series_id, position_sort);

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_id_key UNIQUE (id);

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (token_hash);

ALTER TABLE ONLY settings
    ADD CONSTRAINT settings_pkey PRIMARY KEY (key);

ALTER TABLE ONLY sign_in_failures
    ADD CONSTRAINT sign_in_failures_pkey PRIMARY KEY (address);

ALTER TABLE ONLY signing_keys
    ADD CONSTRAINT signing_keys_pkey PRIMARY KEY (name);

ALTER TABLE ONLY subjects
    ADD CONSTRAINT subjects_pkey PRIMARY KEY (id);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_username_key UNIQUE (username);

ALTER TABLE ONLY work_contributors
    ADD CONSTRAINT work_contributors_pkey PRIMARY KEY (work_id, person_id, role);

ALTER TABLE ONLY work_identifiers
    ADD CONSTRAINT work_identifiers_pkey PRIMARY KEY (work_id, scheme, value);

ALTER TABLE ONLY work_ratings
    ADD CONSTRAINT work_ratings_pkey PRIMARY KEY (user_id, work_id);

ALTER TABLE ONLY work_series
    ADD CONSTRAINT work_series_pkey PRIMARY KEY (work_id, series_id, "position");

ALTER TABLE ONLY work_subjects
    ADD CONSTRAINT work_subjects_pkey PRIMARY KEY (work_id, subject_id);

ALTER TABLE ONLY works
    ADD CONSTRAINT works_pkey PRIMARY KEY (id);

CREATE INDEX api_tokens_user ON api_tokens USING btree (user_id, created_at DESC);

CREATE INDEX bibliography_books_identifiers ON bibliography_books USING gin (identifiers);

CREATE INDEX bibliography_books_person ON bibliography_books USING btree (person_id, provider_code);

CREATE INDEX book_groupings_needs_attention ON book_groupings USING btree (status) WHERE (status <> 'confirmed'::text);

CREATE UNIQUE INDEX bookmarks_one_per_place ON bookmarks USING btree (user_id, edition_id, position_kind, position_value);

CREATE INDEX bookmarks_user_edition ON bookmarks USING btree (user_id, edition_id);

CREATE INDEX catalogue_facts_cover_asset ON catalogue_facts USING btree (cover_asset_id) WHERE (cover_asset_id IS NOT NULL);

CREATE UNIQUE INDEX data_flags_open ON data_flags USING btree (entity_kind, entity_id, field_name) WHERE (cleared_at IS NULL);

CREATE INDEX data_flags_open_by_library ON data_flags USING btree (library_id, raised_at DESC) WHERE (cleared_at IS NULL);

CREATE INDEX edition_contributors_person ON edition_contributors USING btree (person_id);

CREATE UNIQUE INDEX edition_identifiers_scheme_value ON edition_identifiers USING btree (scheme, value);

CREATE UNIQUE INDEX edition_works_primary ON edition_works USING btree (edition_id) WHERE (ordinal = 0);

CREATE INDEX edition_works_work ON edition_works USING btree (work_id);

CREATE INDEX editions_awaiting_auto_filing ON editions USING btree (id) WHERE (auto_filed_at IS NULL);

CREATE INDEX editions_catalogue_changed ON editions USING btree (id) WHERE (catalogue_changed_at IS NOT NULL);

CREATE INDEX editions_library ON editions USING btree (library_id);

CREATE INDEX email_deliveries_pending ON email_deliveries USING btree (created_at) WHERE (status = 'pending'::text);

CREATE INDEX email_deliveries_recent ON email_deliveries USING btree (created_at DESC);

CREATE INDEX field_candidates_entity ON field_candidates USING btree (entity_kind, entity_id);

CREATE INDEX field_provenance_locked ON field_provenance USING btree (entity_kind, entity_id) WHERE locked;

CREATE INDEX field_provenance_source_kind ON field_provenance USING btree (source_kind);

CREATE INDEX file_fingerprints_kind_value ON file_fingerprints USING btree (kind, value);

CREATE INDEX filing_moves_recent ON filing_moves USING btree (filed_at DESC, id);

CREATE INDEX grouping_members_content ON grouping_members USING btree (grouping_id, ordinal) WHERE (role = 'content'::text);

CREATE INDEX grouping_members_file ON grouping_members USING btree (media_file_id);

CREATE INDEX grouping_reconciliations_left ON grouping_reconciliations USING btree (left_id);

CREATE UNIQUE INDEX grouping_reconciliations_open ON grouping_reconciliations USING btree (left_id, right_id) WHERE (resolved_at IS NULL);

CREATE INDEX grouping_reconciliations_pending ON grouping_reconciliations USING btree (raised_at DESC) WHERE (resolved_at IS NULL);

CREATE INDEX grouping_reconciliations_right ON grouping_reconciliations USING btree (right_id);

CREATE INDEX hardcover_links_book ON hardcover_links USING btree (book_id) WHERE (book_id IS NOT NULL);

CREATE INDEX hardcover_links_state ON hardcover_links USING btree (state);

CREATE INDEX hardcover_outbox_due ON hardcover_outbox USING btree (next_at) WHERE (state = 'pending'::text);

CREATE UNIQUE INDEX hardcover_outbox_one_pending ON hardcover_outbox USING btree (user_id, edition_id) WHERE (state = 'pending'::text);

CREATE INDEX hardcover_outbox_user ON hardcover_outbox USING btree (user_id, queued_at DESC);

CREATE INDEX hardcover_progress_due ON hardcover_progress USING btree (due_at) WHERE (due_at IS NOT NULL);

CREATE UNIQUE INDEX highlights_one_per_place ON highlights USING btree (user_id, edition_id, kind, value);

CREATE INDEX highlights_shared ON highlights USING btree (edition_id) WHERE shared;

CREATE INDEX highlights_user_edition ON highlights USING btree (user_id, edition_id);

CREATE INDEX invites_pending ON invites USING btree (expires_at) WHERE (used_at IS NULL);

CREATE INDEX library_access_library ON library_access USING btree (library_id);

CREATE INDEX media_file_paths_path ON media_file_paths USING btree (path);

CREATE INDEX media_files_current_path ON media_files USING btree (current_path);

CREATE INDEX media_files_root_folder ON media_files USING btree (root_folder_id);

CREATE INDEX metadata_alerts_library_open ON metadata_alerts USING btree (library_id) WHERE (resolved_at IS NULL);

CREATE UNIQUE INDEX metadata_alerts_open_unique ON metadata_alerts USING btree (entity_kind, entity_id, field_name, kind) WHERE (resolved_at IS NULL);

CREATE INDEX people_sort_name ON people USING btree (sort_name);

CREATE UNIQUE INDEX person_aliases_sort_name ON person_aliases USING btree (sort_name);

CREATE INDEX person_folds_kept ON person_folds USING btree (kept_person_id);

CREATE UNIQUE INDEX person_identifiers_scheme_value ON person_identifiers USING btree (scheme, value);

CREATE INDEX provider_cache_expiry ON provider_cache USING btree (expires_at);

CREATE INDEX provider_covers_asset ON provider_covers USING btree (asset_id) WHERE (asset_id IS NOT NULL);

CREATE INDEX provider_records_title_key ON provider_records USING btree (provider_code, record_title_key((payload ->> 'title'::text))) WHERE (kind = 'book'::text);

CREATE INDEX reading_positions_user_recent ON reading_positions USING btree (user_id, updated_at DESC);

CREATE INDEX reading_set_aside_by_user ON reading_set_aside USING btree (user_id);

CREATE INDEX root_folders_library ON root_folders USING btree (library_id);

CREATE INDEX root_folders_scannable ON root_folders USING btree (kind, library_id) WHERE ((kind = 'library'::text) AND enabled);

CREATE INDEX scans_by_library ON scans USING btree (library_id, started_at DESC);

CREATE INDEX scans_heartbeat ON scans USING btree (heartbeat_at) WHERE (state = 'running'::text);

CREATE UNIQUE INDEX scans_one_running_per_root ON scans USING btree (root_folder_id) WHERE (state = 'running'::text);

CREATE INDEX scans_running ON scans USING btree (started_at) WHERE (state = 'running'::text);

CREATE INDEX scans_succeeded_by_root ON scans USING btree (root_folder_id, started_at DESC) WHERE (state = 'succeeded'::text);

CREATE INDEX series_slots_record ON series_slots USING btree (provider_code, external_id);

CREATE UNIQUE INDEX series_sort_name_unique ON series USING btree (sort_name);

CREATE INDEX sessions_expiry ON sessions USING btree (expires_at);

CREATE INDEX sessions_user ON sessions USING btree (user_id);

CREATE INDEX sign_in_failures_blocked ON sign_in_failures USING btree (blocked_until) WHERE (blocked_until IS NOT NULL);

CREATE UNIQUE INDEX subjects_identity ON subjects USING btree (kind, sort_label);

CREATE INDEX work_contributors_person ON work_contributors USING btree (person_id);

CREATE UNIQUE INDEX work_identifiers_scheme_value ON work_identifiers USING btree (scheme, value);

CREATE INDEX work_ratings_hc_due ON work_ratings USING btree (hc_due_at) WHERE (hc_due_at IS NOT NULL);

CREATE INDEX work_series_series ON work_series USING btree (series_id, position_sort);

CREATE INDEX work_subjects_subject ON work_subjects USING btree (subject_id);

CREATE INDEX works_sort_title ON works USING btree (sort_title);

CREATE TRIGGER edition_moved_work AFTER UPDATE OF work_id ON edition_works FOR EACH ROW WHEN ((old.work_id IS DISTINCT FROM new.work_id)) EXECUTE FUNCTION requeue_edition_for_filing();

CREATE TRIGGER editions_withdraw_alerts AFTER DELETE ON editions FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('edition');

CREATE TRIGGER people_withdraw_alerts AFTER DELETE ON people FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('person');

CREATE TRIGGER series_withdraw_alerts AFTER DELETE ON series FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('series');

CREATE TRIGGER work_authors_resourced AFTER UPDATE ON field_provenance FOR EACH ROW WHEN (((new.entity_kind = 'work'::text) AND (new.field_name = 'authors'::text) AND ((old.source_kind IS DISTINCT FROM new.source_kind) OR (old.source_ref IS DISTINCT FROM new.source_ref)))) EXECUTE FUNCTION requeue_work_editions_for_filing();

CREATE TRIGGER work_authors_sourced AFTER INSERT ON field_provenance FOR EACH ROW WHEN (((new.entity_kind = 'work'::text) AND (new.field_name = 'authors'::text))) EXECUTE FUNCTION requeue_work_editions_for_filing();

CREATE TRIGGER works_title_changed AFTER UPDATE OF title ON works FOR EACH ROW WHEN ((old.title IS DISTINCT FROM new.title)) EXECUTE FUNCTION requeue_work_editions_for_filing();

CREATE TRIGGER works_withdraw_alerts AFTER DELETE ON works FOR EACH ROW EXECUTE FUNCTION withdraw_alerts_of_deleted('work');

ALTER TABLE ONLY api_tokens
    ADD CONSTRAINT api_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY bibliography_books
    ADD CONSTRAINT bibliography_books_person_id_fkey FOREIGN KEY (person_id) REFERENCES people(id) ON DELETE CASCADE;

ALTER TABLE ONLY bibliography_books
    ADD CONSTRAINT bibliography_books_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY book_groupings
    ADD CONSTRAINT book_groupings_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY bookmarks
    ADD CONSTRAINT bookmarks_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY bookmarks
    ADD CONSTRAINT bookmarks_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY catalogue_facts
    ADD CONSTRAINT catalogue_facts_cover_asset_id_fkey FOREIGN KEY (cover_asset_id) REFERENCES assets(id) ON DELETE SET NULL;

ALTER TABLE ONLY catalogue_facts
    ADD CONSTRAINT catalogue_facts_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY catalogue_facts
    ADD CONSTRAINT catalogue_facts_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;

ALTER TABLE ONLY chapters
    ADD CONSTRAINT chapters_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY data_flags
    ADD CONSTRAINT data_flags_cleared_by_user_id_fkey FOREIGN KEY (cleared_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY data_flags
    ADD CONSTRAINT data_flags_library_id_fkey FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE;

ALTER TABLE ONLY data_flags
    ADD CONSTRAINT data_flags_raised_by_user_id_fkey FOREIGN KEY (raised_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY edition_contributors
    ADD CONSTRAINT edition_contributors_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY edition_contributors
    ADD CONSTRAINT edition_contributors_person_id_fkey FOREIGN KEY (person_id) REFERENCES people(id) ON DELETE CASCADE;

ALTER TABLE ONLY edition_contributors
    ADD CONSTRAINT edition_contributors_role_fkey FOREIGN KEY (role) REFERENCES contributor_roles(code);

ALTER TABLE ONLY edition_identifiers
    ADD CONSTRAINT edition_identifiers_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY edition_identifiers
    ADD CONSTRAINT edition_identifiers_scheme_fkey FOREIGN KEY (scheme) REFERENCES identifier_schemes(code);

ALTER TABLE ONLY edition_works
    ADD CONSTRAINT edition_works_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY edition_works
    ADD CONSTRAINT edition_works_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;

ALTER TABLE ONLY editions
    ADD CONSTRAINT editions_cover_asset_fkey FOREIGN KEY (cover_asset_id) REFERENCES assets(id) ON DELETE SET NULL;

ALTER TABLE ONLY editions
    ADD CONSTRAINT editions_library_id_fkey FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE;

ALTER TABLE ONLY field_provenance
    ADD CONSTRAINT field_provenance_set_by_user_id_fkey FOREIGN KEY (set_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY file_fingerprints
    ADD CONSTRAINT file_fingerprints_kind_fkey FOREIGN KEY (kind) REFERENCES fingerprint_kinds(code);

ALTER TABLE ONLY file_fingerprints
    ADD CONSTRAINT file_fingerprints_media_file_id_fkey FOREIGN KEY (media_file_id) REFERENCES media_files(id) ON DELETE CASCADE;

ALTER TABLE ONLY finished_records
    ADD CONSTRAINT finished_records_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY finished_records
    ADD CONSTRAINT finished_records_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY grouping_members
    ADD CONSTRAINT grouping_members_grouping_id_fkey FOREIGN KEY (grouping_id) REFERENCES book_groupings(id) ON DELETE CASCADE;

ALTER TABLE ONLY grouping_members
    ADD CONSTRAINT grouping_members_media_file_id_fkey FOREIGN KEY (media_file_id) REFERENCES media_files(id) ON DELETE CASCADE;

ALTER TABLE ONLY grouping_reconciliations
    ADD CONSTRAINT grouping_reconciliations_left_id_fkey FOREIGN KEY (left_id) REFERENCES book_groupings(id) ON DELETE CASCADE;

ALTER TABLE ONLY grouping_reconciliations
    ADD CONSTRAINT grouping_reconciliations_resolved_by_user_id_fkey FOREIGN KEY (resolved_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY grouping_reconciliations
    ADD CONSTRAINT grouping_reconciliations_right_id_fkey FOREIGN KEY (right_id) REFERENCES book_groupings(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_accounts
    ADD CONSTRAINT hardcover_accounts_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_device_grants
    ADD CONSTRAINT hardcover_device_grants_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_links
    ADD CONSTRAINT hardcover_links_chosen_by_fkey FOREIGN KEY (chosen_by) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY hardcover_links
    ADD CONSTRAINT hardcover_links_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_outbox
    ADD CONSTRAINT hardcover_outbox_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_outbox
    ADD CONSTRAINT hardcover_outbox_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_progress
    ADD CONSTRAINT hardcover_progress_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_progress
    ADD CONSTRAINT hardcover_progress_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_shelf
    ADD CONSTRAINT hardcover_shelf_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_sync_skips
    ADD CONSTRAINT hardcover_sync_skips_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY hardcover_sync_skips
    ADD CONSTRAINT hardcover_sync_skips_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY highlights
    ADD CONSTRAINT highlights_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY highlights
    ADD CONSTRAINT highlights_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY identifier_verdicts
    ADD CONSTRAINT identifier_verdicts_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY invites
    ADD CONSTRAINT invites_created_by_user_id_fkey FOREIGN KEY (created_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY invites
    ADD CONSTRAINT invites_used_by_user_id_fkey FOREIGN KEY (used_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY library_access
    ADD CONSTRAINT library_access_granted_by_user_id_fkey FOREIGN KEY (granted_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY library_access
    ADD CONSTRAINT library_access_library_id_fkey FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE;

ALTER TABLE ONLY library_access
    ADD CONSTRAINT library_access_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY media_file_paths
    ADD CONSTRAINT media_file_paths_media_file_id_fkey FOREIGN KEY (media_file_id) REFERENCES media_files(id) ON DELETE CASCADE;

ALTER TABLE ONLY media_file_paths
    ADD CONSTRAINT media_file_paths_root_folder_id_fkey FOREIGN KEY (root_folder_id) REFERENCES root_folders(id) ON DELETE CASCADE;

ALTER TABLE ONLY media_files
    ADD CONSTRAINT media_files_root_folder_id_fkey FOREIGN KEY (root_folder_id) REFERENCES root_folders(id) ON DELETE CASCADE;

ALTER TABLE ONLY metadata_alerts
    ADD CONSTRAINT metadata_alerts_library_id_fkey FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE;

ALTER TABLE ONLY metadata_alerts
    ADD CONSTRAINT metadata_alerts_resolved_by_user_id_fkey FOREIGN KEY (resolved_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY people
    ADD CONSTRAINT people_image_asset_fkey FOREIGN KEY (image_asset_id) REFERENCES assets(id) ON DELETE SET NULL;

ALTER TABLE ONLY person_aliases
    ADD CONSTRAINT person_aliases_person_id_fkey FOREIGN KEY (person_id) REFERENCES people(id) ON DELETE CASCADE;

ALTER TABLE ONLY person_folds
    ADD CONSTRAINT person_folds_kept_person_id_fkey FOREIGN KEY (kept_person_id) REFERENCES people(id) ON DELETE CASCADE;

ALTER TABLE ONLY person_folds
    ADD CONSTRAINT person_folds_restored_person_id_fkey FOREIGN KEY (restored_person_id) REFERENCES people(id) ON DELETE SET NULL;

ALTER TABLE ONLY person_identifiers
    ADD CONSTRAINT person_identifiers_person_id_fkey FOREIGN KEY (person_id) REFERENCES people(id) ON DELETE CASCADE;

ALTER TABLE ONLY person_identifiers
    ADD CONSTRAINT person_identifiers_scheme_fkey FOREIGN KEY (scheme) REFERENCES identifier_schemes(code);

ALTER TABLE ONLY provider_cache
    ADD CONSTRAINT provider_cache_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY provider_calls
    ADD CONSTRAINT provider_calls_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY provider_covers
    ADD CONSTRAINT provider_covers_asset_id_fkey FOREIGN KEY (asset_id) REFERENCES assets(id) ON DELETE SET NULL;

ALTER TABLE ONLY provider_covers
    ADD CONSTRAINT provider_covers_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY provider_records
    ADD CONSTRAINT provider_records_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY reading_dnf
    ADD CONSTRAINT reading_dnf_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY reading_dnf
    ADD CONSTRAINT reading_dnf_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY reading_positions
    ADD CONSTRAINT reading_positions_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY reading_positions
    ADD CONSTRAINT reading_positions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY reading_set_aside
    ADD CONSTRAINT reading_set_aside_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY reading_set_aside
    ADD CONSTRAINT reading_set_aside_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE SET NULL;

ALTER TABLE ONLY record_refusals
    ADD CONSTRAINT record_refusals_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE CASCADE;

ALTER TABLE ONLY record_refusals
    ADD CONSTRAINT record_refusals_refused_by_fkey FOREIGN KEY (refused_by) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY root_folders
    ADD CONSTRAINT root_folders_library_id_fkey FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE;

ALTER TABLE ONLY scan_targets
    ADD CONSTRAINT scan_targets_root_folder_id_fkey FOREIGN KEY (root_folder_id) REFERENCES root_folders(id) ON DELETE CASCADE;

ALTER TABLE ONLY scans
    ADD CONSTRAINT scans_library_id_fkey FOREIGN KEY (library_id) REFERENCES libraries(id) ON DELETE CASCADE;

ALTER TABLE ONLY scans
    ADD CONSTRAINT scans_requested_by_user_id_fkey FOREIGN KEY (requested_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY scans
    ADD CONSTRAINT scans_root_folder_id_fkey FOREIGN KEY (root_folder_id) REFERENCES root_folders(id) ON DELETE CASCADE;

ALTER TABLE ONLY series_slots
    ADD CONSTRAINT series_slots_provider_code_fkey FOREIGN KEY (provider_code) REFERENCES providers(code) ON DELETE CASCADE;

ALTER TABLE ONLY series_slots
    ADD CONSTRAINT series_slots_series_id_fkey FOREIGN KEY (series_id) REFERENCES series(id) ON DELETE CASCADE;

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY settings
    ADD CONSTRAINT settings_updated_by_user_id_fkey FOREIGN KEY (updated_by_user_id) REFERENCES users(id) ON DELETE SET NULL;

ALTER TABLE ONLY work_contributors
    ADD CONSTRAINT work_contributors_person_id_fkey FOREIGN KEY (person_id) REFERENCES people(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_contributors
    ADD CONSTRAINT work_contributors_role_fkey FOREIGN KEY (role) REFERENCES contributor_roles(code);

ALTER TABLE ONLY work_contributors
    ADD CONSTRAINT work_contributors_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_identifiers
    ADD CONSTRAINT work_identifiers_scheme_fkey FOREIGN KEY (scheme) REFERENCES identifier_schemes(code);

ALTER TABLE ONLY work_identifiers
    ADD CONSTRAINT work_identifiers_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_ratings
    ADD CONSTRAINT work_ratings_edition_id_fkey FOREIGN KEY (edition_id) REFERENCES editions(id) ON DELETE SET NULL;

ALTER TABLE ONLY work_ratings
    ADD CONSTRAINT work_ratings_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_ratings
    ADD CONSTRAINT work_ratings_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_series
    ADD CONSTRAINT work_series_series_id_fkey FOREIGN KEY (series_id) REFERENCES series(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_series
    ADD CONSTRAINT work_series_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_subjects
    ADD CONSTRAINT work_subjects_subject_id_fkey FOREIGN KEY (subject_id) REFERENCES subjects(id) ON DELETE CASCADE;

ALTER TABLE ONLY work_subjects
    ADD CONSTRAINT work_subjects_work_id_fkey FOREIGN KEY (work_id) REFERENCES works(id) ON DELETE CASCADE;


--


-- Lookup rows.

INSERT INTO contributor_roles (code, label, applies_to) VALUES ('author', 'Author', 'work');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('co_author', 'Co-author', 'work');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('editor', 'Editor', 'work');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('translator', 'Translator', 'work');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('illustrator', 'Illustrator', 'work');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('narrator', 'Narrator', 'edition');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('full_cast', 'Full cast', 'edition');
INSERT INTO contributor_roles (code, label, applies_to) VALUES ('abridger', 'Abridger', 'edition');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('title', 'hardcover', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('title', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('subtitle', 'hardcover', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('subtitle', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('authors', 'hardcover', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('authors', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('narrators', 'audnexus', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('narrators', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('series', 'hardcover', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('series', 'openlibrary', 2, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('series', '', 3, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('description', 'hardcover', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('description', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('original_publication_date', 'hardcover', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('original_publication_date', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('language', '', 1, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('chapters', 'audnexus', 1, true, 'provider');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('chapters', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('cover', '', 2, true, 'filetag');
INSERT INTO field_priorities (field_name, source_ref, rank, enabled, source_kind) VALUES ('cover', 'hardcover', 1, true, 'provider');
INSERT INTO fingerprint_kinds (code, label) VALUES ('blake3', 'BLAKE3');
INSERT INTO fingerprint_kinds (code, label) VALUES ('sha256', 'SHA-256');
INSERT INTO fingerprint_kinds (code, label) VALUES ('oshash', 'OpenSubtitles hash');
INSERT INTO fingerprint_kinds (code, label) VALUES ('duration', 'Duration in seconds');
INSERT INTO fingerprint_kinds (code, label) VALUES ('audio_stream_sha256', 'SHA-256 of the demuxed audio stream, tags excluded');
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('asin', 'Amazon ASIN', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('audible_asin', 'Audible ASIN', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('isbn10', 'ISBN-10', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('isbn13', 'ISBN-13', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('olid', 'OpenLibrary ID', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('hardcover', 'Hardcover ID', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('google_books', 'Google Books ID', true);
INSERT INTO identifier_schemes (code, label, enabled) VALUES ('goodreads', 'Goodreads ID', true);
INSERT INTO providers (code, label, enabled, base_url, api_key, requires_api_key, rate_limit_per_min, timeout_ms, ttl_days, negative_ttl_hours, daily_reserve, daily_remaining, daily_resets_at, held_until) VALUES ('audnexus', 'Audnexus / Audible', true, 'https://api.audnex.us', '', false, 30, 10000, 30, 24, 0, NULL, NULL, NULL);
INSERT INTO providers (code, label, enabled, base_url, api_key, requires_api_key, rate_limit_per_min, timeout_ms, ttl_days, negative_ttl_hours, daily_reserve, daily_remaining, daily_resets_at, held_until) VALUES ('openlibrary', 'OpenLibrary', true, 'https://openlibrary.org', '', false, 60, 10000, 30, 24, 0, NULL, NULL, NULL);
INSERT INTO providers (code, label, enabled, base_url, api_key, requires_api_key, rate_limit_per_min, timeout_ms, ttl_days, negative_ttl_hours, daily_reserve, daily_remaining, daily_resets_at, held_until) VALUES ('google_books', 'Google Books', true, 'https://www.googleapis.com/books/v1', '', true, 60, 10000, 30, 24, 0, NULL, NULL, NULL);
INSERT INTO providers (code, label, enabled, base_url, api_key, requires_api_key, rate_limit_per_min, timeout_ms, ttl_days, negative_ttl_hours, daily_reserve, daily_remaining, daily_resets_at, held_until) VALUES ('hardcover', 'Hardcover', true, 'https://api.hardcover.app/v1/graphql', '', true, 60, 10000, 30, 24, 1000, NULL, NULL, NULL);
