package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestDepName(t *testing.T) {
	tests := map[string]string{
		"glibc>=2.38":    "glibc",
		"libfoo.so=1-64": "libfoo.so",
		"bar":            "bar",
		"baz<2":          "baz",
		" qux = 1":       "qux",
		"":               "",
	}
	for dep, want := range tests {
		if got := depName(dep); got != want {
			t.Errorf("depName(%q) = %q, want %q", dep, got, want)
		}
	}
}

func TestDependencyRows(t *testing.T) {
	rows := dependencyRows(7,
		Strlist{"foo>=1", "foo"},
		Strlist{"foo: optional"},
		Strlist{"make"},
		Strlist{"check"})

	want := []struct {
		name, op, version, depType string
	}{
		{"foo", ">=", "1", "D"},
		{"foo", "", "", "O"},
		{"make", "", "", "M"},
		{"check", "", "", "C"},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v, want %d entries", rows, len(want))
	}
	for i := range want {
		row := rows[i]
		if row.DepName != want[i].name || row.DepOp != want[i].op ||
			row.DepVersion != want[i].version || row.DepType != want[i].depType ||
			row.PackageID != 7 {
			t.Errorf("row %d = %+v, want %+v", i, row, want[i])
		}
	}
}

func TestRequiredBy(t *testing.T) {
	al := newTestArchLoong(t)
	repo := Repo{Name: "core"}
	arches := map[string]Arch{}
	for _, name := range []string{"loong64", "any", "x86_64"} {
		a := Arch{Name: name}
		if err := al.db.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
		arches[name] = a
	}
	base := Base{Name: "libfoo"}
	if err := al.db.Create(&base).Error; err != nil {
		t.Fatal(err)
	}
	if err := al.db.Create(&repo).Error; err != nil {
		t.Fatal(err)
	}

	mk := func(name string, arch Arch, depends, optDepends, makeDepends, checkDepends, provides Strlist) *Package {
		p := &Package{
			Name:         name,
			RepoID:       int(repo.ID),
			ArchID:       int(arch.ID),
			BaseID:       int(base.ID),
			Depends:      depends,
			OptDepends:   optDepends,
			MakeDepends:  makeDepends,
			CheckDepends: checkDepends,
			Provides:     provides,
		}
		if err := al.db.Create(p).Error; err != nil {
			t.Fatal(err)
		}
		return p
	}

	lib := mk("libfoo", arches["loong64"], nil, nil, nil, nil, Strlist{"sh=2.0"})
	lib.Arch = arches["loong64"]
	lib.Repo = repo
	lib.Version = "2.0-1"
	if err := al.db.Save(lib).Error; err != nil {
		t.Fatal(err)
	}
	mk("app", arches["loong64"], Strlist{"libfoo>=1.0"}, nil, nil, nil, nil)
	mk("old-app", arches["loong64"], Strlist{"libfoo>=3.0"}, nil, nil, nil, nil)
	mk("sh-user", arches["loong64"], Strlist{"sh>=1.5"}, nil, nil, nil, nil)
	mk("sh-old", arches["loong64"], Strlist{"sh>=3.0"}, nil, nil, nil, nil)
	mk("any-user", arches["any"], Strlist{"libfoo"}, nil, nil, nil, nil)
	mk("otherarch", arches["x86_64"], Strlist{"libfoo"}, nil, nil, nil, nil)
	mk("opt-user", arches["loong64"], nil, Strlist{"libfoo"}, nil, nil, nil)
	mk("make-user", arches["loong64"], nil, nil, Strlist{"libfoo"}, nil, nil)
	mk("check-user", arches["loong64"], nil, nil, nil, Strlist{"libfoo"}, nil)

	al.rebuildDepsIfNeeded()

	refs := al.requiredBy(lib)
	want := []struct {
		name    string
		depType string
		depName string
	}{
		{"any-user", "D", "libfoo"},
		{"app", "D", "libfoo"},
		{"sh-user", "D", "sh"},
		{"opt-user", "O", "libfoo"},
		{"make-user", "M", "libfoo"},
		{"check-user", "C", "libfoo"},
	}
	if len(refs) != len(want) {
		t.Fatalf("requiredBy = %+v, want %d packages", refs, len(want))
	}
	for i := range want {
		ref := refs[i]
		if ref.Name != want[i].name || ref.DepType != want[i].depType || ref.DepName != want[i].depName {
			t.Errorf("ref %d = %+v, want %s/%s/%s", i, ref, want[i].name, want[i].depType, want[i].depName)
		}
		if ref.Repo != "core" {
			t.Errorf("ref %d repo = %q", i, ref.Repo)
		}
	}
	if refs[0].Arch != "any" || refs[1].Arch != "loong64" {
		t.Errorf("unexpected architectures: %+v", refs[:2])
	}
}

func TestTrimRequiredBy(t *testing.T) {
	refs := []PackageRef{
		{Name: "app", Repo: "core"},
		{Name: "app", Repo: "core-testing"},
		{Name: "other", Repo: "extra"},
	}

	stable := trimRequiredBy(refs, false)
	if len(stable) != 2 {
		t.Fatalf("stable trim = %+v, want 2 entries", stable)
	}
	if stable[0].Name != "app" || stable[0].Repo != "core" {
		t.Errorf("stable trim kept %+v", stable[0])
	}
	if stable[1].Name != "other" {
		t.Errorf("stable trim lost other: %+v", stable)
	}

	testing := trimRequiredBy(refs, true)
	if len(testing) != 2 {
		t.Fatalf("testing trim = %+v, want 2 entries", testing)
	}
	if testing[0].Name != "app" || testing[0].Repo != "core-testing" {
		t.Errorf("testing trim kept %+v", testing[0])
	}
}

func TestOnePackageIncludesRequiredBy(t *testing.T) {
	al := newTestArchLoong(t)
	repo := Repo{Name: "core"}
	arch := Arch{Name: "loong64"}
	base := Base{Name: "libfoo"}
	for _, v := range []interface{}{&repo, &arch, &base} {
		if err := al.db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	mk := func(name string, depends, optDepends Strlist) {
		p := Package{
			Name:       name,
			RepoID:     int(repo.ID),
			ArchID:     int(arch.ID),
			BaseID:     int(base.ID),
			Depends:    depends,
			OptDepends: optDepends,
		}
		if err := al.db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
	}
	mk("libfoo", nil, nil)
	mk("app", Strlist{"libfoo"}, nil)
	mk("opt-app", nil, Strlist{"libfoo"})
	al.rebuildDepsIfNeeded()

	w := get(t, al.SetupRouter(), "/api/v1/package/?repo=core&arch=loong64&name=libfoo", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	var resp struct {
		RequiredBy []PackageRef `json:"requiredby"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.RequiredBy) != 2 {
		t.Fatalf("requiredby = %+v, want 2", resp.RequiredBy)
	}
	if resp.RequiredBy[0].Name != "app" || resp.RequiredBy[0].DepType != "D" {
		t.Errorf("first requiredby = %+v", resp.RequiredBy[0])
	}
	if resp.RequiredBy[1].Name != "opt-app" || resp.RequiredBy[1].DepType != "O" {
		t.Errorf("second requiredby = %+v", resp.RequiredBy[1])
	}
}
