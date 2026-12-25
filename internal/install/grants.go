package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/locusipse/legatus/internal/atomicfile"
)

// Centurion grants a program and a folder by absolute path, so a release's
// bundles name them by these words, which the install replaces with the paths
// of its home. The result is the same for every run of an install.
const (
	grantProgram = `"@LGTS@"` // bin/lgts
	grantWork    = `"@WORK@"` // work/
)

// renderGrants writes the paths of the home into the bundles under dir, the
// unpacked folder of Legatus's workflows, when there is one.
func (in *Installer) renderGrants(dir string) error {
	bundles, err := filepath.Glob(filepath.Join(dir, "*", "bundle.json"))
	if err != nil {
		return err
	}
	for _, p := range bundles {
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link", p)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for word, path := range map[string]string{grantProgram: in.path("bin", Program), grantWork: in.path("work")} {
			value, err := json.Marshal(path)
			if err != nil {
				return err
			}
			data = bytes.ReplaceAll(data, []byte(word), value)
		}
		if err := atomicfile.Write(p, data, st.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}
