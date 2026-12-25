package install

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/locusipse/legatus/internal/release"
)

// stageShares removes the .<name>.new and .<name>.old entries an earlier run
// left in share/, then copies each share/ entry of the release under root to
// share/.<name>.new. On failure it removes what it copied.
func (in *Installer) stageShares(root string, assets []release.Asset, p *plan) error {
	_, err := os.Lstat(p.shareDir)
	p.hadShare = err == nil
	if p.hadShare {
		for _, n := range sortedKeys(p.known) {
			for _, left := range []string{"." + n + ".new", "." + n + ".old"} {
				path := filepath.Join(p.shareDir, left)
				if _, err := os.Lstat(path); err != nil {
					continue
				}
				if err := os.RemoveAll(path); err != nil {
					return fmt.Errorf("remove %s, left by an earlier run: %w", path, err)
				}
				in.say("removed share/%s, left by an earlier run", left)
			}
		}
	}
	for _, a := range assets {
		for _, n := range p.shares[a.Component] {
			if err := os.MkdirAll(p.shareDir, 0o755); err != nil {
				p.dropStagedShares()
				return fmt.Errorf("create %s: %w", p.shareDir, err)
			}
			src := filepath.Join(root, a.Component, "share", n)
			if err := copyTree(src, filepath.Join(p.shareDir, "."+n+".new")); err != nil {
				p.dropStagedShares()
				return fmt.Errorf("copy share/%s: %w", n, err)
			}
		}
	}
	return nil
}

// dropStagedShares removes the share/.<name>.new copies, and share/ if this
// run made it and it is empty.
func (p *plan) dropStagedShares() {
	for _, names := range p.shares {
		for _, n := range names {
			os.RemoveAll(filepath.Join(p.shareDir, "."+n+".new"))
		}
	}
	if !p.hadShare {
		os.Remove(p.shareDir) // only if empty
	}
}

// copyTree copies src to dst, which must not exist: regular files with their
// permissions, directories, and links as links. It refuses any other kind of
// file. Nothing is hard-linked, so neither copy changes the other.
func copyTree(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	mode := st.Mode()
	switch {
	case mode&fs.ModeSymlink != 0:
		t, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(t, dst)
	case mode.IsDir():
		if err := os.Mkdir(dst, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		return os.Chmod(dst, mode.Perm())
	case mode.IsRegular():
		return copyFile(src, dst, mode.Perm())
	default:
		return fmt.Errorf("%s is not a regular file, directory or link", src)
	}
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := out.Chmod(perm); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
