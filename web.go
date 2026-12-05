package main

import (
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
)

const (
	pageLimit = 100
	maxPage   = 1000000
)

func parseOffset(page string) (pageNum, limit, offset int) {
	limit = pageLimit
	pageNum = 1
	if p, err := strconv.Atoi(page); err == nil {
		pageNum = p
	}
	if pageNum < 1 {
		pageNum = 1
	}
	if pageNum > maxPage {
		pageNum = maxPage
	}

	offset = (pageNum - 1) * limit

	return
}

func parseSort(c *gin.Context) (order string) {
	order = "packages.name"
	sort := c.DefaultQuery("sort", "pkgname")
	switch sort {
	case "pkgname":
		order = "packages.name"
	case "-pkgname":
		order = "packages.name desc"
	case "repo":
		order = "Repo__name"
	case "-repo":
		order = "Repo__name desc"
	case "arch":
		order = "Arch__name"
	case "-arch":
		order = "Arch__name desc"
	case "last_update":
		order = "packages.build_date"
	case "-last_update":
		order = "packages.build_date desc"
	}
	return
}

func pageCount(total int64, limit int) int {
	var num int
	count := int(total)
	remainder := count % limit
	if remainder > 0 {
		num = (count / limit) + 1
	} else {
		num = count / limit
	}
	return num
}

func MirrorList(c *gin.Context) {
	al := c.MustGet("archloong").(*ArchLoong)
	mirrors := al.GetMirrors()

	if strings.Contains(c.GetHeader("Accept"), "json") {
		c.JSON(http.StatusOK, mirrors)
		return
	}

	mirror_status := c.Query("use_mirror_status")
	txt_tmpl := `##
## Arch Linux repository mirrorlist
{{- if .Status }}
## Filtered by mirror score from mirror status page
{{- end }}
## Generated on {{ .Created.Format "2006-01-02" }}
##

{{ $status := .Status }}
{{- range $key,$value := .Mirrors }}
{{- if $status }}
## {{ .Region }}
{{- else }}
{{- if (eq $key 0) }}
## {{ .Region }}
{{- end }}
{{- end }}
#Server = {{ .URL }}/$repo/os/$arch
{{- end }}
`
	type Mirror struct {
		Region string
		URL    string
	}

	type MirrorList struct {
		Created time.Time
		Mirrors []Mirror
		Status  bool
	}

	tmpl, err := template.New("mirror_tmpl").Parse(txt_tmpl)
	if err != nil {
		c.String(http.StatusNotFound, "404 page not found")
		return
	}

	var ml []Mirror

	for _, l := range mirrors {
		m := Mirror{
			Region: "China",
			URL:    l,
		}
		ml = append(ml, m)
	}

	mlist := MirrorList{Created: time.Now(), Mirrors: ml}
	if mirror_status != "" {
		mlist.Status = true
	}

	buf := new(strings.Builder)
	if err := tmpl.Execute(buf, mlist); err != nil {
		c.String(http.StatusInternalServerError, "failed to render mirrorlist")
		return
	}
	c.String(http.StatusOK, buf.String())
}

func Version(c *gin.Context) {
	al := c.MustGet("archloong").(*ArchLoong)

	type Release struct {
		Version    string   `yaml:"version" json:"version"`
		IsoFile    string   `yaml:"isofile" json:"iso_file"`
		LivecdFile string   `yaml:"livefile" json:"livecd_file"`
		TarFile    string   `yaml:"tarfile" json:"tar_file"`
		Kernel     string   `yaml:"kernel" json:"kernel"`
		Size       int      `yaml:"size" json:"size"`
		BtHash     string   `yaml:"bthash" json:"bthash"`
		Mirrors    []string `json:"mirrors"`
	}
	release := &Release{}

	data := al.getVersionYAML()
	if len(data) == 0 {
		c.String(http.StatusNotFound, "404 page not found")
		return
	}

	etag := makeBodyETag(data)
	c.Header("ETag", etag)
	if etagMatch(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}

	if err := yaml.Unmarshal(data, release); err != nil {
		c.String(http.StatusNotFound, "404 page not found")
		return
	}
	release.Mirrors = al.GetMirrors()
	c.JSON(http.StatusOK, release)
}

func OnePackage(c *gin.Context) {
	al := c.MustGet("archloong").(*ArchLoong)
	var pkg Package
	id := c.Query("id")
	repo := c.Query("repo")
	arch := c.Query("arch")
	name := c.Query("name")

	if id != "" {
		pkgID, err := strconv.ParseUint(id, 10, 64)
		if err != nil || pkgID == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid package id"})
			return
		}
		if err := al.db.Joins("Arch").Joins("Repo").Joins("Base").First(&pkg, uint(pkgID)).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
			return
		}
	} else if repo != "" && arch != "" && name != "" {
		var r Repo
		var a Arch
		if err := al.db.Where("name = ?", arch).First(&a).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
			return
		}
		if err := al.db.Where("name = ?", repo).First(&r).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
			return
		}
		pkg.Name = name
		pkg.Repo = r
		pkg.RepoID = int(r.ID)
		pkg.Arch = a
		pkg.ArchID = int(a.ID)
		if err := al.db.Joins("Arch").Joins("Repo").Joins("Base").Where(pkg).First(&pkg).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
			return
		}
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing query parameters"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":              pkg.ID,
		"pkgname":         pkg.Name,
		"pkgbase":         pkg.Base.Name,
		"repo":            pkg.Repo.Name,
		"arch":            pkg.Arch.Name,
		"pkgver":          pkg.Version,
		"pkgdesc":         pkg.Description,
		"url":             pkg.URL,
		"filename":        pkg.FileName,
		"compressed_size": pkg.CompressedSize,
		"installed_size":  pkg.InstalledSize,
		"build_date":      pkg.BuildDate,
		"packager":        pkg.Packager,
		"groups":          pkg.Groups,
		"licenses":        pkg.Licenses,
		"conflicts":       pkg.Conflicts,
		"provides":        pkg.Provides,
		"replaces":        pkg.Replaces,
		"depends":         pkg.Depends,
		"optdepends":      pkg.OptDepends,
		"makedepends":     pkg.MakeDepends,
		"checkdepends":    pkg.CheckDepends,
		"requiredby":      al.requiredBy(&pkg),
	})
}

func OnePackageFiles(c *gin.Context) {
	al := c.MustGet("archloong").(*ArchLoong)
	repo := c.Query("repo")
	arch := c.Query("arch")
	name := c.Query("name")
	if repo == "" || arch == "" || name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing query parameters"})
		return
	}

	var r Repo
	var a Arch
	var pkg Package
	if err := al.db.Where("name = ?", arch).First(&a).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}
	if err := al.db.Where("name = ?", repo).First(&r).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}
	pkg.Name = name
	pkg.Repo = r
	pkg.RepoID = int(r.ID)
	pkg.Arch = a
	pkg.ArchID = int(a.ID)
	if err := al.db.Joins("Arch").Joins("Repo").Joins("Base").Select("packages.version").Where(pkg).First(&pkg).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}

	flist, err := al.getPackageFiles(r.Name, a.Name, pkg.Name, pkg.Version)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read package file list"})
		return
	}

	files_count := len(flist)
	var dir_count int
	for i := 0; i < files_count; i++ {
		if strings.HasSuffix(flist[i], "/") {
			dir_count += 1
		}
	}
	files := PackageFiles{
		Name:       name,
		Repo:       r.Name,
		Arch:       a.Name,
		Version:    pkg.Version,
		FilesCount: files_count,
		DirCount:   dir_count,
		Files:      flist,
	}
	c.JSON(http.StatusOK, files)
}

func PackageDownload(c *gin.Context) {
	al := c.MustGet("archloong").(*ArchLoong)
	var pkg Package
	repo := c.Param("repo")
	arch := c.Param("arch")
	name := c.Param("name")
	if repo == "" || arch == "" || name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "missing path parameters"})
		return
	}

	var r Repo
	var a Arch
	if err := al.db.Where("name = ?", arch).First(&a).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}
	if err := al.db.Where("name = ?", repo).First(&r).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}
	pkg.Name = name
	pkg.Repo = r
	pkg.RepoID = int(r.ID)
	pkg.Arch = a
	pkg.ArchID = int(a.ID)
	if err := al.db.Joins("Arch").Joins("Repo").Joins("Base").Select("packages.file_name").Where(pkg).First(&pkg).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}
	if pkg.FileName == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "package not found"})
		return
	}
	mirrors := al.GetMirrors()
	if len(mirrors) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "no mirrors configured"})
		return
	}

	mirror := mirrors[rand.Intn(len(mirrors))]
	url := fmt.Sprintf("%s/%s/os/loong64/%s", mirror, repo, pkg.FileName)
	c.Redirect(http.StatusFound, url)
}

// packageFilters resolves repository and architecture names to records.
// It reports false when either one does not exist.
func (al *ArchLoong) packageFilters(repo, arch string) (Repo, Arch, bool) {
	var r Repo
	var a Arch
	if repo != "" {
		if err := al.db.Where("name = ?", repo).First(&r).Error; err != nil {
			return r, a, false
		}
	}
	if arch != "" {
		if err := al.db.Where("name = ?", arch).First(&a).Error; err != nil {
			return r, a, false
		}
	}
	return r, a, true
}

func emptyPackageList(c *gin.Context, pageNum int) {
	c.JSON(http.StatusOK, gin.H{
		"page_num":   strconv.Itoa(pageNum),
		"page_count": 0,
		"results":    0,
		"exacts":     nil,
		"packages":   nil,
	})
}

func PackageList(c *gin.Context) {
	al := c.MustGet("archloong").(*ArchLoong)

	type Line struct {
		ID          uint      `json:"id"`
		Name        string    `json:"pkgname"`
		Repo        string    `json:"repo"`
		Arch        string    `json:"arch"`
		Version     string    `json:"version"`
		Description string    `json:"pkgdesc"`
		BuildDate   time.Time `json:"build_date"`
	}

	q := c.Query("q")
	arch := c.Query("arch")
	repo := c.Query("repo")

	page := c.DefaultQuery("page", "1")
	pageNum, limit, offset := parseOffset(page)
	order := parseSort(c)

	var exacts []Line
	var lists []Line
	var count int64

	if q != "" {
		var pkgs []Package
		var pkg Package
		pkg.Name = q
		r, a, ok := al.packageFilters(repo, arch)
		if !ok {
			emptyPackageList(c, pageNum)
			return
		}
		pkg.Repo = r
		pkg.RepoID = int(r.ID)
		pkg.Arch = a
		pkg.ArchID = int(a.ID)
		al.db.Joins("Arch").Joins("Repo").Select("packages.id", "packages.name", "packages.version", "packages.description", "packages.build_date").Where(pkg).Find(&pkgs)
		for i := 0; i < len(pkgs); i++ {
			line := Line{
				ID:          pkgs[i].ID,
				Name:        pkgs[i].Name,
				Repo:        pkgs[i].Repo.Name,
				Arch:        pkgs[i].Arch.Name,
				Version:     pkgs[i].Version,
				Description: pkgs[i].Description,
				BuildDate:   pkgs[i].BuildDate,
			}
			exacts = append(exacts, line)
		}
		pkg.Name = ""

		if err := al.db.Model(&Package{}).Joins("Arch").Joins("Repo").Where(pkg).Where("packages.name like ?", "%"+q+"%").Count(&count).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to count packages"})
			return
		}
		al.db.Joins("Arch").Joins("Repo").Select("packages.id", "packages.name", "packages.version", "packages.description", "packages.build_date").Where(pkg).Where("packages.name like ?", "%"+q+"%").Order(order).Limit(limit).Offset(offset).Find(&pkgs)

		for i := 0; i < len(pkgs); i++ {
			line := Line{
				ID:          pkgs[i].ID,
				Name:        pkgs[i].Name,
				Repo:        pkgs[i].Repo.Name,
				Arch:        pkgs[i].Arch.Name,
				Version:     pkgs[i].Version,
				Description: pkgs[i].Description,
				BuildDate:   pkgs[i].BuildDate,
			}
			lists = append(lists, line)
		}

	} else {
		var pkgs []Package
		var pkg Package
		r, a, ok := al.packageFilters(repo, arch)
		if !ok {
			emptyPackageList(c, pageNum)
			return
		}
		pkg.Repo = r
		pkg.RepoID = int(r.ID)
		pkg.Arch = a
		pkg.ArchID = int(a.ID)
		if err := al.db.Model(&Package{}).Joins("Arch").Joins("Repo").Where(&pkg).Count(&count).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to count packages"})
			return
		}
		al.db.Joins("Arch").Joins("Repo").Select("packages.id", "packages.name", "packages.version", "packages.description", "packages.build_date").Where(&pkg).Order(order).Limit(limit).Offset(offset).Find(&pkgs)

		for i := 0; i < len(pkgs); i++ {
			line := Line{
				ID:          pkgs[i].ID,
				Name:        pkgs[i].Name,
				Repo:        pkgs[i].Repo.Name,
				Arch:        pkgs[i].Arch.Name,
				Version:     pkgs[i].Version,
				Description: pkgs[i].Description,
				BuildDate:   pkgs[i].BuildDate,
			}
			lists = append(lists, line)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"page_num":   strconv.Itoa(pageNum),
		"page_count": pageCount(count, limit),
		"results":    count,
		"exacts":     exacts,
		"packages":   lists,
	})
}

// ArchLoongMiddleware will add the ArchLoong to the context
func ArchLoongMiddleware(al *ArchLoong) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set("archloong", al)
		c.Next()
	}
}

func (al *ArchLoong) SetupRouter() *gin.Engine {
	al.route = gin.Default()
	if gin.Mode() == gin.DebugMode {
		al.route.Use(cors.Default())
	} else {
		al.route.Use(cors.New(cors.Config{
			AllowOrigins:     al.cfg.Origins,
			AllowMethods:     []string{"GET", "PATCH", "HEAD", "OPTIONS"},
			AllowHeaders:     []string{"Origin", "Content-Length", "Content-Type"},
			ExposeHeaders:    []string{"Content-Length"},
			AllowCredentials: false,
			MaxAge:           12 * time.Hour,
		}))
	}
	al.route.Use(ArchLoongMiddleware(al))
	al.route.Use(al.httpCache())

	v1 := al.route.Group("/api/v1")
	routes := []struct {
		path    string
		handler gin.HandlerFunc
	}{
		{"/mirrorlist/", MirrorList},
		{"/version/", Version},
		{"/packages/", PackageList},
		{"/package/", OnePackage},
		{"/package/files/", OnePackageFiles},
		{"/:repo/:arch/:name/download/", PackageDownload},
	}
	for _, r := range routes {
		v1.Match([]string{http.MethodGet, http.MethodHead}, r.path, r.handler)
	}
	return al.route
}

func (al *ArchLoong) WebServer() {
	if err := al.SetupRouter().Run(":" + strconv.Itoa(al.cfg.Port)); err != nil {
		log.Fatal(err)
	}
}
