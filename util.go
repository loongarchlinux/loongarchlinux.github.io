package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Jguer/go-alpm/v2"
)

var httpClient = &http.Client{Timeout: 15 * time.Second}

func expandUser(path string) string {
	if home, err := os.UserHomeDir(); err == nil {
		return strings.ReplaceAll(path, "~", home)
	}
	return path
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func execDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Dir(exe), nil
}

func cwdDir() string {
	wd, _ := os.Getwd()
	return wd
}

// sqliteDSN enables WAL and a busy timeout so readers are not blocked by the
// daily update transaction.
func sqliteDSN(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL"
}

func str2int64(str string) int64 {
	s := strings.TrimSpace(str)
	i, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return i
}

func getURL(url string) (body []byte, err error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		fmt.Println("http get request error:", err)
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusBadRequest {
		err = fmt.Errorf("http get %s: unexpected status %s", url, resp.Status)
		fmt.Println(err)
		return nil, err
	}

	body, err = io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println("read body error:", err)
		return nil, err
	}
	return body, nil
}

func dep2str_list(deps []alpm.Depend) []string {
	slice := []string{}
	for _, v := range deps {
		if v.Mod > 1 {
			slice = append(slice, fmt.Sprintf("%s%s%s", v.Name, v.Mod.String(), v.Version))
		} else {
			slice = append(slice, v.Name)
		}
	}
	return slice
}

func strlst_contains(s []string, str string) bool {
	for _, v := range s {
		if v == str {
			return true
		}
	}

	return false
}
