package main

import (
	"log"
	"strings"

	"gorm.io/gorm"
)

const (
	depIndexAttr    = "depindex"
	depIndexVersion = "2"
)

// PackageDep is the normalized reverse-dependency index: one row per
// (package, dependency type, dependency name). It is rebuilt by the daily
// update, mirroring the Depend table used by archweb.
type PackageDep struct {
	ID         uint   `gorm:"primarykey"`
	PackageID  uint   `gorm:"index:idx_pkgdep_pkg"`
	DepName    string `gorm:"index:idx_pkgdep_name"`
	DepOp      string `gorm:"size:2"`
	DepVersion string
	DepType    string `gorm:"size:1;index:idx_pkgdep_type"`
}

type targetVersion struct {
	version   string
	versioned bool
}

// PackageRef is a compact reverse-dependency entry. DepType uses the pacman
// letters: D=depends, O=optdepends, M=makedepends, C=checkdepends.
type PackageRef struct {
	PackageID  uint   `gorm:"column:package_id" json:"-"`
	Name       string `gorm:"column:pkgname" json:"pkgname"`
	Repo       string `gorm:"column:repo" json:"repo"`
	Arch       string `gorm:"column:arch" json:"arch"`
	DepType    string `gorm:"column:dep_type" json:"deptype"`
	DepName    string `gorm:"column:dep_name" json:"depname"`
	DepOp      string `gorm:"column:dep_op" json:"-"`
	DepVersion string `gorm:"column:dep_version" json:"-"`
}

// depName strips a version constraint from a dependency string.
// "glibc>=2.38" -> "glibc", "libfoo.so=1-64" -> "libfoo.so".
func depName(dep string) string {
	name, _, _ := parseDep(dep)
	return name
}

func dependencyRows(pkgID uint, depends, optDepends, makeDepends, checkDepends Strlist) []PackageDep {
	rows := make([]PackageDep, 0, len(depends)+len(optDepends)+len(makeDepends)+len(checkDepends))
	seen := make(map[string]struct{})

	add := func(list Strlist, depType string) {
		for _, dep := range list {
			name, op, version := parseDep(dep)
			if name == "" {
				continue
			}
			key := depType + "\x00" + name
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			rows = append(rows, PackageDep{
				PackageID:  pkgID,
				DepName:    name,
				DepOp:      op,
				DepVersion: version,
				DepType:    depType,
			})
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

func storedDepIndexVersion(db *gorm.DB) string {
	var attrs []Attr
	if err := db.Where("name = ?", depIndexAttr).Limit(1).Find(&attrs).Error; err != nil || len(attrs) == 0 {
		return ""
	}
	return attrs[0].Value
}

func setDepIndexVersion(tx *gorm.DB) error {
	var attr Attr
	return tx.Where(Attr{Name: depIndexAttr}).
		Assign(Attr{Value: depIndexVersion}).
		FirstOrCreate(&attr).Error
}

// rebuildDepsIfNeeded backfills the reverse-dependency index after upgrading
// from a database without the package_deps table or with an older schema.
func (al *ArchLoong) rebuildDepsIfNeeded() {
	var count int64
	if err := al.db.Model(&PackageDep{}).Count(&count).Error; err != nil {
		return
	}
	if count > 0 && storedDepIndexVersion(al.db) == depIndexVersion {
		return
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
		if len(rows) > 0 {
			if err := tx.CreateInBatches(rows, 1000).Error; err != nil {
				return err
			}
		}
		return setDepIndexVersion(tx)
	})
	if err != nil {
		log.Printf("rebuild dependency index: %v", err)
	}
}

// requiredBy returns packages that depend on pkg, either by its name or by a
// name it provides. It follows archweb: all dependency types are included,
// version constraints are compared with pacman's vercmp, entries are filtered
// to the package architecture plus "any", and duplicates are reduced to the
// strongest dependency type (D > O > M > C).
func (al *ArchLoong) requiredBy(pkg *Package) []PackageRef {
	targets := make(map[string][]targetVersion)
	addTarget := func(name, version string, versioned bool) {
		if name == "" {
			return
		}
		targets[name] = append(targets[name], targetVersion{version: version, versioned: versioned})
	}

	addTarget(pkg.Name, pkg.Version, true)
	for _, provided := range pkg.Provides {
		name, _, version := parseDep(provided)
		addTarget(name, version, version != "")
	}

	query := al.db.Table("package_deps").
		Select("packages.id AS package_id, packages.name AS pkgname, repos.name AS repo, "+
			"arches.name AS arch, package_deps.dep_type AS dep_type, "+
			"package_deps.dep_name AS dep_name, package_deps.dep_op AS dep_op, "+
			"package_deps.dep_version AS dep_version").
		Joins("JOIN packages ON packages.id = package_deps.package_id").
		Joins("JOIN repos ON repos.id = packages.repo_id").
		Joins("JOIN arches ON arches.id = packages.arch_id").
		Where("package_deps.dep_name IN ?", keysOf(targets)).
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

		matched := false
		for _, target := range targets[row.DepName] {
			if row.DepOp == "" {
				matched = true
				break
			}
			if target.versioned && versionSatisfies(target.version, row.DepOp, row.DepVersion) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}

		seen[row.PackageID] = struct{}{}
		refs = append(refs, row)
	}

	return trimRequiredBy(refs, strings.HasSuffix(pkg.Repo.Name, "-testing"))
}

func keysOf(m map[string][]targetVersion) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

func isTestingRepo(repo string) bool {
	return strings.HasSuffix(repo, "-testing")
}

// trimRequiredBy collapses entries with the same package name, preferring the
// testing status of the target package, like archweb does.
func trimRequiredBy(refs []PackageRef, targetTesting bool) []PackageRef {
	seen := make(map[string]struct{}, len(refs))
	hasDuplicates := false
	for _, ref := range refs {
		if _, ok := seen[ref.Name]; ok {
			hasDuplicates = true
			break
		}
		seen[ref.Name] = struct{}{}
	}
	if !hasDuplicates {
		return refs
	}

	chosen := make(map[string]PackageRef, len(refs))
	order := make([]string, 0, len(refs))
	for _, ref := range refs {
		current, ok := chosen[ref.Name]
		if !ok {
			chosen[ref.Name] = ref
			order = append(order, ref.Name)
			continue
		}
		if isTestingRepo(current.Repo) != targetTesting && isTestingRepo(ref.Repo) == targetTesting {
			chosen[ref.Name] = ref
		}
	}

	out := make([]PackageRef, 0, len(order))
	for _, name := range order {
		out = append(out, chosen[name])
	}
	return out
}
