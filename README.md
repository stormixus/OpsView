![OpsView — Built with Blood · Desktop & CCTV monitoring](docs/brand/opsview.svg)

<div align="center">

**객실 관리 PC와 여러 대의 CCTV를 한 화면에서 확인하세요.**<br>
[Blood](https://blood-lang.org/)로 만든 네이티브 뷰어가 PC 화면과 카메라 영상을 함께 그립니다.

[**macOS · Apple Silicon**](https://github.com/stormixus/OpsView/releases/download/v0.18.13/opsview-viewer-darwin-arm64.dmg)　·　[**Windows · x64**](https://github.com/stormixus/OpsView/releases/download/v0.18.13/opsview-viewer-windows-amd64-setup.exe)　·　[**Windows 에이전트**](https://github.com/stormixus/OpsView/releases/download/v0.18.13/opsview-agent-setup.exe)

[릴리스 노트](https://github.com/stormixus/OpsView/releases/tag/v0.18.13)　·　[Blood 소스](https://github.com/stormixus/OpsView/tree/v0.18.13/viewer/native)　·　[프로토콜](docs/PROTOCOL.md)

</div>

## 성능 비교

[![운영 릴레이 메모리 84.8% 감소 · 맥 합성 시험에서 에이전트 객실표 처리 시간 77.9% 감소 · 뷰어 혼합 화면 처리 시간 73.2% 감소](docs/brand/benchmarks.svg)](docs/BENCHMARKS.md)

**36채널 녹화 중인 운영 서버**에서 약 5분씩 측정한 평균 메모리는 3 GiB에서 0.46 GiB로 줄었습니다. 에이전트와 뷰어 수치는 **M4 Pro 맥에서 합성 화면으로 측정한 처리 시간**입니다.

| 측정 구간 | 이전 | 개선 후 | 감소율 |
| --- | ---: | ---: | ---: |
| 운영 릴레이 · 평균 메모리 | 2.998 GiB | 0.455 GiB | **84.8%** |
| 운영 릴레이 · 평균 CPU (1코어 = 100%) | 229.43% | 122.71% | **46.5%** |
| 녹화 약 68만 건 · 보관 대상 검사 | 217.83초 | 95.00초 | **56.4%** |
| 보관 대상 검사 · 최대 메모리 (RSS) | 2,210 MiB | 192 MiB | **91.3%** |
| 에이전트 · 객실표 전체 압축과 메시지 생성 중앙값 | 21.211 ms | 4.690 ms | **77.9%** |
| 에이전트 · 객실표 전체 처리 P95 | 21.502 ms | 4.991 ms | **76.8%** |
| 에이전트 · 객실표 한 프레임 전송 크기 | 415,420 B | 276,297 B | **33.5%** |
| 에이전트 · 객실표 4개 타일 갱신 중앙값 | 0.674 ms | 0.153 ms | **77.3%** |
| 뷰어 · 객실표 압축 해제와 합성 평균 | 7.179 ms | 4.423 ms | **38.4%** |
| 뷰어 · 혼합 화면 압축 해제와 합성 평균 | 21.712 ms | 5.816 ms | **73.2%** |

### 3명이 동시에 16채널씩 시청하면

격리된 서버 안에서 같은 영상을 두 릴레이에 보내고, 시청자별로 송출부터 WebSocket 수신까지 걸린 시간을 쟀습니다. **메모리는 크게 줄었고 수신 지연 차이는 작았습니다.**

| 36채널 입력 · 3명 동시 시청 | 이전 | 개선 후 | 감소율 |
| --- | ---: | ---: | ---: |
| 평균 메모리 | 638.91 MiB | 150.74 MiB | **76.4%** |
| 평균 CPU | 13.16% | 10.31% | **21.7%** |
| 수신 지연 P95 · 시청자별 값의 중앙값 | 211 µs | 205 µs | **2.8%** |
| 수신 지연 P99 · 시청자별 값의 중앙값 | 996 µs | 952 µs | **4.4%** |

P95는 측정값의 95%가 이 시간 이내였다는 뜻입니다. 외부 회선과 PC 화면 표시까지의 지연은 포함하지 않습니다. 릴레이 수치에는 녹화·인덱스 최적화 효과도 포함됩니다.

**[전체 벤치마크와 측정 조건 보기 →](docs/BENCHMARKS.md)** · 코덱별 비교, 부분 갱신, CPU 시간, 메모리 할당량, 시청자별 지연, 성능이 저하된 사례

## 한 화면에 담는 네 가지 보기

**데스크톱**에서 객실표를 크게 보거나 **CCTV**에서 여러 채널을 동시에 확인하세요. **혼합**은 두 화면을 좌우 또는 위아래로 나눕니다. **콜라주**는 PC 화면 주변의 빈 공간을 같은 너비의 카메라 타일로 채웁니다.

## Blood로 구현한 부분

| 구성 | 동작 | 배포판 소스 |
| --- | --- | --- |
| Windows 에이전트 | DXGI로 캡처한 화면에서 바뀐 타일만 압축합니다. 글자와 표는 무손실 Zstd를 우선하고, 복잡한 영역은 JPEG로 전환합니다. | [타일 압축](https://github.com/stormixus/OpsView/blob/v0.18.13/agent/native/zstd.blood) · [JPEG](https://github.com/stormixus/OpsView/blob/v0.18.13/agent/native/tile.blood) |
| PC 화면 수신 | Blood가 Zstd와 JPEG 타일을 직접 풀고 기존 화면에서 바뀐 영역만 갱신합니다. | [화면 합성](https://github.com/stormixus/OpsView/blob/v0.18.13/viewer/native/desktop.blood) |
| CCTV 재생 | WebRTC 연결과 암호화는 Go의 Pion이 담당합니다. Blood가 RTP 패킷에서 H.264 영상을 재조립합니다. | [RTP 처리](https://github.com/stormixus/OpsView/blob/v0.18.13/viewer/native/rtp.blood) |
| 네이티브 UI | Blood UI가 창 크기에 따라 채널을 배치하고 영상 위에 채널명과 프레임 수를 표시합니다. | [화면 구성](https://github.com/stormixus/OpsView/blob/v0.18.13/viewer/native/ui.blood) · [앱 진입점](https://github.com/stormixus/OpsView/blob/v0.18.13/viewer/native/main.blood) |

> 위 링크는 **v0.18.13** 기준입니다. 기본 브랜치에는 이전 Wails 뷰어가 남아 있습니다. 새 뷰어를 빌드할 때는 [릴리스 태그](https://github.com/stormixus/OpsView/tree/v0.18.13)를 사용하세요.

## 연결 구조

운영 PC의 **에이전트**가 PC 화면과 DVR 영상을 보냅니다. **릴레이**는 지점별 연결과 녹화를 관리하고, **뷰어**는 선택한 지점의 화면을 보여 줍니다. 카메라 재생 경로는 WebRTC, WebSocket, HLS 중에서 고를 수 있습니다.

<details>
<summary>기존 구성도와 기본 브랜치의 모듈 살펴보기</summary>

![OpsView Overview](docs/architecture-overview.png)

![OpsView Architecture Detail](docs/architecture-detail.png)

| Component | Path | Description |
|-----------|------|-------------|
| **proto** | `proto/` | OVP(OpsView Protocol) v1 바이너리 프로토콜 |
| **relay** | `relay/` | Go WebSocket 릴레이 서버 (인증, fan-out, backpressure) |
| **agent** | `agent/` | Windows 화면 캡처 에이전트 (DXGI Desktop Duplication) |
| **viewer** | `viewer/` | Wails 데스크톱 뷰어 (Ops / CCTV / Mixed 탭) |
| **web** | `web/` | 브라우저 웹 뷰어 (Canvas + WASM zstd) |

</details>

<details>
<summary>웹 대시보드의 다채널 재생과 전송 규격</summary>

대시보드 로그인 후 지점의 라이브 탭을 열면, WS/MSE 재생이 가능한 브라우저에서 여러 채널이 데스크톱 최대 4개, 모바일 최대 2개의 WebSocket 연결을 공유합니다. 구독 수가 적은 정상 연결부터 배정해 한 연결의 영상 대기가 전체 채널에 영향을 주는 것을 줄입니다. 화면에 보이는 채널을 우선하며 동시 디코더 수는 데스크톱 12개, 모바일 4개로 제한하고 나머지는 순환합니다. 전체 화면 플레이어와 기존 클라이언트는 개별 스트림 연결을 유지합니다.

같은 지점에서 탭이나 필터를 전환하면 영상 구독과 디코더는 즉시 해제하고, 정상 공유 연결만 최대 20초 보관해 재사용합니다. 로그아웃·지점 변경 시 연결을 폐기하며, 백그라운드 전환·페이지 이탈·네트워크 복구 시에는 보관 중인 유휴 연결을 폐기합니다. 이 재사용은 빠른 재방문을 위한 것으로 첫 접속의 연결 시간을 줄였다는 의미는 아닙니다.

대시보드 전용 전송 규약:

- `GET /dashboard/api/live-grid-ws?agent=<agent-id>`를 WebSocket으로 업그레이드합니다. 대시보드 세션 쿠키로 인증하며 구독은 선택한 지점의 스트림에 한정됩니다.
- JSON 제어 메시지: `{"op":"sub","slot":1,"stream":"dvr1_ch1"}`로 구독하고 `{"op":"unsub","slot":1}`로 해제합니다. 슬롯은 1–65535 범위이며 서버는 연결당 최대 16개 구독을 허용합니다.
- 각 바이너리 응답은 **2바이트 big-endian 슬롯 번호 + 기존 fMP4 메시지**입니다. 슬롯별 초기화 세그먼트와 미디어 프래그먼트를 해당 채널의 MSE 플레이어에 순서대로 전달합니다.
- 실험 옵션인 `flow=1`을 요청한 클라이언트에는 서버가 먼저 `{"op":"flow","window":262144}`를 보냅니다. 클라이언트는 폐기된 슬롯까지 포함해 받은 바이너리 바이트의 누적 합을 `{"op":"ack","received":12345}`로 확인합니다. 미확인 영상은 연결당 256KiB와 한 패킷까지만 전송하며, 한도에 도달해도 구독 변경·종료·핑은 처리합니다. 구버전 서버가 협상 메시지를 보내지 않으면 ACK 없이 기존 방식으로 동작합니다. 공개 주소 측정에서 일관된 속도 이득이 확인되지 않아 기본 그리드에서는 요청하지 않습니다.
- 공유 연결이 열리기 전에 실패하거나 6초 연결 제한을 넘기면 다른 정상 공유 연결을 우선합니다. 모든 공유 연결이 불가능하면 이후 시작은 기존 개별 스트림 경로를 사용합니다. 슬롯 번호를 재사용하기 전에는 공유 연결을 새로 만들어 이전 연결의 프레임과 섞이지 않게 합니다.
- 플레이어는 실제 연결 시도부터 최대 6초간 연결을 기다리고, 연결이 열리면 채널 초기화 데이터를 별도로 최대 6초간 기다립니다. 대기열에서 순서를 기다리는 시간은 이 제한에 포함하지 않습니다.

</details>

<details>
<summary>기본 브랜치 개발 환경과 실행 방법</summary>

## Quick Start

```bash
# 0) Publisher 시크릿 설정 (필수). relay와 agent가 동일한 값을 사용해야 합니다.
#    미설정 시 relay는 기동을 거부합니다(fail-closed).
export RELAY_PUBLISHER_TOKEN=$(openssl rand -hex 16)

# 1) Relay 시작
cd relay
go build -o opsview-relay .
./opsview-relay

# 2) Agent 시작 (같은 RELAY_PUBLISHER_TOKEN 환경에서)
cd ../agent
go build -o opsview-agent .
./opsview-agent

# 3) 브라우저에서 시청 (에이전트에 표시된 6자리 PIN 입력)
open http://127.0.0.1:8080
```

> **보안:** `RELAY_PUBLISHER_TOKEN`은 publisher(agent)만 아는 공유 시크릿으로, 시청자 PIN과 별개입니다. 시청자는 여전히 6자리 PIN으로 인증합니다.

## Environment Variables

```bash
# Relay
RELAY_PORT=8080
RELAY_PUBLISHER_TOKEN=your-secret

# Agent
AGENT_RELAY_URL=ws://127.0.0.1:8080/publish
AGENT_TOKEN=your-secret
AGENT_PROFILE=1080   # or 720

# Viewer
WATCH_URL=ws://127.0.0.1:8080/watch
WATCH_TOKEN=pin-number
```

See [`.env.example`](.env.example) for full list.

## Documentation

- [Build & Run Guide](docs/BUILD.md)
- [OVP Protocol Spec](docs/PROTOCOL.md)

</details>

## 디자인 출처

배너의 [Hemo-chan](https://github.com/anomalyco/blood/tree/edfa41ee2a75eb489441af039ee657501bbd98f2/site/requiem) 그림은 Blood 공식 캐릭터 코드를 실행해 만든 정지 화면입니다. [Blood 로고](https://github.com/anomalyco/blood/blob/edfa41ee2a75eb489441af039ee657501bbd98f2/docs/assets/blood.svg)는 배너에 맞춰 색상을 조정했습니다. 두 요소는 © 2026 Anomaly · [MIT License](docs/brand/BLOOD-LICENSE.txt)를 따릅니다.

## License

Private - All rights reserved.
