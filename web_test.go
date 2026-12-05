package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var testDBSeq atomic.Uint64

func newTestArchLoong(t *testing.T) *ArchLoong {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared",
		strings.ReplaceAll(t.Name(), "/", "_"), testDBSeq.Add(1))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { sqlDB.Close() })
	}
	if err := db.AutoMigrate(&Attr{}, &Repo{}, &Arch{}, &Base{}, &Package{}, &FileCache{}, &PackageDep{}); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}

	al := &ArchLoong{
		cfg: &Config{
			Mirrors: []string{"https://mirror.example/loongarch/archlinux"},
			Origins: []string{"http://localhost:1313"},
		},
		db: db,
	}
	al.filesCache = newPackageFilesCache(filesCacheMaxBytes, filesCacheMaxItems)
	al.setMirrors(al.cfg.Mirrors)
	al.loadDataVersion()
	return al
}

func seedTestPackage(t *testing.T, al *ArchLoong) uint {
	t.Helper()
	pkg := Package{
		Name:      "acl",
		Version:   "2.4.0-1",
		FileName:  "acl-2.4.0-1-loong64.pkg.tar.zst",
		Repo:      Repo{Name: "extra"},
		Arch:      Arch{Name: "loong64"},
		Base:      Base{Name: "acl"},
		BuildDate: time.Unix(0, 0),
	}
	if err := al.db.Create(&pkg).Error; err != nil {
		t.Fatalf("seed package: %v", err)
	}
	return pkg.ID
}

func get(t *testing.T, h http.Handler, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestParseOffset(t *testing.T) {
	tests := []struct {
		page           string
		pageNum, limit int
		offset         int
	}{
		{"1", 1, pageLimit, 0},
		{"3", 3, pageLimit, 2 * pageLimit},
		{"0", 1, pageLimit, 0},
		{"-5", 1, pageLimit, 0},
		{"abc", 1, pageLimit, 0},
		{"", 1, pageLimit, 0},
		{"999999999999", maxPage, pageLimit, (maxPage - 1) * pageLimit},
	}
	for _, tt := range tests {
		pageNum, limit, offset := parseOffset(tt.page)
		if pageNum != tt.pageNum || limit != tt.limit || offset != tt.offset {
			t.Errorf("parseOffset(%q) = (%d, %d, %d), want (%d, %d, %d)",
				tt.page, pageNum, limit, offset, tt.pageNum, tt.limit, tt.offset)
		}
	}
}

func TestParseSort(t *testing.T) {
	tests := map[string]string{
		"":             "packages.name",
		"pkgname":      "packages.name",
		"-pkgname":     "packages.name desc",
		"repo":         "Repo__name",
		"-repo":        "Repo__name desc",
		"arch":         "Arch__name",
		"-arch":        "Arch__name desc",
		"last_update":  "packages.build_date",
		"-last_update": "packages.build_date desc",
		"bogus":        "packages.name",
	}
	for sort, want := range tests {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/?sort="+sort, nil)
		if got := parseSort(c); got != want {
			t.Errorf("parseSort(sort=%q) = %q, want %q", sort, got, want)
		}
	}
}

func TestStrlistScan(t *testing.T) {
	var list Strlist

	if err := list.Scan(nil); err != nil {
		t.Fatalf("Scan(nil) error: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("Scan(nil) = %v, want empty", list)
	}

	if err := list.Scan(""); err != nil {
		t.Fatalf("Scan(\"\") error: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("Scan(\"\") = %v, want empty", list)
	}

	for _, val := range []interface{}{"a|b", []byte("a|b")} {
		if err := list.Scan(val); err != nil {
			t.Fatalf("Scan(%T) error: %v", val, err)
		}
		if strings.Join(list, ",") != "a,b" {
			t.Errorf("Scan(%T) = %v, want [a b]", val, list)
		}
	}

	if err := list.Scan(42); err == nil {
		t.Error("Scan(int) should return an error")
	}
}

func TestMirrorListAccept(t *testing.T) {
	al := newTestArchLoong(t)
	router := al.SetupRouter()

	for _, accept := range []string{"json", "application/json"} {
		w := get(t, router, "/api/v1/mirrorlist/", map[string]string{"Accept": accept})
		if w.Code != http.StatusOK {
			t.Fatalf("Accept %q: status = %d, want 200", accept, w.Code)
		}
		if !strings.HasPrefix(w.Body.String(), "[") {
			t.Errorf("Accept %q: expected JSON body, got %q", accept, w.Body.String())
		}
	}

	w := get(t, router, "/api/v1/mirrorlist/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("default Accept: status = %d, want 200", w.Code)
	}
	if !strings.HasPrefix(w.Body.String(), "##") {
		t.Errorf("default Accept: expected text mirrorlist, got %q", w.Body.String())
	}
}

func TestOnePackage(t *testing.T) {
	al := newTestArchLoong(t)
	id := seedTestPackage(t, al)
	router := al.SetupRouter()

	badRequests := []string{
		"/api/v1/package/?id=1%20OR%201=1",
		"/api/v1/package/?id=abc",
		"/api/v1/package/?id=0",
		"/api/v1/package/",
	}
	for _, target := range badRequests {
		w := get(t, router, target, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (body: %s)", target, w.Code, w.Body.String())
		}
	}

	w := get(t, router, fmt.Sprintf("/api/v1/package/?id=%d", id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("by id: status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	var byID map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &byID); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if byID["pkgname"] != "acl" {
		t.Errorf("by id: pkgname = %v, want acl", byID["pkgname"])
	}

	w = get(t, router, "/api/v1/package/?repo=extra&arch=loong64&name=acl", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("by name: status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}

	w = get(t, router, "/api/v1/package/?repo=extra&arch=loong64&name=missing", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing package: status = %d, want 404", w.Code)
	}
}

func TestOnePackageFilesNotFound(t *testing.T) {
	al := newTestArchLoong(t)
	seedTestPackage(t, al)
	router := al.SetupRouter()

	w := get(t, router, "/api/v1/package/files/?repo=extra&arch=loong64&name=missing", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing package files: status = %d, want 404 (body: %s)", w.Code, w.Body.String())
	}

	w = get(t, router, "/api/v1/package/files/?repo=extra", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing parameters: status = %d, want 400", w.Code)
	}
}

func TestPackageDownload(t *testing.T) {
	al := newTestArchLoong(t)
	seedTestPackage(t, al)
	router := al.SetupRouter()

	w := get(t, router, "/api/v1/extra/loong64/missing/download/", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing package: status = %d, want 404 (body: %s)", w.Code, w.Body.String())
	}

	al.setMirrors(nil)
	w = get(t, router, "/api/v1/extra/loong64/acl/download/", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("no mirrors: status = %d, want 503 (body: %s)", w.Code, w.Body.String())
	}

	al.setMirrors([]string{"https://mirror.example/loongarch/archlinux"})
	w = get(t, router, "/api/v1/extra/loong64/acl/download/", nil)
	if w.Code != http.StatusFound {
		t.Fatalf("download: status = %d, want 302 (body: %s)", w.Code, w.Body.String())
	}
	want := "https://mirror.example/loongarch/archlinux/extra/os/loong64/acl-2.4.0-1-loong64.pkg.tar.zst"
	if got := w.Header().Get("Location"); got != want {
		t.Errorf("download location = %q, want %q", got, want)
	}
}

func TestPackageListPageClamp(t *testing.T) {
	al := newTestArchLoong(t)
	seedTestPackage(t, al)
	router := al.SetupRouter()

	for _, page := range []string{"0", "-1", "abc", ""} {
		w := get(t, router, "/api/v1/packages/?page="+page, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("page=%q: status = %d, want 200", page, w.Code)
		}
		var resp struct {
			PageNum   string                   `json:"page_num"`
			PageCount int                      `json:"page_count"`
			Results   int                      `json:"results"`
			Packages  []map[string]interface{} `json:"packages"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("page=%q: decode JSON: %v", page, err)
		}
		if resp.PageNum != "1" {
			t.Errorf("page=%q: page_num = %q, want 1", page, resp.PageNum)
		}
		if resp.Results != 1 || resp.PageCount != 1 || len(resp.Packages) != 1 {
			t.Errorf("page=%q: results=%d page_count=%d packages=%d, want 1/1/1",
				page, resp.Results, resp.PageCount, len(resp.Packages))
		}
	}
}

func TestPackageListSearch(t *testing.T) {
	al := newTestArchLoong(t)
	seedTestPackage(t, al)
	router := al.SetupRouter()

	tests := []struct {
		target           string
		results          int
		exacts, packages int
		pageNum          string
	}{
		{"/api/v1/packages/?q=acl", 1, 1, 1, "1"},
		{"/api/v1/packages/?q=zzz", 0, 0, 0, "1"},
		{"/api/v1/packages/?repo=extra", 1, 0, 1, "1"},
		{"/api/v1/packages/?repo=core", 0, 0, 0, "1"},
		{"/api/v1/packages/?arch=loong64", 1, 0, 1, "1"},
		{"/api/v1/packages/?page=2", 1, 0, 0, "2"},
	}
	for _, tt := range tests {
		w := get(t, router, tt.target, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200 (body: %s)", tt.target, w.Code, w.Body.String())
		}
		var resp struct {
			PageNum  string            `json:"page_num"`
			Results  int               `json:"results"`
			Exacts   []json.RawMessage `json:"exacts"`
			Packages []json.RawMessage `json:"packages"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: decode JSON: %v", tt.target, err)
		}
		if resp.PageNum != tt.pageNum || resp.Results != tt.results ||
			len(resp.Exacts) != tt.exacts || len(resp.Packages) != tt.packages {
			t.Errorf("%s: page_num=%q results=%d exacts=%d packages=%d, want %q/%d/%d/%d",
				tt.target, resp.PageNum, resp.Results, len(resp.Exacts), len(resp.Packages),
				tt.pageNum, tt.results, tt.exacts, tt.packages)
		}
	}
}

func TestPackageInsertWithIDs(t *testing.T) {
	al := newTestArchLoong(t)

	repo := Repo{Name: "core"}
	arch := Arch{Name: "loong64"}
	base := Base{Name: "acl"}
	for _, v := range []interface{}{&repo, &arch, &base} {
		if err := al.db.Create(v).Error; err != nil {
			t.Fatalf("create fixture: %v", err)
		}
	}

	pkg := Package{
		Name:     "acl",
		RepoID:   int(repo.ID),
		ArchID:   int(arch.ID),
		BaseID:   int(base.ID),
		Version:  "2.4.0-1",
		FileName: "acl-2.4.0-1-loong64.pkg.tar.zst",
	}
	if err := al.db.Create(&pkg).Error; err != nil {
		t.Fatalf("insert package with ids only: %v", err)
	}

	w := get(t, al.SetupRouter(), "/api/v1/package/?repo=core&arch=loong64&name=acl", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if resp["pkgbase"] != "acl" || resp["repo"] != "core" || resp["arch"] != "loong64" {
		t.Errorf("unexpected package: %v", resp)
	}
}

func TestHeadEndpoints(t *testing.T) {
	al := newTestArchLoong(t)
	seedTestPackage(t, al)
	router := al.SetupRouter()

	for _, target := range []string{
		"/api/v1/mirrorlist/",
		"/api/v1/packages/",
		"/api/v1/package/?id=1",
	} {
		req := httptest.NewRequest(http.MethodHead, target, nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("HEAD %s: status = %d, want 200", target, w.Code)
		}
	}
}

func TestConfigDirs(t *testing.T) {
	if got := sysConfigDir("archloong"); got != "/etc/archloong" {
		t.Errorf("sysConfigDir = %q, want /etc/archloong", got)
	}
	if got := legacySysConfigDir("archloong", "0.1"); got != "/etc/xdg/archloong/0.1" {
		t.Errorf("legacySysConfigDir = %q", got)
	}
	if got := userConfigDir("archloong"); !strings.HasSuffix(got, "/archloong") {
		t.Errorf("userConfigDir = %q, want .../archloong", got)
	}
}

func TestLoadConfigError(t *testing.T) {
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	const name = "archloong-test.toml"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("mirrors = [broken"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig("test", "0.1", name); err == nil {
		t.Error("LoadConfig should fail on malformed TOML")
	}
}

func TestVersionEmptyUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/iso/latest/arch/version.yaml" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	al := newTestArchLoong(t)
	al.setMirrors([]string{upstream.URL})
	router := al.SetupRouter()

	w := get(t, router, "/api/v1/version/", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("empty upstream: status = %d, want 404 (body: %s)", w.Code, w.Body.String())
	}
}

func TestVersionOK(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "version: 2026.10.14\nisofile: archlinux-2026.10.14-loong64.iso\nkernel: 7.2.9-1\nsize: 1024\n")
	}))
	defer upstream.Close()

	al := newTestArchLoong(t)
	al.setMirrors([]string{upstream.URL})
	router := al.SetupRouter()

	w := get(t, router, "/api/v1/version/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	var release struct {
		Version string   `json:"version"`
		Mirrors []string `json:"mirrors"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &release); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if release.Version != "2026.10.14" {
		t.Errorf("version = %q, want 2026.10.14", release.Version)
	}
	if len(release.Mirrors) != 1 || release.Mirrors[0] != upstream.URL {
		t.Errorf("mirrors = %v, want [%s]", release.Mirrors, upstream.URL)
	}
}

func TestGetURLNoPanicOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	if _, err := getURL(url); err == nil {
		t.Error("getURL on closed server should return an error")
	}
}

func TestGetURLRejectsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	if _, err := getURL(srv.URL); err == nil {
		t.Error("getURL should treat HTTP 404 as an error")
	}
}
