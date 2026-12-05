package main

import "strings"

// vercmp implements libalpm's alpm_pkg_vercmp for [epoch:]version[-pkgrel]
// strings. It returns -1, 0 or 1.
func vercmp(a, b string) int {
	if a == b {
		return 0
	}

	epoch1, version1, release1, hasRelease1 := parseEVR(a)
	epoch2, version2, release2, hasRelease2 := parseEVR(b)

	ret := rpmvercmp(epoch1, epoch2)
	if ret == 0 {
		ret = rpmvercmp(version1, version2)
		if ret == 0 && hasRelease1 && hasRelease2 {
			ret = rpmvercmp(release1, release2)
		}
	}
	return ret
}

// parseEVR splits [epoch:]version[-release], following libalpm's parseEVR.
func parseEVR(evr string) (epoch, version, release string, hasRelease bool) {
	s := 0
	for s < len(evr) && isDigit(evr[s]) {
		s++
	}

	sep := -1
	if s < len(evr) {
		if i := strings.LastIndexByte(evr[s:], '-'); i >= 0 {
			sep = s + i
		}
	}

	epoch = "0"
	versionStart := 0
	if s < len(evr) && evr[s] == ':' {
		if s > 0 {
			epoch = evr[:s]
		}
		versionStart = s + 1
	}

	versionEnd := len(evr)
	if sep >= versionStart {
		versionEnd = sep
		release = evr[sep+1:]
		hasRelease = true
	}
	version = evr[versionStart:versionEnd]
	return
}

// rpmvercmp compares alphanumeric segments like libalpm/rpm's rpmvercmp.
func rpmvercmp(a, b string) int {
	if a == b {
		return 0
	}

	i, j := 0, 0
	for i < len(a) && j < len(b) {
		sepStartI, sepStartJ := i, j
		for i < len(a) && !isAlnum(a[i]) {
			i++
		}
		for j < len(b) && !isAlnum(b[j]) {
			j++
		}
		if i >= len(a) || j >= len(b) {
			break
		}

		if i-sepStartI != j-sepStartJ {
			if i-sepStartI < j-sepStartJ {
				return -1
			}
			return 1
		}

		startI, startJ := i, j
		isnum := isDigit(a[startI])
		if isnum {
			for i < len(a) && isDigit(a[i]) {
				i++
			}
			for j < len(b) && isDigit(b[j]) {
				j++
			}
		} else {
			for i < len(a) && isAlpha(a[i]) {
				i++
			}
			for j < len(b) && isAlpha(b[j]) {
				j++
			}
		}

		// Different segment types: numeric segments are newer than alpha ones.
		if startJ == j {
			if isnum {
				return 1
			}
			return -1
		}

		segI := a[startI:i]
		segJ := b[startJ:j]
		if isnum {
			segI = strings.TrimLeft(segI, "0")
			segJ = strings.TrimLeft(segJ, "0")
			if len(segI) != len(segJ) {
				if len(segI) > len(segJ) {
					return 1
				}
				return -1
			}
		}

		if segI < segJ {
			return -1
		}
		if segI > segJ {
			return 1
		}
	}

	if i >= len(a) && j >= len(b) {
		return 0
	}
	if i >= len(a) {
		if j < len(b) && !isAlpha(b[j]) {
			return -1
		}
		return 1
	}
	if isAlpha(a[i]) {
		return -1
	}
	return 1
}

// parseDep splits "name[op version]" and strips an optdepend description.
func parseDep(dep string) (name, op, version string) {
	dep = strings.TrimSpace(dep)
	if i := strings.IndexAny(dep, "<>="); i >= 0 {
		name = strings.TrimSpace(dep[:i])
		rest := dep[i:]
		switch {
		case strings.HasPrefix(rest, ">="):
			op, version = ">=", strings.TrimSpace(rest[2:])
		case strings.HasPrefix(rest, "<="):
			op, version = "<=", strings.TrimSpace(rest[2:])
		case strings.HasPrefix(rest, "="):
			op, version = "=", strings.TrimSpace(rest[1:])
		case strings.HasPrefix(rest, ">"):
			op, version = ">", strings.TrimSpace(rest[1:])
		case strings.HasPrefix(rest, "<"):
			op, version = "<", strings.TrimSpace(rest[1:])
		default:
			name = strings.TrimSpace(dep)
		}
		return
	}

	if i := strings.Index(dep, ": "); i >= 0 {
		dep = dep[:i]
	}
	return strings.TrimSpace(dep), "", ""
}

func versionSatisfies(version, op, constraint string) bool {
	if op == "" {
		return true
	}
	if constraint == "" {
		return false
	}

	cmp := vercmp(version, constraint)
	switch op {
	case "=":
		return cmp == 0
	case ">":
		return cmp > 0
	case "<":
		return cmp < 0
	case ">=":
		return cmp >= 0
	case "<=":
		return cmp <= 0
	}
	return false
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isAlnum(c byte) bool {
	return isDigit(c) || isAlpha(c)
}
