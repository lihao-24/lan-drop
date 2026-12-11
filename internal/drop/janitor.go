package drop

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

func (a *App) clean(now time.Time) error {
	return errors.Join(a.pruneMessages(now), a.pruneUploads(now))
}

func (a *App) pruneMessages(now time.Time) error {
	a.mutations.Lock()
	defer a.mutations.Unlock()
	used, err := a.db.usedBytes()
	if err != nil {
		return err
	}
	rows, err := a.db.Query(`SELECT m.id,m.created_at,coalesce(sum(a.size),0)
		FROM messages m LEFT JOIN attachments a ON a.message_id=m.id WHERE m.pinned=0
		GROUP BY m.id ORDER BY m.created_at,m.id`)
	if err != nil {
		return err
	}
	type candidate struct {
		id     string
		millis int64
		size   int64
	}
	remove := []candidate{}
	cutoff := now.AddDate(0, 0, -a.cfg.RetentionDays).UnixMilli()
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.millis, &c.size); err != nil {
			rows.Close()
			return err
		}
		if c.millis < cutoff || used > a.cfg.MaxBytes {
			remove = append(remove, c)
			used -= c.size
		}
	}
	rows.Close()
	err = rows.Err()
	for _, c := range remove {
		err = errors.Join(err, a.removeMessage(c.id))
	}
	if len(remove) > 0 {
		a.broadcastStorage()
	}
	return err
}

func (a *App) pruneUploads(now time.Time) error {
	root := filepath.Join(a.cfg.DataDir, "tmp")
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		id := entry.Name()
		if !validID(id) {
			continue
		}
		lock := a.uploadLock(id)
		if !lock.TryLock() {
			continue
		}
		path := filepath.Join(root, id)
		info, statErr := os.Stat(path)
		switch {
		case statErr == nil && now.Sub(info.ModTime()) > uploadLifetime:
			err = errors.Join(err, a.removeStaging(path))
		case statErr != nil && !os.IsNotExist(statErr):
			err = errors.Join(err, statErr)
		}
		lock.Unlock()
	}
	return err
}
