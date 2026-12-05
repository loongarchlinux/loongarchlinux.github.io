package main

import (
	"log"
	"strings"

	"gorm.io/gorm"
)

// PackageDep is the normalized reverse-dependency index: one row per
// (package, dependency type, dependency name). It is rebuilt by the daily
// update, mirroring the Depend table used by archweb.
type PackageDep struct {
	ID        uint   `gorm:"primarykey"`
	PackageID uint   `gorm:"index:idx_pkgdep_pkg"`
	DepName   string `gorm:"index:idx_pkgdep_name"`
	DepType   string `gorm:"size:1;index:idx_pkgdep_type"`
}

// PackageRef is a compact reverse-dependency entry. DepType uses the pacman
// letters: D=depends, O=optdepends, M=makedepends, C=checkdepends.
type PackageRef struct {
	PackageID uint   `gorm:"column:package_id" json:"-"`
	Name      string `gorm:"column:pkgname" json:"pkgname"`
	Repo      string `gorm:"column:repo" json:"repo"`
	Arch      string `gorm:"column:arch" json:"arch"`
	DepType   string `gorm:"column:dep_type" json:"deptype"`
	DepName   string `gorm:"column:dep_name" json:"depname"`
}

// depName strips a version constraint from a dependency string.
// "glibc>=2.38" -> "glibc", "libfoo.so=1-64" -> "libfoo.so".
func depName(dep string) string {
	dep = strings.TrimSpace(dep)
	if i := strings.IndexAny(dep, "<>=:"); i >= 0 {
		dep = dep[:i]
	}
	return strings.TrimSpace(dep)
}

func dependencyRows(pkgID uint, depends, optDepends, makeDepends, checkDepends Strlist) []PackageDep {
	rows := make([]PackageDep, 0, len(depends)+len(optDepends)+len(makeDepends)+len(checkDepends))
	seen := make(map[string]struct{})

	add := func(list Strlist, depType string) {
		for _, dep := range list {
			name := depName(dep)
			if name == "" {
				continue
			}
			key := depType + "\x00" + name
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			rows = append(rows, PackageDep{PackageID: pkgID, DepName: name, DepType: depType})
		}
	}

	add(depends, "D")
	add(optDepends, "O")
	add(makeDepends, "M")
	add(checkDepends, "C")
	return rows
}

func (al *ArchLoong) addPackageDeps(tx *gorm.DB, pkgID uint, e *repoEntry) error {
	rows := dependencyRows(pkgID, e.Depends, e.OptDepends, e.MakeDepends, e.CheckDepends)
	if len(rows) == 0 {
		return nil
	}
	return tx.CreateInBatches(rows, 200).Error
}

// rebuildDepsIfNeeded backfills the reverse-dependency index after upgrading
// from a database that did not have the package_deps table, or that stored
// direct dependencies only.
func (al *ArchLoong) rebuildDepsIfNeeded() {
	var count, legacy int64
	if err := al.db.Model(&PackageDep{}).Count(&count).Error; err != nil {
		return
	}
	if count > 0 {
		if err := al.db.Model(&PackageDep{}).
			Where("dep_type = '' OR dep_type IS NULL").
			Count(&legacy).Error; err != nil {
			return
		}
		if legacy == 0 {
			return
		}
	}

	var pkgs []Package
	if err := al.db.Select("id", "depends", "opt_depends", "make_depends", "check_depends").
		Find(&pkgs).Error; err != nil {
		return
	}

	var rows []PackageDep
	for i := range pkgs {
		rows = append(rows, dependencyRows(pkgs[i].ID, pkgs[i].Depends,
			pkgs[i].OptDepends, pkgs[i].MakeDepends, pkgs[i].CheckDepends)...)
	}

	err := al.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&PackageDep{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.CreateInBatches(rows, 1000).Error
	})
	if err != nil {
		log.Printf("rebuild dependency index: %v", err)
	}
}

// requiredBy returns packages that depend on pkg, either by its name or by a
// name it provides. It follows archweb: all dependency types are included,
// entries are filtered to the package architecture plus "any", and duplicates
// are reduced to the strongest dependency type (D > O > M > C).
func (al *ArchLoong) requiredBy(pkg *Package) []PackageRef {
	names := []string{pkg.Name}
	seenNames := map[string]struct{}{pkg.Name: {}}
	for _, provided := range pkg.Provides {
		name := depName(provided)
		if name == "" {
			continue
		}
		if _, ok := seenNames[name]; ok {
			continue
		}
		seenNames[name] = struct{}{}
		names = append(names, name)
	}

	query := al.db.Table("package_deps").
		Select("packages.id AS package_id, packages.name AS pkgname, repos.name AS repo, "+
			"arches.name AS arch, package_deps.dep_type AS dep_type, package_deps.dep_name AS dep_name").
		Joins("JOIN packages ON packages.id = package_deps.package_id").
		Joins("JOIN repos ON repos.id = packages.repo_id").
		Joins("JOIN arches ON arches.id = packages.arch_id").
		Where("package_deps.dep_name IN ?", names).
		Where("packages.id <> ?", pkg.ID).
		Order("CASE package_deps.dep_type " +
			"WHEN 'D' THEN 0 WHEN 'O' THEN 1 WHEN 'M' THEN 2 WHEN 'C' THEN 3 ELSE 9 END, " +
			"packages.name, arches.name, repos.name")

	if pkg.Arch.Name != "" && pkg.Arch.Name != "any" {
		query = query.Where("arches.name IN ?", []string{pkg.Arch.Name, "any"})
	}

	var rows []PackageRef
	if err := query.Scan(&rows).Error; err != nil {
		log.Printf("required by %s: %v", pkg.Name, err)
		return []PackageRef{}
	}

	refs := make([]PackageRef, 0, len(rows))
	seen := make(map[uint]struct{}, len(rows))
	for _, row := range rows {
		if _, ok := seen[row.PackageID]; ok {
			continue
		}
		seen[row.PackageID] = struct{}{}
		refs = append(refs, row)
	}
	return refs
}
