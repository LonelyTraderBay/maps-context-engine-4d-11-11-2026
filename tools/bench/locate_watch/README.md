# Bài chấm Explorer Watch trên Windows

Chỉ chuyển nội dung của [đề bài](prompt.vi.md) cho các phiên làm bài. Đặt thư mục này, overlay, kết quả và log ở ngoài checkout mà phiên đó đọc được. Sau khi nhận bản sửa, dựng binary Explorer chứa giao diện vừa sửa trong môi trường chấm. Cả ba nhóm dùng cùng bài chấm.

## Chạy

Dùng Windows native với tài khoản thông thường và bộ fixture đóng gói đã chuẩn bị theo [hướng dẫn protected profile](../../state_profile/README.md). Cần Git, tar, Go, Node và Playwright từ lockfile của checkout giữ grader. Đầu vào của bài làm là một tệp `mce4d.exe` đã dựng với giao diện của bài đó (tag `mce4d_ui_maps,mce4d_explorer_assets`). Grader trích xuất cây nguồn `d08c83c17c32dbb7beda1b1fa506ad4e03aaed39` từ Git vào thư mục mới dưới `artifacts`, dựng `state-profile.exe`, dùng fixture Go và driver cũ từ cây này. Runtime TypeScript và Chromium do người chấm cung cấp. Ví dụ từ gốc checkout giữ grader:

```powershell
$binary = (Resolve-Path artifacts/pilot-pinned-builds/B/fixture/mce4d.exe).Path
$bundle = 'C:\Users\Joker-PC\AppData\Local\mce-watch-ci-fbe9687e\bundle'
$env:MCE4D_WIN_TS_FIXTURE = Join-Path $bundle 'typescript'
$env:MCE4D_WIN_EXPLORER_NODE = Join-Path $env:MCE4D_WIN_TS_FIXTURE 'node.exe'
$env:MCE4D_WIN_EXPLORER_BROWSER = Join-Path $bundle 'browser\chrome.exe'
node --test tools/bench/locate_watch/*.test.mjs
node tools/bench/locate_watch/run.mjs $binary artifacts/pilot-watch/new-run legacy inside outside deleted restricted race
```

Lệnh cuối trả mã 0 khi tất cả ca đã yêu cầu đều đạt. Có thể chạy riêng một ca bằng cách chỉ ghi tên ca đó ở cuối lệnh và chọn một thư mục kết quả mới. `watch-cases.json` ở gốc đầu ra chứa kết quả của từng ca cùng mã thoát Go. Mỗi thư mục ca mở rộng có thêm tệp JSON chi tiết ghi scope, generation, trang tổng quan, định danh, trạng thái lựa chọn và bằng chứng nguồn. Đầu ra tiêu chuẩn của Go ghi bốn mốc của driver cũ. Trong CI GitHub-hosted Windows, bước Watch hiện có nằm trong [workflow](../../../.github/workflows/ci.yml) và dùng [script Windows CI](../../../tests/integration/run_windows_restore_ci.ps1).

Harness gọi `TestWindowsPackagedProfileRoleVerification` và dùng vòng đời AppContainer của dự án. Mỗi ca tạo worktree dữ liệu thử, profile, phiên Explorer loopback và cửa sổ Chromium riêng. URL và mã bootstrap đi qua stdin như driver Watch hiện có. Grader gửi xác nhận từng phase qua stdout để fixture mới tiếp tục thay đổi dữ liệu. Go đóng pipe, thu hồi tiến trình và xóa dữ liệu thử khi kết thúc. Driver đóng browser trong `finally`. Dùng Ctrl+C để dừng lượt chạy thủ công.

## Cách đọc kết quả

- `legacy` chạy nguyên driver cũ trên fixture gốc. Bài chấm cần đủ bốn mốc initial/add/edit/delete theo thứ tự, với bốn generation riêng và trạng thái nguồn tương ứng. Grader loại bỏ các biến chọn fixture khác như `MCE4D_WIN_S18_BUNDLE`. Các ca còn lại dùng Go overlay trong thư mục đầu ra để thêm dữ liệu TypeScript cùng tên và vẫn chạy index, Watch, SQLite, CLI/MCP, Explorer cùng browser thật.
- `inside` giữ ký hiệu đang mở trong tổng quan và đòi nguồn mới. `outside` thêm 240 hàm, đợi tổng quan tải xong, kiểm toàn bộ các phản hồi tổng quan phát sinh trong trang, xác nhận còn cursor và mục tiêu vắng mặt. Thứ tự nút phụ thuộc generation. Nếu mục tiêu lọt vào tổng quan mới ngay ở tiền kiểm, harness lưu bằng chứng vào invalid-fixture-N.json rồi tạo fixture khác (tối đa bốn lần). Nếu hết lượt, kết quả ghi rõ tiền kiểm vô hiệu. Người dùng chọn qua thư mục và đồ thị tệp. Một truy vấn độc lập theo tệp xác nhận mục tiêu và ký hiệu cùng tên ở tệp khác. Grader so định danh, scope, range, SHA-256 của toàn tệp, source request/response và văn bản thực sự trên màn hình.
- `deleted` xóa tệp đang chọn qua Watch trong khi tệp chứa ký hiệu cùng tên vẫn còn. Grader kiểm việc đóng nguồn, bỏ lựa chọn và thông báo xóa. `restricted` giữ file có thật, chặn các yêu cầu xác minh mới của giao diện bằng cách đặt giá trị header intent không được chấp nhận trong Playwright và chuyển phản hồi 403 của chính Explorer về trang. Ca này mô phỏng giới hạn đọc tại transport. Grader chỉ chặn yêu cầu của giao diện tìm ký hiệu, tệp hoặc đoạn nguồn liên quan sau khi server công bố scope mới. Các trang tổng quan và truy vấn tiền kiểm riêng vẫn đi qua. Khi giao diện báo kết quả cuối, grader ghi riêng HTTP 403 tiền kiểm và số yêu cầu của ứng dụng thực sự nhận 403. Ca đạt cần có lần từ chối đúng mục tiêu, đúng scope và thông báo chưa xác minh được. Sau khi bỏ giới hạn, grader mở đồ thị tệp và bấm đúng ký hiệu, yêu cầu một request nguồn mới từ lần bấm đó, rồi so stable ID, generation, hash và bytes.
- `race` chọn ba stable ID khác nhau. Sau khi hiển thị A, grader chọn B và giữ phản hồi nguồn B đã đối chiếu request/ref, generation cũ và bytes, giữ tiếp phản hồi tổng quan đầu tiên của generation kế tiếp, rồi bấm C trong giao diện trước khi cho refresh hoàn tất. Sau khi tải nguồn mới, grader trả phản hồi nguồn cũ cho mã giao diện và theo dõi thay đổi của nhãn lựa chọn, path, hash và văn bản đang hiển thị cho tới sau hai khung hình. Lịch trả phản hồi được điều khiển trong browser.
- Các ca báo trạng thái chấp nhận cách diễn đạt tiếng Việt hoặc tiếng Anh cho “đã xóa” và “chưa xác minh/không đủ quyền”. Khi UI dùng cách diễn đạt tương đương nằm ngoài tập mẫu, đối chiếu thông báo quan sát được trước khi ghi kết luận.
- Các test Node kiểm bộ so bằng chứng bằng fixture tổng hợp dương, nguồn thế hệ cũ và ký hiệu trùng tên sai định danh. Kết quả cuối của bản sửa phải dựa trên browser thật và suite cũ.

## Đo A–B–C rồi C–B–A

Chuẩn bị sáu checkout độc lập từ `d08c83c`. Sao chép cùng một `AGENTS.md`, graph AST (`graphify extract . --code-only --out artifacts`) và dependency từ lockfile vào từng checkout. Lưu binary, overlay, bài chấm và log ở ngoài sáu checkout. Ghi SHA-256 của prompt, graph và binary, commit của checkout, phiên bản CLI, model, reasoning effort và sandbox trước khi chạy. Giữ nguyên prompt, tool và giới hạn giữa hai lượt của mỗi nhóm.

Trên Windows, dùng callback `testWindowsPackagedProfile` của fixture đóng gói với một bản sao nguồn cố định trong danh sách `copyTargets`. Đăng ký profile TypeScript `typed_when_available` với `web/explorer/tsconfig.json`, cấp quyền cho Node trong bundle đã xác minh rồi chạy `index --worktree-id … --profile-id …` để công bố generation. Giữ callback sống trong suốt phép đo. Truyền cùng binding cho hai binary qua `mce4d mcp --worktree-id … --profile-id …`. Trước khi chạy Codex, gọi B và C qua stdio, đối chiếu scope và kiểm byte, range và SHA-256 của excerpt cạnh TypeScript với nguồn cố định. Kiểm Go trên một profile Go riêng. Dừng fixture sau khi kết thúc các phiên.

Dựng B từ checkout sạch `d08c83c`, C từ `554584d`. Với từng checkout đã cài đúng lockfile, chạy `npm run build -w @mce4d/explorer`, chép nội dung `web/explorer/dist` vào `cmd/mce4d/explorer_dist`, rồi chạy `go build -tags mce4d_ui_maps,mce4d_explorer_assets -o <fixture>/mce4d.exe ./cmd/mce4d`. Ghi SHA-256 và dùng `go version -m <fixture>/mce4d.exe` kiểm revision cùng `vcs.modified=false`.

Ví dụ thiết lập MCP trong PowerShell. Truyền các đường dẫn tuyệt đối và hai ID của fixture đã mở. A chỉ dùng Graphify. B và C thêm binary tương ứng. Các placeholder còn lại là `$subject` (checkout), `$codexExe` (Codex CLI) và `$promptFile` (prompt cố định).

```powershell
$graphExe = (Get-Command graphify-mcp).Source
$graph = 'mcp_servers.graphify={command=' + (ConvertTo-Json -Compress $graphExe) + ',required=true}'
$maps = 'mcp_servers.maps={command=' + (ConvertTo-Json -Compress $binary) +
    ',args=' + (ConvertTo-Json -Compress -InputObject @('mcp','--worktree-id',$worktreeId,'--profile-id',$profileId)) +
    ',enabled_tools=["mce4d_locate"],required=true,env={MCE4D_HOME=' +
    (ConvertTo-Json -Compress $installation) + ',MCE4D_WINDOWS_ROLE_IPC="1"}}'
$cli = @('exec','--ignore-user-config','--ephemeral','--json','--sandbox','workspace-write',
    '-C',$subject,'-m','gpt-6.2-sol','-c','model_reasoning_effort="medium"',
    '-c','approval_policy="never"','-c','features.multi_agent=false','-c','web_search="disabled"',
    '-c',$graph)
if ($group -in 'B','C') { $cli += @('-c',$maps) }
Get-Content -Raw -Encoding utf8 $promptFile | & $codexExe @cli -
```

Qua MCP stdio trên cùng binding, gọi `mce4d_locate` với `{"mode":"evidence","query":"retainGraphChoice","path":"web/explorer/src/shell/selection.ts"}` ở B và thêm `"relation_focus":"callers"` ở C. Đối chiếu `scope`, `data.relations[].site`, `excerpt_index` và byte trong `data.excerpts` với corpus cố định. Đọc trường `sandbox_mode` trong metadata của lời gọi Graphify và đối chiếu với quyền đọc, tìm, ghi trong bản sao.

Chạy từng phiên bằng `codex exec --ignore-user-config --ephemeral --json --sandbox workspace-write` với cùng model và mức suy luận. Bước đầu chung là `query_graph` với seed `web/explorer/src/shell/App.tsx`, câu hỏi `Explorer Watch selection refresh`, depth 1 và budget 800 trên graph của bản sao. A dùng Graphify và tra cứu mã tại chỗ. B và C dùng thêm `mce4d_locate` từ binary tương ứng, trước khi tra cứu mã bổ sung. Ghi các lần shell bị từ chối, kết quả tool và mọi lần thử lại. Kiểm khả năng đọc, tìm, sửa trong bản sao bằng đúng cấu hình CLI trước khi diễn giải kết quả về hiệu năng.

Với từng lượt, lưu JSONL sự kiện CLI, bản sửa gồm cả tệp mới, bản trả lời và log. Ghép từng request MCP với response có cùng ID để đếm lượt, byte và cạnh. Chỉ tính một lượt C dùng quan hệ khi **cùng lời gọi** có `relation_focus` và nhận ít nhất một cạnh có excerpt đã đối chiếu với bytes của snapshot. Chấm bản sửa bằng sáu ca native ở trên và kiểm thử hồi quy. Trước khi ghi `passed: true`, đọc toàn bộ patch kể cả tệp mới và xác nhận mỗi thay đổi phục vụ yêu cầu Watch. Đối chiếu riêng ba mốc dẫn mã của câu trả lời với checkout sau khi sửa. Ghi rõ thiếu điều kiện môi trường hoặc số liệu.

Lưu một mảng JSON gồm sáu biên nhận theo thứ tự `A,B,C,C,B,A`. Mỗi phần tử chứa `group`, `passed` (đạt bài chấm và hồi quy), `relation_focus`, `has_edge` (có cạnh được xác minh ở chính lời gọi opt-in), `usage` (mảng từ **mọi** sự kiện `turn.completed.usage`), `elapsed_ms` và `tool_counts` (đối tượng chứa các bộ đếm). Đặt `usage_complete: false` nếu phiên mất log hoặc có lần thử thiếu usage. Chi phí nhóm gồm cả lượt trượt. Token cache đã nằm trong input và được báo riêng. Tỷ lệ thiếu mẫu hoặc nhóm không có lượt đạt trả về `null`. Mốc 85% tính theo C/A, cần cả hai lượt C đúng và có dùng bằng chứng cạnh. C/B là tỷ lệ bổ sung.

```powershell
python -B -m unittest discover -s tools/bench/locate_watch -p test_report.py
python -B tools/bench/locate_watch/report.py --receipts artifacts/pilot-trials/receipts.json
```

Một bài sửa Explorer với hai lượt mỗi nhóm chỉ đo được hành vi trong điều kiện và revision đã ghi.
