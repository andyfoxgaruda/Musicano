package musicano

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

type trashRecord struct {
	key                     string
	track, library          int64
	original, stored, state string
}

func (a *App) commitTrash(item trashRecord, restore bool) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if restore {
		_, err = tx.Exec("UPDATE tracks SET available=1,path=? WHERE id=?", item.original, item.track)
		if err == nil {
			_, err = tx.Exec("DELETE FROM trash WHERE id=?", item.key)
		}
	} else {
		_, err = tx.Exec("UPDATE tracks SET available=0,path=? WHERE id=?", item.stored, item.track)
		if err == nil {
			_, err = tx.Exec("UPDATE trash SET state='ready' WHERE id=?", item.key)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (a *App) recoverTrash(ctx context.Context) {
	rows, err := a.db.QueryContext(ctx, "SELECT id,track_id,library_id,path,stored_path,state FROM trash WHERE state<>'ready'")
	if err != nil {
		a.log.Error("could not query interrupted trash operations")
		return
	}
	var items []trashRecord
	for rows.Next() {
		var item trashRecord
		if err = rows.Scan(&item.key, &item.track, &item.library, &item.original, &item.stored, &item.state); err != nil {
			break
		}
		items = append(items, item)
	}
	err = errors.Join(err, rows.Err(), rows.Close())
	if err != nil {
		a.log.Error("could not read interrupted trash operations")
		return
	}
	for _, item := range items {
		if err = a.recoverTrashRecord(item); err != nil {
			a.log.Warn("interrupted trash operation requires inspection", "trash_id", item.key)
		}
	}
}

func (a *App) recoverTrashRecord(item trashRecord) error {
	lib, exists := a.lookupLibrary(item.library)
	if !exists {
		return fs.ErrNotExist
	}
	if !safePath(item.original) || !safeSegment(item.key) || item.stored != internalDirectory+"/trash-"+item.key {
		return fs.ErrInvalid
	}
	root := lib.root
	if err := preparePrivate(root); err != nil {
		return err
	}
	if err := checkPath(root, item.original, true); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	orig, stored := filepath.FromSlash(item.original), filepath.FromSlash(item.stored)
	origInfo, origErr := root.Lstat(orig)
	storedInfo, storedErr := root.Lstat(stored)
	origExists, storedExists := origErr == nil, storedErr == nil
	if (!origExists && !errors.Is(origErr, fs.ErrNotExist)) || (!storedExists && !errors.Is(storedErr, fs.ErrNotExist)) ||
		(origExists && !origInfo.Mode().IsRegular()) || (storedExists && !storedInfo.Mode().IsRegular()) {
		return fs.ErrPermission
	}
	if origExists && storedExists {
		if !os.SameFile(origInfo, storedInfo) {
			if item.state == "restoring" {
				_, err := a.db.Exec("UPDATE trash SET state='ready' WHERE id=?", item.key)
				return err
			}
			return fs.ErrExist
		}
		// An interrupted link/unlink left two names for one file.
		if err := root.Remove(stored); err != nil {
			return err
		}
		storedExists = false
	}
	if !origExists && !storedExists {
		return fs.ErrNotExist
	}
	if item.state == "pending" {
		if storedExists {
			return a.commitTrash(item, false)
		}
		_, err := a.db.Exec("DELETE FROM trash WHERE id=?", item.key)
		return err
	}
	if origExists {
		return a.commitTrash(item, true)
	}
	_, err := a.db.Exec("UPDATE trash SET state='ready' WHERE id=?", item.key)
	return err
}
