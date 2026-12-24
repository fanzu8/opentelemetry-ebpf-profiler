package main

import (
	"strings"
	"testing"
)

func TestCgroupMatchesV1(t *testing.T) {
	v1 := "11:cpuset:/docker/abc123\n" +
		"5:cpu,cpuacct:/kubepods/burstable/pod6a96cb0b/abc123\n" +
		"8:memory:/kubepods/burstable/pod6a96cb0b/abc123\n" +
		"1:name=systemd:/docker/abc123\n"
	for _, pat := range []string{
		"pod6a96cb0b",
		"/kubepods/burstable",
		"cpu,cpuacct:/kubepods",
		"5:cpu,cpuacct:",
		"*/pod6a96cb0b/*",
		"abc123",
	} {
		if !cgroupMatches(v1, pat) {
			t.Errorf("v1 should match %q", pat)
		}
	}
	for _, pat := range []string{"pod_other", "memory:/docker/abc123"} {
		if cgroupMatches(v1, pat) {
			t.Errorf("v1 should not match %q", pat)
		}
	}
}

func TestCgroupMatchesV2(t *testing.T) {
	v2 := "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod6a96cb0b.slice/cri-containerd-abc123.scope\n"
	for _, pat := range []string{
		"pod6a96cb0b",
		"kubepods.slice",
		"cri-containerd-abc123",
		"0::/kubepods.slice",
		"*/kubepods-*pod6a96cb0b.slice/*",
	} {
		if !cgroupMatches(v2, pat) {
			t.Errorf("v2 should match %q", pat)
		}
	}
	if cgroupMatches(v2, "pod_other") {
		t.Errorf("v2 should not match pod_other")
	}
}

func TestCgroupMatchesHybrid(t *testing.T) {
	hybrid := "11:memory:/kubepods/burstable/podAAA\n" +
		"10:cpu,cpuacct:/kubepods/burstable/podAAA\n" +
		"0::/system.slice/docker-123.scope\n"
	for _, pat := range []string{"podAAA", "cpu,cpuacct:/kubepods"} {
		if !cgroupMatches(hybrid, pat) {
			t.Errorf("hybrid should match %q", pat)
		}
	}
	for _, pat := range []string{"podBBB", "system.slice/docker-123", "0::/system.slice", "11:memory:"} {
		if cgroupMatches(hybrid, pat) {
			t.Errorf("hybrid CPU filter should not match %q", pat)
		}
	}
	if cgroupMatches("8:cpuacct:/a\n4:cpuset:/a", "/a") {
		t.Fatal("cpuacct and cpuset are not the cpu controller")
	}
	if !cgroupMatches("0::/unified\n4:cpuset:/elsewhere", "unified") {
		t.Fatal("without a v1 cpu membership, use the unified hierarchy")
	}
}

func TestNormalizeAndParseContainerIDs(t *testing.T) {
	id := strings.Repeat("a1b2c3d4", 8)
	ids, err := parseContainerIDs([]string{"Containerd://" + id[:12], id[:6] + "," + id[:8]})
	if err != nil {
		t.Fatalf("parseContainerIDs failed: %v", err)
	}
	if len(ids) != 3 || ids[0] != id[:12] || ids[1] != id[:6] || ids[2] != id[:8] {
		t.Fatalf("parseContainerIDs = %v", ids)
	}
	longID := id + id // >64 hex chars is accepted (only minimum length is enforced)
	if got, err := normalizeContainerID(longID); err != nil || got != longID {
		t.Errorf("normalizeContainerID(long) = %q, %v", got, err)
	}
	if got, err := normalizeContainerID(id[:10]); err != nil || got != id[:10] {
		t.Errorf("normalizeContainerID(10-char prefix) = %q, %v", got, err)
	}
	for _, bad := range []string{"abc", "zzzzzz", "1234567x"} {
		if _, err := parseContainerIDs([]string{bad}); err == nil {
			t.Errorf("parseContainerIDs(%q) succeeded, want error", bad)
		}
	}
}

func TestContainerIDMatchingAndExtraction(t *testing.T) {
	id := strings.Repeat("a1b2c3d4", 8)
	full64 := id
	cases := []struct {
		name    string
		cgroup  string
		runtime string
	}{
		{"containerd systemd", "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod6a96cb0b.slice/cri-containerd-" + id + ".scope\n", "containerd"},
		{"docker systemd", "0::/system.slice/docker-" + id + ".scope\n", "docker"},
		{"nerdctl systemd", "0::/system.slice/nerdctl-" + id + ".scope\n", "containerd"},
		{"docker cgroupfs", "5:cpu,cpuacct:/docker/" + id + "\n11:cpuset:/docker/" + id + "\n", "docker"},
		{"k8s cgroupfs", "0::/kubepods/burstable/pod6a96cb0b/" + id + "\n", "kubernetes"},
		{"cri-o systemd", "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod6a96cb0b.slice/crio-" + id + ".scope\n", "cri-o"},
		{"podman systemd", "0::/machine.slice/libpod-" + id + ".scope\n", "podman"},
		{"hybrid docker", "5:cpu,cpuacct:/docker/" + id + "\n0::/system.slice/docker-" + id + ".scope\n", "docker"},
	}
	for _, c := range cases {
		for _, p := range []string{id[:6], id[:8], id[:12], full64} {
			if !cgroupMatchesContainerID(c.cgroup, []string{p}) {
				t.Errorf("%s: should match prefix %q", c.name, p)
			}
		}
		if cgroupMatchesContainerID(c.cgroup, []string{"deadbeef"}) {
			t.Errorf("%s: should not match deadbeef", c.name)
		}
		gotID, gotRuntime := extractContainerInfo(c.cgroup)
		if gotID != full64 || gotRuntime != c.runtime {
			t.Errorf("%s: extractContainerInfo = %q/%q, want %q/%q", c.name, gotID, gotRuntime, full64, c.runtime)
		}
	}
	if cgroupMatchesContainerID("0::/user.slice/user-1000.slice/session-1.scope\n", []string{id[:12]}) {
		t.Errorf("non-container cgroup should not match")
	}
}

func TestParseProcCgroupFormats(t *testing.T) {
	v1 := "11:cpuset:/docker/abc123\n5:cpu,cpuacct:/kubepods/burstable/podAAA/abc123\n"
	e1 := parseProcCgroup(v1)
	if len(e1) != 2 || e1[0].Hierarchy != "11" || e1[0].Controllers != "cpuset" || e1[0].Path != "/docker/abc123" ||
		e1[1].Controllers != "cpu,cpuacct" || e1[1].Path != "/kubepods/burstable/podAAA/abc123" {
		t.Errorf("v1 parse = %+v", e1)
	}
	v2 := "0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-podAAA.slice/cri-containerd-abc123.scope\n"
	e2 := parseProcCgroup(v2)
	if len(e2) != 1 || e2[0].Hierarchy != "0" || e2[0].Controllers != "" || e2[0].Path != "/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-podAAA.slice/cri-containerd-abc123.scope" {
		t.Errorf("v2 parse = %+v", e2)
	}
	hybrid := "11:memory:/kubepods/burstable/podAAA/abc123\n5:cpu,cpuacct:/kubepods/burstable/podAAA/abc123\n0::/system.slice/docker-abc123.scope\n"
	e3 := parseProcCgroup(hybrid)
	if len(e3) != 3 || e3[2].Hierarchy != "0" || e3[2].Path != "/system.slice/docker-abc123.scope" {
		t.Errorf("hybrid parse = %+v", e3)
	}
}

func TestContainerIDHybridRuntimePreference(t *testing.T) {
	id := strings.Repeat("a1b2c3d4", 8)
	hybrid := "11:memory:/kubepods/burstable/pod6a96cb0b/" + id + "\n" +
		"5:cpu,cpuacct:/kubepods/burstable/pod6a96cb0b/" + id + "\n" +
		"0::/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod6a96cb0b.slice/cri-containerd-" + id + ".scope\n"
	if !cgroupMatchesContainerID(hybrid, []string{id[:6]}) {
		t.Errorf("hybrid should match short prefix")
	}
	gotID, runtime := extractContainerInfo(hybrid)
	if gotID != id || runtime != "containerd" {
		t.Errorf("hybrid extract = %q/%q, want %q/containerd", gotID, runtime, id)
	}
}

func TestContainerIDArbitraryPrefixLengths(t *testing.T) {
	id := strings.Repeat("0123456789abcdef", 4) // 64 hex chars
	v2 := "0::/system.slice/docker-" + id + ".scope\n"
	for _, n := range []int{6, 7, 8, 10, 12, 16, 32, 64} {
		if !cgroupMatchesContainerID(v2, []string{id[:n]}) {
			t.Errorf("prefix length %d should match", n)
		}
	}
}
