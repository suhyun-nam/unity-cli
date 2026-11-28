package client

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// I-5: 커넥터는 heartbeat 파일을 File.Replace로 바꾼다. Windows에서는 그 순간
// 다른 프로세스가 파일을 열지 못하거나(sharing violation) 목록에서 잠깐 사라진다.
// 이런 순간에 CLI가 "인스턴스 없음"으로 끝나지 않는지 본다.

// stubReadFile은 path를 읽는 처음 failures번은 err를 돌려주고, 그 뒤에는 실제로 읽는다.
func stubReadFile(t *testing.T, failures int, err error) *int {
	t.Helper()
	orig := readFile
	var mu sync.Mutex
	calls := 0
	readFile = func(path string) ([]byte, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n <= failures {
			return nil, err
		}
		return orig(path)
	}
	t.Cleanup(func() { readFile = orig })
	return &calls
}

// errSharingViolation은 Windows가 File.Replace 순간에 내는 열기 실패를 흉내 낸다.
var errSharingViolation = errors.New("the process cannot access the file because it is being used by another process")

func TestScanInstances_RetriesTransientReadError(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	writeInstanceFiles(t, map[string]Instance{
		"a.json": {State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 100, Timestamp: 1000},
	})
	stubReadFile(t, 1, errSharingViolation)

	instances, err := ScanInstances()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(instances) != 1 {
		t.Fatalf("a file that could not be opened once must be read again: got %d instances, want 1", len(instances))
	}
}

func TestScanInstances_SkipsPersistentReadError(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	writeInstanceFiles(t, map[string]Instance{
		"a.json": {State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 100, Timestamp: 1000},
	})
	calls := stubReadFile(t, 1000, errSharingViolation)

	instances, err := ScanInstances()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(instances) != 0 {
		t.Fatalf("got %d instances, want 0", len(instances))
	}
	if *calls > instanceReadAttempts {
		t.Fatalf("read %d times, want at most %d", *calls, instanceReadAttempts)
	}
}

func TestDiscoverInstance_WaitsForFileBrieflyMissing(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	home := writeInstanceFiles(t, map[string]Instance{})
	path := filepath.Join(home, ".unity-cli", "instances", "a.json")

	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(discoverRetryDelay / 2)
		data, _ := json.Marshal(Instance{State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 100, Timestamp: 1000})
		_ = os.WriteFile(path, data, 0644)
	}()
	t.Cleanup(func() { <-done })

	inst, err := DiscoverInstance("/projects/a")
	if err != nil {
		t.Fatalf("an instance file missing for a moment must be found on the next look: %v", err)
	}
	if inst.ProjectPath != "/projects/a" {
		t.Fatalf("ProjectPath: got %q", inst.ProjectPath)
	}
}

func TestDiscoverInstance_NotFoundExplainsEachFile(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	home := writeInstanceFiles(t, map[string]Instance{
		"stopped.json": {State: "stopped", ProjectPath: "/projects/target", Port: 8090, PID: 100, Timestamp: 1000},
		"fresh.json":   {State: "ready", ProjectPath: "/projects/target", Port: 8091, PID: 101, Timestamp: 0},
		"other.json":   {State: "ready", ProjectPath: "/projects/other", Port: 8092, PID: 102, Timestamp: 1000},
	})
	dir := filepath.Join(home, ".unity-cli", "instances")
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}

	_, err := DiscoverInstance("/projects/target")
	if err == nil {
		t.Fatal("expected not found error")
	}
	msg := err.Error()
	// 첫 줄은 그대로 둔다 (kit·cmd/test.go가 이 문구로 판정한다).
	if !strings.HasPrefix(msg, "no Unity instance found for project: /projects/target") {
		t.Fatalf("first line changed: %q", msg)
	}
	for _, want := range []string{
		"stopped.json", "stopped",
		"fresh.json", "no heartbeat yet",
		"other.json", "/projects/other",
		"broken.json", "unreadable",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message does not mention %q:\n%s", want, msg)
		}
	}
}

func TestDiscoverInstance_NoInstancesExplainsEachFile(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	writeInstanceFiles(t, map[string]Instance{
		"stopped.json": {State: "stopped", ProjectPath: "/projects/target", Port: 8090, PID: 100, Timestamp: 1000},
	})

	_, err := DiscoverInstance("")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "no Unity instances running") {
		t.Fatalf("first line changed: %q", msg)
	}
	if !strings.Contains(msg, "stopped.json") || !strings.Contains(msg, "stopped") {
		t.Errorf("message does not explain the stopped file:\n%s", msg)
	}
}
