package main

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestParseMirrorList(t *testing.T) {
	body := []byte(`##
## Arch Linux repository mirrorlist
##

#Server = https://commented.example/loongarch/archlinux/$repo/os/$arch
Server = https://a.example/loongarch/archlinux/$repo/os/$arch
Server=https://b.example/loongarch/archlinux/$repo/os/$arch/
garbage line
Repo = https://not-a-server.example/$repo
Server = https://a.example/loongarch/archlinux/$repo/os/$arch
`)
	current := []string{"https://existing.example/loongarch/archlinux"}
	want := []string{
		"https://existing.example/loongarch/archlinux",
		"https://a.example/loongarch/archlinux",
		"https://b.example/loongarch/archlinux",
	}

	got := parseMirrorList(body, current)
	if !equalStrings(got, want) {
		t.Errorf("parseMirrorList() = %v, want %v", got, want)
	}
}

func TestMirrorPersistence(t *testing.T) {
	al := newTestArchLoong(t)
	want := []string{
		"https://mirror.example/loongarch/archlinux",
		"https://new.example/loongarch/archlinux",
	}

	al.setMirrors(want)
	if err := al.saveMirrors(want); err != nil {
		t.Fatalf("saveMirrors: %v", err)
	}

	reloaded := &ArchLoong{
		cfg: &Config{Mirrors: []string{"https://mirror.example/loongarch/archlinux"}},
		db:  al.db,
	}
	reloaded.loadMirrors()

	if got := reloaded.GetMirrors(); !equalStrings(got, want) {
		t.Errorf("reloaded mirrors = %v, want %v", got, want)
	}
}

func TestMirrorPersistenceDeduplicates(t *testing.T) {
	al := newTestArchLoong(t)
	mirrors := []string{
		"https://mirror.example/loongarch/archlinux",
		"https://new.example/loongarch/archlinux",
	}
	al.setMirrors(mirrors)
	if err := al.saveMirrors(mirrors); err != nil {
		t.Fatalf("saveMirrors: %v", err)
	}

	reloaded := &ArchLoong{cfg: &Config{Mirrors: append([]string(nil), mirrors...)}, db: al.db}
	reloaded.loadMirrors()

	if got := reloaded.GetMirrors(); !equalStrings(got, mirrors) {
		t.Errorf("deduplicated mirrors = %v, want %v", got, mirrors)
	}
}

func TestMirrorsConcurrentAccess(t *testing.T) {
	al := newTestArchLoong(t)
	base := strings.Join(al.GetMirrors(), ",")
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = al.GetMirrors()
			}
		}()
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				al.setMirrors([]string{fmt.Sprintf("https://mirror-%d.example/loongarch/archlinux", n)})
			}
		}(i)
	}
	wg.Wait()

	if base == "" {
		t.Error("initial mirror list should not be empty")
	}
}
