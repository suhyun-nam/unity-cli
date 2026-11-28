package client

import (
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

// stubReadDirMissing은 처음 misses번의 디렉터리 읽기에서 name을 목록에서 뺀다 (교체 순간 흉내).
func stubReadDirMissing(t *testing.T, name string, misses int) {
	t.Helper()
	orig := readDir
	calls := 0
	readDir = func(dir string) ([]os.DirEntry, error) {
		entries, err := orig(dir)
		calls++
		if err != nil || calls > misses {
			return entries, err
		}
		var kept []os.DirEntry
		for _, e := range entries {
			if e.Name() != name {
				kept = append(kept, e)
			}
		}
		return kept, nil
	}
	t.Cleanup(func() { readDir = orig })
}

// stubSleep은 기다림을 건너뛰고 횟수만 센다.
func stubSleep(t *testing.T) *int {
	t.Helper()
	orig := sleep
	count := 0
	sleep = func(time.Duration) { count++ }
	t.Cleanup(func() { sleep = orig })
	return &count
}

func TestScanInstances_ReadRetriesShareOneWaitBudget(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	writeInstanceFiles(t, map[string]Instance{
		"a.json": {State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 100, Timestamp: 1000},
		"b.json": {State: "ready", ProjectPath: "/projects/b", Port: 8091, PID: 101, Timestamp: 1000},
		"c.json": {State: "ready", ProjectPath: "/projects/c", Port: 8092, PID: 102, Timestamp: 1000},
	})
	stubReadFile(t, 1000, errSharingViolation)
	sleeps := stubSleep(t)

	if _, err := ScanInstances(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *sleeps != instanceReadAttempts-1 {
		t.Fatalf("three unreadable files waited %d times, want %d (one shared wait per retry round)", *sleeps, instanceReadAttempts-1)
	}
}

func TestDiscoverInstance_WaitsForFileBrieflyMissing(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	writeInstanceFiles(t, map[string]Instance{
		"a.json": {State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 100, Timestamp: 1000},
	})
	stubReadDirMissing(t, "a.json", 1)
	stubSleep(t)

	inst, err := DiscoverInstance("/projects/a")
	if err != nil {
		t.Fatalf("an instance file missing for a moment must be found on the next look: %v", err)
	}
	if inst.ProjectPath != "/projects/a" {
		t.Fatalf("ProjectPath: got %q", inst.ProjectPath)
	}
}

func TestDiscoverInstance_NotFoundExplainsEachFile(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{103: true})
	stubSleep(t)
	home := writeInstanceFiles(t, map[string]Instance{
		"stopped.json": {State: "stopped", ProjectPath: "/projects/target", Port: 8090, PID: 100, Timestamp: 1000},
		"fresh.json":   {State: "ready", ProjectPath: "/projects/target", Port: 8091, PID: 101, Timestamp: 0},
		"other.json":   {State: "ready", ProjectPath: "/projects/other", Port: 8092, PID: 102, Timestamp: 1000},
		"dead.json":    {State: "ready", ProjectPath: "/projects/target", Port: 8093, PID: 103, Timestamp: 1000},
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
		// 첫 시도에서 지운 파일의 이유도 마지막 오류에 남는다.
		"dead.json", "process 103 is not running",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message does not mention %q:\n%s", want, msg)
		}
	}
	// 이유 줄은 파일 경로를 되풀이하지 않는다 (줄 앞에 파일 이름이 있다).
	if strings.Contains(msg, filepath.Join(home, ".unity-cli")) {
		t.Errorf("message repeats the instances directory path:\n%s", msg)
	}
}

func TestDiscoverInstance_NoInstancesExplainsEachFile(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{101: true})
	stubSleep(t)
	writeInstanceFiles(t, map[string]Instance{
		"stopped.json": {State: "stopped", ProjectPath: "/projects/target", Port: 8090, PID: 100, Timestamp: 1000},
		"dead.json":    {State: "ready", ProjectPath: "/projects/target", Port: 8091, PID: 101, Timestamp: 1000},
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
	if !strings.Contains(msg, "dead.json") || !strings.Contains(msg, "not running") {
		t.Errorf("message does not explain the removed file of a dead process:\n%s", msg)
	}
}

func TestScanInstances_ReportsUnreadableWithoutPath(t *testing.T) {
	stubIsProcessDead(t, map[int]bool{})
	stubSleep(t)
	home := writeInstanceFiles(t, map[string]Instance{
		"a.json": {State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 100, Timestamp: 1000},
	})
	stubReadFile(t, 1000, &os.PathError{Op: "open", Path: filepath.Join(home, "x", "a.json"), Err: errSharingViolation})

	_, _, notes, err := scanInstances()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(notes) != 1 || notes[0].reason != "unreadable: "+errSharingViolation.Error() {
		t.Fatalf("notes: %+v", notes)
	}
}
