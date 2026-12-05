package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Jguer/go-alpm/v2"
	"gorm.io/gorm"
)

type Attr struct {
	ID    uint   `gorm:"primarykey"`
	Name  string `gorm:"uniqueIndex"`
	Value string
}

type Repo struct {
	ID          uint       `gorm:"primarykey"`
	Name        string     `gorm:"uniqueIndex"`
	PackageList []*Package `gorm:"foreignKey:RepoID"`
}

type Arch struct {
	ID          uint       `gorm:"primarykey"`
	Name        string     `gorm:"uniqueIndex"`
	PackageList []*Package `gorm:"foreignKey:ArchID"`
}

type Base struct {
	ID          uint       `gorm:"primarykey"`
	Name        string     `gorm:"uniqueIndex"`
	PackageList []*Package `gorm:"foreignKey:BaseID"`
}

type Package struct {
	ID             uint      `gorm:"primarykey" json:"id"`
	Name           string    `gorm:"unique_index:anr" json:"pkgname"`
	Base           Base      `json:"pkgbase"`
	Repo           Repo      `gorm:"unique_index:anr" json:"repo"`
	Arch           Arch      `gorm:"unique_index:anr" json:"arch"`
	Version        string    `json:"version"`
	Description    string    `json:"pkgdesc"`
	URL            string    `json:"url"`
	FileName       string    `json:"filename"`
	CompressedSize int64     `json:"compressed_size"`
	InstalledSize  int64     `json:"installed_size"`
	BuildDate      time.Time `json:"build_date"`
	Packager       string    `json:"packager"`
	Groups         Strlist   `json:"groups"`
	Licenses       Strlist   `json:"licenses"`
	Conflicts      Strlist   `json:"conflicts"`
	Provides       Strlist   `json:"provides"`
	Replaces       Strlist   `json:"replaces"`
	Depends        Strlist   `json:"depends"`
	OptDepends     Strlist   `json:"optdepends"`
	MakeDepends    Strlist   `json:"makedepends"`
	CheckDepends   Strlist   `json:"checkdepends"`
	RepoID         int
	ArchID         int
	BaseID         int
}

type PackageFiles struct {
	Name       string  `gorm:"unique_index:anr" json:"pkgname"`
	Repo       string  `gorm:"unique_index:anr" json:"repo"`
	Arch       string  `gorm:"unique_index:anr" json:"arch"`
	Version    string  `json:"version"`
	FilesCount int     `json:"files_count"`
	DirCount   int     `json:"dir_count"`
	Files      Strlist `json:"files"`
}

var (
	repos = []string{"core",
		"core-testing",
		"extra",
		"extra-testing",
		"laur",
		"laur-testing",
	}
	archs = []string{
		"any",
		"loong64",
	}
)

func (al *ArchLoong) DBUpdate() bool {
	downloaded, err := DownloadRepos(al)
	if err != nil {
		fmt.Printf("download repositories failed: %s\n", err)
		return false
	}
	if len(downloaded) == 0 {
		fmt.Println("no repositories downloaded, keeping the current database")
		return false
	}

	remote := al.getLastUpdate()
	strSync := strconv.FormatInt(remote.Unix(), 10)

	err = al.db.Transaction(func(tx *gorm.DB) error {
		for _, r := range repos {
			if err := tx.FirstOrCreate(&Repo{}, Repo{Name: r}).Error; err != nil {
				return err
			}
		}

		for _, a := range archs {
			if err := tx.FirstOrCreate(&Arch{}, Arch{Name: a}).Error; err != nil {
				return err
			}
		}

		// 清空表，失败时整个事务回滚
		if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&Base{}).Error; err != nil {
			return err
		}
		if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&Package{}).Error; err != nil {
			return err
		}
		// Cached file lists belong to the previous package database.
		if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&FileCache{}).Error; err != nil {
			return err
		}

		if err := UpdatePackages(al, tx, downloaded); err != nil {
			return err
		}

		// update lastsync
		var lastsync Attr
		if err := tx.Where("name = ?", "lastsync").First(&lastsync).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			lastsync = Attr{Name: "lastsync", Value: strSync}
			return tx.Create(&lastsync).Error
		}
		lastsync.Value = strSync
		return tx.Save(&lastsync).Error
	})
	if err != nil {
		fmt.Printf("database update failed: %s\n", err)
		return false
	}

	al.setDataVersion(remote.Unix())
	if al.filesCache != nil {
		al.filesCache.reset()
	}
	return true
}

// DownloadRepos downloads the sync databases and returns the ones that are
// available for parsing. Optional repositories (laur) are skipped when a
// mirror does not provide them.
func DownloadRepos(al *ArchLoong) ([]string, error) {
	sync_dir := filepath.Join(al.cfg.RepoDir, "sync")
	var downloaded []string

	for _, r := range repos {
		optional := strings.HasPrefix(r, "laur")
		ok := true
		for _, ext := range []string{".db", ".files"} {
			rpath := fmt.Sprintf("/%s/os/loong64/%s%s", r, r, ext)
			lpath := filepath.Join(sync_dir, r+ext)
			fmt.Printf("download %s to %s\n", rpath, lpath)
			if !al.fetchFile(rpath, lpath) {
				ok = false
				break
			}
		}

		if !ok {
			if optional {
				fmt.Printf("skip optional repository %s\n", r)
				continue
			}
			return nil, fmt.Errorf("failed to download repository %s", r)
		}
		downloaded = append(downloaded, r)
	}

	return downloaded, nil
}

func (al *ArchLoong) getPkgFiles(repo, pkg string) ([]string, error) {
	var files []string
	repo_files := filepath.Join(al.cfg.RepoDir, "sync", repo+".files")
	srcFile, err := os.Open(repo_files)
	if err != nil {
		return files, err
	}
	defer srcFile.Close()
	gr, err := gzip.NewReader(srcFile)
	if err != nil {
		return files, err
	}
	defer gr.Close()

	buf := new(strings.Builder)
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}

		if err != nil {
			return files, err
		}

		if hdr.Typeflag == tar.TypeReg && hdr.Name == pkg+"/files" {
			io.Copy(buf, tr)
			break
		}
	}
	if buf.Len() > 0 {
		files = strings.Split(buf.String(), "\n")
		if files[0] == "%FILES%" {
			files = files[1:]
		}
		if files[len(files)-1] == "" {
			files = files[:len(files)-1]
		}
	}
	return files, nil
}

func UpdatePackages(al *ArchLoong, tx *gorm.DB, selected []string) error {
	h, er := alpm.Initialize("/", al.cfg.RepoDir)
	if er != nil {
		return fmt.Errorf("initialize alpm: %w", er)
	}
	defer h.Release()

	for _, r := range selected {
		syncDB, err := h.RegisterSyncDB(r, 0)
		if err != nil {
			return fmt.Errorf("register sync database %q: %w", r, err)
		}

		for _, pkg := range syncDB.PkgCache().Slice() {
			var repo Repo
			var arch Arch
			var base Base
			if err := tx.Where("name = ?", pkg.DB().Name()).First(&repo).Error; err != nil {
				return fmt.Errorf("find repository %q: %w", pkg.DB().Name(), err)
			}
			if err := tx.Where("name = ?", pkg.Architecture()).First(&arch).Error; err != nil {
				return fmt.Errorf("find architecture %q: %w", pkg.Architecture(), err)
			}
			if err := tx.FirstOrCreate(&base, Base{Name: pkg.Base()}).Error; err != nil {
				return fmt.Errorf("find package base %q: %w", pkg.Base(), err)
			}

			p := Package{
				Name:           pkg.Name(),
				RepoID:         int(repo.ID),
				ArchID:         int(arch.ID),
				BaseID:         int(base.ID),
				Version:        pkg.Version(),
				Description:    pkg.Description(),
				URL:            pkg.URL(),
				FileName:       pkg.FileName(),
				CompressedSize: pkg.Size(),
				InstalledSize:  pkg.ISize(),
				BuildDate:      pkg.BuildDate(),
				//LastUpdate:
				Packager:     pkg.Packager(),
				Groups:       pkg.Groups().Slice(),
				Licenses:     pkg.Licenses().Slice(),
				Conflicts:    dep2str_list(pkg.Conflicts().Slice()),
				Provides:     dep2str_list(pkg.Provides().Slice()),
				Replaces:     dep2str_list(pkg.Replaces().Slice()),
				Depends:      dep2str_list(pkg.Depends().Slice()),
				OptDepends:   dep2str_list(pkg.OptionalDepends().Slice()),
				MakeDepends:  dep2str_list(pkg.MakeDepends().Slice()),
				CheckDepends: dep2str_list(pkg.CheckDepends().Slice()),
				//FilesLastUpdate:
			}
			if err := tx.Create(&p).Error; err != nil {
				return fmt.Errorf("insert package %q: %w", pkg.Name(), err)
			}
		}
	}

	return nil
}
