package personal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"quic-image/internal/authz"
	"quic-image/internal/catalog"
	"quic-image/internal/catalog/readmodel"
	"quic-image/internal/storage/pg"
)

type Bookmark struct {
	ID         uuid.UUID `json:"id"`
	ArchiveID  uuid.UUID `json:"archive_id"`
	RevisionID uuid.UUID `json:"revision_id"`
	PageNo     int       `json:"page_no"`
	Note       string    `json:"note"`
	RowVersion int64     `json:"row_version"`
	CreatedAt  time.Time `json:"created_at"`
}
type Note struct {
	ArchiveID  uuid.UUID `json:"archive_id"`
	Body       string    `json:"body"`
	RowVersion int64     `json:"row_version"`
	UpdatedAt  time.Time `json:"updated_at,omitzero"`
}
type Preferences struct {
	ReaderSettings json.RawMessage `json:"reader_settings"`
	UISettings     json.RawMessage `json:"ui_settings"`
	RowVersion     int64           `json:"row_version"`
}
type ArchiveReaderSettings struct {
	ArchiveID  uuid.UUID       `json:"archive_id"`
	Settings   json.RawMessage `json:"settings"`
	RowVersion int64           `json:"row_version"`
}

func validText(v string, max int) bool {
	return len(v) <= max && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
}
func validObject(v json.RawMessage) bool {
	if len(v) > 32768 || !utf8.Valid(v) {
		return false
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(v, &obj) == nil && obj != nil
}
func pagination(limit, offset int) error {
	if limit < 1 || limit > 100 || offset < 0 {
		return ErrInvalidInput
	}
	return nil
}
func actor(user uuid.UUID, p *authz.UserPolicy) bool {
	return user != uuid.Nil && p != nil && p.UserID == user && p.Status == "active"
}
func (s *Service) SetFavorite(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, id uuid.UUID, fav bool) error {
	return s.withArchive(ctx, userID, p, id, func(tx pgx.Tx, _ activeRevision) error {
		sql := `DELETE FROM qi.user_favorites WHERE user_id=$1 AND archive_id=$2`
		if fav {
			sql = `INSERT INTO qi.user_favorites(user_id,archive_id) VALUES($1,$2) ON CONFLICT DO NOTHING`
		}
		_, err := tx.Exec(ctx, sql, userID, id)
		return err
	})
}
func (s *Service) ListFavorites(ctx context.Context, userID uuid.UUID, p *authz.UserPolicy, limit, offset int) (out []catalog.ArchiveSummary, err error) {
	if !actor(userID, p) {
		return nil, pgx.ErrNoRows
	}
	if err = pagination(limit, offset); err != nil {
		return
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 3)
	err = pg.WithUserReadTx(ctx, s.pool, userID, func(tx pgx.Tx) error {
		rows, e := tx.Query(ctx, `SELECT to_jsonb(item)-'favorited_at' FROM (SELECT `+readmodel.SummaryColumns+`,uf.created_at AS favorited_at FROM qi.user_favorites uf JOIN qi.archives a ON a.id=uf.archive_id `+readmodel.RevisionJoin+readmodel.StateJoin+readmodel.ProgressJoin+` WHERE uf.user_id=qi.current_user_id() AND `+f.SQL+` ORDER BY uf.created_at DESC,a.id LIMIT $1 OFFSET $2) item ORDER BY favorited_at DESC,id`, append([]any{limit, offset}, f.Args...)...)
		if e != nil {
			return e
		}
		out, e = pgx.CollectRows(rows, pgx.RowTo[catalog.ArchiveSummary])
		for i := range out {
			out[i].CanManage = p.HasLibraryManage(out[i].LibraryID)
		}
		return e
	})
	return
}

const bookmarkFields = `b.id,b.archive_id,b.revision_id,b.page_no,b.note,b.row_version,b.created_at`

func (s *Service) ListBookmarks(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out []Bookmark, err error) {
	if !actor(user, p) {
		return nil, pgx.ErrNoRows
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		// A visible archive with no bookmarks returns []; an invisible one has no row.
		return tx.QueryRow(ctx, `SELECT coalesce((SELECT jsonb_agg(to_jsonb(item) ORDER BY item.revision_id,item.page_no) FROM (SELECT `+bookmarkFields+` FROM qi.user_bookmarks b WHERE b.archive_id=a.id) item),'[]') FROM qi.archives a WHERE a.id=$1 AND `+f.SQL, append([]any{id}, f.Args...)...).Scan(&out)
	})
	return
}
func (s *Service) ListAllBookmarks(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, limit, offset int) (out []Bookmark, err error) {
	if !actor(user, p) {
		return nil, pgx.ErrNoRows
	}
	if err = pagination(limit, offset); err != nil {
		return
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 3)
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		rows, e := tx.Query(ctx, `SELECT `+bookmarkFields+` FROM qi.user_bookmarks b JOIN qi.archives a ON a.id=b.archive_id WHERE `+f.SQL+` ORDER BY b.created_at DESC,b.id LIMIT $1 OFFSET $2`, append([]any{limit, offset}, f.Args...)...)
		if e != nil {
			return e
		}
		out, e = pgx.CollectRows(rows, pgx.RowToStructByPos[Bookmark])
		return e
	})
	return
}
func (s *Service) AddBookmark(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id, revisionID uuid.UUID, pageNo int, note string) (out Bookmark, err error) {
	if pageNo < 1 || !validText(note, 16384) {
		return out, ErrInvalidInput
	}
	err = s.withArchive(ctx, user, p, id, func(tx pgx.Tx, rev activeRevision) error {
		count := rev.pageCount
		if rev.id != revisionID { // Historical bookmarks may target a published revision of this same archive.
			if e := tx.QueryRow(ctx, `SELECT page_count FROM qi.archive_revisions WHERE archive_id=$1 AND id=$2 AND status='ready'`, id, revisionID).Scan(&count); e != nil {
				return e
			}
		}
		if pageNo > count {
			return ErrInvalidInput
		}
		e := tx.QueryRow(ctx, `INSERT INTO qi.user_bookmarks AS b(user_id,archive_id,revision_id,page_no,note) VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING RETURNING `+bookmarkFields, user, id, revisionID, pageNo, note).Scan(&out.ID, &out.ArchiveID, &out.RevisionID, &out.PageNo, &out.Note, &out.RowVersion, &out.CreatedAt)
		return casError(e)
	})
	return
}
func (s *Service) DeleteBookmark(ctx context.Context, user, bookmarkID uuid.UUID) error {
	p, err := s.loader.Load(ctx, user)
	if err != nil {
		return err
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	return pg.WithUserTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT b.archive_id FROM qi.user_bookmarks b JOIN qi.archives a ON a.id=b.archive_id WHERE b.id=$1 AND `+f.SQL+` FOR SHARE OF a`, append([]any{bookmarkID}, f.Args...)...).Scan(&id); err != nil {
			return err
		}
		var deleted uuid.UUID
		return tx.QueryRow(ctx, `DELETE FROM qi.user_bookmarks b USING qi.archives a WHERE b.id=$1 AND a.id=b.archive_id AND `+f.SQL+` RETURNING b.id`, append([]any{bookmarkID}, f.Args...)...).Scan(&deleted)
	})
}
func casError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrVersionConflict
	}
	var db *pgconn.PgError
	if errors.As(err, &db) && (db.Code == "23514" || db.Code == "22P05" || db.Code == "22003" || db.Code == "22P02") {
		return ErrInvalidInput
	}
	return err
}

const noteFields = `archive_id,body,row_version,updated_at`

func (s *Service) GetNote(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out Note, err error) {
	out, err = s.NoteOrEmpty(ctx, user, p, id)
	if err == nil && out.RowVersion == 0 {
		err = pgx.ErrNoRows
	}
	return
}

// NoteOrEmpty returns the initial editable note only for a readable archive.
func (s *Service) NoteOrEmpty(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out Note, err error) {
	if !actor(user, p) {
		return out, pgx.ErrNoRows
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		var updated *time.Time
		err := tx.QueryRow(ctx, `SELECT a.id,coalesce(n.body,''),coalesce(n.row_version,0),n.updated_at FROM qi.archives a LEFT JOIN qi.user_notes n ON n.archive_id=a.id AND n.user_id=qi.current_user_id() WHERE a.id=$1 AND `+f.SQL, append([]any{id}, f.Args...)...).Scan(&out.ArchiveID, &out.Body, &out.RowVersion, &updated)
		if updated != nil {
			out.UpdatedAt = *updated
		}
		return err
	})
	return
}

// expectedRowVersion=0 creates only; positive versions update only. Neither
// stale updates nor racing creates can resurrect or overwrite another write.
func (s *Service) UpsertNote(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, body string, expectedRowVersion int64) (out Note, err error) {
	if expectedRowVersion < 0 || !validText(body, 65536) {
		return out, ErrInvalidInput
	}
	err = s.withArchive(ctx, user, p, id, func(tx pgx.Tx, _ activeRevision) error {
		args := []any{user, id, body}
		sql := `INSERT INTO qi.user_notes(user_id,archive_id,body) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
		if expectedRowVersion > 0 {
			sql = `UPDATE qi.user_notes SET body=$3,updated_at=now(),row_version=row_version+1 WHERE user_id=$1 AND archive_id=$2 AND row_version=$4`
			args = append(args, expectedRowVersion)
		}
		return casError(tx.QueryRow(ctx, sql+` RETURNING `+noteFields, args...).Scan(&out.ArchiveID, &out.Body, &out.RowVersion, &out.UpdatedAt))
	})
	return
}
func (s *Service) DeleteNote(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) error {
	return s.withArchive(ctx, user, p, id, func(tx pgx.Tx, _ activeRevision) error {
		var deleted uuid.UUID
		return tx.QueryRow(ctx, `DELETE FROM qi.user_notes WHERE user_id=$1 AND archive_id=$2 RETURNING archive_id`, user, id).Scan(&deleted)
	})
}
func (s *Service) GetPreferences(ctx context.Context, user uuid.UUID) (out Preferences, err error) {
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(reader_settings,'{}'),coalesce(ui_settings,'{}'),coalesce(row_version,0) FROM qi.users u LEFT JOIN qi.user_preferences p ON p.user_id=u.id WHERE u.id=$1 AND u.status='active'`, user).Scan(&out.ReaderSettings, &out.UISettings, &out.RowVersion)
	})
	return
}
func (s *Service) UpdatePreferences(ctx context.Context, user uuid.UUID, readerSettings, uiSettings json.RawMessage, expectedRowVersion int64) (out Preferences, err error) {
	if expectedRowVersion < 0 || (readerSettings != nil && !validObject(readerSettings)) || (uiSettings != nil && !validObject(uiSettings)) {
		return out, ErrInvalidInput
	}
	err = pg.WithUserTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT true FROM qi.users WHERE id=$1 AND status='active' FOR SHARE`, user).Scan(&ok); err != nil {
			return err
		}
		args := []any{user, readerSettings, uiSettings}
		sql := `INSERT INTO qi.user_preferences(user_id,reader_settings,ui_settings) VALUES($1,coalesce($2::jsonb,'{}'),coalesce($3::jsonb,'{}')) ON CONFLICT DO NOTHING`
		if expectedRowVersion > 0 {
			sql = `UPDATE qi.user_preferences SET reader_settings=coalesce($2,reader_settings),ui_settings=coalesce($3,ui_settings),row_version=row_version+1,updated_at=now() WHERE user_id=$1 AND row_version=$4`
			args = append(args, expectedRowVersion)
		}
		return casError(tx.QueryRow(ctx, sql+` RETURNING reader_settings,ui_settings,row_version`, args...).Scan(&out.ReaderSettings, &out.UISettings, &out.RowVersion))
	})
	return
}
func (s *Service) GetArchiveReaderSettings(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID) (out ArchiveReaderSettings, err error) {
	if !actor(user, p) {
		return out, pgx.ErrNoRows
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 2)
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT a.id,coalesce(u.settings,'{}'),coalesce(u.row_version,0) FROM qi.archives a LEFT JOIN qi.user_archive_reader_settings u ON u.archive_id=a.id AND u.user_id=qi.current_user_id() WHERE a.id=$1 AND `+f.SQL, append([]any{id}, f.Args...)...).Scan(&out.ArchiveID, &out.Settings, &out.RowVersion)
	})
	return
}
func (s *Service) UpdateArchiveReaderSettings(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, id uuid.UUID, settings json.RawMessage, expectedRowVersion int64) (out ArchiveReaderSettings, err error) {
	if expectedRowVersion < 0 || !validObject(settings) {
		return out, ErrInvalidInput
	}
	err = s.withArchive(ctx, user, p, id, func(tx pgx.Tx, _ activeRevision) error {
		args := []any{user, id, settings}
		sql := `INSERT INTO qi.user_archive_reader_settings(user_id,archive_id,settings) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
		if expectedRowVersion > 0 {
			sql = `UPDATE qi.user_archive_reader_settings SET settings=$3,row_version=row_version+1 WHERE user_id=$1 AND archive_id=$2 AND row_version=$4`
			args = append(args, expectedRowVersion)
		}
		return casError(tx.QueryRow(ctx, sql+` RETURNING archive_id,settings,row_version`, args...).Scan(&out.ArchiveID, &out.Settings, &out.RowVersion))
	})
	return
}

type BookmarkWithArchive struct {
	Bookmark
	Archive catalog.ArchiveSummary `json:"archive"`
}

func (s *Service) BookmarksWithArchives(ctx context.Context, user uuid.UUID, p *authz.UserPolicy, limit, offset int) (out []BookmarkWithArchive, err error) {
	if !actor(user, p) {
		return nil, pgx.ErrNoRows
	}
	if err = pagination(limit, offset); err != nil {
		return
	}
	f := authz.BuildArchiveSQL(*p, nil, false, 3)
	err = pg.WithUserReadTx(ctx, s.pool, user, func(tx pgx.Tx) error {
		rows, e := tx.Query(ctx, `SELECT to_jsonb(item) FROM (SELECT `+bookmarkFields+`,(SELECT to_jsonb(summary) FROM (SELECT `+readmodel.SummaryColumns+`) summary) AS archive FROM qi.user_bookmarks b JOIN qi.archives a ON a.id=b.archive_id `+readmodel.RevisionJoin+readmodel.StateJoin+readmodel.ProgressJoin+` WHERE `+f.SQL+` ORDER BY b.created_at DESC,b.id LIMIT $1 OFFSET $2) item ORDER BY created_at DESC,id`, append([]any{limit, offset}, f.Args...)...)
		if e != nil {
			return e
		}
		out, e = pgx.CollectRows(rows, pgx.RowTo[BookmarkWithArchive])
		for i := range out {
			out[i].Archive.CanManage = p.HasLibraryManage(out[i].Archive.LibraryID)
		}
		return e
	})
	return
}
