package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-co-op/gocron"
	"golang.org/x/sync/singleflight"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const (
	mirrorsAttr   = "mirrors"
	mirrorListURL = "https://raw.githubusercontent.com/loongarchlinux/core/main/pacman-mirrorlist/mirrorlist"
)

type ArchLoong struct {
	cfg      *Config
	cron     *gocron.Scheduler
	route    *gin.Engine
	db       *gorm.DB
	mirrorMu sync.RWMutex

	mirrorHash         atomic.Uint64
	dataVersion        atomic.Int64
	dataVersionChecked atomic.Int64
	dataVersionMu      sync.Mutex
	versionMu          sync.Mutex
	versionBody        []byte
	versionAt          time.Time
	filesCache         *packageFilesCache
	filesGroup         singleflight.Group
}

func NewArchLoong(cfg *Config) *ArchLoong {
	al := &ArchLoong{
		cfg:  cfg,
		cron: gocron.NewScheduler(time.Local),
	}
	db, err := gorm.Open(sqlite.Open(sqliteDSN(cfg.Sqlite)), &gorm.Config{})
	if err != nil {
		panic("failed to connect database")
	}
	db.AutoMigrate(&Attr{})
	db.AutoMigrate(&Repo{})
	db.AutoMigrate(&Arch{})
	db.AutoMigrate(&Base{})
	db.AutoMigrate(&Package{})
	db.AutoMigrate(&FileCache{})
	db.AutoMigrate(&PackageDep{})
	al.db = db
	al.filesCache = newPackageFilesCache(filesCacheMaxBytes, filesCacheMaxItems)
	al.setMirrors(cfg.Mirrors)
	al.loadMirrors()
	al.loadDataVersion()
	al.rebuildDepsIfNeeded()

	return al
}

// GetMirrors returns a copy of the configured mirrors, safe for concurrent use.
func (al *ArchLoong) GetMirrors() []string {
	al.mirrorMu.RLock()
	defer al.mirrorMu.RUnlock()
	return append([]string(nil), al.cfg.Mirrors...)
}

func (al *ArchLoong) setMirrors(mirrors []string) {
	al.mirrorMu.Lock()
	al.cfg.Mirrors = append([]string(nil), mirrors...)
	al.mirrorMu.Unlock()
	al.mirrorHash.Store(mirrorsHash(mirrors))
}

// loadMirrors merges mirrors discovered by earlier updates into the config.
func (al *ArchLoong) loadMirrors() {
	var attrs []Attr
	if err := al.db.Where("name = ?", mirrorsAttr).Limit(1).Find(&attrs).Error; err != nil {
		log.Printf("load mirrors: %v", err)
		return
	}
	if len(attrs) == 0 {
		return
	}

	mirrors := al.GetMirrors()
	for _, m := range strings.Split(attrs[0].Value, "\n") {
		m = strings.TrimSpace(m)
		if m != "" && !strlst_contains(mirrors, m) {
			mirrors = append(mirrors, m)
		}
	}
	al.setMirrors(mirrors)
}

func (al *ArchLoong) saveMirrors(mirrors []string) error {
	var attr Attr
	return al.db.Where(Attr{Name: mirrorsAttr}).Assign(Attr{Value: strings.Join(mirrors, "\n")}).FirstOrCreate(&attr).Error
}

func (al *ArchLoong) getURLBytes(path string) []byte {
	var text []byte
	var err error

	for _, host := range al.GetMirrors() {
		url := fmt.Sprintf("%s/%s", host, path)
		if text, err = getURL(url); err == nil {
			break
		}
	}
	return text
}

func (al *ArchLoong) getURLString(path string) string {
	var b = al.getURLBytes(path)
	return string(b)
}

func (al *ArchLoong) fetchFile(rpath, lpath string) bool {
	ldir := filepath.Dir(lpath)
	if !isDir(ldir) {
		if err := os.MkdirAll(ldir, os.ModePerm); err != nil {
			return false
		}
	}

	bytes := al.getURLBytes(rpath)
	if len(bytes) == 0 {
		return false
	}
	if err := os.WriteFile(lpath, bytes, 0644); err != nil {
		return false
	}
	return true
}

func (al *ArchLoong) getLastUpdate() time.Time {
	i := str2int64(al.getURLString("/lastupdate"))
	return time.Unix(i, 0)
}

func (al *ArchLoong) ShouldUpdate() bool {
	var sync Attr
	al.db.FirstOrCreate(&sync, Attr{Name: "lastsync"})
	i := str2int64(sync.Value)
	if i == 0 {
		return true
	}
	local := time.Unix(i, 0)
	remote := al.getLastUpdate()

	if local.Before(remote) {
		return true
	}
	return false
}

// parseMirrorList extracts "Server = ..." entries from a pacman mirrorlist.
func parseMirrorList(body []byte, current []string) []string {
	mirrors := append([]string(nil), current...)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "Server" {
			continue
		}
		server := strings.TrimSpace(value)
		if i := strings.Index(server, "$"); i >= 0 {
			server = server[:i]
		}
		server = strings.TrimRight(server, "/")
		if server == "" || strlst_contains(mirrors, server) {
			continue
		}
		mirrors = append(mirrors, server)
	}
	return mirrors
}

func (al *ArchLoong) UpdateMirrors() {
	body, err := getURL(mirrorListURL)
	if err != nil {
		log.Printf("update mirrors: %v", err)
		return
	}

	mirrors := parseMirrorList(body, al.GetMirrors())
	al.setMirrors(mirrors)
	if err := al.saveMirrors(mirrors); err != nil {
		log.Printf("save mirrors: %v", err)
	}
}

// 更新数据库
func (al *ArchLoong) Update() {
	if al.ShouldUpdate() {
		if al.DBUpdate() {
			al.UpdateMirrors()
		}
	}
}

// 运行web server
func (al *ArchLoong) Server() {
	al.cron.Every(1).Day().At("03:00").Do(al.Update)
	al.cron.StartAsync()

	// 启动web server
	if al.cfg.Mode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}
	al.WebServer()
}
