// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func parsePIDs(s string) (map[int]bool, error) {
	res := make(map[int]bool)
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "-") {
			return nil, fmt.Errorf("invalid pid %q: looks like a flag (is your pid shell variable empty?)", p)
		}
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid pid %q: %v", p, err)
		}
		res[int(n)] = true
	}
	return res, nil
}

func matchComm(patterns []string, comm string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pat := range patterns {
		for _, p := range strings.Split(pat, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if ok, err := path.Match(p, comm); err == nil && ok {
				return true
			}
		}
	}
	return false
}
