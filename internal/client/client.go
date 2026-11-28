package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Instance represents a running Unity Editor discovered from ~/.unity-cli/instances/.
type Instance struct {
	State            string `json:"state"`
	ProjectPath      string `json:"projectPath"`
	Port             int    `json:"port"`
	PID              int    `json:"pid"`
	UnityVersion     string `json:"unityVersion,omitempty"`
	ConnectorVersion string `json:"connectorVersion,omitempty"`
	Timestamp        int64  `json:"timestamp,omitempty"`
	CompileErrors    bool   `json:"compileErrors,omitempty"`
	Ready            bool   `json:"ready,omitempty"`
	ListenerRunning  bool   `json:"listenerRunning,omitempty"`
}

// CommandRequest is the JSON body sent to Unity's HTTP server.
type CommandRequest struct {
	Command string      `json:"command"`
	Params  interface{} `json:"params"`
}

// CommandResponse is the JSON body returned by Unity.
// Data is raw JSON so callers can unmarshal into any shape.
type CommandResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// HealthResponse is returned by the connector listener without Unity main-thread dispatch.
type HealthResponse struct {
	Success bool     `json:"success"`
	Message string   `json:"message"`
	Data    Instance `json:"data"`
}

var (
	// ErrUnityUnreachable: HTTP 연결 자체가 안 됨 (에디터 종료, 포트 닫힘).
	ErrUnityUnreachable = errors.New("cannot connect to Unity")
	// ErrUnityNotAccepting: 연결은 됐지만 컴파일/리로드 등으로 명령을 받을 수 없음 (보통 503).
	ErrUnityNotAccepting = errors.New("unity is not accepting commands")
	// ErrUnityDisconnected: 요청은 나갔는데 응답 본문이 비어 연결이 끊긴 경우.
	ErrUnityDisconnected = errors.New("unity closed the connection before responding")
)

// IsTransientUnityError는 같은 명령을 다시 보내도 되는 일시 오류인지 본다.
// 버전 불일치나 잘못된 JSON 같은 영구 오류는 false다.
func IsTransientUnityError(err error) bool {
	return errors.Is(err, ErrUnityUnreachable) ||
		errors.Is(err, ErrUnityNotAccepting) ||
		errors.Is(err, ErrUnityDisconnected)
}

// isProcessDead returns true only when the process is confirmed to not exist.
// Permission errors or transient failures return false (not confirmed dead),
// so the instance file is preserved.
// Defaults to the OS-specific implementation; overridden in tests.
var isProcessDead = checkProcessDead

// instancesDir은 커넥터가 heartbeat JSON을 쓰는 디렉터리다.
func instancesDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".unity-cli", "instances")
}

// instanceNote는 인스턴스 파일 하나를 고르지 않은(또는 고를 수 있는) 이유다.
// 인스턴스를 못 찾았을 때 메시지에 파일마다 한 줄로 쓴다.
type instanceNote struct {
	file   string
	reason string
}

// scanInstances는 ~/.unity-cli/instances/*.json을 읽는다.
// PID가 없거나 프로세스가 죽은 파일은 지운다. 읽지 못한 파일은 건너뛰고 이유를 남긴다.
//
// 커넥터는 .tmp에 쓴 뒤 File.Replace로 바꾼다. Windows에서는 그 순간 파일을 열지 못하거나
// (다른 프로세스가 사용 중) 반쯤 쓰인 내용을 읽을 수 있다. 그래서 먼저 모두 한 번 읽고,
// 실패한 파일만 묶어서 짧게 기다렸다 다시 읽는다. 기다림은 파일 수와 상관없이 스캔 한 번에
// 최대 (instanceReadAttempts-1) × instanceReadRetryDelay다.
func scanInstances() ([]Instance, []string, []instanceNote, error) {
	dir := instancesDir()
	entries, err := readDir(dir)
	if err != nil {
		return nil, nil, nil, err
	}

	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		names = append(names, e.Name())
	}

	read := make(map[string]Instance, len(names))
	lastErr := make(map[string]error)
	pending := names
	for attempt := 0; attempt < instanceReadAttempts && len(pending) > 0; attempt++ {
		if attempt > 0 {
			sleep(instanceReadRetryDelay)
		}
		var failed []string
		for _, name := range pending {
			inst, err := readInstanceOnce(filepath.Join(dir, name))
			if err != nil {
				lastErr[name] = err
				failed = append(failed, name)
				continue
			}
			read[name] = inst
		}
		pending = failed
	}

	var instances []Instance
	var files []string
	var notes []instanceNote
	for _, name := range names {
		inst, ok := read[name]
		if !ok {
			notes = append(notes, instanceNote{name, "unreadable: " + shortError(lastErr[name])})
			continue
		}
		// PID 0이거나 프로세스가 없으면 오래된 heartbeat로 보고 삭제한다.
		if inst.PID <= 0 || isProcessDead(inst.PID) {
			reason := fmt.Sprintf("removed: process %d is not running (%s)", inst.PID, inst.ProjectPath)
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				reason = fmt.Sprintf("stale: process %d is not running (%s), could not remove: %s", inst.PID, inst.ProjectPath, shortError(err))
			}
			notes = append(notes, instanceNote{name, reason})
			continue
		}
		instances = append(instances, inst)
		files = append(files, name)
	}
	return instances, files, notes, nil
}

// shortError는 이유 줄에 쓰려고 파일 경로를 뺀 오류 문구를 돌려준다 (줄 앞에 파일 이름이 이미 있다).
func shortError(err error) string {
	if err == nil {
		return "unknown error"
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// ScanInstances는 ~/.unity-cli/instances/*.json을 읽는다.
// PID가 없거나 프로세스가 죽은 파일은 지운다. 읽지 못한 파일은 건너뛴다.
func ScanInstances() ([]Instance, error) {
	instances, _, _, err := scanInstances()
	return instances, err
}

// isActiveInstance는 정상 종료(stopped)가 아니고 heartbeat가 한 번이라도 쓰인 인스턴스인지 본다.
func isActiveInstance(inst Instance) bool {
	return inst.State != "stopped" && inst.Timestamp > 0
}

// activeInstances는 살아 있는 인스턴스와, 고르지 않은 파일의 이유를 함께 돌려준다.
func activeInstances() ([]Instance, []string, []instanceNote, error) {
	instances, files, notes, err := scanInstances()
	if err != nil {
		return nil, nil, nil, err
	}
	var alive []Instance
	var aliveFiles []string
	for i, inst := range instances {
		if isActiveInstance(inst) {
			alive = append(alive, inst)
			aliveFiles = append(aliveFiles, files[i])
			continue
		}
		reason := "no heartbeat yet"
		if inst.State == "stopped" {
			reason = "stopped"
		}
		notes = append(notes, instanceNote{files[i], fmt.Sprintf("%s (%s)", reason, inst.ProjectPath)})
	}
	return alive, aliveFiles, notes, nil
}

// ActiveInstances는 살아 있고 stopped가 아닌 Unity 목록만 돌려준다.
func ActiveInstances() ([]Instance, error) {
	alive, _, _, err := activeInstances()
	return alive, err
}

// notFoundError는 "인스턴스 없음" 계열 오류다. 파일 교체 순간이면 곧 다시 보이므로
// DiscoverInstance가 짧게 다시 본다. 메시지 첫 줄은 그대로 두고 파일마다 이유를 덧붙인다.
type notFoundError struct {
	head  string
	notes []instanceNote
}

func (e *notFoundError) Error() string {
	if len(e.notes) == 0 {
		return e.head
	}
	notes := append([]instanceNote(nil), e.notes...)
	sort.Slice(notes, func(i, j int) bool { return notes[i].file < notes[j].file })
	lines := []string{e.head, "Instance files:"}
	for _, n := range notes {
		lines = append(lines, fmt.Sprintf("  %s: %s", n.file, n.reason))
	}
	return strings.Join(lines, "\n")
}

// DiscoverInstance는 실행 중인 Unity 하나를 고른다.
// project가 있으면 경로 일치(정확 일치 우선, 그다음 부분 문자열)로 고른다.
// 없으면 현재 작업 디렉터리와 맞는 프로젝트를 찾고, 인스턴스가 하나뿐이면 그걸 쓴다.
// 여러 개인데 어디인지 모르면 --project를 요구한다.
//
// 커넥터가 heartbeat 파일을 바꾸는 순간(Windows File.Replace)에는 파일이 목록에서 잠깐
// 사라질 수 있다. 그래서 "없음"이면 RetryWhileMissing으로 짧게 몇 번 더 본다. 다른 오류
// (여럿이라 모호함)는 다시 보지 않는다. 마지막 시도의 오류를 돌려주되, 앞 시도에서만 나온
// 이유(첫 시도에서 지운 종료된 프로세스의 파일)도 그 오류에 합친다.
func DiscoverInstance(project string) (*Instance, error) {
	var found *Instance
	var lastErr error
	var earlier []instanceNote
	RetryWhileMissing(func() bool {
		inst, err := discoverInstanceOnce(project)
		if err == nil {
			found, lastErr = inst, nil
			return false
		}
		var nf *notFoundError
		if !errors.As(err, &nf) {
			lastErr = err
			return false
		}
		// 최근 시도의 이유가 앞에 오도록 붙인다 (mergeNotes는 파일마다 먼저 나온 이유를 쓴다).
		if prev, ok := lastErr.(*notFoundError); ok {
			earlier = append(append([]instanceNote(nil), prev.notes...), earlier...)
		}
		lastErr = nf
		return true
	})
	if found != nil {
		return found, nil
	}
	if nf, ok := lastErr.(*notFoundError); ok {
		nf.notes = mergeNotes(nf.notes, earlier)
	}
	return nil, lastErr
}

// RetryWhileMissing은 인스턴스 파일 교체 순간을 넘기려고, fn이 "아직 없음"(true)을 돌려주는 동안
// 짧게 기다렸다 다시 부른다. 첫 호출을 포함해 최대 discoverAttempts번이다.
func RetryWhileMissing(fn func() (missing bool)) {
	for attempt := 0; attempt < discoverAttempts; attempt++ {
		if attempt > 0 {
			sleep(discoverRetryDelay)
		}
		if !fn() {
			return
		}
	}
}

// mergeNotes는 마지막 시도의 이유에, 앞 시도에서만 나온 파일의 이유를 더한다 (파일 이름 기준).
func mergeNotes(last, earlier []instanceNote) []instanceNote {
	seen := make(map[string]bool, len(last))
	for _, n := range last {
		seen[n.file] = true
	}
	merged := append([]instanceNote(nil), last...)
	for _, n := range earlier {
		if !seen[n.file] {
			seen[n.file] = true
			merged = append(merged, n)
		}
	}
	return merged
}

// discoverInstanceOnce는 인스턴스 파일을 한 번 훑어 Unity 하나를 고른다.
func discoverInstanceOnce(project string) (*Instance, error) {
	alive, aliveFiles, notes, err := activeInstances()
	if err != nil {
		return nil, fmt.Errorf("no Unity instances found.\nIs Unity running with the Connector package?\nExpected: %s", instancesDir())
	}

	if len(alive) == 0 {
		return nil, &notFoundError{head: "no Unity instances running", notes: notes}
	}

	if project != "" {
		projectNorm := normalizeProjectPath(project)
		var exact []int
		var matches []int
		for i, inst := range alive {
			instNorm := normalizeProjectPath(inst.ProjectPath)
			if instNorm == projectNorm {
				exact = append(exact, i)
				continue
			}
			if strings.Contains(instNorm, projectNorm) {
				matches = append(matches, i)
			}
		}
		// 정확 일치가 하나면 그걸 쓰고, 여럿이면 모호하니 에러.
		if len(exact) == 1 {
			return &alive[exact[0]], nil
		}
		if len(exact) > 1 {
			return nil, fmt.Errorf("multiple Unity instances found for exact project path: %s", project)
		}
		if len(matches) == 1 {
			return &alive[matches[0]], nil
		}
		if len(matches) > 1 {
			var projects []string
			for _, idx := range matches {
				projects = append(projects, fmt.Sprintf("  %s", alive[idx].ProjectPath))
			}
			return nil, fmt.Errorf("multiple Unity instances match project: %s\n%s", project, strings.Join(projects, "\n"))
		}
		for i, inst := range alive {
			notes = append(notes, instanceNote{aliveFiles[i], fmt.Sprintf("different project %s (%s)", inst.ProjectPath, inst.State)})
		}
		return nil, &notFoundError{head: fmt.Sprintf("no Unity instance found for project: %s", project), notes: notes}
	}

	// --project가 없으면 cwd가 그 Unity 프로젝트 안인지 먼저 본다.
	if cwd, err := os.Getwd(); err == nil {
		cwdNorm := normalizeProjectPath(cwd)
		for i, inst := range alive {
			projNorm := normalizeProjectPath(inst.ProjectPath)
			if cwdNorm == projNorm || strings.HasPrefix(cwdNorm, projNorm+"/") {
				return &alive[i], nil
			}
		}
	}

	if len(alive) == 1 {
		return &alive[0], nil
	}

	var projects []string
	for _, inst := range alive {
		projects = append(projects, fmt.Sprintf("  %s", inst.ProjectPath))
	}
	return nil, fmt.Errorf("multiple Unity instances running; use --project:\n%s", strings.Join(projects, "\n"))
}

// normalizeProjectPath는 경로 비교용으로 슬래시/대소문자/심볼릭 링크를 맞춘다.
func normalizeProjectPath(path string) string {
	normalized := filepath.Clean(path)
	if filepath.IsAbs(normalized) {
		if resolved, err := filepath.EvalSymlinks(normalized); err == nil {
			normalized = resolved
		}
	}
	normalized = strings.TrimRight(filepath.ToSlash(normalized), "/")
	if runtime.GOOS == "windows" {
		normalized = strings.ToLower(normalized)
	}
	return normalized
}

// readFile·readDir은 인스턴스 파일과 디렉터리 읽기다. 시험에서 바꿔 교체 순간의 열기 실패와
// 목록에서 잠깐 빠지는 것을 시간에 기대지 않고 흉내 낸다.
var (
	readFile = os.ReadFile
	// sleep은 다시 읽기·다시 보기 사이의 기다림이다. 시험에서 바꿔 기다린 횟수를 센다.
	sleep   = time.Sleep
	readDir = os.ReadDir
)

const (
	// instanceReadAttempts는 인스턴스 파일 하나를 읽는 최대 횟수다 (스캔 한 번 안에서).
	instanceReadAttempts = 4
	// instanceReadRetryDelay는 인스턴스 파일을 다시 읽기 전에 기다리는 시간이다.
	instanceReadRetryDelay = 25 * time.Millisecond
	// discoverAttempts는 인스턴스를 못 찾았을 때 목록을 다시 훑는 최대 횟수다 (첫 번 포함).
	discoverAttempts = 3
	// discoverRetryDelay는 인스턴스를 못 찾았을 때 다시 볼 때까지 기다리는 시간이다.
	discoverRetryDelay = 50 * time.Millisecond
)

// readInstanceOnce는 heartbeat JSON을 한 번 읽는다. 다시 읽기는 scanInstances가 묶어서 한다.
func readInstanceOnce(path string) (Instance, error) {
	data, err := readFile(path)
	if err != nil {
		return Instance{}, err
	}
	var inst Instance
	if err := json.Unmarshal(data, &inst); err != nil {
		return Instance{}, err
	}
	return inst, nil
}

// Health는 GET /health로 리스너가 살아 있고 명령을 받을 수 있는지 확인한다.
// 메인 스레드에 명령을 넣지 않으므로 컴파일 중에도 응답이 온다.
// state가 ready/playing/paused가 아니면 ErrUnityNotAccepting을 돌려 호출측이 기다리게 한다.
func Health(inst *Instance, timeoutMs int) (*Instance, error) {
	timeout := time.Duration(timeoutMs) * time.Millisecond
	if timeoutMs <= 0 {
		timeout = 2 * time.Second
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/health", inst.Port)
	httpClient := &http.Client{Timeout: timeout}

	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, errors.New("cannot reach Unity health endpoint")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		if len(body) > 0 {
			return nil, fmt.Errorf("HTTP %d from Unity health endpoint: %s", resp.StatusCode, string(body))
		}
		return nil, fmt.Errorf("HTTP %d from Unity health endpoint", resp.StatusCode)
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var result HealthResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("invalid Unity health response: %w", err)
	}
	if !result.Success {
		if result.Message == "" {
			result.Message = "unknown health error"
		}
		return nil, errors.New(result.Message)
	}
	// snapshot이 비어 있으면 리스너는 떠 있어도 아직 heartbeat가 안 쓰인 것이다.
	if !result.Data.Ready || result.Data.ProjectPath == "" || result.Data.PID == 0 || result.Data.Timestamp == 0 {
		return nil, errors.New("unity health endpoint is not ready")
	}
	// 발견한 인스턴스와 health가 다른 프로젝트를 가리키면 잘못된 포트다.
	if inst.ProjectPath != "" && normalizeProjectPath(result.Data.ProjectPath) != normalizeProjectPath(inst.ProjectPath) {
		return nil, fmt.Errorf("unity health project mismatch: expected %s, got %s", inst.ProjectPath, result.Data.ProjectPath)
	}
	// compiling/reloading 등에서는 명령을 보내지 않는다. CLI가 기다렸다가 다시 Health를 친다.
	if !canAcceptCommands(result.Data.State) {
		state := result.Data.State
		if state == "" {
			state = "unknown"
		}
		return nil, fmt.Errorf("%w (%s)", ErrUnityNotAccepting, state)
	}
	return &result.Data, nil
}

// canAcceptCommands는 Unity가 지금 도구를 실행할 수 있는 상태인지 본다.
// ready(편집), playing, paused만 허용한다. compiling/reloading/refreshing은 거부한다.
func canAcceptCommands(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "ready", "playing", "paused":
		return true
	default:
		return false
	}
}

// Send는 POST /command로 명령을 한 번 보낸다. 재시도하지 않는다.
// 재시도는 cmd.sendWithRetry가 Health로 받을 수 있을 때까지 기다린 뒤 여기서 한 번 호출한다.
// 503이면 아직 못 받는다. 빈 본문은 도메인 리로드 등으로 연결이 끊긴 것이다.
func Send(inst *Instance, command string, params interface{}, timeoutMs int) (*CommandResponse, error) {
	if params == nil {
		params = map[string]interface{}{}
	}

	body, err := json.Marshal(CommandRequest{Command: command, Params: params})
	if err != nil {
		return nil, err
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/command", inst.Port)
	if timeoutMs <= 0 {
		timeoutMs = 120000
	}
	httpClient := &http.Client{Timeout: time.Duration(timeoutMs) * time.Millisecond}

	resp, err := httpClient.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnityUnreachable
	}
	defer resp.Body.Close()

	// 커넥터는 컴파일/리로드 중이면 큐에 넣지 않고 503을 준다.
	if resp.StatusCode == http.StatusServiceUnavailable {
		var body []byte
		body, _ = io.ReadAll(resp.Body)
		message := parseUnityErrorMessage(body)
		if message == "" {
			message = "busy"
		}
		return nil, fmt.Errorf("%w: %s", ErrUnityNotAccepting, message)
	}

	if resp.StatusCode != http.StatusOK {
		var body []byte
		body, _ = io.ReadAll(resp.Body)
		if len(body) > 0 {
			return nil, fmt.Errorf("HTTP %d from Unity: %s", resp.StatusCode, string(body))
		}
		return nil, fmt.Errorf("HTTP %d from Unity (command: %s)", resp.StatusCode, command)
	}

	// 200인데 본문이 없으면 처리 중 리스너가 죽은 것이다. 성공으로 치우지 않는다.
	respBody, err := io.ReadAll(resp.Body)
	if err != nil || len(respBody) == 0 {
		return nil, ErrUnityDisconnected
	}

	var result CommandResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("invalid Unity response: %w", err)
	}

	return &result, nil
}

// parseUnityErrorMessage는 503 본문에서 사람이 읽을 메시지를 꺼낸다.
// JSON이면 message 필드, 아니면 본문 그대로.
func parseUnityErrorMessage(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var result CommandResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return strings.TrimSpace(string(body))
	}
	return strings.TrimSpace(result.Message)
}
