//go:build !windows

package bridge

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Two servers on one machine: stopping one must leave the other's browser alone.
func TestKillServerChromeSparesOtherServers(t *testing.T) {
	dir := t.TempDir()
	start := func(server string) (*exec.Cmd, chan error) {
		profile := filepath.Join(dir, server, ".pinchtab", "profiles", "default")
		cmd := exec.Command("sh", "-c", "sleep 30; :", "chrome", "--user-data-dir="+profile)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, done
	}
	_, mine := start("mine")
	_, other := start("other")
	time.Sleep(100 * time.Millisecond)

	KillServerChrome(filepath.Join(dir, "mine", ".pinchtab", "profiles"))
	select {
	case <-mine:
	case <-time.After(5 * time.Second):
		t.Error("the server's own browser survived")
	}
	select {
	case <-other:
		t.Error("another server's browser was killed")
	case <-time.After(200 * time.Millisecond):
	}
}

// cmdlineHasExactArg lives in cleanup.go, which is //go:build !windows. Keeping its
// test beside the tagged implementation is what stops `go vet ./...` and the package
// test binary from failing to build on Windows.
func TestCmdlineHasExactUserDataDirArgAvoidsPrefixCollision(t *testing.T) {
	args := [][]byte{
		[]byte("/Applications/Chrome"),
		[]byte("--user-data-dir=/var/lib/pt/profile10"),
		[]byte("--remote-debugging-port=9222"),
	}
	if cmdlineHasExactArg(args, "--user-data-dir=/var/lib/pt/profile1") {
		t.Fatal("profile1 matched profile10")
	}
	if !cmdlineHasExactArg(args, "--user-data-dir=/var/lib/pt/profile10") {
		t.Fatal("profile10 should match exact user-data-dir arg")
	}
}
