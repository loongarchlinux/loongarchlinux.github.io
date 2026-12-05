package main

import (
	"database/sql/driver"
	"fmt"
	"strings"
)

type Strlist []string

func (m *Strlist) Scan(val interface{}) error {
	var s string
	switch v := val.(type) {
	case nil:
		*m = Strlist{}
		return nil
	case string:
		s = v
	case []byte:
		s = string(v)
	default:
		return fmt.Errorf("unsupported type for Strlist: %T", val)
	}

	if len(s) > 0 {
		*m = strings.Split(s, "|")
	} else {
		*m = Strlist{}
	}
	return nil
}

func (m Strlist) Value() (driver.Value, error) {
	str := strings.Join(m, "|")
	return str, nil
}
