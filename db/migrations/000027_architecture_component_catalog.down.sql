CREATE TABLE redis_icon_revisions (
    revision integer PRIMARY KEY CHECK (revision > 0),
    strokes jsonb NOT NULL CHECK (jsonb_typeof(strokes) = 'array'),
    published_by varchar(64) REFERENCES users(id) ON DELETE SET NULL,
    published_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO redis_icon_revisions (revision, strokes, published_by, published_at)
SELECT revision, strokes, published_by, published_at
FROM architecture_component_revisions
WHERE slug = 'redis-cache'
ORDER BY revision;

DROP TABLE architecture_component_revisions;
DROP TABLE architecture_components;
