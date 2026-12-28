package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/bart-sysf/vault-gate-mcp/internal/markdown"
)

// NoteMeta is the stored frontmatter, aliases and tags of a note.
type NoteMeta struct {
	FrontmatterJSON  string // "" when the note has no usable frontmatter
	FrontmatterError string
	Aliases          []string // in frontmatter order
	Tags             []string // sorted
}

// SourceLink is a link together with the note it appears in.
type SourceLink struct {
	Source, SourceTitle string
	markdown.Link
}

// TaskRow is a task together with the path of its note.
type TaskRow struct {
	Path string
	markdown.Task
}

// TaskFilter selects tasks for EachTask.
type TaskFilter struct {
	Path, Folder string // at most one; both "" means every note
	Status       string // "open", "done" or "all"
	AfterPath    string // when not "", only tasks after (AfterPath, AfterLine)
	AfterLine    int
}

// NameKey returns the name key of the note at p: its lowercased base name.
func NameKey(p string) string { return strings.ToLower(path.Base(p)) }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// extracted is the metadata of one note, ready to be stored.
type extracted struct {
	markdown.Meta
	frontmatterJSON string // "" when the note has no usable frontmatter
}

// extract reads the metadata of body. It runs before the transaction, so that
// reading a large note doesn't hold it.
func extract(body string) (extracted, error) {
	m := extracted{Meta: markdown.Parse(body)}
	if m.HasFrontmatter && m.FrontmatterError == "" {
		b, err := json.Marshal(m.Frontmatter)
		if err != nil {
			return extracted{}, err
		}
		m.frontmatterJSON = string(b)
	}
	return m, nil
}

// writeMeta replaces the metadata of note id with m.
func writeMeta(ctx context.Context, tx *sql.Tx, id int64, p string, m extracted) error {
	if _, err := tx.ExecContext(ctx, `UPDATE notes SET name_key = ?, frontmatter_json = ?, frontmatter_error = ?,
  metadata_version = ? WHERE id = ?`, NameKey(p), m.frontmatterJSON, m.FrontmatterError, MetadataVersion, id); err != nil {
		return err
	}
	for _, table := range []string{"note_aliases", "note_tags", "note_headings", "note_links", "note_tasks"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE note_id = ?", id); err != nil {
			return err
		}
	}
	// insert runs q for i in 0..n-1 with id followed by args(i).
	insert := func(q string, n int, args func(i int) []any) error {
		if n == 0 {
			return nil
		}
		st, err := tx.PrepareContext(ctx, q)
		if err != nil {
			return err
		}
		defer st.Close()
		for i := 0; i < n; i++ {
			if _, err := st.ExecContext(ctx, append([]any{id}, args(i)...)...); err != nil {
				return err
			}
		}
		return nil
	}
	if err := insert("INSERT INTO note_aliases (note_id, ord, alias) VALUES (?, ?, ?)", len(m.Aliases),
		func(i int) []any { return []any{i, m.Aliases[i]} }); err != nil {
		return err
	}
	if err := insert("INSERT INTO note_tags (note_id, tag) VALUES (?, ?)", len(m.Tags),
		func(i int) []any { return []any{m.Tags[i]} }); err != nil {
		return err
	}
	if err := insert("INSERT INTO note_headings (note_id, ord, level, text, line) VALUES (?, ?, ?, ?, ?)", len(m.Headings),
		func(i int) []any { h := m.Headings[i]; return []any{i, h.Level, h.Text, h.Line} }); err != nil {
		return err
	}
	if err := insert(`INSERT INTO note_links (note_id, ord, line, kind, embed, raw, target, subpath, display, name_key)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, len(m.Links), func(i int) []any {
		l := m.Links[i]
		return []any{i, l.Line, l.Kind, b2i(l.Embed), l.Raw, l.Target, l.Subpath, l.Display, l.NameKey}
	}); err != nil {
		return err
	}
	return insert(`INSERT INTO note_tasks (note_id, ord, line, status, done, text, heading)
VALUES (?, ?, ?, ?, ?, ?, ?)`, len(m.Tasks), func(i int) []any {
		k := m.Tasks[i]
		return []any{i, k.Line, k.Status, b2i(k.Done), k.Text, k.Heading}
	})
}

// ReindexMetadata re-extracts the metadata of the existing note p from body
// and leaves every other column alone. It returns ErrNotFound when there is
// no row for p.
func (x *Index) ReindexMetadata(ctx context.Context, p, body string) error {
	m, err := extract(body)
	if err != nil {
		return fmt.Errorf("index: reindex metadata %q: %w", p, err)
	}
	err = x.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM notes WHERE path = ?", p).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return writeMeta(ctx, tx, id, p, m)
	})
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("index: reindex metadata %q: %w", p, err)
	}
	return nil
}

// column returns the single string column of every row of q.
func (x *Index) column(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := x.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// NoteMeta returns the frontmatter, aliases and tags of note p, or
// ErrNotFound.
func (x *Index) NoteMeta(ctx context.Context, p string) (NoteMeta, error) {
	var m NoteMeta
	var id int64
	err := x.db.QueryRowContext(ctx, "SELECT id, frontmatter_json, frontmatter_error FROM notes WHERE path = ?", p).
		Scan(&id, &m.FrontmatterJSON, &m.FrontmatterError)
	if errors.Is(err, sql.ErrNoRows) {
		return NoteMeta{}, ErrNotFound
	}
	if err != nil {
		return NoteMeta{}, fmt.Errorf("index: note metadata: %w", err)
	}
	if m.Aliases, err = x.column(ctx, "SELECT alias FROM note_aliases WHERE note_id = ? ORDER BY ord", id); err != nil {
		return NoteMeta{}, fmt.Errorf("index: note metadata: %w", err)
	}
	if m.Tags, err = x.column(ctx, "SELECT tag FROM note_tags WHERE note_id = ? ORDER BY tag", id); err != nil {
		return NoteMeta{}, fmt.Errorf("index: note metadata: %w", err)
	}
	return m, nil
}

// Headings returns the headings of note p in document order.
func (x *Index) Headings(ctx context.Context, p string) ([]markdown.Heading, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT h.level, h.text, h.line FROM note_headings h
JOIN notes n ON n.id = h.note_id WHERE n.path = ? ORDER BY h.ord`, p)
	if err != nil {
		return nil, fmt.Errorf("index: headings: %w", err)
	}
	defer rows.Close()
	out := []markdown.Heading{}
	for rows.Next() {
		var h markdown.Heading
		if err := rows.Scan(&h.Level, &h.Text, &h.Line); err != nil {
			return nil, fmt.Errorf("index: headings: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("index: headings: %w", err)
	}
	return out, nil
}

const linkColumns = "l.line, l.kind, l.embed, l.raw, l.target, l.subpath, l.display, l.name_key"

func scanLink(s scanner, extra ...any) (markdown.Link, error) {
	var l markdown.Link
	err := s.Scan(append(extra, &l.Line, &l.Kind, &l.Embed, &l.Raw, &l.Target, &l.Subpath, &l.Display, &l.NameKey)...)
	return l, err
}

// Links returns the links of note p in document order.
func (x *Index) Links(ctx context.Context, p string) ([]markdown.Link, error) {
	rows, err := x.db.QueryContext(ctx, "SELECT "+linkColumns+` FROM note_links l
JOIN notes n ON n.id = l.note_id WHERE n.path = ? ORDER BY l.ord`, p)
	if err != nil {
		return nil, fmt.Errorf("index: links: %w", err)
	}
	defer rows.Close()
	out := []markdown.Link{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("index: links: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("index: links: %w", err)
	}
	return out, nil
}

// PathsByName returns the paths of the notes whose name key is nameKey, in
// path order.
func (x *Index) PathsByName(ctx context.Context, nameKey string) ([]string, error) {
	out, err := x.column(ctx, "SELECT path FROM notes WHERE name_key = ? ORDER BY path", nameKey)
	if err != nil {
		return nil, fmt.Errorf("index: paths by name: %w", err)
	}
	return out, nil
}

// EachLinkByName calls fn for every link whose name key is nameKey, ordered
// by source path and position, until fn returns false.
func (x *Index) EachLinkByName(ctx context.Context, nameKey string, fn func(SourceLink) (more bool)) error {
	rows, err := x.db.QueryContext(ctx, "SELECT n.path, n.title, "+linkColumns+` FROM note_links l
JOIN notes n ON n.id = l.note_id WHERE l.name_key = ? ORDER BY n.path, l.ord`, nameKey)
	if err != nil {
		return fmt.Errorf("index: links by name: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sl SourceLink
		if sl.Link, err = scanLink(rows, &sl.Source, &sl.SourceTitle); err != nil {
			return fmt.Errorf("index: links by name: %w", err)
		}
		if !fn(sl) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("index: links by name: %w", err)
	}
	return nil
}

// EachTag calls fn for every (tag, note path) pair, ordered by tag and path,
// until fn returns false. With prefix "" it visits every tag; otherwise
// prefix and the tags nested below it.
func (x *Index) EachTag(ctx context.Context, prefix string, fn func(tag, path string) (more bool)) error {
	q := "SELECT t.tag, n.path FROM note_tags t JOIN notes n ON n.id = t.note_id"
	var args []any
	if prefix != "" {
		q += " WHERE " + tagFilter("t.tag")
		args = []any{prefix, prefix, prefix}
	}
	q += " ORDER BY t.tag, n.path"
	rows, err := x.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("index: each tag: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tag, p string
		if err := rows.Scan(&tag, &p); err != nil {
			return fmt.Errorf("index: each tag: %w", err)
		}
		if !fn(tag, p) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("index: each tag: %w", err)
	}
	return nil
}

// EachTask calls fn for every task that f selects, ordered by path and line,
// until fn returns false.
func (x *Index) EachTask(ctx context.Context, f TaskFilter, fn func(TaskRow) (more bool)) error {
	q := `SELECT n.path, k.line, k.status, k.done, k.text, k.heading FROM note_tasks k
JOIN notes n ON n.id = k.note_id WHERE 1 = 1`
	var args []any
	switch f.Status {
	case "open":
		q += " AND k.done = 0"
	case "done":
		q += " AND k.done = 1"
	case "all":
	default:
		return fmt.Errorf("index: each task: unknown status %q", f.Status)
	}
	switch {
	case f.Path != "":
		q += " AND n.path = ?"
		args = append(args, f.Path)
	case f.Folder != "":
		q += " AND " + folderFilter("n.path")
		args = append(args, f.Folder, f.Folder)
	}
	if f.AfterPath != "" {
		q += " AND (n.path > ? OR (n.path = ? AND k.line > ?))"
		args = append(args, f.AfterPath, f.AfterPath, f.AfterLine)
	}
	q += " ORDER BY n.path, k.line, k.ord"
	rows, err := x.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("index: each task: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r TaskRow
		if err := rows.Scan(&r.Path, &r.Line, &r.Status, &r.Done, &r.Text, &r.Heading); err != nil {
			return fmt.Errorf("index: each task: %w", err)
		}
		if !fn(r) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("index: each task: %w", err)
	}
	return nil
}
