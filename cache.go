package main

import (
	"container/list"
	"fmt"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	cachePackageMaxAge = 300 // 5 minutes
	cacheMirrorMaxAge  = 300
	cacheVersionMaxAge = 60
	versionCacheTTL    = 5 * time.Minute
	dataVersionRefresh = 30 * time.Second
	filesCacheMaxBytes = 64 << 20
	filesCacheMaxItems = 2048
)

// httpCache adds browser caching headers. Package data only changes when the
// daily update runs, so the ETag is derived from the database version instead
// of the response body; a revalidation can then be answered with 304 without
// touching SQLite.
func (al *ArchLoong) httpCache() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
			c.Next()
			return
		}

		path := c.FullPath()
		if path == "" {
			path = c.Request.URL.Path
		}

		var (
			maxAge       int
			version      uint64
			versioned    bool
			lastModified bool
			varyAccept   bool
		)
		switch path {
		case "/api/v1/packages/", "/api/v1/package/", "/api/v1/package/files/":
			maxAge = cachePackageMaxAge
			version = uint64(al.DataVersion())
			versioned = true
			lastModified = true
		case "/api/v1/mirrorlist/":
			maxAge = cacheMirrorMaxAge
			version = al.MirrorVersion()
			versioned = true
			varyAccept = true
		case "/api/v1/version/":
			maxAge = cacheVersionMaxAge
		default:
			if strings.HasSuffix(path, "/download/") {
				c.Header("Cache-Control", "no-store")
			}
			c.Next()
			return
		}

		c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", maxAge))
		if varyAccept {
			c.Writer.Header().Add("Vary", "Accept")
		}

		if versioned {
			etag := makeETag(version, c.Request.URL.RequestURI(), c.GetHeader("Accept"))
			c.Header("ETag", etag)
			if lastModified && version > 0 {
				c.Header("Last-Modified", time.Unix(int64(version), 0).UTC().Format(http.TimeFormat))
			}
			if etagMatch(c.GetHeader("If-None-Match"), etag) {
				c.Status(http.StatusNotModified)
				c.Abort()
				return
			}
		}

		c.Next()
	}
}

func makeETag(version uint64, uri, accept string) string {
	h := fnv.New64a()
	h.Write([]byte(uri))
	h.Write([]byte{0})
	h.Write([]byte(accept))
	return fmt.Sprintf("W/\"%x-%x\"", version, h.Sum64())
}

func makeBodyETag(body []byte) string {
	h := fnv.New64a()
	h.Write(body)
	return fmt.Sprintf("W/\"%x\"", h.Sum64())
}

// etagMatch implements the weak comparison used for If-None-Match.
func etagMatch(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" {
		return false
	}
	target := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == target {
			return true
		}
	}
	return false
}

func mirrorsHash(mirrors []string) uint64 {
	h := fnv.New64a()
	for _, m := range mirrors {
		h.Write([]byte(m))
		h.Write([]byte{0})
	}
	return h.Sum64()
}

type packageFilesItem struct {
	key   string
	files []string
	size  int64
}

// packageFilesCache is a size-bounded LRU cache for package file lists.
// Returned slices are shared and must not be modified.
type packageFilesCache struct {
	mu       sync.Mutex
	ll       *list.List
	items    map[string]*list.Element
	bytes    int64
	maxBytes int64
	maxItems int
}

func newPackageFilesCache(maxBytes int64, maxItems int) *packageFilesCache {
	return &packageFilesCache{
		ll:       list.New(),
		items:    make(map[string]*list.Element),
		maxBytes: maxBytes,
		maxItems: maxItems,
	}
}

func (c *packageFilesCache) get(key string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.ll.MoveToFront(e)
		return e.Value.(*packageFilesItem).files, true
	}
	return nil, false
}

func (c *packageFilesCache) add(key string, files []string) {
	var size int64
	for _, f := range files {
		size += int64(len(f)) + 32
	}
	if size > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		item := e.Value.(*packageFilesItem)
		c.bytes += size - item.size
		item.files = files
		item.size = size
		c.ll.MoveToFront(e)
	} else {
		e := c.ll.PushFront(&packageFilesItem{key: key, files: files, size: size})
		c.items[key] = e
		c.bytes += size
	}

	for c.ll.Len() > c.maxItems || c.bytes > c.maxBytes {
		e := c.ll.Back()
		if e == nil {
			break
		}
		item := e.Value.(*packageFilesItem)
		c.ll.Remove(e)
		delete(c.items, item.key)
		c.bytes -= item.size
	}
}

// DataVersion returns the upstream sync timestamp of the package database.
// It re-reads it from SQLite occasionally so an update performed by another
// process is picked up without restarting the server.
func (al *ArchLoong) DataVersion() int64 {
	if time.Since(time.Unix(0, al.dataVersionChecked.Load())) < dataVersionRefresh {
		return al.dataVersion.Load()
	}

	al.dataVersionMu.Lock()
	defer al.dataVersionMu.Unlock()
	if time.Since(time.Unix(0, al.dataVersionChecked.Load())) < dataVersionRefresh {
		return al.dataVersion.Load()
	}
	al.loadDataVersion()
	return al.dataVersion.Load()
}

// MirrorVersion returns a hash of the current mirror list.
func (al *ArchLoong) MirrorVersion() uint64 {
	return al.mirrorHash.Load()
}

func (al *ArchLoong) setDataVersion(version int64) {
	al.dataVersion.Store(version)
	al.dataVersionChecked.Store(time.Now().UnixNano())
}

func (al *ArchLoong) loadDataVersion() {
	defer al.dataVersionChecked.Store(time.Now().UnixNano())

	var attrs []Attr
	if err := al.db.Where("name = ?", "lastsync").Limit(1).Find(&attrs).Error; err != nil || len(attrs) == 0 {
		return
	}
	al.dataVersion.Store(str2int64(attrs[0].Value))
}

// getVersionYAML caches the upstream release file for a short time and keeps
// serving the last good copy if the mirrors are temporarily unreachable.
func (al *ArchLoong) getVersionYAML() []byte {
	al.versionMu.Lock()
	defer al.versionMu.Unlock()

	if len(al.versionBody) > 0 && time.Since(al.versionAt) < versionCacheTTL {
		return al.versionBody
	}

	data := al.getURLBytes("/iso/latest/arch/version.yaml")
	if len(data) == 0 {
		return al.versionBody
	}
	al.versionBody = append([]byte(nil), data...)
	al.versionAt = time.Now()
	return al.versionBody
}

func (al *ArchLoong) getPackageFiles(repo, arch, name, version string) ([]string, error) {
	key := strings.Join([]string{repo, arch, name, version}, "\x00")
	if files, ok := al.filesCache.get(key); ok {
		return files, nil
	}

	v, err, _ := al.filesGroup.Do(key, func() (interface{}, error) {
		if files, ok := al.filesCache.get(key); ok {
			return files, nil
		}
		if files, ok := al.loadCachedFiles(repo, arch, name, version); ok {
			al.filesCache.add(key, files)
			return files, nil
		}

		files, err := al.getPkgFiles(repo, name+"-"+version)
		if err != nil {
			return nil, err
		}
		al.saveCachedFiles(repo, arch, name, version, files)
		al.filesCache.add(key, files)
		return files, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]string), nil
}

func (c *packageFilesCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ll.Init()
	c.items = make(map[string]*list.Element)
	c.bytes = 0
}
