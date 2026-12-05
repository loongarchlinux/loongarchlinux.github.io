package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseRepoDB(t *testing.T) {
	desc := `%FILENAME%
foo-1.0-1-loong64.pkg.tar.zst

%NAME%
foo

%BASE%
foo

%VERSION%
1.0-1

%DESC%
Foo package

%CSIZE%
123

%ISIZE%
456

%URL%
https://example.com/foo

%LICENSE%
MIT
Apache-2.0

%ARCH%
loong64

%BUILDDATE%
1700000000

%PACKAGER%
Someone <a@b>

%GROUPS%
base

%DEPENDS%
glibc>=2.38
bar

%OPTDEPENDS%
baz: optional
`
	noBase := `%NAME%
standalone

%VERSION%
2.0-1

%ARCH%
any
`

	path := filepath.Join(t.TempDir(), "test.db")
	writeRepoDB(t, path, map[string]string{
		"foo-1.0-1/desc":        desc,
		"standalone-2.0-1/desc": noBase,
	})

	entries, err := parseRepoDB(path)
	if err != nil {
		t.Fatalf("parseRepoDB: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	byName := make(map[string]repoEntry, len(entries))
	for _, entry := range entries {
		byName[entry.Name] = entry
	}

	foo, ok := byName["foo"]
	if !ok {
		t.Fatalf("foo missing from %+v", entries)
	}
	if foo.Base != "foo" || foo.Version != "1.0-1" {
		t.Errorf("unexpected package: %+v", foo)
	}
	if foo.CompressedSize != 123 || foo.InstalledSize != 456 {
		t.Errorf("sizes = %d/%d, want 123/456", foo.CompressedSize, foo.InstalledSize)
	}
	if !foo.BuildDate.Equal(time.Unix(1700000000, 0)) {
		t.Errorf("BuildDate = %v", foo.BuildDate)
	}
	if !equalStrings(foo.Licenses, []string{"MIT", "Apache-2.0"}) {
		t.Errorf("Licenses = %v", foo.Licenses)
	}
	if !equalStrings(foo.Depends, []string{"glibc>=2.38", "bar"}) {
		t.Errorf("Depends = %v", foo.Depends)
	}
	if foo.FileName != "foo-1.0-1-loong64.pkg.tar.zst" {
		t.Errorf("FileName = %q", foo.FileName)
	}

	standalone, ok := byName["standalone"]
	if !ok {
		t.Fatalf("standalone missing from %+v", entries)
	}
	if standalone.Base != "standalone" {
		t.Errorf("missing BASE should fall back to NAME, got %q", standalone.Base)
	}
}

func writeRepoDB(t *testing.T, path string, descs map[string]string) {
	t.Helper()

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range descs {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestParseDesc(t *testing.T) {
	fields := parseDesc([]byte("%NAME%\nfoo\n\n%LICENSE%\nMIT\nGPL\n"))
	if got := firstField(fields, "NAME"); got != "foo" {
		t.Errorf("NAME = %q", got)
	}
	if got := strings.Join(fields["LICENSE"], ","); got != "MIT,GPL" {
		t.Errorf("LICENSE = %q", got)
	}
}
