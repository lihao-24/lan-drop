package drop

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS messages (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL CHECK (kind IN ('text', 'image', 'file', 'mixed')),
	content TEXT NOT NULL,
	sender_name TEXT NOT NULL,
	pinned INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS messages_order ON messages(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS messages_cleanup ON messages(pinned, created_at, id);
CREATE TABLE IF NOT EXISTS attachments (
	id TEXT PRIMARY KEY,
	message_id TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	position INTEGER NOT NULL,
	filename TEXT NOT NULL,
	mime_type TEXT NOT NULL,
	size INTEGER NOT NULL,
	storage_path TEXT NOT NULL,
	thumb_path TEXT NOT NULL,
	width INTEGER NOT NULL,
	height INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS attachments_message ON attachments(message_id, position);
`

type Message struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"`
	Content     string       `json:"content,omitempty"`
	SenderName  string       `json:"sender_name"`
	Pinned      bool         `json:"pinned"`
	CreatedAt   time.Time    `json:"created_at"`
	Attachments []Attachment `json:"attachments"`
}

type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	MIMEType    string `json:"mime_type"`
	Size        int64  `json:"size"`
	StoragePath string `json:"storage_path"`
	ThumbPath   string `json:"thumb_path,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
}

type store struct{ *sql.DB }

func openStore(root string) (store, error) {
	path, err := filepath.Abs(filepath.Join(root, "app.db"))
	if err != nil {
		return store{}, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return store{}, err
	}
	db.SetMaxOpenConns(4)
	if _, err = db.Exec("PRAGMA journal_mode = WAL"); err == nil {
		_, err = db.Exec(schema)
	}
	if err != nil {
		db.Close()
	}
	return store{db}, err
}

func (s store) insert(m Message) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO messages(id,kind,content,sender_name,pinned,created_at)
		VALUES (?,?,?,?,?,?)`, m.ID, m.Kind, m.Content, m.SenderName, m.Pinned, m.CreatedAt.UnixMilli())
	if err != nil {
		return err
	}
	for i, a := range m.Attachments {
		_, err = tx.Exec(`INSERT INTO attachments
			(id,message_id,position,filename,mime_type,size,storage_path,thumb_path,width,height)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, a.ID, m.ID, i, a.Filename, a.MIMEType, a.Size,
			a.StoragePath, a.ThumbPath, a.Width, a.Height)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

const messageSelect = `SELECT m.id,m.kind,m.content,m.sender_name,m.pinned,m.created_at,
	coalesce(a.id,''),coalesce(a.filename,''),coalesce(a.mime_type,''),coalesce(a.size,0),
	coalesce(a.storage_path,''),coalesce(a.thumb_path,''),coalesce(a.width,0),coalesce(a.height,0)
	FROM messages m LEFT JOIN attachments a ON a.message_id=m.id`

func (s store) messages(where string, args ...any) ([]Message, error) {
	rows, err := s.Query(messageSelect+where+" ORDER BY m.created_at DESC, m.id DESC, a.position", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []Message{}
	for rows.Next() {
		var m Message
		var a Attachment
		var unixMillis int64
		if err := rows.Scan(&m.ID, &m.Kind, &m.Content, &m.SenderName, &m.Pinned, &unixMillis,
			&a.ID, &a.Filename, &a.MIMEType, &a.Size, &a.StoragePath, &a.ThumbPath, &a.Width, &a.Height); err != nil {
			return nil, err
		}
		if len(messages) == 0 || messages[len(messages)-1].ID != m.ID {
			m.CreatedAt = time.UnixMilli(unixMillis).UTC()
			m.Attachments = []Attachment{}
			messages = append(messages, m)
		}
		if a.ID != "" {
			last := &messages[len(messages)-1]
			last.Attachments = append(last.Attachments, a)
		}
	}
	return messages, rows.Err()
}

func (s store) message(id string) (Message, error) {
	messages, err := s.messages(" WHERE m.id=?", id)
	if err == nil && len(messages) == 0 {
		err = sql.ErrNoRows
	}
	if err != nil {
		return Message{}, err
	}
	return messages[0], nil
}

func (s store) list(filter, keyword string) ([]Message, error) {
	terms := []string{}
	args := []any{}
	switch filter {
	case "text":
		terms = append(terms, "m.kind='text'")
	case "image":
		terms = append(terms, "EXISTS (SELECT 1 FROM attachments x WHERE x.message_id=m.id AND x.mime_type LIKE 'image/%')")
	case "file":
		terms = append(terms, "EXISTS (SELECT 1 FROM attachments x WHERE x.message_id=m.id AND x.mime_type NOT LIKE 'image/%')")
	case "pinned":
		terms = append(terms, "m.pinned=1")
	}
	if keyword != "" {
		terms = append(terms, `(instr(lower(m.content),lower(?))>0 OR EXISTS
			(SELECT 1 FROM attachments x WHERE x.message_id=m.id AND instr(lower(x.filename),lower(?))>0))`)
		args = append(args, keyword, keyword)
	}
	where := ""
	if len(terms) > 0 {
		where = " WHERE " + strings.Join(terms, " AND ")
	}
	return s.messages(where, args...)
}

func (s store) attachment(id string) (Attachment, error) {
	var a Attachment
	err := s.QueryRow(`SELECT id,filename,mime_type,size,storage_path,thumb_path,width,height
		FROM attachments WHERE id=?`, id).Scan(&a.ID, &a.Filename, &a.MIMEType, &a.Size,
		&a.StoragePath, &a.ThumbPath, &a.Width, &a.Height)
	return a, err
}

func (s store) usedBytes() (int64, error) {
	var used int64
	err := s.QueryRow("SELECT coalesce(sum(size),0) FROM attachments").Scan(&used)
	return used, err
}

// A process exit between placing files and committing SQLite can leave directories behind.
func (a *App) sweepOrphans() error {
	for _, name := range []string{"uploads", "thumbs"} {
		root := filepath.Join(a.cfg.DataDir, name)
		entries, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			var exists int
			err = a.db.QueryRow("SELECT 1 FROM messages WHERE id=?", entry.Name()).Scan(&exists)
			if errors.Is(err, sql.ErrNoRows) {
				err = os.RemoveAll(filepath.Join(root, entry.Name()))
			}
			if err != nil {
				return fmt.Errorf("sweep %s: %w", name, err)
			}
		}
	}
	return nil
}
