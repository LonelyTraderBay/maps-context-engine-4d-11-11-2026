# Bài chấm Explorer Watch trên Windows

Chỉ chuyển nội dung của [đề bài](prompt.vi.md) cho các phiên làm bài. Đặt thư mục này, overlay, kết quả và log ở ngoài checkout mà phiên đó đọc được. Sau khi nhận bản sửa, dựng binary Explorer chứa giao diện vừa sửa trong môi trường chấm. Cả ba nhóm dùng cùng bài chấm.

## Chạy

Dùng Windows native với tài khoản thông thường và bộ fixture đóng gói đã chuẩn bị theo [hướng dẫn protected profile](../../state_profile/README.md). Cần Go, Node, Playwright từ lockfile của checkout chạy grader và của subject cho driver cũ. Thư mục binary gồm `state-profile.exe` và `mce4d.exe` được dựng với assets của đúng bài làm (tag `mce4d_ui_maps,mce4d_explorer_assets`). Thư mục TypeScript cần có runtime và compiler tương thích với manifest của dự án. Biến browser trỏ đến Chromium tương thích với Playwright đã cài. Ví dụ từ gốc checkout giữ grader:

```powershell
$subject = (Resolve-Path artifacts/pilot-pinned-builds/B/src).Path
$env:MCE4D_WIN_PACKAGE_FIXTURE = (Resolve-Path artifacts/pilot-pinned-builds/B/fixture).Path
$bundle = 'C:\Users\Joker-PC\AppData\Local\mce-watch-ci-fbe9687e\bundle'
$env:MCE4D_WIN_TS_FIXTURE = Join-Path $bundle 'typescript'
$env:MCE4D_WIN_EXPLORER_NODE = Join-Path $env:MCE4D_WIN_TS_FIXTURE 'node.exe'
$env:MCE4D_WIN_EXPLORER_BROWSER = Join-Path $bundle 'browser\chrome.exe'
node --test tools/bench/locate_watch/oracle.test.mjs
node tools/bench/locate_watch/run.mjs $subject artifacts/pilot-watch/native legacy inside outside deleted restricted race
```

Lệnh cuối trả mã 0 khi tất cả ca đã yêu cầu đều đạt. Có thể chạy riêng một ca bằng cách chỉ ghi tên ca đó ở cuối lệnh và chọn một thư mục kết quả mới. `watch-cases.json` ở gốc đầu ra chứa kết quả của từng ca cùng mã thoát Go. Mỗi thư mục ca mở rộng có thêm tệp JSON chi tiết ghi scope, generation, trang tổng quan, định danh, trạng thái lựa chọn và bằng chứng nguồn. Đầu ra tiêu chuẩn của Go ghi bốn mốc của driver cũ. Trong CI GitHub-hosted Windows, bước Watch hiện có nằm trong [workflow](../../../.github/workflows/ci.yml) và dùng [script Windows CI](../../../tests/integration/run_windows_restore_ci.ps1).

Harness gọi `TestWindowsPackagedProfileRoleVerification` và dùng vòng đời AppContainer của dự án. Mỗi ca tạo worktree dữ liệu thử, profile, phiên Explorer loopback và cửa sổ Chromium riêng. URL và mã bootstrap đi qua stdin như driver Watch hiện có. Grader gửi xác nhận từng phase qua stdout để fixture mới tiếp tục thay đổi dữ liệu. Go đóng pipe, thu hồi tiến trình và xóa dữ liệu thử khi kết thúc. Driver đóng browser trong `finally`. Dùng Ctrl+C để dừng lượt chạy thủ công.

## Cách đọc kết quả

- `legacy` chạy nguyên driver cũ trên fixture gốc. Các ca còn lại dùng Go overlay trong thư mục đầu ra để thêm dữ liệu TypeScript cùng tên và vẫn chạy index, Watch, SQLite, CLI/MCP, Explorer cùng browser thật.
- `inside` giữ ký hiệu đang mở trong tổng quan và đòi nguồn mới. `outside` thêm 240 hàm, đợi tổng quan tải xong, kiểm toàn bộ các phản hồi tổng quan phát sinh trong trang, xác nhận còn cursor và mục tiêu vắng mặt. Thứ tự nút phụ thuộc generation. Nếu mục tiêu lọt vào tổng quan mới ngay ở tiền kiểm, harness lưu bằng chứng vào invalid-fixture-N.json rồi tạo fixture khác (tối đa bốn lần). Nếu hết lượt, kết quả ghi rõ tiền kiểm vô hiệu. Người dùng chọn qua thư mục và đồ thị tệp. Một truy vấn độc lập theo tệp xác nhận mục tiêu và ký hiệu cùng tên ở tệp khác. Grader so định danh, scope, range, SHA-256 của toàn tệp, source request/response và văn bản thực sự trên màn hình.
- `deleted` xóa tệp đang chọn qua Watch trong khi tệp chứa ký hiệu cùng tên vẫn còn. Grader kiểm việc đóng nguồn, bỏ lựa chọn và thông báo xóa. `restricted` giữ file có thật, chặn các yêu cầu xác minh mới của giao diện bằng cách đặt giá trị header intent không được chấp nhận trong Playwright và chuyển phản hồi 403 của chính Explorer về trang. Ca này mô phỏng giới hạn đọc tại transport. Grader chỉ chặn yêu cầu của giao diện tìm ký hiệu, tệp hoặc đoạn nguồn liên quan sau khi server công bố scope mới. Các trang tổng quan và truy vấn tiền kiểm riêng vẫn đi qua. Khi giao diện báo kết quả cuối, grader ghi riêng HTTP 403 tiền kiểm và số yêu cầu của ứng dụng thực sự nhận 403. Ca đạt cần có lần từ chối đúng mục tiêu, đúng scope và thông báo chưa xác minh được. Sau khi bỏ giới hạn, grader mở đồ thị tệp và bấm đúng ký hiệu, yêu cầu một request nguồn mới từ lần bấm đó, rồi so stable ID, generation, hash và bytes.
- `race` chọn ba stable ID khác nhau. Sau khi hiển thị A, grader chọn B và giữ phản hồi nguồn B đã đối chiếu request/ref, generation cũ và bytes, giữ tiếp phản hồi tổng quan đầu tiên của generation kế tiếp, rồi bấm C trong giao diện trước khi cho refresh hoàn tất. Sau khi tải nguồn mới, grader trả phản hồi nguồn cũ cho mã giao diện và theo dõi thay đổi của nhãn lựa chọn, path, hash và văn bản đang hiển thị cho tới sau hai khung hình. Lịch trả phản hồi được điều khiển trong browser.
- Các ca báo trạng thái chấp nhận cách diễn đạt tiếng Việt hoặc tiếng Anh cho “đã xóa” và “chưa xác minh/không đủ quyền”. Khi UI dùng cách diễn đạt tương đương nằm ngoài tập mẫu, đối chiếu thông báo quan sát được trước khi ghi kết luận.
- Các test Node kiểm bộ so bằng chứng bằng fixture tổng hợp dương, nguồn thế hệ cũ và ký hiệu trùng tên sai định danh. Kết quả cuối của bản sửa phải dựa trên browser thật và suite cũ.
