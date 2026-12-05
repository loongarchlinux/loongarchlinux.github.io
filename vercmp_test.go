package main

import "testing"

func TestVercmp(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.5.0", "1.5.0", 0},
		{"1.5.1", "1.5.0", 1},
		{"1.5.1", "1.5", 1},
		{"1.5.0-1", "1.5.0-1", 0},
		{"1.5.0-1", "1.5.0-2", -1},
		{"1.5.0-1", "1.5.1-1", -1},
		{"1.5.0-2", "1.5.1-1", -1},
		{"1.5-1", "1.5.1-1", -1},
		{"1.5-2", "1.5.1-1", -1},
		{"1.5-2", "1.5.1-2", -1},
		{"1.5", "1.5-1", 0},
		{"1.5-1", "1.5", 0},
		{"1.1-1", "1.1", 0},
		{"1.0-1", "1.1", -1},
		{"1.1-1", "1.0", 1},
		{"1.5b-1", "1.5-1", -1},
		{"1.5b", "1.5", -1},
		{"1.5b-1", "1.5", -1},
		{"1.5b", "1.5.1", -1},
		{"1.0a", "1.0alpha", -1},
		{"1.0alpha", "1.0b", -1},
		{"1.0b", "1.0beta", -1},
		{"1.0beta", "1.0rc", -1},
		{"1.0rc", "1.0", -1},
		{"1.5.a", "1.5", 1},
		{"1.5.b", "1.5.a", 1},
		{"1.5.1", "1.5.b", 1},
		{"1.5.b-1", "1.5.b", 0},
		{"1.5-1", "1.5.b", -1},
		{"2.0", "2_0", 0},
		{"2.0_a", "2_0.a", 0},
		{"2.0a", "2.0.a", -1},
		{"2___a", "2_a", 1},
		{"0:1.0", "0:1.0", 0},
		{"0:1.0", "0:1.1", -1},
		{"1:1.0", "0:1.0", 1},
		{"1:1.0", "0:1.1", 1},
		{"1:1.0", "2:1.1", -1},
		{"1:1.0", "0:1.0-1", 1},
		{"1:1.0-1", "0:1.1-1", 1},
		{"0:1.0", "1.0", 0},
		{"0:1.0", "1.1", -1},
		{"0:1.1", "1.0", 1},
		{"1:1.0", "1.0", 1},
		{"1:1.0", "1.1", 1},
		{"1:1.1", "1.1", 1},
	}

	for _, tt := range tests {
		if got := vercmp(tt.a, tt.b); got != tt.want {
			t.Errorf("vercmp(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := vercmp(tt.b, tt.a); got != -tt.want {
			t.Errorf("vercmp(%q, %q) = %d, want %d", tt.b, tt.a, got, -tt.want)
		}
	}
}

func TestVersionSatisfies(t *testing.T) {
	tests := []struct {
		version, op, constraint string
		want                    bool
	}{
		{"2.0-1", "", "", true},
		{"2.0-1", ">=", "2.0", true},
		{"2.0-1", ">=", "2.0-1", true},
		{"2.0-1", ">=", "2.1", false},
		{"2.0-1", ">", "2.0-1", false},
		{"2.0-1", "=", "2.0-1", true},
		{"2.0-1", "=", "2.0", true},
		{"2.0-1", "<", "2.1", true},
		{"2.0-1", "<=", "2.0-1", true},
		{"1:2.0-1", ">=", "2.0-1", true},
		{"2.0-1", ">=", "", false},
	}
	for _, tt := range tests {
		if got := versionSatisfies(tt.version, tt.op, tt.constraint); got != tt.want {
			t.Errorf("versionSatisfies(%q, %q, %q) = %v, want %v",
				tt.version, tt.op, tt.constraint, got, tt.want)
		}
	}
}

func TestParseDep(t *testing.T) {
	tests := []struct {
		dep, name, op, version string
	}{
		{"glibc>=2.38", "glibc", ">=", "2.38"},
		{"libfoo.so=1-64", "libfoo.so", "=", "1-64"},
		{"bar", "bar", "", ""},
		{"baz<2", "baz", "<", "2"},
		{"qux>1.0", "qux", ">", "1.0"},
		{"foo<=3", "foo", "<=", "3"},
		{"zlib: compression support", "zlib", "", ""},
	}
	for _, tt := range tests {
		name, op, version := parseDep(tt.dep)
		if name != tt.name || op != tt.op || version != tt.version {
			t.Errorf("parseDep(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tt.dep, name, op, version, tt.name, tt.op, tt.version)
		}
	}
}
