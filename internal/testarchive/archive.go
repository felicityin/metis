// Package testarchive extracts repository test vectors into test directories.
package testarchive

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Extract unpacks the named files, or the entire archive if names is empty.
func Extract(t testing.TB, archive, dest string, names ...string) {
	t.Helper()
	if err := extract(archive, dest, names...); err != nil {
		t.Fatalf("extract %s: %v", archive, err)
	}
}

func extract(archive, dest string, names ...string) error {
	file, err := os.Open(archive) // #nosec G304 -- tests supply the repository fixture path.
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	pending := make(map[string]bool, len(names))
	for _, name := range names {
		pending[name] = true
	}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(names) != 0 && !pending[header.Name] {
			continue
		}
		if err := extractEntry(dest, header, reader); err != nil {
			return err
		}
		if header.Typeflag == tar.TypeReg {
			delete(pending, header.Name)
		}
	}
	for _, name := range names {
		if pending[name] {
			return fmt.Errorf("missing entry %q", name)
		}
	}
	return nil
}

func extractEntry(dest string, header *tar.Header, reader io.Reader) error {
	name := filepath.FromSlash(header.Name)
	if !filepath.IsLocal(name) {
		return fmt.Errorf("invalid entry path %q", header.Name)
	}
	path := filepath.Join(dest, name)
	switch header.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(path, 0o700)
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o600)
	default:
		return fmt.Errorf("unsupported entry %q of type %d", header.Name, header.Typeflag)
	}
}
