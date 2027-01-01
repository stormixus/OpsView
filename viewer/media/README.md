# OpsView 네이티브 뷰어

데스크톱 앱은 Go 호스트와 Blood `ui.app` 창을 함께 실행한다. 로그인, 설정, DVR 관리,
데스크톱, CCTV, 혼합 보기는 모두 `viewer/native`에 있다. 별도의 브라우저 서버를 열지 않는다.
저장소의 `web` 및 Android 앱은 독립된 클라이언트다.

## 사용

- 주소 예시로 `wss://relay.example.com` 또는 `ws://127.0.0.1:8080`을 입력한다.
  외부망에서는 wss를 사용한다. 연결에 성공하면 마지막 주소를 `~/.opsview/relay-url`에
  저장한다. Blood Store는 릴레이 한 곳의 주소와 PIN을 macOS 키체인 또는 Windows 자격 증명 관리자에 보관한다.
- 기존 Wails 뷰어의 저장 정보가 있으면 같은 주소에서 ‘저장된 PIN으로 연결’을 누른다.
  인증 성공 후에만 이 기기의 Blood Store로 복사한다. 기존 뷰어의 데이터는 변경하지 않는다.
  새 PIN은 ‘PIN 저장’을 켜고 연결해야 저장된다. ‘저장 해제’를 두 번 누르면 저장한 PIN을 지우고
  구버전에서 다시 가져오지 않는다. 기기 간 동기화는 하지 않는다.
- 기존 `~/.opsview/cctv.db`는 로컬 DVR 모드에서 사용한다. DVR 추가 시 이름, 호스트와
  포트, 사용자, 비밀번호, 프로토콜을 입력한다. 네이티브 카메라 디코더는 H.264 전용이다.
- 초기 연결에는 WS를 사용한다. 상단의 WebRTC, WS, HLS는 요청한 방식이고 타일 위의 표시는 현재 재생 방식이다.
  WebRTC는 OVP 메시지 15를 지원하는 Agent와 Relay가 있어야 한다. ops.hotelpos.net에 WSS로 연결한 경우 WebRTC 선택 시
  같은 서버에서 단기 이용권을 받아 TURN 연결도 시도한다. 직접 연결이 가능하면 우선 사용한다.
  별도 구축 환경에서는 필요하면 두 쪽 모두
  `OPSVIEW_STUN`에 관리 중인 stun: 주소를 설정한다. 외부망에서 직접 연결이 어려우면 뷰어에 관리 중인 TURN 서버 주소
  `OPSVIEW_TURN`(예시 `turns:relay.example.org:443?transport=tcp`)와 `OPSVIEW_TURN_USER`,
  `OPSVIEW_TURN_PASSWORD`를 함께 설정한다. 직접 연결과 중계를 함께 시도한다. TURN 서버는 별도로 운영한다.
  WebRTC 협상 중에는 WS 영상을 유지한다. 요청 후 5초 안에 응답이 없으면 하단에 표시한다.
  첫 RTP 패킷이 도착한 채널만 WS 구독을 해제한다. 이후 RTP 수신이나 화면 갱신이 중단되면 해당 채널만 WS로 복귀한다.
- 1·4·9·16·25·36 분할과 페이지 전환을 지원한다. 타일을 클릭하면 확대되고 다시 클릭하거나
  Esc를 누르면 돌아간다. 혼합 화면에서는 상하 및 좌우 배치와 위치 교환이 가능하다.
  창 크기와 채널 영상 비율에 따라 행마다 채널 수를 조정한다. 원본 비율을 유지하면서 중앙을 기준으로
  타일을 채우므로 가장자리가 일부 잘릴 수 있다. 채널 정보는 영상 위에 표시한다. CCTV 몰입 모드에서는
  창 전체에 영상을 표시하며 확대 상태에서 Esc를 누르면 몰입 그리드로 돌아간다.
  설정에서 움직임 감지를 켜면 타일에 주황색 표시가 뜬다. 확대 시 전체 또는 화면 절반을 선택한다.
- 설정에서 자동 시작과 업데이트를 확인한다. 배포자 공개 키가 설정되어 있지 않으면 업데이트 설치가 거부된다.

## 데이터 경로

Go가 인증된 /watch에서 OVP 설정과 WebRTC 신호를 처리한다. Pion은 ICE, DTLS, SRTP를 맡고
복호화한 RTP를 전달한다. Blood가 RTP 순서를 복구하고 단일 NAL, STAP-A, FU-A를 재조립한다.
WS의 fMP4는 Blood에서 파싱한다. HLS는 Go의 gohlslib가 재생 목록과 세그먼트를 처리하고
Blood에 AVCC를 전달한다. 영상 디코딩, 색 변환, 움직임 분석, 그리드와 출력은 Blood가 담당한다.
데스크톱의 OVP JPEG 및 Zstd 타일은 Go에서 RGBA로 합성한 뒤 Blood가 화면에 표시한다.

익명 파이프의 헤더는 8바이트다. 첫 바이트 255는 JSON 이벤트, 254는 데스크톱, 253은 앱 아이콘이다.
카메라는 상위 2비트로 WS, HLS, WebRTC, RTSP를 구분하고 하위 6비트가 슬롯이다.
이후 채널 수 1바이트, 길이 4바이트, 채널 번호 또는 데스크톱 폭 2바이트가 빅 엔디언으로 온다.
역방향은 JSON 한 줄 또는 0x80에 슬롯 번호를 더한 프레임 업로드 확인 1바이트다.

## 빌드와 검증

Blood v0.0.28 및 Go 1.25.6을 사용한다. 아래 명령은 viewer 폴더에서 실행한다.
빌드 스크립트는 공통 fragment.blood를 native 패키지로 복사한다.

~~~sh
bash native/build.sh
(cd native && blood check && blood lint && blood test --engine vm)
go test ./...
go test -race -run 'TestNative|TestDesktopDelta|TestWatchEndpoint' .
~~~

macOS 실화면 테스트는 로컬 Pion 송신기로 키 프레임을 보내고 Blood 창의 이미지 업로드를 확인한다.

~~~sh
OPSVIEW_TEST_WALL="$PWD/build/bin/opsview-viewer.app/Contents/MacOS/OpsView.app/Contents/MacOS/opsview-ui" go test -count=1 -run TestNativePeerRTP .
~~~

맥에서 Windows x64로 교차 빌드할 때는 Clang과 MinGW-w64를 설치하고
`bash native/build.sh windows`를 실행한다. 로컬 맥 빌드는 설치된 /Applications/opsview-viewer.app과 일치하는
Developer ID가 키체인에 있으면 그 인증서로 호스트와 Blood UI를 서명한다.
`OPSVIEW_SIGN_IDENTITY`로 인증서를 지정할 수 있다. 인증서가 없거나 `-`를 지정하면
임시 서명을 사용한다. 임시 서명에서는 macOS가 WebRTC UDP 통신을 차단할 수 있다.
`media/wasm`은 독립적인 코덱 회귀 테스트용이다. 데스크톱 앱에 포함되지 않는다.
`node --test media/*.test.cjs`로 실행한다.

연결 화면의 스트림 버튼은 RTSP, RTSPS, HTTP(S) HLS 주소를 직접 연다. 이 주소는 릴레이로
보내거나 저장하지 않는다. 로컬 DVR 타일을 확대하면 채널 설정에서 이름과 순서를 변경할 수 있다.
