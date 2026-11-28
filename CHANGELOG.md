# Changelog

fork(`suhyun-nam/unity-cli`)의 릴리스 기록이다. 원본은 [youngwoocho02/unity-cli](https://github.com/youngwoocho02/unity-cli)이고, 여기에는 fork에서 바뀐 것만 적는다.

- 형식은 [Keep a Changelog](https://keepachangelog.com/ko/1.1.0/)를 따른다. 분류는 `Added`(추가), `Changed`(변경), `Fixed`(버그 수정).
- 버전은 `X.Y.Z-fork.N`이다 (첫 접미사 릴리스는 `0.4.3-fork.1`). 접미사 없이 낸 `0.4.2`만 예외다.
- 항목마다 첫 줄에 기반 upstream을 적는다. 그 릴리스가 기반한 upstream 커밋이 마지막 upstream 태그보다 앞서 있으면 `v0.4.1 + 07c62fd`처럼 태그와 커밋을 함께 적는다.
- 릴리스 전 변경은 `[Unreleased]`에 쌓고, 릴리스할 때 그 절을 버전 제목으로 바꾼다.
- 0.4.2 이전 버전은 [upstream 릴리스 노트](https://github.com/youngwoocho02/unity-cli/releases)를 본다.

## [Unreleased]

기반 upstream: `v0.4.1 + 07c62fd`

## [0.4.3-fork.1] - 2026-11-29

기반 upstream: `v0.4.1 + 07c62fd`

### Added
- fork 릴리스 기록 `CHANGELOG.md`를 둔다.
- CI가 Windows에서도 빌드·시험하고, Windows 대상 `go vet`을 돈다.
- 버전 시험: 커넥터 패키지 버전과 heartbeat 보고 버전이 같은지, 패키지 버전이 `X.Y.Z-fork.N`(또는 예외 `0.4.2`)인지 PR·main CI에서 본다.

### Changed
- 릴리스 관문: 태그를 달면 그 커밋에서 CI 검사 전체를 다시 돌리고, 태그가 `vX.Y.Z-fork.N` 형식이며 커넥터 패키지 버전과 같은지 본다. 하나라도 실패하면 빌드·공개하지 않는다 (태그는 남는다). 공개는 정상 릴리스(draft·prerelease 아님)로 하고, 처음 공개되는 릴리스가 latest가 된다 (이미 공개된 릴리스를 다시 돌려도 latest는 바뀌지 않는다). 버전 형식은 semver처럼 앞자리 0을 허용하지 않고, 주석 속 버전 선언은 대조에 쓰지 않는다.

### Fixed
- 에디터가 열려 있는데도 명령이 `no Unity instance found for project`로 바로 끝나던 문제. Windows에서 커넥터가 인스턴스 파일을 바꾸는 순간 CLI가 파일을 열지 못하거나 목록에서 못 보면 그 에디터를 건너뛰었고, 명령 시작의 첫 탐색은 다시 보지 않았다. 이제 파일을 열지 못하면 짧게 다시 읽고, 못 찾으면 잠깐 뒤 다시 본다 (`status`도 같다. 에디터가 정말 없으면 그만큼, 최대 약 0.1초 늦게 끝난다). 그래도 못 찾으면 인스턴스 파일마다 고르지 않은 이유(읽을 수 없음, stopped, heartbeat 없음, 다른 프로젝트, 종료된 프로세스)를 함께 보여 준다. 첫 줄 문구는 그대로다.

## [0.4.2] - 2026-11-28

기반 upstream: `v0.4.1 + 07c62fd`

### Fixed
- PlayMode 테스트의 대기·결과 파일을 프로젝트별 status 폴더로 나눈다. 에디터 여러 개가 같은 폴더를 쓰면 다른 프로젝트의 결과를 자기 결과로 받던 문제. CLI는 커넥터가 알려 준 이번 실행의 결과 파일만 기다린다. 결과 경로를 주지 않는 이전 커넥터와는 PlayMode 테스트가 오류로 끝나므로 CLI와 커넥터를 함께 갱신한다. ([#2](https://github.com/suhyun-nam/unity-cli/pull/2))
- 커넥터가 Asset Import Worker 프로세스에서 시작하지 않는다. worker가 같은 프로젝트의 인스턴스 파일을 덮어쓰고 종료 때 stopped를 남기던 문제. ([#2](https://github.com/suhyun-nam/unity-cli/pull/2), upstream [#37](https://github.com/youngwoocho02/unity-cli/issues/37))
- `exec`는 비어 있지 않은 코드를 인자나 `--code`로 주면 stdin을 읽지 않는다. stdin이 닫히지 않는 파이프(에이전트 셸, CI, ssh)에서 응답 없이 멈추던 문제. help와 README에 동작을 적었다. ([#3](https://github.com/suhyun-nam/unity-cli/pull/3), upstream [#38](https://github.com/youngwoocho02/unity-cli/issues/38))

### Changed
- 저장소 주소를 fork로 바꾼다: Go 모듈 경로, `unity-cli update`가 조회하는 릴리스, 설치 스크립트, help와 README의 설치 안내, Unity Connector 패키지의 git URL. 패키지 이름(`com.youngwoocho02.unity-cli-connector`)은 그대로라 기존 Unity 프로젝트는 `Packages/manifest.json`의 URL만 fork로 바꾸면 된다. README 맨 위에 fork 안내를 더했다. ([#1](https://github.com/suhyun-nam/unity-cli/pull/1))

[Unreleased]: https://github.com/suhyun-nam/unity-cli/compare/v0.4.3-fork.1...HEAD
[0.4.3-fork.1]: https://github.com/suhyun-nam/unity-cli/releases/tag/v0.4.3-fork.1
[0.4.2]: https://github.com/suhyun-nam/unity-cli/releases/tag/v0.4.2
