package configdb

import (
	"database/sql"
	"errors"
)

// KeySetAfterSeed reports whether a stored key was set on its own after the
// store's first write.
//
// Defaults are seeded together with the store and keep that first stamp until
// their value changes: a save only upserts the keys whose value changed, and
// one transaction stamps all of its upserts alike. So a key that still carries
// the oldest stamp in the store is a seeded default, and so is a key that
// moved in a bulk write with other keys (a later version seeding its new
// fields, a restore). A key whose stamp is later than the first one and is
// shared by no other key was written on its own: a choice somebody made with
// a switch, a command or a tool. A missing store or key reports false: there
// is no stored choice to keep.
func KeySetAfterSeed(path, key string) (bool, error) {
	if !fileExists(path) {
		return false, nil
	}
	db, release, err := openPooled(path)
	if err != nil {
		return false, err
	}
	defer release()
	var stamp int64
	if err := db.QueryRow(`SELECT updated_at FROM config_entries WHERE key=?`, key).Scan(&stamp); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	var first sql.NullInt64
	if err := db.QueryRow(`SELECT MIN(updated_at) FROM config_entries`).Scan(&first); err != nil {
		return false, err
	}
	if !first.Valid || stamp <= first.Int64 {
		return false, nil
	}
	var atStamp int
	if err := db.QueryRow(`SELECT COUNT(*) FROM config_entries WHERE updated_at=?`, stamp).Scan(&atStamp); err != nil {
		return false, err
	}
	return atStamp == 1, nil
}
