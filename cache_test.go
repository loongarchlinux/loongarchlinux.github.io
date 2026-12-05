package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCachePackageHeaders(t *testing.T) {
	al := newTestArchLoong(t)
	seedTestPackage(t, al)
	al.setDataVersion(1700000000)
	router := al.SetupRouter()

	w := get(t, router, "/api/v1/packages/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=300") {
		t.Errorf("Cache-Control = %q, want max-age=300", cc)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	if lm := w.Header().Get("Last-Modified"); lm == "" {
		t.Error("missing Last-Modified")
	}

	w = get(t, router, "/api/v1/packages/", map[string]string{"If-None-Match": etag})
	if w.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304 (body: %s)", w.Code, w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Errorf("304 body = %q, want empty", w.Body.String())
	}
}

func TestCacheMirrorVariesByAccept(t *testing.T) {
	al := newTestArchLoong(t)
	router := al.SetupRouter()

	jsonResp := get(t, router, "/api/v1/mirrorlist/", map[string]string{"Accept": "application/json"})
	textResp := get(t, router, "/api/v1/mirrorlist/", nil)

	jsonETag := jsonResp.Header().Get("ETag")
	textETag := textResp.Header().Get("ETag")
	if jsonETag == "" || textETag == "" {
		t.Fatal("missing ETag")
	}
	if jsonETag == textETag {
		t.Errorf("JSON and text mirrorlists share ETag %q", jsonETag)
	}
	if vary := jsonResp.Header().Get("Vary"); !strings.Contains(vary, "Accept") {
		t.Errorf("Vary = %q, want Accept", vary)
	}

	w := get(t, router, "/api/v1/mirrorlist/", map[string]string{
		"Accept":        "application/json",
		"If-None-Match": jsonETag,
	})
	if w.Code != http.StatusNotModified {
		t.Errorf("conditional mirrorlist status = %d, want 304", w.Code)
	}
}

func TestVersionCache(t *testing.T) {
	var hits int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		fmt.Fprint(w, "version: 2026.10.14\nisofile: archlinux-2026.10.14-loong64.iso\n")
	}))
	defer upstream.Close()

	al := newTestArchLoong(t)
	al.setMirrors([]string{upstream.URL})
	router := al.SetupRouter()

	first := get(t, router, "/api/v1/version/", nil)
	if first.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", first.Code, first.Body.String())
	}
	if cc := first.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=60") {
		t.Errorf("Cache-Control = %q, want max-age=60", cc)
	}

	second := get(t, router, "/api/v1/version/", nil)
	if second.Code != http.StatusOK {
		t.Fatalf("second status = %d, want 200", second.Code)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("upstream requests = %d, want 1 (cached)", got)
	}

	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	third := get(t, router, "/api/v1/version/", map[string]string{"If-None-Match": etag})
	if third.Code != http.StatusNotModified {
		t.Errorf("conditional version status = %d, want 304", third.Code)
	}
}

func TestPackageFilesCacheLRU(t *testing.T) {
	c := newPackageFilesCache(1000, 2)
	c.add("a", []string{"one"})
	c.add("b", []string{"two"})

	if _, ok := c.get("a"); !ok {
		t.Fatal("entry a missing")
	}
	c.add("c", []string{"three"}) // b is now the least recently used

	if _, ok := c.get("b"); ok {
		t.Error("entry b should have been evicted")
	}
	if _, ok := c.get("a"); !ok {
		t.Error("entry a should still be present")
	}
	if _, ok := c.get("c"); !ok {
		t.Error("entry c missing")
	}

	small := newPackageFilesCache(10, 10)
	small.add("big", []string{"01234567890123456789"})
	if _, ok := small.get("big"); ok {
		t.Error("oversized entry should not be cached")
	}
}

func TestPackageFilesDBCache(t *testing.T) {
	al := newTestArchLoong(t)
	al.cfg.RepoDir = t.TempDir()

	archive := filepath.Join(al.cfg.RepoDir, "sync", "testrepo.files")
	writeFilesArchive(t, archive, "pkg-1.0-1", []string{"usr/", "usr/bin/", "usr/bin/pkg"})

	files, err := al.getPackageFiles("testrepo", "loong64", "pkg", "1.0-1")
	if err != nil {
		t.Fatalf("getPackageFiles: %v", err)
	}
	if len(files) != 3 || files[2] != "usr/bin/pkg" {
		t.Fatalf("files = %v", files)
	}

	var rows []FileCache
	if err := al.db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("file cache rows = %d, want 1", len(rows))
	}

	// Remove the archive and the in-memory cache: the list must come from SQLite.
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	al.filesCache.reset()

	cached, err := al.getPackageFiles("testrepo", "loong64", "pkg", "1.0-1")
	if err != nil {
		t.Fatalf("getPackageFiles from database: %v", err)
	}
	if !equalStrings(cached, files) {
		t.Errorf("cached files = %v, want %v", cached, files)
	}
}

func writeFilesArchive(t *testing.T, path, pkg string, files []string) {
	t.Helper()

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	content := "%FILES%\n" + strings.Join(files, "\n") + "\n"
	hdr := &tar.Header{
		Name:     pkg + "/files",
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

func TestETagMatch(t *testing.T) {
	const etag = `W/"abc-123"`
	tests := []struct {
		header string
		want   bool
	}{
		{"", false},
		{etag, true},
		{`"abc-123"`, true},
		{`W/"other", W/"abc-123"`, true},
		{"*", true},
		{`W/"other"`, false},
	}
	for _, tt := range tests {
		if got := etagMatch(tt.header, etag); got != tt.want {
			t.Errorf("etagMatch(%q) = %v, want %v", tt.header, got, tt.want)
		}
	}
}

func TestFileListEncoding(t *testing.T) {
	files := []string{"usr/", "usr/bin/", "usr/bin/a|b", "usr/share/x\ny"}
	data, err := encodeFileList(files)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeFileList(data)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(decoded, files) {
		t.Errorf("decoded = %#v, want %#v", decoded, files)
	}
}

func TestDataVersionRefresh(t *testing.T) {
	al := newTestArchLoong(t)
	al.setDataVersion(1)
	if err := al.db.Create(&Attr{Name: "lastsync", Value: "1700000000"}).Error; err != nil {
		t.Fatal(err)
	}
	al.dataVersionChecked.Store(0) // force a refresh
	if got := al.DataVersion(); got != 1700000000 {
		t.Errorf("DataVersion = %d, want 1700000000", got)
	}
}

func TestLoadDataVersion(t *testing.T) {
	al := newTestArchLoong(t)
	if err := al.db.Create(&Attr{Name: "lastsync", Value: "1700000000"}).Error; err != nil {
		t.Fatal(err)
	}
	al.loadDataVersion()
	if got := al.DataVersion(); got != 1700000000 {
		t.Errorf("DataVersion = %d, want 1700000000", got)
	}
}
