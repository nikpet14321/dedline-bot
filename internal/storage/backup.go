package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const backupPrefix, backupSuffix = "state-", ".json"

// BackupDir — папка резервных копий рядом с файлом состояния.
func (st *Store) BackupDir() string {
	return filepath.Join(filepath.Dir(st.path), "backups")
}

// Backup раз в день сохраняет копию состояния в BackupDir()/state-ГГГГ-ММ-ДД.json
// и оставляет только keep последних копий (более старые копии удаляются).
// Возвращает путь к новой копии или "" — если копия за этот день уже есть.
func (st *Store) Backup(day time.Time, keep int) (string, error) {
	dir := st.BackupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(dir, backupPrefix+day.Format("2006-01-02")+backupSuffix)
	if _, err := os.Stat(name); err == nil {
		return "", nil
	}

	st.mu.Lock()
	data, err := json.MarshalIndent(st.s, "", "  ")
	st.mu.Unlock()
	if err != nil {
		return "", err
	}
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, name); err != nil {
		return "", err
	}
	return name, st.pruneBackups(keep)
}

// Backups — имена копий от старых к новым.
func (st *Store) Backups() []string {
	entries, err := os.ReadDir(st.BackupDir())
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, backupPrefix) && strings.HasSuffix(n, backupSuffix) {
			names = append(names, n)
		}
	}
	sort.Strings(names) // дата в имени — сортировка по имени = по времени
	return names
}

func (st *Store) pruneBackups(keep int) error {
	names := st.Backups()
	if keep < 1 || len(names) <= keep {
		return nil
	}
	for _, n := range names[:len(names)-keep] {
		if err := os.Remove(filepath.Join(st.BackupDir(), n)); err != nil {
			return err
		}
	}
	return nil
}
