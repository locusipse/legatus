package migrate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// backupNumber names one backup in Centurion's backups folder.
var backupNumber = regexp.MustCompile(`^[0-9]{6,}$`)

// aside says whether the database at rel under dir is one nothing runs on: a
// file of a finished backup, which Centurion writes as
// backups/<database>/<number>/{engine,store}.db beside a copy.json, or a
// database of an eval, which has the eval's own workflow in bundles/eval/ beside it.
// A run left in one cannot sensibly be finished. Whatever lacks those marks is
// taken to be in use.
func aside(dir, rel string) bool {
	name, folder := filepath.Base(rel), filepath.Dir(rel)
	switch name {
	case "engine.db", "store.db":
		if backupNumber.MatchString(filepath.Base(folder)) && filepath.Base(filepath.Dir(filepath.Dir(folder))) == "backups" {
			if _, err := os.Stat(filepath.Join(dir, folder, "copy.json")); err == nil {
				return true
			}
		}
	}
	if name != "centurion.db" && name != "store.db" {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, folder, "bundles", "eval", "eval_file.lua")); err != nil {
		return false
	}
	main, err := os.ReadFile(filepath.Join(dir, folder, "bundles", "eval", "main.lua"))
	return err == nil && strings.Contains(string(main), `require("centurion.eval")`)
}
