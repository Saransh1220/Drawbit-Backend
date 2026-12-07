package main

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/drawbit/backend/internal/modules/canvas/infrastructure"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRunRequiresExplicitScopeAndDatabase(t *testing.T) {
	for _, test := range []struct {
		args []string
		dsn  string
		want string
	}{
		{[]string{"-help"}, "", ""},
		{nil, "", "specify -scope"},
		{[]string{"-scope", "trash", "unexpected"}, "", "specify -scope"},
		{[]string{"-scope", "trash", "-confirm="}, "", "requires the 64-character"},
		{[]string{"-scope", "history", "-confirm", strings.Repeat("b", 64)}, "", "set DRAWBIT_RETENTION_DATABASE_URL"},
		{[]string{"-scope", "history"}, "postgresql://user:test-secret@[invalid", "could not configure"},
	} {
		err := run(t.Context(), test.args, test.dsn, io.Discard, io.Discard)
		if test.want == "" && err == nil {
			continue
		}
		if err == nil || test.want == "" || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "test-secret") {
			t.Errorf("run(%v) = %v, want %q", test.args, err, test.want)
		}
	}
}

func TestSafeRetentionError(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{infrastructure.ErrRetentionPreviewChanged, "preview changed"},
		{&pgconn.PgError{Code: "55P03", Detail: "private data"}, "canvas is busy"},
		{&pgconn.PgError{Code: "42P01", Detail: "private data"}, "SQLSTATE 42P01"},
		{errors.New("private data"), "check the database connection"},
	} {
		message := safeRetentionError(test.err).Error()
		if !strings.Contains(message, test.want) || strings.Contains(message, "private data") {
			t.Errorf("unexpected command error: %s", message)
		}
	}
}
