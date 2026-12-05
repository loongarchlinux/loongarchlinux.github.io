package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// repoEntry is one package description from a pacman sync database.
type repoEntry struct {
	Name           string
	Base           string
	Version        string
	Description    string
	URL            string
	FileName       string
	Arch           string
	CompressedSize int64
	InstalledSize  int64
	BuildDate      time.Time
	Packager       string
	Groups         Strlist
	Licenses       Strlist
	Conflicts      Strlist
	Provides       Strlist
	Replaces       Strlist
	Depends        Strlist
	OptDepends     Strlist
	MakeDepends    Strlist
	CheckDepends   Strlist
}

// parseRepoDB reads a gzip-compressed pacman sync database and returns the
// package descriptions it contains. It replaces the libalpm dependency used by
// earlier versions of this server.
func parseRepoDB(path string) ([]repoEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	var entries []repoEntry
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg || !strings.HasSuffix(hdr.Name, "/desc") {
			continue
		}

		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		entries = append(entries, repoEntryFromDesc(parseDesc(data)))
	}
	return entries, nil
}

func parseDesc(data []byte) map[string][]string {
	fields := make(map[string][]string)
	key := ""

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "%") && strings.HasSuffix(line, "%") && len(line) > 2 {
			key = strings.Trim(line, "%")
			if _, ok := fields[key]; !ok {
				fields[key] = nil
			}
			continue
		}
		if line == "" {
			key = ""
			continue
		}
		if key != "" {
			fields[key] = append(fields[key], line)
		}
	}

	return fields
}

func repoEntryFromDesc(fields map[string][]string) repoEntry {
	name := firstField(fields, "NAME")
	base := firstField(fields, "BASE")
	if base == "" {
		base = name
	}

	return repoEntry{
		Name:           name,
		Base:           base,
		Version:        firstField(fields, "VERSION"),
		Description:    firstField(fields, "DESC"),
		URL:            firstField(fields, "URL"),
		FileName:       firstField(fields, "FILENAME"),
		Arch:           firstField(fields, "ARCH"),
		CompressedSize: intField(fields, "CSIZE"),
		InstalledSize:  intField(fields, "ISIZE"),
		BuildDate:      time.Unix(intField(fields, "BUILDDATE"), 0),
		Packager:       firstField(fields, "PACKAGER"),
		Groups:         Strlist(fields["GROUPS"]),
		Licenses:       Strlist(fields["LICENSE"]),
		Conflicts:      Strlist(fields["CONFLICTS"]),
		Provides:       Strlist(fields["PROVIDES"]),
		Replaces:       Strlist(fields["REPLACES"]),
		Depends:        Strlist(fields["DEPENDS"]),
		OptDepends:     stripOptDepends(fields["OPTDEPENDS"]),
		MakeDepends:    Strlist(fields["MAKEDEPENDS"]),
		CheckDepends:   Strlist(fields["CHECKDEPENDS"]),
	}
}

// stripOptDepends removes the ": description" suffix that pacman allows on
// optional dependencies, matching what libalpm returned before.
func stripOptDepends(values []string) Strlist {
	out := make(Strlist, 0, len(values))
	for _, value := range values {
		if i := strings.Index(value, ": "); i >= 0 {
			value = value[:i]
		}
		out = append(out, value)
	}
	return out
}

func firstField(fields map[string][]string, key string) string {
	if values := fields[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func intField(fields map[string][]string, key string) int64 {
	value := firstField(fields, key)
	if value == "" {
		return 0
	}
	i, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return i
}
