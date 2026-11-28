package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/suhyun-nam/unity-cli/internal/client"
)

// I-5 리뷰 반영: 인스턴스 탐색이 교체 순간을 넘기려고 잠깐 기다리게 되면서 cmd 쪽에서 닿는 곳.

func TestStatusInstances_RetriesWhenFileBrieflyMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".unity-cli", "instances")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(5 * time.Millisecond)
		data, _ := json.Marshal(client.Instance{State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: os.Getpid(), Timestamp: time.Now().UnixMilli()})
		_ = os.WriteFile(filepath.Join(dir, "a.json"), data, 0644)
	}()
	t.Cleanup(func() { <-done })

	instances, err := statusInstances("/projects/a")
	if err != nil {
		t.Fatalf("status must look again when the instance file is missing for a moment: %v", err)
	}
	if len(instances) != 1 {
		t.Fatalf("got %d instances, want 1", len(instances))
	}
}

func TestSendWithRetry_DoesNotSendAfterDeadline(t *testing.T) {
	origHealth, origSend := healthCheck, sendCommand
	t.Cleanup(func() { healthCheck, sendCommand = origHealth, origSend })
	healthCheck = func(*client.Instance, int) (*client.Instance, error) {
		t.Fatal("health must not be checked after the deadline")
		return nil, nil
	}
	sendCommand = func(*client.Instance, string, interface{}, int) (*client.CommandResponse, error) {
		t.Fatal("command must not be sent after the deadline")
		return nil, nil
	}

	resolve := func() (*client.Instance, error) {
		time.Sleep(30 * time.Millisecond) // 탐색이 마감보다 오래 걸린 경우
		return &client.Instance{State: "ready", ProjectPath: "/projects/a", Port: 8090, PID: 1, ConnectorVersion: "0.4.2"}, nil
	}
	if _, err := sendWithRetry(resolve, "list", nil, 10); err == nil {
		t.Fatal("expected a timeout error")
	}
}

func TestPollTestResults_ReadsResultsWrittenDuringFinalResolve(t *testing.T) {
	dir := setTestHome(t)

	prevTimeout, prevGrace := testResultsPollTimeout, testResultsGoneGrace
	testResultsPollTimeout = time.Second
	testResultsGoneGrace = 0
	t.Cleanup(func() {
		testResultsPollTimeout = prevTimeout
		testResultsGoneGrace = prevGrace
	})

	resultsPath := filepath.Join(dir, "test-results-final-1.json")
	resp, err := pollTestResults(resultsPath, func() (*client.Instance, error) {
		// 탐색이 도는 사이 커넥터가 결과를 쓰고 에디터가 사라진 경우
		data, _ := json.Marshal(client.CommandResponse{Success: true, Message: "done"})
		_ = os.WriteFile(resultsPath, data, 0644)
		return nil, fmt.Errorf("no Unity instance found for project: /projects/current")
	})
	if err != nil {
		t.Fatalf("results written before giving up must be returned, got %v", err)
	}
	if !resp.Success || resp.Message != "done" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if _, err := os.Stat(resultsPath); !os.IsNotExist(err) {
		t.Fatalf("results file must be removed after reading: %v", err)
	}
}
