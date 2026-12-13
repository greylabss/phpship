package store

const settingsSchema = `
CREATE TABLE IF NOT EXISTS settings (
	key TEXT NOT NULL PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
`

// GetSetting reads one platform setting. It returns sql.ErrNoRows when
// the key was never set.
func (s *Store) GetSetting(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if err != nil {
		return "", err
	}
	return v, nil
}

// SetSetting creates or replaces one platform setting.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
