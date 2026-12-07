# TailDesk – Điều khiển máy tính Windows từ xa qua LAN / Tailscale

TailDesk dùng để điều khiển máy tính Windows từ điện thoại Android, máy tính bảng, Chromebook hoặc trình duyệt.
Kết nối **chỉ đi trong mạng nội bộ (LAN) hoặc qua Tailscale**, không qua máy chủ trung gian.
Phần mềm được tối ưu độ trễ cho chơi game và giữ màu đúng cho công việc đồ hoạ.

| Thành phần | Chạy trên | File phát hành |
|---|---|---|
| **TailDesk Host** | Windows 10 (1809+) / 11, 64-bit | `TailDesk-Setup-x.y.z.exe` (tải FFmpeg khi cài) hoặc `…-offline.exe` |
| **TailDesk Android** | Android 7+ và Chromebook (ứng dụng Android) | `TailDesk-Android-x.y.z.apk` |
| **TailDesk Web** | Docker trên NAS Synology (Intel/AMD) | `TailDesk-NAS-Docker-x.y.z.zip` |
| Web PWA | Chrome/Edge trên mọi máy, cài được như ứng dụng trên Chromebook | có sẵn trong Host và bản NAS |

---

## Tính năng

- **Video phần cứng độ trễ thấp**: H.265 (HEVC), AV1, H.264. Hỗ trợ NVIDIA NVENC, Intel Quick Sync và AMD AMF. Máy không có GPU phù hợp sẽ dùng x264 (chạy bằng CPU).
  - Ảnh màn hình được chụp bằng Desktop Duplication và mã hoá ngay trên GPU, không chép qua RAM (zero-copy).
  - Chế độ **Chơi game**: preset nhanh nhất, không dùng B-frame, bộ đệm VBV khoảng 2 khung hình, client hiển thị khung hình ngay khi giải mã xong (không giữ bộ đệm).
  - Chế độ **Đồ hoạ**: preset chất lượng cao, dùng AQ, cho phép khung I lớn để chữ và nét mảnh sắc hơn.
  - Màu được gắn chuẩn BT.709. Tuỳ chọn **Màu chuẩn xác tuyệt đối** đổi màu bằng CPU theo đúng ma trận BT.709.
  - Tự chọn codec theo khả năng của từng thiết bị: ưu tiên codec mà thiết bị giải mã được bằng phần cứng (⚡).
  - **AV1/VP9/VP8 kiểu Chrome Remote Desktop** (VP9/VP8 từ 1.5.0, AV1 từ 1.5.1): mã hoá bằng CPU (libaom, libvpx) với đúng các thông số CRD dùng – bitrate cố định, lượng tử 10–50, chế độ nội dung màn hình, không phát khung hình chính định kỳ. AV1 có công cụ riêng cho màn hình (bảng màu) nên chữ nét ngay từ khung đầu và ngay khi vừa dừng cuộn, với bitrate chỉ bằng 1/3–1/4 so với H.264/VP9. Thiết bị giải mã bằng phần mềm nên tránh được độ trễ của bộ giải mã phần cứng trên một số máy (vd Chromebook Snapdragon giải mã phần cứng H.264/H.265/VP9 nhưng không có AV1 – đây là lý do CRD chạy tốt trên các máy đó). Chọn **AV1 phần mềm (kiểu CRD)** trong Cài đặt; chọn **AV1** thường thì máy tính dùng card đồ hoạ nếu có.
  - **Hình đủ màu 4:4:4** (từ 1.5.1): bật “Màu chuẩn xác tuyệt đối” cùng AV1/VP9 mã hoá bằng CPU → gửi AV1/VP9 profile 1, chữ màu và nét mảnh không bị nhoè màu (CRD mặc định chỉ gửi 4:2:0). Tốn CPU hơn ở cả hai đầu.
  - Chế độ Tự động: nếu thiết bị giải mã một codec chậm (≥ 25 ms/khung) TailDesk ghi nhớ và kết nối lại bằng codec khác; nếu bộ giải mã chậm là bộ phần cứng thì bỏ qua luôn mọi codec giải mã phần cứng, sang thẳng codec giải mã phần mềm (AV1 trước). Codec mới không lên hình sau 15 giây thì tự thử codec kế. Nút "Đo lại" trong Cài đặt xoá ghi nhớ này.
- **Nhiều màn hình**: chuyển qua lại bằng nút 1, 2, 3… trên thanh công cụ. Mỗi màn hình tự dùng GPU đang nối với nó.
- **Âm thanh** hệ thống (WASAPI loopback → Opus stereo, khung 10 ms).
- **Bút stylus**: gửi lực nhấn, độ nghiêng, xoay, đầu tẩy và nút bên vào Windows Ink. Chạy được với Photoshop, Krita, Clip Studio, OneNote… Khi đang dùng bút, chạm bằng tay bị bỏ qua để tránh tì tay nhầm.
- **Hai kiểu điều khiển cảm ứng**:
  - *Touchpad*: kéo để di chuột, chạm để nhấp, chạm hai ngón để nhấp phải, chạm đúp rồi giữ để kéo thả.
  - *Màn hình cảm ứng*: chạm đúng chỗ để nhấp, giữ để nhấp phải.
  - *Chạm trực tiếp*: ở kiểu Màn hình cảm ứng, tắt nút "Zoom: máy này" thì mọi thao tác chạm (tối đa 10 ngón) được gửi nguyên sang Windows, như thể máy tính có màn hình cảm ứng thật.
  - Cả hai kiểu: kéo hai ngón để cuộn, chụm/mở hai ngón để phóng to, chạm ba ngón để mở thanh công cụ.
- **Con trỏ đồng bộ**: client hiện đúng hình con trỏ của Windows (mũi tên, chữ I, bàn tay, con trỏ riêng của ứng dụng…).
  - Với chuột thật, con trỏ được vẽ ngay trên máy client nên không có độ trễ.
  - Với cảm ứng, con trỏ ảo đi theo vị trí thật trên host.
  - *Chế độ game* khoá chuột và gửi chuyển động tương đối, phù hợp game bắn súng.
- **Bàn phím**: dùng scan code nên phím chạy được trong game. Gõ tiếng Việt từ bàn phím ảo (Telex/VNI) được. Có thanh phím Esc/Tab/Ctrl/Alt/Win/F1–F12/Alt+Tab/Task Manager.
- **Clipboard** văn bản chép qua lại hai chiều. Từ 1.5.0: bấm Ctrl+V trên thiết bị sẽ dán nội dung clipboard *của thiết bị*; chép chữ trên máy tính thì clipboard của thiết bị tự nhận theo.
- **Truyền file** (từ 1.5.0), ba cách:
  - *Kéo thả vào cửa sổ TailDesk*: file/thư mục được đặt đúng chỗ con trỏ – thả lên Màn hình nền thì lưu vào Màn hình nền, thả vào cửa sổ thư mục thì dán vào thư mục đó, thả vào ứng dụng (Zalo, Outlook, Teams…) thì dán như Ctrl+V.
  - *Copy – paste* (hình và file từ 1.5.2 đi được cả hai chiều):
    - Thiết bị → máy tính: chép file, thư mục, hình (chụp màn hình, “Copy image”) hoặc chữ trên thiết bị rồi bấm Ctrl+V trong cửa sổ TailDesk. File được dán dạng file, hình được dán dạng hình (vào Paint, Word, khung chat…), chữ dạng chữ.
    - Bên nào chép sau thì Ctrl+V dán thứ của bên đó (từ 1.5.3). Chép rồi dán ngay trong máy tính qua phiên điều khiển thì clipboard của máy tính được giữ nguyên vẹn (định dạng chữ, hình gốc, file) – thiết bị không gửi đè lên.
    - Máy tính → thiết bị: chữ và hình vừa chép trên máy tính tự vào clipboard của thiết bị, Ctrl+V là dán. File/thư mục: với cửa sổ TailDesk trên Windows (“Kết nối tới máy khác”), file nhỏ (tổng ≤ 30 MB) tự vào clipboard của máy đang ngồi, lớn hơn hoặc là thư mục thì bấm “Chép vào clipboard” trên khay rồi Ctrl+V. Trên trình duyệt/Chromebook/Android, trình duyệt không cho trang web đặt file vào clipboard nên dùng khay “Máy tính vừa chép…” để tải về hoặc kéo ra.
  - *Hộp thoại Truyền file* (nút trên thanh công cụ): duyệt thư mục của máy tính, gửi file/cả thư mục lên, tải file hoặc cả thư mục (nén .zip) về.
  - Không cho truyền file khi máy tính đang khoá hoặc chưa có ai đăng nhập. Ở chế độ dịch vụ, file được đọc/ghi bằng quyền của người đang đăng nhập.
- **Thêm màn hình phụ**: khi kết nối, chọn xem màn hình có sẵn hoặc thêm một màn hình ảo đúng độ phân giải của thiết bị. Màn hình ảo tự gỡ khi ngắt kết nối (cần mục "Màn hình ảo" trong bộ cài, dùng Parsec Virtual Display Driver).
- **PC điều khiển PC**: TailDesk trên Windows có sẵn cửa sổ **Kết nối tới máy khác** (menu Start, biểu tượng khay hệ thống hoặc nút trong bảng điều khiển). Cửa sổ này là một phần của ứng dụng, có hồ sơ riêng, không cần mở bản web hay NAS. Bật Toàn màn hình để gửi cả phím Windows và Alt+Tab sang máy kia.
- **Dùng làm màn hình phụ**: hiện con trỏ thật của máy tính ngay trong hình; chuột máy tính chỉ bị điều khiển khi thiết bị thật sự gửi thao tác.
- **Chống xé/vỡ hình khi mạng yếu**: bộ đệm mã hoá lớn hơn và bộ đệm hiển thị khoảng 80 ms. Tự bật khi bitrate ≤ 10 Mbps.
- **Tay cầm chơi game**: tay cầm nối với điện thoại/máy tính bảng thành tay cầm Xbox 360 trên máy tính (driver ViGEmBus), có rung.
- **Âm thanh phát ở**: thiết bị, máy tính hoặc cả hai.
- **Bản web chạy được cả HTTP lẫn HTTPS trên cùng cổng 4199**: trình duyệt chỉ cho dùng camera, micro, clipboard trên trang https. Mở `https://<địa-chỉ-máy>:4199` (chứng chỉ tự ký, trình duyệt cảnh báo một lần), hoặc bật "Dùng chứng chỉ HTTPS của Tailscale" trong bảng điều khiển để mở bằng tên máy `…ts.net` mà không bị cảnh báo.
- **Menu “Âm thanh, camera”**: chọn ngay trong phiên việc tiếng phát ở thiết bị, ở máy tính hay cả hai; máy tính dùng micro, camera của nó hay của thiết bị. Khi dùng micro của thiết bị, TailDesk tạm đặt micro ảo làm micro mặc định của Windows và trả lại khi tắt. Menu hiện trạng thái do máy tính báo về (đang nhận hình/tiếng, hay thiếu thành phần nào).
- **Camera ít trễ**: chọn mức hình gửi đi (360p/540p/720p); máy tính chỉ đưa khung hình mới nhất vào camera ảo nên không dồn trễ.
- **Bút**: gửi từng điểm ngay khi phần cứng báo (`pointerrawupdate`) và vẽ “vệt bút tức thời” tại chỗ trong lúc chờ nét thật.
- **Cài bản web thành ứng dụng**: nút “Cài ứng dụng” ở trang chính. **Cài micro ảo** ngay từ bảng điều khiển trên máy tính.
- **Camera và micro của thiết bị thành camera/micro ảo trên máy tính**: camera hiện tên "DirectShow Softcam" (Zoom, Meet, Discord, OBS). Micro phát vào VB-CABLE, trong ứng dụng chọn micro "CABLE Output".
- Từ 1.5.1, ở chế độ dịch vụ FFmpeg được chạy thẳng trên desktop đang hiển thị và không còn làm con trỏ chuột của Windows chuyển thành vòng xoay “đang mở ứng dụng” mỗi lần bộ mã hoá khởi động lại.
- **Dịch vụ TailDesk** (mục trong bộ cài, từ 1.4.0): TailDesk chạy bằng quyền hệ thống trong phiên của người dùng nên thấy và điều khiển được cả màn hình khoá, hộp thoại xin quyền (UAC) và cửa sổ quyền quản trị. Chỉ có tác dụng sau khi máy đã đăng nhập ít nhất một lần kể từ lúc bật.
- **Tự chỉnh bitrate theo mạng** (từ 1.4.0): bitrate đã chọn là mức tối đa; khi mạng nghẽn máy tính tự hạ bitrate (kèm khung hình/giây, độ phân giải) rồi tăng lại khi mạng thông thoáng. Đổi mức không làm hình đứng.
- **Đường truyền trực tiếp khi Tailscale phải đi vòng** (từ 1.4.0): đăng nhập và bắt tay luôn đi trong Tailscale; nếu Tailscale phải đi qua máy chủ trung chuyển thì hình/tiếng (đã mã hoá đầu-cuối) được thử gửi thẳng giữa hai máy, không được thì tự quay về Tailscale. Tắt được trong bảng điều khiển.
- **Thêm/thu hồi màn hình giữa phiên**: nút “Thêm màn hình” tạo thêm một màn hình ảo mở rộng và mở nó ở cửa sổ mới (tự đặt lên màn hình thứ hai của thiết bị); số màn hình tối đa tính theo card đồ hoạ.
- **Bảo mật**:
  - Cổng web/điều khiển (TCP 4199) chỉ nhận kết nối từ IP LAN và Tailscale (100.64.0.0/10); tường lửa Windows cũng chỉ mở cổng này cho các dải đó. Riêng UDP của TailDesk được mở cho mọi địa chỉ để dùng được đường truyền trực tiếp: mọi gói UDP đều phải khớp khoá của phiên đã bắt tay qua LAN/Tailscale.
  - Thiết bị **đăng nhập cùng tài khoản Tailscale** với host được vào thẳng (host kiểm tra bằng `tailscale whois`). Thiết bị khác phải nhập **mã ghép nối 6 số**. Mã dùng một lần, tự đổi sau 10 phút, khoá tạm sau 5 lần nhập sai.
  - Hình, tiếng và thao tác được mã hoá bằng WebRTC (DTLS-SRTP).

## Cách hoạt động

```
 Android / Chromebook / Trình duyệt                       Máy Windows (TailDesk Host)
 ┌───────────────────────────┐   HTTP :4199 (bắt tay)   ┌──────────────────────────────┐
 │ Giao diện web (chung)     │ ────────────────────────▶ │ Go + Pion WebRTC             │
 │  - giải mã video phần cứng│ ◀──── WebRTC UDP :4198 ─ │  FFmpeg: ddagrab → NVENC/QSV/ │
 │  - DataChannel điều khiển │ ────── chuột/phím/bút ──▶ │          AMF → RTP           │
 └───────────────────────────┘                           │  WASAPI → Opus               │
            ▲                                            │  SendInput / Windows Ink     │
            │ (bản web) giao diện + chuyển tiếp bắt tay   └──────────────────────────────┘
   ┌────────┴────────┐
   │ NAS (Docker)    │  Chỉ chuyển tiếp lời bắt tay. Hình và tiếng đi thẳng từ host tới trình duyệt.
   └─────────────────┘
```

---

## Hướng dẫn cài đặt

### 1. Máy Windows (Host)
1. Chạy `TailDesk-Setup-x.y.z.exe`. Bộ cài sẽ:
   - tải FFmpeg (bộ mã hoá video, khoảng 160 MB). Bản *offline* đã có sẵn FFmpeg. Khi nâng cấp, FFmpeg đã có được giữ lại;
   - tuỳ chọn cài Tailscale (qua winget, hoặc tải MSI chính thức);
   - mở tường lửa cho cổng 4199/TCP và 4198/UDP, **chỉ cho LAN và Tailscale**;
   - đăng ký TailDesk tự chạy khi đăng nhập Windows, với quyền cao để điều khiển được cả các cửa sổ cần quyền Admin.
2. Biểu tượng TailDesk hiện ở góc phải thanh Taskbar. Bấm vào biểu tượng để mở bảng điều khiển. Bảng điều khiển có mã ghép nối, địa chỉ LAN/Tailscale, thiết bị đang kết nối, danh sách thiết bị tin cậy và các cài đặt.
3. Gỡ cài đặt như ứng dụng thường: **Settings → Apps → TailDesk → Uninstall**. Bộ gỡ dừng TailDesk, xoá tác vụ tự chạy và quy tắc tường lửa, rồi hỏi có xoá cài đặt hay không.

### 2. Android / Chromebook
- Cài `TailDesk-Android-x.y.z.apk` (cho phép "Cài ứng dụng không rõ nguồn gốc"). Trên Chromebook, cần bật hỗ trợ ứng dụng Android hoặc chế độ nhà phát triển để cài APK.
- Hoặc trên Chromebook: mở bản web rồi chọn **Cài đặt ứng dụng** trong menu Chrome (PWA). Cách này cần trang HTTPS có chứng chỉ được tin cậy: bật "Dùng chứng chỉ HTTPS của Tailscale" trong bảng điều khiển TailDesk rồi mở `https://<tên-máy>.<tailnet>.ts.net:4199`.
- Bấm **Thêm máy tính** và nhập IP LAN (vd `192.168.1.20`) hoặc IP/tên Tailscale (vd `100.88.12.34`, `legion-5.tailxxxx.ts.net`).

### 3. NAS Synology (Docker)
Xem file `HUONG-DAN.txt` trong gói zip. Tóm tắt:
1. Giải nén vào `docker/taildesk-web`.
2. Mở **Container Manager → Dự án → Tạo**, chọn thư mục đó và dùng `docker-compose.yml` có sẵn.
3. Mở `http://<IP-NAS>:8080`.
4. **Khi cập nhật**: chỉ chép đè thư mục `app/` rồi khởi động lại dự án. Image nền (alpine) không phải tải lại; `.env` và `data/` được giữ nguyên.

---

## Build từ mã nguồn

Cách dễ nhất là đẩy mã nguồn lên GitHub. Workflow `.github/workflows/build.yml` sẽ build:
- `TailDesk-Setup-*.exe` và bản offline (trên Windows runner: Go, Inno Setup, FFmpeg);
- `TailDesk-Android-*.apk` (Gradle, Android SDK có sẵn trên runner);
- `TailDesk-NAS-Docker-*.zip`, kèm bước chạy thử bằng Docker.

Khi tạo tag `v1.0.1`, workflow tự tạo Release với cả ba file. Muốn ký APK bằng khoá riêng, thêm các secret `ANDROID_KEYSTORE_BASE64`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS` và `ANDROID_KEY_PASSWORD`. Nếu không có, APK được ký bằng khoá debug, vẫn cài được.

Build tay:
```bash
# Host (cần Go 1.23+)
cd host
go get github.com/pion/webrtc/v4@latest github.com/pion/ice/v4@latest github.com/pion/interceptor@latest github.com/pion/rtcp@latest github.com/pion/rtp@latest
go mod tidy
GOOS=windows GOARCH=amd64 go build -ldflags "-s -w -H=windowsgui" -o ../dist/host/taildesk.exe .
# Bộ cài (trên Windows, Inno Setup 6.3+)
iscc installer\taildesk.iss
# NAS
./scripts/build-nas-zip.sh
# Android
cd android && ./gradlew assembleRelease
```

### Chạy thử host không cần Windows
`go build -tags tdtest` tạo bản host dùng hình mẫu của FFmpeg thay cho màn hình thật và coi mọi địa chỉ là mạng nội bộ. Bản này chạy được trên Linux, đủ để thử trọn một phiên WebRTC thật với trình duyệt (kết nối, điều khiển, camera, micro). Đặt `TAILDESK_TEST_DIR=<thư mục>` để camera ảo/micro ảo giả lập ghi số khung hình và số byte nhận được ra file. Bản phát hành không chứa các đoạn mã này.

### Cấu trúc thư mục
```
host/            TailDesk Host (Go). internal/platform = Windows API (thư viện chuẩn, không cần cgo)
web/             Giao diện client dùng chung (web, NAS, Android, Chromebook) + admin.html (bảng điều khiển host)
android/         Ứng dụng Android/ChromeOS (Kotlin, WebView + pointer capture + toàn màn hình)
nas/             Máy chủ web cho NAS (Go) + docker-compose.yml + hướng dẫn
installer/       Bộ cài Inno Setup
scripts/         Script đóng gói
```

## Thiết kế cho độ trễ thấp
- Encoder chỉ bật khi đường truyền đã thông, nên hình đầu tiên hiện sau khoảng 1 giây (không phải chờ khung hình chính kế tiếp).
- Hình và tiếng đi thành hai luồng riêng: trình duyệt không giữ hình lại để chờ khớp với tiếng.
- Máy tính yêu cầu thiết bị hiển thị khung hình ngay khi giải mã xong (playout-delay = 0).
- Khi encoder khởi động lại (đổi màn hình, đổi chất lượng), mốc thời gian của luồng hình nhảy đúng theo thời gian thật để bộ đệm của trình duyệt không bị phình ra.
- Chuyển động chuột được gửi ngay khi xảy ra (tối đa 250 lần/giây), không gom theo khung hình.

## Mẹo cho độ trễ thấp nhất
- Máy host nên **cắm dây LAN**. Thiết bị client dùng Wi‑Fi 5 GHz/6 GHz.
- Để **độ phân giải gốc** để GPU mã hoá trực tiếp. Thu nhỏ độ phân giải trên NVIDIA/AMD sẽ đi qua RAM và tốn CPU hơn; Intel vẫn thu nhỏ trên GPU.
- Dùng **H.265** hoặc **AV1** nếu thiết bị có dấu ⚡ (giải mã phần cứng).
- Qua Tailscale khi ở ngoài: đặt bitrate 5–15 Mbps. Nếu Tailscale báo kết nối "relay" (DERP) thay vì "direct", độ trễ sẽ cao hơn.

## Giới hạn hiện tại
- Màn hình bảo mật của Windows (hộp UAC, màn hình khoá, Ctrl+Alt+Del) hiện màu đen vì TailDesk chạy trong phiên người dùng. Hãy dùng nút "Task Mgr" thay cho Ctrl+Alt+Del.
- Truyền file: trình duyệt không cho trang web đặt file vào clipboard của thiết bị, nên trên trình duyệt/Chromebook/Android file chép trên máy tính được nhận qua khay tải về (không dán thẳng bằng Ctrl+V). Cửa sổ TailDesk trên Windows thì dán thẳng được vì nhờ TailDesk tại máy đó đặt clipboard. Kéo file từ cửa sổ thư mục *bên trong* hình máy tính ra ngoài cũng không làm được; dùng khay hoặc hộp thoại. Ứng dụng Android chưa nhận file kéo thả/dán từ ứng dụng khác – dùng hộp thoại Truyền file.
- Khi gặp lỗi nhập liệu: bật “Thông số” trên thanh công cụ. Dòng “Điều khiển” cho biết kênh điều khiển có mở không, thiết bị đã gửi bao nhiêu lệnh và máy tính đã nhận bao nhiêu.
- Màn hình ảo: mọi bước (cắm, Windows nhận, ổn định, bị rút) đều ghi trong Nhật ký hoạt động của máy tính với dòng bắt đầu bằng “Màn hình ảo:”.
- Camera ảo dùng chuẩn DirectShow: Zoom, Chrome/Edge (Meet), Discord và OBS đều thấy. Riêng ứng dụng Camera và Teams bản mới của Windows 11 có thể không thấy.
- Chế độ "âm thanh chỉ phát trên thiết bị" tắt tiếng loa máy tính. Trên một số máy, khi loa bị tắt tiếng, Windows cũng không cho thu âm thanh để truyền đi. Nếu gặp trường hợp này, hãy chọn "Cả hai".
- Hình 4:4:4 chỉ có với AV1/VP9 mã hoá bằng CPU (trình duyệt giải mã bằng phần mềm). Encoder phần cứng (H.264/H.265/AV1 của card đồ hoạ) luôn ở dạng 4:2:0; với chúng, muốn chữ nhỏ sắc nét hãy dùng chế độ Đồ hoạ với bitrate cao.
- Bản offline có kèm FFmpeg bản GPL. Nếu phân phối ra ngoài, cần tuân thủ giấy phép GPL của FFmpeg.

## Giấy phép bên thứ ba
Pion WebRTC (MIT), FFmpeg (GPL/LGPL – bản BtbN), AndroidX (Apache 2.0), Inno Setup.
