package architecture

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/drawbit/backend/internal/modules/auth/interfaces"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type sketch [][][]float64

type publishedIcon struct {
	Revision int    `json:"revision"`
	Strokes  sketch `json:"strokes"`
}

func validSketch(strokes sketch) bool {
	if len(strokes) == 0 || len(strokes) > 16 {
		return false
	}
	total := 0
	for _, stroke := range strokes {
		if len(stroke) < 2 || len(stroke) > 128 {
			return false
		}
		total += len(stroke)
		for _, p := range stroke {
			if len(p) != 2 || p[0] < 0 || p[0] > 100 || p[1] < 0 || p[1] > 76 {
				return false
			}
		}
	}
	return total <= 1024
}

func Register(r chi.Router, db *pgxpool.Pool, requireAuth func(http.Handler) http.Handler) {
	r.Route("/architecture/redis-cache", func(r chi.Router) {
		read := func(w http.ResponseWriter, r *http.Request) {
			revision := int64(0)
			if raw := chi.URLParam(r, "revision"); raw != "" {
				var err error
				revision, err = strconv.ParseInt(raw, 10, 32)
				if err != nil || revision < 1 {
					response.Error(w, appErrors.NewBadRequest("Invalid icon revision."))
					return
				}
			}
			var result publishedIcon
			err := db.QueryRow(r.Context(), "SELECT revision, strokes FROM redis_icon_revisions WHERE ($1::integer = 0 OR revision = $1) ORDER BY revision DESC LIMIT 1", int(revision)).Scan(&result.Revision, &result.Strokes)
			if errors.Is(err, pgx.ErrNoRows) {
				response.Error(w, appErrors.NewNotFound("Icon revision not found."))
				return
			}
			if err != nil {
				response.Error(w, appErrors.NewInternal("Could not load the architecture icon.", err))
				return
			}
			if revision == 0 {
				w.Header().Set("Cache-Control", "no-cache")
			} else {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			response.OK(w, result)
		}
		r.Get("/", read)
		r.Get("/{revision}", read)
		r.With(requireAuth).Post("/", func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			actor, _ := ctx.Value(interfaces.ContextKeyUserID).(string)
			tx, err := db.Begin(ctx)
			if err != nil {
				response.Error(w, appErrors.NewInternal("Could not open the icon store.", err))
				return
			}
			defer tx.Rollback(ctx)
			var allowed bool
			err = tx.QueryRow(ctx, "SELECT is_admin AND NOT is_anonymous FROM users WHERE id = $1 FOR SHARE", actor).Scan(&allowed)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && !allowed) {
				response.Error(w, appErrors.NewForbidden("Only Drawbit administrators can publish architecture icons."))
				return
			}
			if err != nil {
				response.Error(w, appErrors.NewInternal("Could not verify the publisher.", err))
				return
			}

			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
			decoder.DisallowUnknownFields()
			var request struct {
				Strokes sketch `json:"strokes"`
			}
			if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || !validSketch(request.Strokes) {
				response.Error(w, appErrors.NewBadRequest("Select a sketch with up to 16 bounded pencil strokes."))
				return
			}
			if _, err = tx.Exec(ctx, "LOCK TABLE redis_icon_revisions IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				response.Error(w, appErrors.NewInternal("Could not reserve an icon revision.", err))
				return
			}
			var result publishedIcon
			err = tx.QueryRow(ctx, "INSERT INTO redis_icon_revisions (revision, strokes, published_by) SELECT MAX(revision) + 1, $1, $2 FROM redis_icon_revisions RETURNING revision, strokes", request.Strokes, actor).Scan(&result.Revision, &result.Strokes)
			if err == nil {
				err = tx.Commit(ctx)
			}
			if err != nil {
				response.Error(w, appErrors.NewInternal("Could not publish the architecture icon.", err))
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			response.OK(w, result)
		})
	})
}
