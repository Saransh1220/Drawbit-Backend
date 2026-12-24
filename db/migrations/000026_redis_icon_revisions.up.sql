CREATE TABLE redis_icon_revisions (
    revision integer PRIMARY KEY CHECK (revision > 0),
    strokes jsonb NOT NULL CHECK (jsonb_typeof(strokes) = 'array'),
    published_by varchar(64) REFERENCES users(id) ON DELETE SET NULL,
    published_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO redis_icon_revisions (revision, strokes)
VALUES (1, '[[[7,27],[10,21],[20,20],[48,19],[77,20],[89,21],[93,26],[92,34],[83,36],[53,35],[27,36],[11,35],[7,31],[7,27]],[[7,48],[12,41],[27,41],[50,42],[77,41],[89,43],[93,47],[92,55],[86,58],[59,57],[28,58],[12,57],[8,53],[7,48]],[[15,28],[24,27],[31,28]],[[15,50],[24,49],[32,50]],[[76,28],[83,29]],[[74,50],[83,51]],[[52,23],[45,29],[53,29],[49,33]]]'::jsonb);
