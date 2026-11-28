package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 릴리스 관문의 버전 시험 (Phase 2, REQ-001·REQ-012, 콘셉 RULE-04).
// 버전 값은 세 곳에 있다: 태그(v 접두사), 커넥터 패키지(unity-connector/package.json),
// 커넥터 소스의 heartbeat 보고 상수(unity-connector/Editor/Heartbeat.cs의 CONNECTOR_VERSION).
// 이 시험은 `go test`로 돌아 로컬 Verification, PR·main CI, 태그 릴리스 관문이 같은 규칙을 본다.
// 태그 릴리스(GITHUB_REF_TYPE=tag)에서만 태그까지 대조하고, 그 밖에는 두 값과 패키지 버전 형식만 본다.

// connectorVersionDecl은 Heartbeat.cs의 커넥터 버전 상수 선언이다 (예: `const string CONNECTOR_VERSION = "0.4.2";`).
// 사용처(`return CONNECTOR_VERSION;`)는 잡지 않는다. 줄 끝이 CRLF여도 된다.
var connectorVersionDecl = regexp.MustCompile(`\bconst\s+string\s+CONNECTOR_VERSION\s*=\s*"([^"]*)"\s*;`)

// csharpComment는 C# 주석(`/* ... */`, `// ...` 줄 끝까지)이다. 주석 속 선언을 버전으로 읽지 않게
// 정규식을 맞추기 전에 지운다. 문자열 안의 `//`도 지워지지만 선언 줄에는 없으므로 대조에 영향이 없다.
var csharpComment = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\r\n]*`)

// forkVersion은 RULE-04의 버전 형식 X.Y.Z-fork.N이다. 설계가 더한 해석: 세 자리는 semver처럼
// 0 또는 0으로 시작하지 않는 10진 정수, N은 1 이상 (콘셉 "그 밖에는 1").
var forkVersion = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-fork\.[1-9]\d*$`)

// legacyPackageVersion은 접미사 없이 낸 마지막 릴리스다 (RULE-04 예외). 패키지 버전에만 허용하고,
// 태그로는 다시 쓰지 않는다.
const legacyPackageVersion = "0.4.2"

// readConnectorVersions는 저장소 루트에서 커넥터 패키지 버전과 heartbeat 보고 버전을 읽는다.
// 파일·필드·상수가 없거나, 상수 선언이 둘 이상이거나, 값이 비면 오류다 (조용히 통과하지 않는다).
func readConnectorVersions(root string) (pkg, heartbeat string, err error) {
	pkgPath := filepath.Join(root, "unity-connector", "package.json")
	data, err := os.ReadFile(pkgPath)
	if err != nil {
		return "", "", fmt.Errorf("read connector package: %w", err)
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", pkgPath, err)
	}
	if manifest.Version == "" {
		return "", "", fmt.Errorf("%s has no version", pkgPath)
	}

	hbPath := filepath.Join(root, "unity-connector", "Editor", "Heartbeat.cs")
	src, err := os.ReadFile(hbPath)
	if err != nil {
		return "", "", fmt.Errorf("read heartbeat source: %w", err)
	}
	matches := connectorVersionDecl.FindAllSubmatch(csharpComment.ReplaceAll(src, nil), -1)
	switch {
	case len(matches) == 0:
		return "", "", fmt.Errorf("%s has no CONNECTOR_VERSION declaration", hbPath)
	case len(matches) > 1:
		return "", "", fmt.Errorf("%s declares CONNECTOR_VERSION %d times, want 1", hbPath, len(matches))
	}
	heartbeat = string(matches[0][1])
	if heartbeat == "" {
		return "", "", fmt.Errorf("%s has an empty CONNECTOR_VERSION", hbPath)
	}
	return manifest.Version, heartbeat, nil
}

// checkConnectorVersions는 패키지 버전과 heartbeat 보고 버전이 같은지 본다.
func checkConnectorVersions(pkg, heartbeat string) error {
	if pkg != heartbeat {
		return fmt.Errorf("connector versions differ: package.json %q, Heartbeat.cs CONNECTOR_VERSION %q", pkg, heartbeat)
	}
	return nil
}

// checkVersionFormat은 RULE-04의 버전 형식인지 본다.
func checkVersionFormat(version string) error {
	if !forkVersion.MatchString(version) {
		return fmt.Errorf("version %q is not X.Y.Z-fork.N (N >= 1)", version)
	}
	return nil
}

// checkPackageVersion은 패키지 버전이 버전 형식이거나 접미사 없는 예외 0.4.2인지 본다.
// PR·main CI에서도 돌아 접미사 없이 올린 PR을 merge 전에 막는다.
func checkPackageVersion(pkg string) error {
	if pkg == legacyPackageVersion {
		return nil
	}
	if err := checkVersionFormat(pkg); err != nil {
		return fmt.Errorf("connector package: %w", err)
	}
	return nil
}

// checkReleaseTag는 태그가 버전 형식이고 패키지 버전과 같은지 본다. 0.4.2 예외는 없다.
func checkReleaseTag(tag, pkg string) error {
	if tag == "" {
		return fmt.Errorf("tag release without a tag name (GITHUB_REF_NAME is empty)")
	}
	version := strings.TrimPrefix(tag, "v")
	if err := checkVersionFormat(version); err != nil {
		return fmt.Errorf("release tag %s: %w", tag, err)
	}
	if version != pkg {
		return fmt.Errorf("release tag %s (%s) differs from connector package version %q", tag, version, pkg)
	}
	return nil
}

// --- 실제 저장소 ---

func TestConnectorVersions_PackageMatchesHeartbeat(t *testing.T) {
	pkg, hb, err := readConnectorVersions(".")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkConnectorVersions(pkg, hb); err != nil {
		t.Fatal(err)
	}
}

func TestConnectorVersions_PackageVersionFormat(t *testing.T) {
	pkg, _, err := readConnectorVersions(".")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPackageVersion(pkg); err != nil {
		t.Fatal(err)
	}
}

func TestConnectorVersions_ReleaseTagMatches(t *testing.T) {
	if os.Getenv("GITHUB_REF_TYPE") != "tag" {
		t.Skip("not a tag release (GITHUB_REF_TYPE != tag)")
	}
	pkg, _, err := readConnectorVersions(".")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkReleaseTag(os.Getenv("GITHUB_REF_NAME"), pkg); err != nil {
		t.Fatal(err)
	}
}

// --- 고정 파일 ---

func writeConnectorFixture(t *testing.T, packageJSON, heartbeatCS string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "unity-connector", "Editor")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "unity-connector", "package.json"), []byte(packageJSON), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Heartbeat.cs"), []byte(heartbeatCS), 0644); err != nil {
		t.Fatal(err)
	}
	return root
}

func heartbeatSource(decls ...string) string {
	return "namespace X\n{\n    static class Heartbeat\n    {\n" + strings.Join(decls, "\n") + "\n        static string Get() { return CONNECTOR_VERSION; }\n    }\n}\n"
}

func packageSource(version string) string {
	return fmt.Sprintf("{\n  \"name\": \"com.example.connector\",\n  \"version\": %q\n}\n", version)
}

func TestReadConnectorVersions_ReadsCRLFAndForkSuffix(t *testing.T) {
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	root := writeConnectorFixture(t,
		crlf(packageSource("0.4.3-fork.1")),
		crlf(heartbeatSource(`        const string CONNECTOR_VERSION = "0.4.3-fork.1";`)))
	pkg, hb, err := readConnectorVersions(root)
	if err != nil {
		t.Fatal(err)
	}
	if pkg != "0.4.3-fork.1" || hb != "0.4.3-fork.1" {
		t.Fatalf("got package %q, heartbeat %q", pkg, hb)
	}
}

func TestReadConnectorVersions_FailsWhenConstantMissing(t *testing.T) {
	root := writeConnectorFixture(t, packageSource("0.4.2"), heartbeatSource(`        const int INTERVAL = 1;`))
	if _, _, err := readConnectorVersions(root); err == nil {
		t.Fatal("missing CONNECTOR_VERSION must be an error")
	}
}

func TestReadConnectorVersions_FailsWhenConstantDeclaredTwice(t *testing.T) {
	root := writeConnectorFixture(t, packageSource("0.4.2"), heartbeatSource(
		`        const string CONNECTOR_VERSION = "0.4.2";`,
		`        const string CONNECTOR_VERSION = "0.4.3";`))
	if _, _, err := readConnectorVersions(root); err == nil {
		t.Fatal("two CONNECTOR_VERSION declarations must be an error")
	}
}

func TestReadConnectorVersions_FailsWhenConstantEmpty(t *testing.T) {
	root := writeConnectorFixture(t, packageSource("0.4.2"), heartbeatSource(`        const string CONNECTOR_VERSION = "";`))
	if _, _, err := readConnectorVersions(root); err == nil {
		t.Fatal("empty CONNECTOR_VERSION must be an error")
	}
}

func TestReadConnectorVersions_FailsWhenPackageVersionEmpty(t *testing.T) {
	hb := heartbeatSource(`        const string CONNECTOR_VERSION = "0.4.2";`)
	for name, pkgJSON := range map[string]string{
		"empty":   packageSource(""),
		"missing": "{\n  \"name\": \"com.example.connector\"\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := writeConnectorFixture(t, pkgJSON, hb)
			if _, _, err := readConnectorVersions(root); err == nil {
				t.Error("package version must be an error")
			}
		})
	}
}

func TestReadConnectorVersions_IgnoresCommentedDeclaration(t *testing.T) {
	root := writeConnectorFixture(t, packageSource("0.4.3-fork.1"), heartbeatSource(
		`        // const string CONNECTOR_VERSION = "0.4.2";`,
		`        /* const string CONNECTOR_VERSION = "0.4.1"; */`,
		`        const string CONNECTOR_VERSION = "0.4.3-fork.1"; // 릴리스 버전`))
	_, hb, err := readConnectorVersions(root)
	if err != nil {
		t.Fatalf("commented-out declarations must not count: %v", err)
	}
	if hb != "0.4.3-fork.1" {
		t.Fatalf("heartbeat %q, want the live declaration", hb)
	}
}

func TestReadConnectorVersions_FailsWhenOnlyDeclarationIsCommented(t *testing.T) {
	root := writeConnectorFixture(t, packageSource("0.4.2"), heartbeatSource(
		`        // const string CONNECTOR_VERSION = "0.4.2";`))
	if _, _, err := readConnectorVersions(root); err == nil {
		t.Fatal("a commented-out declaration is not a declaration")
	}
}

func TestCheckConnectorVersions_MismatchShowsBothValues(t *testing.T) {
	err := checkConnectorVersions("0.4.3-fork.1", "0.4.2")
	if err == nil {
		t.Fatal("expected mismatch error")
	}
	if !strings.Contains(err.Error(), "0.4.3-fork.1") || !strings.Contains(err.Error(), "0.4.2") {
		t.Fatalf("error must show both values: %v", err)
	}
}

// --- 형식 ---

func TestCheckPackageVersion_AcceptsForkVersionAndLegacyException(t *testing.T) {
	for _, v := range []string{"0.4.3-fork.1", "1.10.0-fork.12", "0.4.2"} {
		if err := checkPackageVersion(v); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
}

func TestCheckPackageVersion_RejectsWithoutForkSuffix(t *testing.T) {
	for _, v := range []string{"0.4.3", "0.4.1", "0.4.3-fork", "0.4.3-beta.1"} {
		if err := checkPackageVersion(v); err == nil {
			t.Errorf("%s must be rejected", v)
		}
	}
}

func TestCheckReleaseTag_AcceptsForkVersion(t *testing.T) {
	if err := checkReleaseTag("v0.4.3-fork.1", "0.4.3-fork.1"); err != nil {
		t.Fatal(err)
	}
}

func TestCheckReleaseTag_RejectsTagWithoutForkSuffix(t *testing.T) {
	if err := checkReleaseTag("v0.4.3", "0.4.3"); err == nil {
		t.Fatal("tag without fork suffix must be rejected even when values match")
	}
}

func TestCheckReleaseTag_RejectsMismatchShowsBothValues(t *testing.T) {
	err := checkReleaseTag("v0.4.3-fork.2", "0.4.3-fork.1")
	if err == nil {
		t.Fatal("expected mismatch error")
	}
	if !strings.Contains(err.Error(), "0.4.3-fork.2") || !strings.Contains(err.Error(), "0.4.3-fork.1") {
		t.Fatalf("error must show both values: %v", err)
	}
}

func TestCheckReleaseTag_RejectsEmptyTagName(t *testing.T) {
	if err := checkReleaseTag("", "0.4.3-fork.1"); err == nil {
		t.Fatal("empty tag name in a tag release must be an error")
	}
}

func TestCheckReleaseTag_RejectsForkZero(t *testing.T) {
	if err := checkReleaseTag("v0.4.3-fork.0", "0.4.3-fork.0"); err == nil {
		t.Fatal("fork.0 must be rejected (N starts at 1)")
	}
}

func TestCheckReleaseTag_RejectsLeadingZeros(t *testing.T) {
	for _, v := range []string{"00.4.3-fork.1", "0.04.3-fork.1", "0.4.03-fork.1", "0.4.3-fork.01"} {
		t.Run(v, func(t *testing.T) {
			if err := checkReleaseTag("v"+v, v); err == nil {
				t.Error("leading zeros must be rejected even when the values match (semver)")
			}
			if err := checkPackageVersion(v); err == nil {
				t.Error("leading zeros must be rejected in the package version too")
			}
		})
	}
	if err := checkVersionFormat("0.10.0-fork.1"); err != nil {
		t.Errorf("0 and multi-digit parts are fine: %v", err)
	}
}

func TestCheckReleaseTag_RejectsLegacyTag(t *testing.T) {
	if err := checkReleaseTag("v0.4.2", "0.4.2"); err == nil {
		t.Fatal("the legacy 0.4.2 exception applies to the package version only, never to a new tag")
	}
}
