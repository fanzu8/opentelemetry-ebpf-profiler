// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"reflect"
	"testing"
)

func TestParsePIDs(t *testing.T) {
	got, err := parsePIDs("1234, 5678,,1234")
	if err != nil {
		t.Fatalf("parsePIDs failed: %v", err)
	}
	want := map[int]bool{1234: true, 5678: true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsePIDs = %v, want %v", got, want)
	}
	if got, err := parsePIDs(""); err != nil || len(got) != 0 {
		t.Fatalf("parsePIDs(empty) = %v, %v", got, err)
	}
	for _, bad := range []string{"-1", "12x", "-", "-123"} {
		if _, err := parsePIDs(bad); err == nil {
			t.Errorf("parsePIDs(%q) succeeded, want error", bad)
		}
	}
}

func TestMatchComm(t *testing.T) {
	tests := []struct {
		patterns []string
		comm     string
		want     bool
	}{
		{nil, "php", true},
		{[]string{"php"}, "php", true},
		{[]string{"php"}, "php-fpm", false},
		{[]string{"php*"}, "php-fpm", true},
		{[]string{"php*"}, "python3", false},
		{[]string{"php*", "java"}, "java", true},
		{[]string{"php*,java"}, "java", true},
		{[]string{"p?p"}, "php", true},
		{[]string{"p?p"}, "php-fpm", false},
		{[]string{"[pj]*"}, "python3", true},
		{[]string{"java"}, "php", false},
		{[]string{" "}, "php", false},
	}
	for _, tt := range tests {
		if got := matchComm(tt.patterns, tt.comm); got != tt.want {
			t.Errorf("matchComm(%v, %q) = %v, want %v", tt.patterns, tt.comm, got, tt.want)
		}
	}
}
