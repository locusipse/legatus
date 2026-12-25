// Package archive unpacks a component's gzipped tar into a directory,
// refusing any entry that would land outside it.
package archive

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// Unpack reads a gzipped tar from r into dest, which must exist. Regular
// files, directories, and symbolic and hard links that stay inside dest are
// unpacked; absolute names, names with "..", names under a link, links that
// leave dest and every other entry type are refused.
func Unpack(r io.Reader, dest string) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	var links []string
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("read gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return followed(root, links)
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}
		name, err := inside(hdr.Name)
		if err != nil {
			return err
		}
		if name == "." {
			continue
		}
		if err := noLinkAbove(root, name); err != nil {
			return fmt.Errorf("unpack %s: %w", hdr.Name, err)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := noLink(root, name); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
			if err := root.MkdirAll(name, 0o755); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
		case tar.TypeReg:
			if err := writeFile(root, name, tr, os.FileMode(hdr.Mode)&0o777); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
		case tar.TypeSymlink:
			if path.IsAbs(hdr.Linkname) {
				return fmt.Errorf("unpack %s: absolute link target %s", hdr.Name, hdr.Linkname)
			}
			if _, err := inside(path.Join(path.Dir(name), hdr.Linkname)); err != nil {
				return fmt.Errorf("unpack %s: link leaves the archive: %s", hdr.Name, hdr.Linkname)
			}
			if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
			if err := root.Symlink(hdr.Linkname, name); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
			links = append(links, name)
		case tar.TypeLink:
			src, err := inside(hdr.Linkname)
			if err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
			if err := noLinkAbove(root, src); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
			if err := noLink(root, src); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
			if err := root.Link(src, name); err != nil {
				return fmt.Errorf("unpack %s: %w", hdr.Name, err)
			}
		case tar.TypeXGlobalHeader:
			continue
		default:
			return fmt.Errorf("unpack %s: unsupported entry type %q", hdr.Name, hdr.Typeflag)
		}
	}
}

// noLinkAbove refuses a name one of whose folders is a link: its place
// would not be the one its text says.
func noLinkAbove(root *os.Root, name string) error {
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if err := noLink(root, dir); err != nil {
			return err
		}
	}
	return nil
}

// noLink refuses a name that is a link. A missing one is none.
func noLink(root *os.Root, name string) error {
	st, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link in the archive", name)
	}
	return nil
}

// followed refuses a link that leaves the folder when it is followed, which
// one that goes through another link can do although its text stays inside.
// It runs after the last entry, when every link is in place.
func followed(root *os.Root, links []string) error {
	for _, name := range links {
		if _, err := root.Stat(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("unpack %s: link leaves the archive: %w", name, err)
		}
	}
	return nil
}

// inside cleans an archive name and refuses one that is absolute or climbs
// out with "..".
func inside(name string) (string, error) {
	if path.IsAbs(name) {
		return "", fmt.Errorf("absolute name in archive: %s", name)
	}
	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("name leaves the archive: %s", name)
	}
	return clean, nil
}

func writeFile(root *os.Root, name string, r io.Reader, perm os.FileMode) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
