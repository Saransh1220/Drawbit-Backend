CREATE TABLE architecture_components (
    slug varchar(64) PRIMARY KEY CHECK (
        slug ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'
        AND length(slug) BETWEEN 2 AND 64
        AND slug <> 'bundle'
    ),
    label varchar(80) NOT NULL CHECK (length(btrim(label)) > 0),
    description varchar(200) NOT NULL DEFAULT '',
    category varchar(32) NOT NULL CHECK (
        category IN (
            'Cloud', 'Infrastructure', 'Storage', 'Clients',
            'Messaging', 'Networking', 'Security', 'Observability', 'DevOps'
        )
    ),
    provider varchar(32) NOT NULL CHECK (
        provider IN (
            'aws', 'azure', 'gcp', 'kubernetes', 'database', 'messaging',
            'client', 'networking', 'security', 'observability', 'devops', 'generic'
        )
    ),
    kind varchar(24) NOT NULL DEFAULT 'node' CHECK (kind IN ('node')),
    keywords text[] NOT NULL DEFAULT '{}' CHECK (cardinality(keywords) <= 20),
    aliases text[] NOT NULL DEFAULT '{}' CHECK (cardinality(aliases) <= 20),
    default_width integer NOT NULL DEFAULT 160 CHECK (default_width BETWEEN 48 AND 512),
    default_height integer NOT NULL DEFAULT 124 CHECK (default_height BETWEEN 48 AND 512),
    status varchar(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deprecated')),
    featured boolean NOT NULL DEFAULT false,
    latest_revision integer NOT NULL CHECK (latest_revision > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE architecture_component_revisions (
    slug varchar(64) NOT NULL REFERENCES architecture_components(slug) ON DELETE RESTRICT,
    revision integer NOT NULL CHECK (revision > 0),
    strokes jsonb NOT NULL CHECK (jsonb_typeof(strokes) = 'array'),
    content_hash char(64) NOT NULL CHECK (content_hash ~ '^[0-9a-f]{64}$'),
    published_by varchar(64) REFERENCES users(id) ON DELETE SET NULL,
    published_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (slug, revision)
);

CREATE INDEX idx_arch_components_status_cat
    ON architecture_components (status, category, provider);

INSERT INTO architecture_components (
    slug, label, description, category, provider, kind,
    keywords, aliases, default_width, default_height,
    status, featured, latest_revision, created_at, updated_at
)
SELECT
    'redis-cache',
    'Redis Cache',
    'In-memory data store',
    'Storage',
    'database',
    'node',
    ARRAY['redis', 'cache', 'memory', 'key value'],
    ARRAY['in-memory store'],
    160,
    124,
    'active',
    true,
    MAX(revision),
    MIN(published_at),
    MAX(published_at)
FROM redis_icon_revisions
HAVING COUNT(*) > 0;

INSERT INTO architecture_component_revisions (slug, revision, strokes, content_hash, published_by, published_at)
SELECT
    'redis-cache',
    revision,
    strokes,
    encode(sha256(convert_to(regexp_replace(strokes::text, '\s+', '', 'g'), 'UTF8')), 'hex'),
    published_by,
    published_at
FROM redis_icon_revisions
ORDER BY revision;

DROP TABLE redis_icon_revisions;
