package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// WriteMCPConfig keeps the first backup, including across repeated init and
// uninstall. Creation is exclusive, so a pre-existing backup is never opened
// for writing. The caller has already checked the complete edited document.
func WriteMCPConfig(path string, before, after []byte) error {
	bak := path + ".ctxw-bak"
	f, err := os.OpenFile(bak, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, writeErr := f.Write(before)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			_ = os.Remove(bak)
			return err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	return replaceIfUnchanged(path, before, after)
}

// ClaudeMCPConfigPath locates the server list for a profile. Claude's
// default ~/.claude.json is a sibling, custom profiles use an in-dir file.
func ClaudeMCPConfigPath(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(dir) == filepath.Join(home, ".claude") {
		return filepath.Join(home, ".claude.json")
	}
	return filepath.Join(dir, ".claude.json")
}
