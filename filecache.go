package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"log"
	"time"

	"gorm.io/gorm/clause"
)

// FileCache persists package file lists extracted from the *.files archives,
// so a restart or a second process does not have to scan them again.
type FileCache struct {
	ID        uint   `gorm:"primarykey"`
	Repo      string `gorm:"uniqueIndex:file_cache_key"`
	Arch      string `gorm:"uniqueIndex:file_cache_key"`
	Name      string `gorm:"uniqueIndex:file_cache_key"`
	Version   string `gorm:"uniqueIndex:file_cache_key"`
	Data      []byte `gorm:"type:blob"`
	CreatedAt time.Time
}

func encodeFileList(files []string) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(zw).Encode(files); err != nil {
		zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeFileList(data []byte) ([]string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	var files []string
	if err := json.NewDecoder(zr).Decode(&files); err != nil {
		return nil, err
	}
	return files, nil
}

func (al *ArchLoong) loadCachedFiles(repo, arch, name, version string) ([]string, bool) {
	var rows []FileCache
	err := al.db.Select("data").
		Where("repo = ? AND arch = ? AND name = ? AND version = ?", repo, arch, name, version).
		Limit(1).Find(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, false
	}

	files, err := decodeFileList(rows[0].Data)
	if err != nil {
		log.Printf("decode cached files for %s/%s/%s: %v", repo, arch, name, err)
		return nil, false
	}
	return files, true
}

func (al *ArchLoong) saveCachedFiles(repo, arch, name, version string, files []string) {
	data, err := encodeFileList(files)
	if err != nil {
		log.Printf("encode cached files for %s/%s/%s: %v", repo, arch, name, err)
		return
	}

	row := FileCache{
		Repo:    repo,
		Arch:    arch,
		Name:    name,
		Version: version,
		Data:    data,
	}
	if err := al.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		log.Printf("save cached files for %s/%s/%s: %v", repo, arch, name, err)
	}
}
