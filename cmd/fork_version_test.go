package cmd

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/suhyun-nam/unity-cli/internal/client"
)

// fork 버전은 `X.Y.Z-fork.N`이다 (콘셉 RULE-04). 버전 검사는 앞의 v·V와 공백만 빼고 문자열을 비교하므로
// 접미사까지 같아야 통과하고, 접미사만 다르거나 한쪽에만 있으면 거부해야 한다 (REQ-010).

func TestCheckConnectorVersion_AllowsMatchingForkSuffix(t *testing.T) {
	inst := &client.Instance{ConnectorVersion: "0.4.3-fork.1"}
	if err := checkConnectorVersion(inst, "v0.4.3-fork.1", false); err != nil {
		t.Fatalf("same fork version must pass: %v", err)
	}
}

func TestCheckConnectorVersion_RejectsDifferentForkBuild(t *testing.T) {
	inst := &client.Instance{ConnectorVersion: "0.4.3-fork.1"}
	err := checkConnectorVersion(inst, "v0.4.3-fork.2", false)
	if err == nil || !strings.Contains(err.Error(), "connector version mismatch") {
		t.Fatalf("different fork build must be rejected, got %v", err)
	}
}

func TestCheckConnectorVersion_RejectsSuffixOnOneSide(t *testing.T) {
	inst := &client.Instance{ConnectorVersion: "0.4.3"}
	err := checkConnectorVersion(inst, "v0.4.3-fork.1", false)
	if err == nil || !strings.Contains(err.Error(), "connector version mismatch") {
		t.Fatalf("suffix on only one side must be rejected, got %v", err)
	}
}

func TestStatusCmd_AcceptsMatchingForkSuffix(t *testing.T) {
	origVersion := Version
	Version = "v0.4.3-fork.1"
	t.Cleanup(func() { Version = origVersion })

	writeInstanceFile(t, client.Instance{
		State:            "ready",
		ProjectPath:      "/home/user/MyProject",
		Port:             8090,
		PID:              os.Getpid(),
		UnityVersion:     "6000.3.28f1",
		ConnectorVersion: "0.4.3-fork.1",
		Timestamp:        time.Now().UnixMilli(),
	})

	if err := statusCmd("/home/user/MyProject", false); err != nil {
		t.Fatalf("heartbeat with the same fork version must pass: %v", err)
	}
}
