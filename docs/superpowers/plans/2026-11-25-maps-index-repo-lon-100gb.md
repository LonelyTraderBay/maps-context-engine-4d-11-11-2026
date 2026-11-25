# Kế hoạch triển khai Maps cho repo lớn đến mốc nghiệm thu 100 GB

> Khi triển khai theo file này, dùng `superpowers:executing-plans` và cập nhật từng ô kiểm cùng bằng chứng. Mỗi việc có điều kiện bắt đầu và nghiệm thu riêng.

**Mục tiêu** — Lập chỉ mục nguyên byte cho toàn bộ mã nguồn trong phạm vi được phép đọc, bỏ trần cố định ở cấp repo trên đường lập index mới và nghiệm thu một revision có ít nhất **100.000.000.000 byte mã nguồn văn bản**.

**Kiến trúc** — Xử lý Git tree và nội dung theo lô có điểm tiếp tục. Tạo index dẫn xuất trong vùng làm việc được bảo vệ, niêm phong dữ liệu sau khi kiểm và công bố theo revision bằng một lần đổi con trỏ active. Giữ một kho dẫn xuất trong pilot và đo trước khi tách vật lý. Tìm kiếm toàn văn, cập nhật tăng dần và phân tích ngữ nghĩa có cổng nghiệm thu riêng.

**Công nghệ** — Go `1.27.4`, Git, SQLite WAL/FTS5, cơ chế quyền và lease hiện có của Maps, CLI/MCP/Explorer. Nghiệm thu đầu tiên trên Windows native/NTFS, nền tảng đã chạy thử Vittrade. Ghi kết quả Linux/WSL2 ext4 riêng khi có lần chạy thật trên nền tảng đó.

**Nguồn chuẩn** — [S08 về kiểm kê và công bố](../../../Maps-Context-Engine-4D_SPEC.md#L556) · [S27 về độ mới, phân vùng và quy mô](../../../Maps-Context-Engine-4D_SPEC.md#L4037) · [Vận hành kho](../../STORE_MAINTENANCE.md) · [Quy tắc tài nguyên](../../AI_RULES_STORAGE_SUPPLEMENT.md).

**Phiên bản kế hoạch** — 1.2, 25/11/2026. Mã Maps được đối chiếu ở `165353e`. Bắt đầu tại [XL00](#xl00--đo-baseline-và-xác-lập-ngân-sách). Baseline lịch sử dùng để tái lập. **Hoàn tất 11/11 bước**. Windows đạt nghiệm thu văn bản 100 GB trên fixture sinh. Thời gian cập nhật một tệp vượt mục tiêu thử.

## Bảng theo dõi

| Thứ tự | Mã | Công việc | Phụ thuộc đạt | Trạng thái | Bằng chứng của bước |
|---:|---|---|---|---|---|
| 1 | XL00 | Đo baseline và xác lập ngân sách | — | DONE | Biên nhận XL00-c0e00f28 ở dưới |
| 2 | XL01 | Kiểm kê theo revision và kiểm chứng byte nguồn | XL00 | DONE | Biên nhận XL01 trong mục bên dưới |
| 3 | XL02 | Lập index văn bản theo lô và tiếp tục sau gián đoạn | XL01 | DONE | Biên nhận XL02 trong mục bên dưới |
| 4 | XL03 | Công bố nguyên tử, phục hồi và dọn dữ liệu dẫn xuất | XL02 | DONE | `xl03-owner-receipt.json` |
| 5 | XL04 | Tra cứu đúng revision qua giao tiếp thật, nghiệm thu Vittrade | XL03 | DONE | `xl04-product-receipt.json` |
| 6 | XL05 | Cập nhật tăng dần và kiểm chứng độ mới | XL04 | DONE | `xl05-incremental-receipt.json` |
| 7 | XL06 | Đo 1 GB, trên một triệu dòng và 10 GB | XL05 | DONE | `xl06-pilot-1gb-receipt.json`, `xl06-10gb-receipt.json` |
| 8 | XL07 | Quyết định phân vùng vật lý dựa trên số đo | XL06 | DONE | `xl07-layout-receipt.json` |
| 9 | XL08 | Đo 30 GB và nghiệm thu văn bản ở 100 GB | XL07 | DONE | `xl08-100gb-receipt.json`, `xl08-30gb-receipt.json`, `xl08-many-files-receipt.json` |
| 10 | XL09 | Nghiệm thu phân tích ngữ nghĩa Dart trên scope có chứng minh | XL05. Ưu tiên sau XL08 | DONE | `xl09-dart-receipt.json` |
| 11 | XL10 | Bàn giao, tài liệu giới hạn đã đo và phương án khôi phục | XL08. Ghi kết quả XL09 riêng | DONE | `xl10-recovery-receipt.json` và `xl10-handover-receipt.json` |

- Dùng `TODO`, `DOING`, `BLOCKED` hoặc `DONE` trong bảng. Mỗi lượt đo ghi `PASS`, `FAIL` hoặc `NOT_RUN`. Chỉ đánh `DONE` sau khi kiểm đủ tiêu chí của bước và gắn biên nhận. Nếu một phép thử thiếu điều kiện, ghi bước bị chặn, lý do, và điểm có thể tiếp tục.
- Mỗi biên nhận ghi mã bước, ngày giờ và múi giờ, người chạy, commit Maps, SHA-256 binary, revision hoặc seed của dữ liệu đích, nền tảng và filesystem, cấu hình, lệnh tái lập, mã thoát, kết quả mong đợi và quan sát, giới hạn, vị trí log. Tách output từng lần chạy. Log chỉ chứa metadata được phép, số đo và hash.
- Khi bắt đầu một việc, đổi trạng thái ở bảng rồi ghi một dòng nhật ký. Mỗi bước đã sửa code đi theo chuỗi **test đỏ → sửa nhỏ → test xanh → kiểm native áp dụng → biên nhận**. Dùng `go test -count=1 -v` với package và `-run` ghi trong từng mục để thấy test thực sự chạy. Sau khi hoàn tất, đánh dấu ô đã kiểm, gắn biên nhận, chốt snapshot theo quy trình repo và ghi việc kế tiếp.
- Nếu bị chặn, thêm **lý do, số đã đo, dữ liệu cần bổ sung và lệnh tiếp tục** vào nhật ký. Chỉ dừng công việc phụ thuộc vào phần bị chặn. Khi mở lại tracker, tiếp tục ô đầu tiên chưa xong của bước đang làm.
- Lưu `receipt.json`, log đã lọc, phiên bản đầu vào và `metrics.json` vào output riêng của mỗi lượt. Receipt có các trường `step`, `status`, `maps_commit`, `binary_sha256`, `target_revision` hoặc `fixture_seed`, `platform`, `filesystem`, `command`, `exit_code`, `expected`, `actual` và `evidence_paths`. Với lỗi hoặc hủy vẫn ghi trạng thái và checkpoint cuối đã commit.

## Các mốc có thể bàn giao

| Mốc | Việc phải đạt | Kết luận được phép |
|---|---|---|
| A · Vittrade | XL00–XL04, gồm reader trên đĩa, phục hồi và đối chiếu đủ mã Dart qua CLI/MCP/Explorer | Tra cứu toàn văn Vittrade ở commit đã kiểm trên Windows |
| B · Dùng hằng ngày | XL05–XL07 | Cập nhật tăng dần đúng bằng rebuild ở tải đã đo. Có quyết định một kho hay tách kho |
| C · Quy mô và vận hành | XL08 và XL10 | Nghiệm thu văn bản 100 GB hoặc báo mốc thấp hơn với nguyên nhân. Nêu chính xác nền tảng, loại dữ liệu và số tệp |
| D · Ngữ nghĩa Dart | XL09 và phần bàn giao ngữ nghĩa trong XL10 | Phân giải ký hiệu trong scope đã đối chiếu. Kết luận ở 100 GB cần thử Dart ở quy mô đó |

Các mốc chỉ nâng kết luận dựa trên lượt đo tương ứng. Dùng scope thử chuyên biệt khi bật opt-in và giữ đường legacy để đối chứng. Khi có writer legacy đi vào scope đang thuộc định dạng mới, từ chối rõ trên đường đó. Chuyển đổi và rollback theo binding/active marker đã xác thực, giữ source và records. Windows là nền tảng bắt buộc cho lượt đầu, Linux/WSL2 là phép nghiệm thu độc lập.

## Baseline đã quan sát

| Phạm vi | Kết quả đã có | Bằng chứng |
|---|---|---|
| Vittrade Flutter ở `1814ac67548595121026d86cb02d2d61cdb005af` | 4.182 tệp khớp nguyên byte với Git, tổng 39.433.419 byte. Có 3.624 tệp Dart, 757.889 dòng và 26.193.162 byte Dart. Bản sao thử nghiệm đã đăng ký. | Biên nhận cục bộ theo đường dẫn dưới đây |
| Windows mặc định | Giới hạn nguồn 1.048.576 byte. Lần chẩn đoán đọc 596.710 byte qua 16 tệp. Tệp kế tiếp 823.933 byte làm vượt giới hạn. Lệnh trả exit 4, trạng thái sau chạy `index_state: missing`. | [Mã capture Windows](../../../internal/compose/native_index_windows.go#L225) |
| Hỗ trợ ngôn ngữ | Bộ lọc mặc định thiếu `.dart`. Go, TS/JS, Python và PowerShell có lối xử lý riêng theo profile hiện có. | [Bộ lọc văn bản](../../../internal/compose/native_index_syntax.go#L299) · [Phân loại profile trên Windows](../../../internal/compose/native_index_windows.go#L205) |
| Quy mô và kho | T039 ghi ca 10.000 và 100.000 tệp trên WSL2 có 0 generation. T077 ghi từ chối có giới hạn ở 150.000 tệp. T075 đo chi phí graph và giữ tắt tái sử dụng fact sets vật lý khi chưa chứng minh closure. | [T039](../../../artifacts/bench/t039-20261121/report.md) · [T077](../../../artifacts/acceptance/t077-xl/acceptance.md) · [T075](../../../artifacts/acceptance/t075-factsets/acceptance.md) |
| Trần ngoài đường capture | CLI hiện từ chối outcome có hơn 100.000 tệp. FTS hiện giới hạn 8 MiB cho một tài liệu. Manifest hiện có ngân sách riêng ở cả phía ghi lẫn đọc. Owner Windows lưu ảnh before-write khi ghi index. Mỗi kết nối đọc index hiện tại lấy một ảnh SQLite qua `windowsIndexReadConnector.Connect`. Đọc nguồn có đường lấy cả file trước khi cắt đoạn. | [CLI progress](../../../internal/cli/index.go#L42) · [FTS staging](../../../internal/store/sqlite/index/search_stage.go#L19) · [Digest manifest](../../../internal/model/capture.go#L104) · [Ảnh ghi Windows](../../../internal/store/sqlite/profile_index_windows.go#L289) · [Ảnh đọc Windows](../../../internal/store/sqlite/profile_index_snapshot_windows.go#L137) · [Đọc cả blob](../../../internal/store/sqlite/index/read_published.go#L153) |

Biên nhận Vittrade trên máy đã chạy nằm tại `%LOCALAPPDATA%/MCE4D-Native-Trials/20261125-vittrade-flutter-full-bf10795f/`. Các tệp cần đối chiếu là `source-verification.json`, `index-attempt.json`, `trace-index-attempt.json` và `native-setup/after-status.stdout`. Nếu chuyển máy, dựng lại bản sao từ commit đã ghim và lưu biên nhận mới trong thư mục output của lượt chạy.

**Kiểm khởi động của bản 1.2** — Đã dựng `mce4d.exe`, `state-profile.exe` và probe với Go 1.27.4 trên Windows/NTFS, commit Maps `165353e94bf260de9a1a5382e38ecaf2851f3651`. Fixture có chạy thật `TestWindowsPackagedProfileRoleVerification` và đạt sau khoảng 60 giây. Binary `mce4d.exe` có SHA-256 `acdc161fefe0e144e27d448750212aeaeece4f5ff9f37c5293aecf8ad3e61a24a`. Log trên máy chạy nằm ở `%LOCALAPPDATA%/Temp/mce4d-plan-smoke-59a93abe/windows-fixture.log`. Đây là kiểm đường native và kho hiện tại bằng dữ liệu nhỏ. XL00 vẫn cần biên nhận baseline Vittrade mới và ngân sách của lượt triển khai.

## Ràng buộc và tiêu chí xuyên suốt

- **Phạm vi** — 100 GB tính bằng byte mã nguồn văn bản hợp lệ chưa nén của một revision, gồm mã sinh tự động đã commit trong phạm vi cho phép. Danh mục vẫn ghi file ngoài phạm vi theo lý do được phép công bố. Lịch sử Git, binary, cache, artifact build và dependency ngoài root có số đo riêng. Dữ liệu làm việc chưa commit đi qua đường kiểm chứng working tree riêng.
- **Giới hạn tài nguyên** — Bỏ ngưỡng tổng số tệp, dòng hoặc byte dùng để từ chối vĩnh viễn riêng vì repo lớn trên đường mới. Giữ ngân sách cho lô, bộ nhớ, đồng thời, thao tác I/O, dung lượng đĩa và câu trả lời. Khi hết ngân sách phục hồi được, trả mã nguyên nhân, mức đã xử lý và yêu cầu tài nguyên để chạy tiếp. Mốc nghiệm thu chỉ áp dụng với cấu hình và tải đã đo.
- **Đầy đủ và chính xác** — Đối chiếu toàn bộ danh mục theo bộ chuẩn kiểm thử độc lập với engine, toàn bộ byte nguồn hợp lệ theo hash, và số lượng hoàn tất theo từng loại. Tìm kiếm văn bản và độ phủ ngữ nghĩa là hai chỉ số riêng. Truy vấn thiếu phân vùng hay bị cắt theo ngân sách phải báo phạm vi còn thiếu hoặc cung cấp cursor.
- **Quyền và nguồn** — Chỉ đọc root đã phê duyệt. Duy trì kiểm tra policy trước khi giữ dữ liệu và trước khi trả kết quả. Repo đích và lịch sử của nó giữ nguyên. Công cụ kiểm thử dùng clone riêng, output riêng, toolchain đã ghim và vật tư phụ thuộc đã duyệt. Binary, encoding ngoài phạm vi, Gitlink hoặc dữ liệu thiếu được ghi rõ. Artifact nghiệm thu chỉ lưu metadata, số đo và hash được phép.
- **Nhất quán** — Danh mục, source refs, kết quả tìm kiếm, graph và cursor cùng pin revision, worktree, profile, policy và generation phù hợp. Đọc snapshot cũ hiển thị thời điểm và revision của nó. Trước các thao tác cần độ mới của working tree, giữ hợp đồng kiểm chứng S27, kể cả khi Watch đã báo không đổi.
- **Tương thích** — Đường mới thử bằng opt-in. Giữ hành vi chuẩn của CLI, profile và dữ liệu cũ cho đến khi có kiểm chứng migration, rollback và hồi quy. Bảo toàn catalog, records và source khi xây lại cache dẫn xuất.
- **Ngân sách ca nặng** — Trước khi sinh fixture hoặc chạy index, đo ổ đích và ghi dung lượng đỉnh dự kiến cho nguồn, SQLite, WAL, scratch, dữ liệu phục hồi và bản cũ giữ lại. Dùng số đo thực ở mốc trước để xác lập ngưỡng. Ghi rõ peak RAM, số writer, deadline theo thao tác, dung lượng còn trống và dung lượng các job khác đã giữ chỗ. Áp dụng quy tắc lưu trữ của repo.
- **Đơn vị đo** — GB dùng 10⁹ byte, GiB dùng 2³⁰ byte. Riêng 100 GB yêu cầu ít nhất 100.000.000.000 byte mã văn bản thực được xử lý và đối chiếu. Ghi thêm số tệp, package, bao nhiêu byte duy nhất và mức trùng lặp.

## Hợp đồng triển khai đã chốt

### Đường vào và trạng thái

- **Index revision** dùng chính xác `mce4d index --worktree-id <id> --profile-id <id> --revision <full-commit-oid>`. Chỉ chấp nhận full OID của commit theo định dạng Git mà adapter đã hỗ trợ. Bản Windows đầu tiên dùng SHA-1, 40 ký tự hex. Từ chối ref động, OID rút gọn, object sai loại, cờ lặp và tổ hợp `--revision` với `--full` hoặc `watch`. Xác minh đúng root, quyền và binding trước khi mở đối tượng hoặc kiểm tra job. Đường `index --full` và `watch` hiện tại giữ hợp đồng riêng. Cổng CLI kiểm cả dấu hiệu từ chối hợp lệ trước lúc tạo staging. [CLI hiện tại](../../../internal/cli/index.go)
- **Điểm nối code đề xuất** — `internal/cli/index_revision.go` sở hữu parse và report. `cmd/mce4d/native_windows.go` nối runner Windows trong phạm vi owner đã xác thực. Chữ ký nội bộ `RunRevisionIndex func(context.Context, RevisionIndexRequest, func(RevisionIndexProgress) error) error` nhận `ConfigPath, WorktreeID, ProfileID, CommitOID string`. Tiến độ mang `JobID, Revision, Phase, GenerationID string`, cờ `InventoryComplete bool` và bộ đếm `EnumeratedFiles, IndexedFiles, IndexedBytes int64`. `GenerationID` có giá trị khi đã publish. Đường này có phép thử với bộ đếm 100.001 để bắt trần cố định còn sót trong reporter.
- **Định danh job** — Nội dung có thể dùng lại cùng installation, worktree, profile, revision, policy digest/epoch, cấu hình tra cứu và phiên bản định dạng. Ngân sách chạy hiện tại như dung lượng đĩa có thể tăng khi tiếp tục và phải kiểm lại. Thay đổi làm đổi kết quả index thì tạo định danh mới. Chạy lại cùng lệnh chỉ trả thành công khi đã công bố generation khớp hoặc tiếp tục tới lúc công bố. Việc tạo mới hoặc mở lại job diễn ra dưới cùng một khóa điều phối worktree.
- **Mã thoát theo quy ước CLI** — `0` đã công bố hoặc tái sử dụng kết quả đã xác minh. `2` yêu cầu sai. `3` quyền, dữ liệu đầu vào bắt buộc chưa có hoặc kho cần phục hồi. `4` bận, thiếu tài nguyên hoặc dừng có thể tiếp tục. `5` lỗi khác. Dùng mã lỗi hiện có khi đúng nghĩa. Thông tin chi tiết cần phân biệt hết đĩa, bận, hủy và cần phục hồi. Sau một lỗi trong lúc publish, đọc trạng thái được xác thực trước khi quyết định retry. [Quy ước index](../../../internal/cli/index.go)
- **Giao tiếp đọc** — Giữ schema v1 của `query status`, `query locate`, MCP và Explorer. `index_state`, `scope`, `readiness`, `coverage` tiếp tục mang nghĩa hiện có. Tiến độ chi tiết của job ở stderr của `index --revision` và biên nhận quản trị được bảo vệ. Schema v1 đặt `additionalProperties: false`, nên XL04 kiểm cả payload của client cũ. Reader mở snapshot theo binding được ủy quyền và kiểm policy khi trả nội dung. Tính năng cần facts ngữ nghĩa báo gap khi chỉ có văn bản. [Registry](../../../contracts/operations.v1.json) · [Schema](../../../contracts/mce4d.v1.schema.json) · [Explorer wire](../../../contracts/explorer-wire.v1.json)

### Dữ liệu và quyền sở hữu

| Hợp đồng | Dữ liệu, quy tắc và bước sở hữu |
|---|---|
| Kiểm kê | XL01 ghi từng đường dẫn chuẩn, object ID, mode, kích thước và trạng thái vào danh mục trên đĩa. Phân biệt inventory chưa tới cuối cây và đã duyệt hết. Dùng tên Git byte-exact trong phạm vi hệ điều hành biểu diễn được. Tên đụng nhau khi so trên Windows được phát hiện và báo rõ. Cursor kiểm kê chỉ hợp lệ cho revision và policy đã ghim. |
| Nội dung | XL01 và XL02 giữ byte gốc đã qua kiểm tra trong kho dẫn xuất được bảo vệ. Sổ lô ghi byte/hash và điểm tiếp tục trong một giao dịch với các hàng của lô đó. Dùng hash và byte range phục vụ tra lại. Ưu tiên cùng một cơ sở dữ liệu staging cho pilot để tránh giao dịch chéo file khi ghi lô. |
| Manifest và con trỏ | XL03 tính digest từ các mục có thứ tự, volume nguồn được xác nhận và danh sách phần đã niêm phong. Tổng hợp có kích thước hữu hạn và trỏ tới danh mục phân trang. Dùng phiên bản định dạng mới nếu đổi cách tính digest. Con trỏ công bố trỏ tới dữ liệu đã ghi và đóng an toàn, kèm danh tính generation, revision, format và phạm vi quyền. Sau khi chọn đúng generation, reader tra theo khóa/index và kiểm dữ liệu thuộc phạm vi truy vấn. Đo để phát hiện việc tải lại toàn danh mục trong mỗi lượt tra. Tính đúng phải dựa trên thứ tự, membership, hash và trạng thái từng phần. |
| Phục hồi | XL02 giữ lô đã commit sau gián đoạn. XL03 dùng record của owner và con trỏ active để phân biệt đang xây, đã sẵn sàng công bố và đã công bố. Khi authority chưa thống nhất, dùng đường báo cáo/khôi phục đã duyệt. Không suy diễn kết quả từ sự tồn tại của file SQLite. |
| Tìm kiếm và cursor | XL04 pin generation, điều kiện truy vấn và quyền. Dùng thứ tự ổn định theo đường dẫn byte-exact, offset và khóa duy nhất. Cursor cũ đọc đúng generation còn được giữ và đủ quyền hoặc trả lỗi hết hạn. Kết quả tìm thiếu phạm vi vì deadline, ngân sách hay phân vùng lỗi phải có trạng thái rõ và điểm tiếp tục nếu an toàn. |
| Tái sử dụng và quan hệ | XL05 giữ nội dung và hàng tìm kiếm bất biến theo hash và phiên bản bộ tách từ. Membership gắn đường dẫn, khóa nội dung và generation. Hàng không đổi được tham chiếu lại trong cùng worktree và phạm vi quyền, còn truy vấn luôn lọc theo membership đang đọc. XL09 tái sử dụng facts ngữ nghĩa qua dependency closure và fingerprint đã kiểm. |

- **Kho Windows** — XL02 dùng một kho staging dẫn xuất cho pilot, có owner/ACL và lease, ghi lô bằng giao dịch ngắn. Kho dẫn xuất có thể giữ dữ liệu bất biến của nhiều generation. Mỗi transaction truy vấn dùng membership đã pin để đọc đúng thế hệ. XL03 niêm phong kết quả và dùng cửa công bố của owner để đổi con trỏ. Tránh đưa từng lô vào đường sao ảnh toàn bộ DB cũ hoặc cho reader mở file đang xây. Thiết kế phải chứng minh quyền, độ bền, tính xác thực và khả năng phục hồi tương đương hợp đồng hiện tại. Khi bản cũ không hiểu format mới, rollback bằng binding/trạng thái đã được hỗ trợ. [Owner Windows](../../../internal/store/sqlite/profile_index_windows.go) · [Khôi phục ảnh kho](../../../internal/store/sqlite/profile_index_snapshot_windows.go)
- **Đường đọc Windows cho định dạng mới** — XL03 phải có một lượt thử đọc theo trang trên đĩa qua owner đã xác thực trước khi nối UI. Chọn file nguồn, danh mục và FTS theo manifest đã công bố. Dùng handle đã xác minh identity dưới lease để ngăn nhầm đường dẫn khi file bị thay thế. Có thể xác minh một phần đã niêm phong một lần cho một phiên đọc được bảo vệ, với quy tắc hết hiệu lực khi file, head, incarnation hoặc quyền đổi. Đường đọc mới giữ chi phí RAM theo trang/chunk và không dùng `windowsIndexReadConnector` để nạp nguyên ảnh của kho lớn. Khi chỉ cần trích đoạn, đọc các chunk liên quan đã kiểm hash và đối chiếu `SourceRef` của file. Cận trên của phần byte đọc và bộ nhớ phải xuất hiện trong biên nhận. [Reader hiện tại](../../../internal/store/sqlite/profile_index_snapshot_windows.go#L137) · [Đường source range Explorer](../../../internal/compose/explorer.go#L192)
- **Tệp lớn và bảo mật nội dung** — Tách ngân sách scanner, tệp nguồn, lô ghi, tài liệu FTS, manifest và câu trả lời. Đọc theo hình thức được kiểm chứng tương đương chính sách trước khi lưu bytes. Với blob lớn, có thể kiểm policy/hash ở lượt đầu rồi đọc lại đúng blob bất biến để lưu theo đoạn. Thử mẫu nhận diện bí mật cắt qua biên đọc, UTF-8 cắt giữa ký tự, CRLF, NUL và một dòng rất dài. Nếu scanner chưa có đường kiểm tương đương, ghi nguyên nhân và giữ mục đó chưa xử lý. Oracle đầy đủ của XL04 hoặc XL08 thất bại khi một tệp hợp lệ trong tập nghiệm thu gặp giới hạn này. [Scanner hiện có](../../../internal/policy/source.go)
- **Nguồn Git thiếu hoặc lệch** — Gitlink thuộc scope phụ chỉ khi được đăng ký riêng. Blob bị thiếu vì clone chưa đầy đủ, con trỏ LFS chưa có nội dung hay object hỏng phải có lý do được phép công bố. Kết quả chỉ được xác nhận đủ nội dung khi oracle yêu cầu đã có bytes thật. Đường indexing chỉ dùng thao tác đọc, toolchain và vật tư đã duyệt, giữ nguyên Git config của repo và tránh chạy bộ lọc, hook hoặc script của repo đích.

### Sổ quyết định khi gặp lỗi

| Tình huống | Kết quả cần thấy và hành động tiếp |
|---|---|
| Blob chưa tải, object hỏng hoặc Gitlink chưa thuộc scope | Ghi mã nguyên nhân. Thiếu đầu vào trong tập đủ điều kiện thì dừng công bố và giữ checkpoint còn hợp lệ. Tiếp tục sau khi đầu vào được cung cấp và kiểm đúng hash. |
| Thiếu đĩa, hết thời gian thao tác hoặc người dùng hủy | Giữ giao dịch đã commit, đóng worker, báo phần còn lại nếu biết. Lặp cùng lệnh sau khi khôi phục tài nguyên. |
| Lỗi sau khi bắt đầu đổi con trỏ active, kết quả commit chưa rõ | Dùng owner đọc lại head và receipt. Đối chiếu candidate với active xác thực. Tiếp tục từ trạng thái quan sát được. |
| Phiên bản schema, nguồn, ACL, policy hoặc incarnation đã đổi | Scope cũ mất hiệu lực ở ranh tương ứng. Tạo job mới hoặc trở về bản liên kết đã được hỗ trợ. Reader giữ quyền kiểm trước khi trả đoạn mã. |
| File phân vùng mất, reader thấy dữ liệu sai hash hoặc phạm vi bị cắt | Báo lỗi/độ phủ theo scope đã công bố. Lượt nghiệm thu cần đọc đủ theo oracle. Dùng recovery hoặc rebuild dữ liệu dẫn xuất để khôi phục. |
| Mốc tải cao hơn vượt tài nguyên khi đã đo đúng | Giữ mốc thấp hơn đã đạt, lưu số đo và lý do. Chọn tối ưu đúng pha hoặc tăng hạ tầng như quyết định riêng trước khi chạy lại. |

## Các ca cần soi khi review

| Ca | Bước và phép thử sở hữu |
|---|---|
| Tên tệp Unicode, khác hoa thường, đường dẫn link hoặc file thay đổi lúc đọc | XL01 · `TestLargeInventoryPreservesGitIdentity` |
| Từ khóa hoặc cụm từ nằm vắt qua biên đoạn, file CRLF có dòng cuối thiếu newline | XL02 · `TestLargeSearchCrossesChunkBoundary` |
| Tiến trình dừng ở ranh hồi phục hoặc policy bị thu hồi khi job đang tiếp tục | XL03 · `TestLargePublicationCrashBoundaries` và `TestLargeResumeRechecksPolicy` |
| Xóa hoặc đổi tên khiến kết quả cũ và liên kết phụ thuộc bị giữ lại | XL05 · `TestLargeIncrementalMatchesRebuild` |
| Mất một phân vùng hoặc mở cursor cũ đúng lúc chuyển generation | XL07 · `TestLargeQueryPinsPartitionSet` nếu tách vật lý. XL04 kiểm pin generation trên kho ban đầu |
| Reader tải nguyên ảnh SQLite hoặc cả file nguồn khi chỉ cần một trang | XL03 · `TestLargeReadStaysWithinPageBudget`, chạy với hai kho khác dung lượng và cùng truy vấn |

Tên test dưới đây là **tên đề xuất cho triển khai**, còn các file nguồn và test sẵn có được dẫn trực tiếp. Khi viết test mới, xác nhận test thực sự được chạy và tái hiện lỗi cần bắt trước khi sửa. Ghi kết quả chạy đạt cùng số ca chạy/bỏ qua. Các lệnh test theo tên bên dưới chỉ chạy sau khi test tương ứng được thêm.

## XL00 — Đo baseline và xác lập ngân sách

**Nơi làm việc** — [CLI index](../../../internal/cli/index.go), [cấu hình](../../../internal/model/runtime_config.go), [fixture native](../../../tests/acceptance/README.md), [benchmark](../../../tools/bench/README.md).

- [x] Ghi lại commit, toolchain, OS, filesystem, profile, trần nguồn, trần manifest, trần tệp, trần ảnh SQLite, thời hạn và cấu hình áp dụng của binary đưa vào kiểm.
- [x] Chạy lại Vittrade trên clone riêng và một fixture nhỏ chạy được. Lưu log gốc, trạng thái published scope, số liệu tài nguyên và bằng chứng repo gốc không bị chỉnh sửa.
- [x] Ghi các giới hạn theo đúng đường thực thi Windows, gồm cả reporter 100.000 tệp, scanner, tài liệu FTS, manifest khi đọc, deadline và ảnh kho. Xác nhận đường mới chỉ bật bằng cờ trong hợp đồng đã chốt. Dùng scope thử mới để đo rebuild lạnh.
- [x] Chốt bộ chỉ số và mục tiêu đo trước khi chạy tải lớn. Dùng S18 làm tham chiếu đúng với fixture của S18. Ghi mục tiêu riêng cho 100 GB theo môi trường và công việc người dùng, gồm thời gian nạp lạnh, truy vấn và sửa một tệp.
- [x] Định nghĩa hồ sơ oracle của fixture gồm danh mục Git, hash độc lập, từ khóa trong nguồn, đường dẫn/vị trí dự kiến, tập thay đổi và kết quả tham chiếu.

**Lệnh bắt đầu trên Windows** — Chạy từ root Maps sau khi chọn output riêng đã kiểm tra dung lượng. `$runDir` là thư mục output đã tạo cho lượt này. Dừng khi một lệnh build/kiểm trả mã lỗi. Build probe để dùng theo hướng dẫn package fixture. Chuẩn bị profile và clone đích riêng theo [hướng dẫn Windows](../../../tools/state_profile/README.md#L150). Fixture native nhận đường dẫn tuyệt đối tới thư mục chứa binary vừa dựng qua `MCE4D_WIN_PACKAGE_FIXTURE`. Với các lệnh test tạo thư mục tạm, kiểm cả volume của `TEMP` và `TMP` theo quy tắc lưu trữ. Dùng PowerShell 7.4 trở lên cho khối dưới. Xác nhận test có dòng RUN cùng kết quả cuối. [Test harness](../../../tests/integration/platform_profile_windows_test.go#L42)

```powershell
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$runDir = (Get-Item -LiteralPath $runDir -ErrorAction Stop).FullName
git status --short --branch
git rev-parse HEAD
go version
go build -o (Join-Path $runDir 'mce4d.exe') ./cmd/mce4d
go build -o (Join-Path $runDir 'state-profile.exe') ./tools/state_profile
go test -c -o (Join-Path $runDir 'integration.test.exe') ./tests/integration
$env:MCE4D_WIN_PACKAGE_FIXTURE = $runDir
go test -count=1 -v -timeout 4m ./tests/integration -run '^TestWindowsPackagedProfileRoleVerification$'
```

Sau khi đăng ký clone Vittrade đúng commit và có ID, đặt `MCE4D_HOME` trỏ tới profile thử và `MCE4D_WINDOWS_ROLE_IPC=1`. Dùng binary vừa dựng chạy `index --worktree-id <id> --profile-id <id> --full` để đo đường cũ. Truyền `{}` vào `mce4d --worktree-id <id> --profile-id <id> query status --input-json -` trước và sau. Lưu exit code và output riêng từng lệnh. Lần chạy lỗi có ý nghĩa khi kiểm được nguyên nhân, trạng thái công bố và mẫu đối chứng nhỏ chạy được.

**Qua bước khi** — Tái lập hoặc giải thích được chênh lệch baseline trước khi chốt số đo. Có biên nhận, oracle và mục tiêu nghiệm thu cho môi trường thử. Chạy `go run ./tools/spec_check` nếu cập nhật đặc tả.

**Kết quả XL00-c0e00f28** — `PASS` cho phép đo baseline. Chạy binary Maps `165353e` trên NTFS với Go 1.27.4, SHA-256 `74462359341858a737e89cb73b27fb007d5a52396116d3c7c39e1c5bb76afc2c`. Dùng bản sao Vittrade `1814ac67` tạo từ bản thử trước, không truy cập repo Vittrade gốc. Đối chiếu độc lập 4.182 tệp, 39.433.419 byte, 3.624 tệp Dart và 0 sai khác. `index --full` trả exit 4 sau 1,75 giây, `index_state: missing`, 0 scope đã công bố. Mã gốc trả exit 2 cho `--revision`. Fixture Windows bản đóng gói đạt sau 35,07 giây và có ca nhỏ công bố index. `go test -count=1 ./...` và `go run ./tools/spec_check` đều đạt ở baseline Windows.

**Bằng chứng** — `%LOCALAPPDATA%/MCE4D-Native-Trials/20261125-xl00-c0e00f28/`, gồm `receipt.json`, `metrics.json`, `windows-fixture.log`, `baseline-go-test.log`, `index-attempt.json`, `native-setup/after-status.stdout`, `source-oracle.ndjson` và `query-oracle.json`. Oracle độc lập ghi path, mode, Git OID, số byte và SHA-256 mỗi tệp. Mẫu tra cứu là `flutter_app/lib/main.dart`, dòng 15, dải byte `[607,620)`. Dữ liệu retained của lượt đo khoảng 451 MB theo kích thước file logic. RAM đỉnh cây tiến trình chưa đo ở XL00.

**Mục tiêu đo XL08** — Mốc đề xuất cho Windows native/NTFS gồm nạp lạnh ≤ 8 giờ, p95 tra văn bản warm ≤ 2 giây trên ít nhất 30 truy vấn, công bố sau một sửa nhỏ ≤ 30 giây và RAM đỉnh cây tiến trình ≤ 2 GiB. Mục tiêu tính đúng là 0 sai khác oracle. Các mốc này dùng để ra quyết định sau khi đo, chưa phải cam kết dịch vụ. Kiểm dung lượng trên từng volume trước từng lượt lớn.

## XL01 — Kiểm kê theo revision và kiểm chứng byte nguồn

**Nơi làm việc** — [inventory Windows](../../../internal/inventory/local_inventory_windows.go), [đọc Git index](../../../internal/inventory/tracked_windows.go), [snapshot](../../../internal/snapshot/manifest.go), [compose Windows](../../../internal/compose/native_index_windows.go).

**Đầu ra cho XL02** — Dòng kiểm kê có revision, đường dẫn, Git object ID, kích thước và trạng thái đọc. Mỗi trang có khóa tiếp tục ổn định theo revision và chính sách. Khi mở nội dung, cung cấp SHA-256 và byte gốc kèm identity đã kiểm.

- [x] Thêm `TestLargeInventoryPreservesGitIdentity` kiểm tập đường dẫn khớp `git ls-tree -r -z` của commit đã ghim, phân trang nhiều lô, Unicode, ký tự hợp lệ đặc biệt, khác hoa thường, link/Gitlink và object thiếu. Kiểm tình huống chuyển branch khi đang đọc, chọn object từ đúng revision ban đầu.
- [x] Bổ sung nguồn kiểm kê theo Git tree và đọc blob theo lô. Giữ thứ tự ổn định và giới hạn bộ nhớ cho cả danh mục. Kiểm policy, root, trạng thái blob và tính toàn vẹn trước khi chuyển nội dung.
- [x] Nhận diện Dart và văn bản được hỗ trợ tại lớp nhận nguồn chung. Kiểm kê tệp không đọc được hoặc ngoài phạm vi theo lý do. Tạo ca UTF-8, CRLF, file rỗng, binary và nguồn bị policy chặn.
- [x] Đặt test danh mục trong `internal/inventory/large_revision_test.go`. Chạy `go test -count=1 -v ./internal/inventory -run '^TestLargeInventoryPreservesGitIdentity$'` trước và sau khi nối reader. Sau đó chạy `go test ./internal/inventory ./internal/snapshot ./internal/compose`. Đối chiếu đủ đường dẫn, byte/hash và nguyên nhân loại trong hai cấu hình lô.

**Qua bước khi** — Duyệt hết một fixture vượt kích thước một lô, số đường dẫn thừa/thiếu ngoài các ngoại lệ đã khai báo bằng 0, sai hash bằng 0 và resume trả đúng trang kế tiếp.

**Kết quả XL01** — `PASS` ở lớp đọc dữ liệu. Reader xử lý theo trang và khôi phục từ mục cuối đã kiểm. Bộ đọc blob đối chiếu Git SHA-1 và SHA-256, giữ nguyên byte và kiểm quyền trước/sau. Ca đổi HEAD dùng bản sao tạm chỉ đọc object của bản thử Vittrade. Kiểm kê đủ 4.182 đường dẫn. Trong 3.624 tệp Dart, 3.618 tệp được phép đọc và khớp SHA-256. Chính sách nội dung từ chối 6 tệp và không có nội dung được trả từ các tệp đó.

**Ruling** — Các trường hợp tên chỉ khác hoa thường được lưu identity riêng trong luồng kiểm kê, để bước staging/owner đối chiếu theo định danh hệ điều hành và chặn chỗ không biểu diễn được. XL01 nhận luồng Git từ nguồn đã được xác thực bởi caller. Nối nguồn này vào owner Windows và CLI thuộc lượt tích hợp XL04. Bằng chứng XL01 dùng Git của harness kiểm thử trên bản sao Vittrade, chưa chứng nhận khả năng lập chỉ mục qua CLI.

**Bằng chứng** — `xl01-red.log`, `xl01-green.log`, `xl01-copy-verified.log`, `xl01-go-test.log` và `xl01-receipt.json` trong thư mục XL00-c0e00f28. Các ca định hướng XL01, `go test -count=1 ./...` và `go vet ./internal/inventory` đạt. Ca đủ 3.624/3.624 ở XL04 hiện còn 6 mục bị policy chặn, phải báo riêng khi nghiệm thu.

## XL02 — Lập index văn bản theo lô và tiếp tục sau gián đoạn

**Nơi làm việc** — [stage search](../../../internal/store/sqlite/index/search_stage.go), [đọc search](../../../internal/store/sqlite/index/search_read.go), [SQLite schema](../../../internal/store/sqlite/migrations/index/001.sql), [compose index](../../../internal/compose/native_index_syntax.go).

**Đầu ra cho XL03** — Mỗi lô staging bền vững có khóa gồm job, baseline và thứ tự lô. Biên nhận gồm thông tin nhóm đường dẫn, hash, số byte, trạng thái ghi và điểm tiếp tục. Ghi dữ liệu và cập nhật tiến độ trong cùng giao dịch của kho sở hữu lô.

- [x] Thêm `TestLargeBatchResumesWithoutDuplicateRows` với 3 lô, ngắt giữa lô 2, mở lại và chạy hai lần. Kiểm đủ danh mục, nội dung và hàng tìm kiếm, không tạo bản trùng.
- [x] Thêm `TestLargeSearchCrossesChunkBoundary`. Dùng từ khóa và cụm từ cắt qua biên, ký tự UTF-8 nhiều byte, CRLF, dòng cuối không có newline và tệp vượt trần mỗi tài liệu. Kỳ vọng tìm đúng byte range từ oracle và mở đúng đoạn nguồn gốc.
- [x] Nối staging nguồn và FTS theo ngân sách lô. Ghi khóa lô duy nhất và từ chối ghi lại cùng khóa với digest khác. Tái sử dụng dữ liệu theo hash trong phạm vi worktree và policy. Cho phép một tệp hợp lệ đi qua nhiều lô và kiểm chứng dải byte bao phủ đủ. Với cụm từ qua biên, đưa đủ ứng viên vào bước xác minh trên byte nguồn và loại trùng theo đường dẫn/dải byte. Giữ cụm từ/offset đúng với chế độ tìm kiếm được công bố.
- [x] Khi thiếu tài nguyên có thể phục hồi, giữ lô đã commit và báo lý do cùng tiến độ. Khi revision, policy, cấu hình hoặc phiên bản schema không còn khớp, yêu cầu job mới hoặc xử lý khôi phục đã định nghĩa.
- [x] Đặt hai test trong `internal/store/sqlite/index/large_revision_stage_test.go` và chạy `go test -count=1 -v ./internal/store/sqlite/index -run '^TestLarge(BatchResumesWithoutDuplicateRows|SearchCrossesChunkBoundary)$'`. Chạy thêm `go test ./internal/store/sqlite/index ./internal/compose` và một fixture có **tổng nguồn vượt 1 MiB** với giới hạn lô thấp hơn tổng nguồn. Dùng một tệp hợp lệ vượt trần tài liệu FTS hiện tại để đo đường lưu và mở lại theo đoạn.

**Qua bước khi** — Tất cả lô hoàn tất, toàn bộ byte của fixture được đối chiếu, thử ngắt rồi tiếp tục cho cùng tập hàng và kết quả như một lần chạy liền mạch.

**Kết quả XL02** — `PASS` ở kho staging SQLite WAL. Một giao dịch ghi range nguồn, FTS, biên nhận và vị trí tiếp tục. Đã kiểm lỗi giữa lô, rollback, mở lại, replay giống và replay khác. Luồng kiểm chính sách khớp chế độ toàn tệp ở các ca UTF-8, CRLF và chỉ báo nội dung cắt qua biên. Ca nguồn đơn vượt 8 MiB tìm chính xác cụm từ vắt qua hai đoạn và phần cuối không có newline.

**Kiểm trên bản sao Vittrade** — Mở lại sau lô 12, nộp lại lô đó và hoàn thành 4.182 mục. Kho có 4.093 nguồn được phép, 83 mục nhị phân và 6 mục chính sách nội dung. Có 3.618/3.624 Dart được lưu khớp hash. Tìm `void main() {` trong `flutter_app/lib/main.dart` trả offset 607 như oracle. Kho thử nằm trong thư mục tạm của test. Chưa trỏ con trỏ công bố của Maps vào kho đó.

**Bằng chứng** — `xl02-receipt.json`, `xl02-policy-red.log`, `xl02-policy-green.log`, `xl02-stage-red.log`, `xl02-search-red.log`, `xl02-stage-search-green.log`, `xl02-stage-vittrade.log` và `xl02-go-test.log` trong thư mục XL00-c0e00f28. `go test -count=1 ./...`, vet hai package thay đổi và `spec_check` đều đạt.

## XL03 — Công bố nguyên tử, phục hồi và dọn dữ liệu dẫn xuất

**Nơi làm việc** — [publish provider](../../../internal/store/sqlite/index/publish_provider.go), [ảnh kho Windows](../../../internal/store/sqlite/profile_index_snapshot_windows.go), [owner ghi Windows](../../../internal/store/sqlite/profile_index_windows.go), [kiểm phục hồi Windows](../../../tests/integration/platform_index_recovery_windows_test.go).

**Đầu ra cho XL04** — Một generation công bố tham chiếu đầy đủ catalog, source và search cùng revision. Job đang staging đọc được tiến độ qua giao tiếp quản trị đã duyệt. Người đọc thường chỉ dùng generation đã công bố.

- [x] Thêm `TestLargePublicationCrashBoundaries` ở điểm trước commit lô, sau commit lô, trước đổi con trỏ active và sau đổi con trỏ active. Sau khi mở lại, xác nhận người đọc thấy toàn bộ generation cũ hoặc mới, và việc retry cho kết quả nhất quán.
- [x] Thêm `TestLargeResumeRechecksPolicy` cho đổi policy, thu hồi quyền, job thứ hai cùng worktree, reader đang mở và job trên worktree khác. Đối chiếu cả dữ liệu đã ghi lẫn dữ liệu trả về.
- [x] Thêm `TestLargeReadStaysWithinPageBudget`. Dùng hai kho khác dung lượng và một request đọc page/đoạn nguồn giống nhau. Đếm bytes từ reader thử và kiểm không chạm dữ liệu ngoài trang hoặc chunk đã xác minh. Kiểm file nguồn lớn hơn trần trả lời, file bị thay sau niêm phong, đổi head và thu hồi quyền khi reader đang mở. Đính kèm phép đo RSS/native và số byte ngoài metadata cần đọc vào receipt. XL04 chỉ bắt đầu khi đường đọc theo trang đã chạy thật qua owner.
- [x] Dùng cơ chế lease/owner. Xác minh coverage, số mục, danh tính và digest bằng truy vấn theo trang hoặc luồng tuần tự trước publish. Đổi con trỏ duy nhất qua cửa đã xác thực, so active head dự kiến để job cũ không ghi đè job mới. Truy vấn phải đọc được generation trước đó khi hết đĩa hoặc hủy. Có lỗi tại điểm không rõ commit thì đối soát trước khi thử lại.
- [x] Kiểm migration, kho cũ, backup/restore và GC. GC giữ mọi blob hoặc phân vùng còn được generation đã giữ lại tham chiếu. Kiểm crash bằng profile riêng với dữ liệu bỏ được, dùng quota hiệu lực để mô phỏng thiếu chỗ.
- [x] Đặt các ca owner trong `tests/integration/platform_large_revision_windows_test.go`. Chạy trên Windows với material của XL00, dùng `go test -count=1 -v ./tests/integration -run '^TestLarge(PublicationCrashBoundaries|ResumeRechecksPolicy|ReadStaysWithinPageBudget)$'` và kiểm test không skip. Chạy thêm `go test ./internal/store/sqlite/... ./tests/integration`. Ghi biên nhận Linux/WSL2 riêng khi có.

**Qua bước khi** — Hoàn tất ma trận crash và retry, hết đĩa, concurrent reader/writer, thu hồi quyền và rollback. Chuỗi kiểm chứng bảo toàn source, catalog và records. Generation đang xây không lộ qua truy vấn thường. Phải có đường đọc theo page/range qua owner Windows với phép đo cận trên.

**Kiểm tra ban đầu XL03 · 25/11/2026**. Kho staging đã tính manifest theo thứ tự, duyệt từng mục và từ chối danh mục chưa hoàn tất hoặc thiếu mục. Trên bản sao Vittrade, manifest khớp bảng đối chiếu dựng từ dữ liệu Git và kết quả phân loại nguồn. Có 4.182 mục, 4.093 nguồn được phép, 36.497.998 byte nguồn và digest `c7fc900be2ed0a24145d39d9b0e265f6b91e627c9e6fff710ed1a30830c75da5`.

- **Đọc theo đoạn** — Trình đọc Windows giữ handle NTFS chặn ghi và thay tên. Khi niêm phong, tạo cây SHA-256 một lượt. Khi mở kho và truy vấn, VFS chỉ xác thực khối 64 KiB được yêu cầu bằng các nhánh bằng chứng 4 KiB, rồi SQLite mới nhận dữ liệu. Với hai kho 380.928 và 13.381.632 byte, cùng đoạn mẫu đọc qua handle lần lượt 131.072 + 8.192 byte và 262.144 + 32.768 byte, mỗi ca chạm một chunk nguồn. Ca sửa khối nguồn, sửa khối bằng chứng, sai hash công bố và thu hồi quyền đều bị từ chối. Đây là byte đọc qua handle, chưa đo I/O vật lý và RAM đỉnh. [Giao diện VFS SQLite](https://www.sqlite.org/vfs.html)
- **Đổi con trỏ** — Ca Windows kết thúc tiến trình trước đổi tên giữ con trỏ cũ và thử lại thành công. Kết thúc ngay sau đổi tên thấy con trỏ mới. Ca đổi quyền ngay trước rename và ca dùng con trỏ dự kiến đã cũ đều giữ trạng thái cũ. Test chạy trên thư mục ACL của fixture và dùng callback quyền thử nghiệm.
- **Bằng chứng** — `xl03-partial-receipt.json` ghi số đo và SHA-256 log. `xl03-native-primitives.log`, `xl03-manifest-green.log`, `xl03-go-test-current.log`, `xl03-vet-current.log`, `xl03-spec-check.log` và `xl03-windows-fixture.log` nằm trong thư mục XL00-c0e00f28. Bộ fixture Windows đóng gói của định dạng hiện hành chạy ca phục hồi và đạt sau 51,97 giây.

**Nghiệm thu owner Windows XL03 · 25/11/2026** — `PASS`. Owner ghi giữ khóa writer của worktree và lease chia sẻ của catalog. Bản ghi dựng và niêm phong xác thực installation, worktree, profile, revision, policy/epoch, binding, incarnation và cấu hình ignore. Đường đọc giữ lease và handle của generation đã chọn, xác thực từng khối SQLite, bỏ qua ảnh index định dạng cũ.

- **Phục hồi** — Kết thúc tiến trình trước/sau ghi lô và trước/sau đổi con trỏ trong fixture owner Windows. Thử lại khôi phục đúng checkpoint hoặc dùng lại generation đã publish. Quota trang SQLite trả `SQLITE_FULL` khi ghi, thế hệ cũ vẫn đọc được và retry thành công khi nới quota. Đây là phép thử quota thật của SQLite trên NTFS.
- **Quyền và đồng thời** — Writer thứ hai cùng worktree bị khóa, writer ở worktree khác vẫn công bố. Reader đang mở vẫn đọc đúng bản đã ghim trong lúc đổi active. Đổi policy thực qua catalog chặn bản cũ và dựng job mới, phạm vi thứ hai tiếp tục đọc được.
- **Đọc theo trang và RAM** — Hai kho lần lượt 1.581.056 và 39.497.728 byte. Cùng đoạn nguồn, reader giữ cận đo lần lượt 589.824 + 36.864 và 851.968 + 106.496 byte cho dữ liệu SQLite và cây chứng minh. RSS đỉnh của tiến trình reader là 38.043.648 và 38.440.960 byte. Số đo RAM chưa gồm tiến trình con, I/O chỉ tính hai handle của SQLite và proof. Ca nguồn đổi sau niêm phong bị từ chối. [API đo bộ nhớ Windows](https://learn.microsoft.com/en-us/windows/win32/api/psapi/nf-psapi-getprocessmemoryinfo)
- **Backup, restore và GC** — Backup định dạng hiện hành bảo toàn index và records. Restore xoay incarnation và khiến kho revision dẫn xuất hết hiệu lực, rồi dựng lại đúng revision qua owner. GC hỗ trợ báo cáo, lưu biên nhận thu hồi trước khi xóa job đã hết hiệu lực và kiểm retry. Các job còn có thể đọc hoặc resume được giữ lại. Khôi phục cache dẫn xuất bằng việc dựng lại trên nguồn đã ghim.
- **Bằng chứng** — `xl03-owner-receipt.json` ghi SHA-256 log. Năm ca owner chạy thật trong `xl03-owner-acceptance.log`, tổng 23,625 giây. `go test -count=1 ./...`, vet và kiểm đặc tả đạt. Fixture đóng gói cũ kèm đủ ca khôi phục đạt sau 67,57 giây trong `xl03-owner-legacy.log`. Linux/WSL2 `NOT_RUN`.

## XL04 — Tra cứu đúng revision qua giao tiếp thật và nghiệm thu Vittrade

**Nơi làm việc** — [CLI query](../../../internal/cli/query.go), [đọc nguồn đã publish](../../../internal/store/sqlite/index/read_published.go), [Explorer](../../../internal/compose/explorer.go), [fixture giao tiếp](../../../tests/acceptance/README.md).

- [x] Nối opt-in `index --revision` qua CLI bình thường. Thêm `TestIndexRevisionCommand` trong `internal/cli/index_revision_test.go` kiểm cờ hợp lệ/sai, mã thoát, job lặp lại, bộ đếm hơn 100.000 và các lệnh cũ. Chạy `go test -count=1 -v ./internal/cli -run '^TestIndexRevisionCommand$'`. Kiểm report số mục còn lại là chưa biết khi inventory chưa hoàn tất. Số tệp đã xử lý và độ phủ văn bản/ngữ nghĩa theo hợp đồng trên.
- [x] Thêm `TestLargeQueryUsesPublishedRevision` trong `tests/integration/platform_large_revision_windows_test.go`. Kiểm CLI/MCP/Explorer mở cùng source range, hash và revision. Kiểm cursor qua nhiều trang với nhiều kết quả cùng tên/cùng đường dẫn, cursor cũ sau đổi generation, cursor hết hạn, policy đổi và câu hỏi vượt ngân sách trả về. Chạy `go test -count=1 -v ./tests/integration -run '^TestLargeQueryUsesPublishedRevision$'` trên Windows với fixture đóng gói của XL00.
- [x] Chạy Vittrade ở commit đã ghim. Dùng bộ chuẩn độc lập đối chiếu 4.182 đường dẫn, 3.624 tệp Dart và 26.193.162 byte Dart. Ghi lý do nếu policy chặn tệp nào. Mục tiêu 100% của bài thử yêu cầu toàn bộ Dart trong commit được phép, đã đọc và kiểm hash.
- [x] Dùng probe CLI với body `{"mode":"text","query":"maps_xl_marker","limit":20}` qua `query locate --input-json -` và truy vấn MCP tương đương. Đặt marker biết trước trong fixture dùng một file nhiều trang và trong ít nhất hai file khác nhau. Đối chiếu số trang, đường dẫn, revision, hash, offset và thứ tự. Sau đó xác minh trên mã thường, mã Dart sinh tự động đã commit, nguồn sâu trong cây thư mục, nguồn cuối tệp, tên Unicode và cả tệp đã loại. [Locate request v1](../../../internal/model/requests.go#L20) Đọc trực tiếp từ CLI/MCP qua `status` và `locate` rồi mở kết quả trong Explorer dùng index thật. Các màn hình graph báo đúng khi scope chỉ có văn bản. Nếu thiếu môi trường Explorer, ghi bước chưa đủ bằng chứng cùng đầu vào cần bổ sung.
- [x] Chạy `go test ./internal/cli ./internal/mcp ./internal/compose`, rồi lưu log ca đóng gói và bảng kết quả Git đối chiếu.

**Qua bước khi** — Vittrade có generation publish được và truy vấn thực thành công. Báo số tệp/byte/hash và từng lý do thiếu. Chỉ đạt mục tiêu đủ mã Dart khi 3.624/3.624 tệp đúng hash, 0 tệp Dart hợp lệ bị bỏ qua, truy vấn đúng nguồn.

**Nghiệm thu XL04 · 25/11/2026** — `PASS` trên Windows cho đường đọc và công bố văn bản trong phạm vi policy đã duyệt. Mục tiêu tuyệt đối 3.624/3.624 Dart vẫn `NOT_MET_POLICY_EXCLUSIONS`.

- **CLI và nguồn Git** — `index --revision` nối owner Windows đã xác thực. Runner Git for Windows phải được policy ghim SHA-256. Git chạy trong AppContainer với object view riêng, không nạp cấu hình, hook hoặc alternates của nguồn. Kiểm SHA-1 của commit trước khi duyệt cây và xác minh SHA-1/SHA-256 khi nhận blob. Ca repo phụ thuộc alternates, quota object view, commit sai, executable thiếu pin và hardlink đến executable đều đã kiểm. SHA-1 ngắn bị từ chối với mã 2, yêu cầu thiếu Git đã duyệt hoặc commit lỗi trả mã 3.
- **Vittrade** — CLI công bố revision `1814ac67548595121026d86cb02d2d61cdb005af` và chạy lại dùng cùng generation. Oracle độc lập khớp 4.182 mục, 4.093 tệp văn bản, 36.497.998 byte và 0 sai khác trong tập được phép. Dart đạt 3.618 tệp với 26.127.343 byte đã đối chiếu trong tổng 3.624 tệp và 26.193.162 byte. Có 6 tệp bị policy chặn và 83 tệp nhị phân. Kiểm thử dùng bản sao XL00.
- **Đọc sản phẩm** — CLI và MCP trả cùng revision, đường dẫn, hash và range `[607,620)`. Explorer đóng gói mở đúng đoạn này qua HTTP, từ chối dải vượt ngân sách và trả gap ngữ nghĩa cho graph. Cursor qua nhiều trang hoạt động cả khi đổi tiến trình, hết hiệu lực sau khi active chuyển sang commit cha. TTL của codec đã được kiểm trong bộ Go. Case thứ tự và kết quả lặp giữa các file/chunk dùng fixture Unicode. Tìm kiếm chính xác có budget và cursor, phép đo hiệu năng toàn kho thuộc XL06.
- **Bằng chứng** — `xl04-product-receipt.json` ghi hash log và giới hạn. Ca `TestLargeQueryUsesPublishedRevision` đạt sau 20,32 giây. `xl04-windows-regression.log` gồm hồi quy owner và đường legacy, chạy 91,809 giây. `go test -count=1 ./...`, `go vet ./...`, `spec_check`, bản Explorer nhúng và 12 ca hợp đồng Explorer đều đạt. Giao diện Explorer được kiểm qua route HTTP đã đóng gói.

## XL05 — Cập nhật tăng dần và giữ độ mới của dữ liệu

**Nơi làm việc** — [invalidation](../../../internal/indexer/invalidation.go), [partition plan](../../../internal/indexer/partition.go), [Watch Windows](../../../internal/compose/native_index_windows.go), [S27](../../../Maps-Context-Engine-4D_SPEC.md#L4037).

- [x] Thêm `TestLargeIncrementalMatchesRebuild`. Mỗi trạng thái thêm/sửa/xóa/đổi tên, đổi revision, thay profile hoặc policy đều so với kết quả cold rebuild trên state độc lập. Kiểm bỏ sót sự kiện Watch bằng fixture.
- [x] So đường dẫn và OID blob trong Git tree của revision đích với danh mục của commit cha đã ghim, dùng hash SHA-256 đã xác minh để giữ lại dữ liệu không đổi. Xử lý đổi tên như bỏ đường dẫn cũ và thêm đường dẫn mới, cho tái sử dụng byte vừa xác minh. So lại danh mục đích từ oracle độc lập, gồm file bị xóa và thay chính sách. Thay cấu hình ảnh hưởng kết quả hoặc thay policy phải làm mất hiệu lực hàng tái sử dụng chịu ảnh hưởng. Nếu không chứng minh được revision cha hoặc đầu vào liên quan, quay về dựng từ revision đích đầy đủ bằng đường XL02.
- [x] Với dữ liệu working tree, kiểm giao diện đọc nguồn theo snapshot và giao diện kiểm độ mới trước edit riêng. Kiểm watcher bị mất sự kiện, branch đổi, object thiếu. Báo đúng trạng thái khi chưa xác minh live.
- [x] Đo số tệp và byte được đọc lại, thời gian, RAM, dung lượng đỉnh, số công việc được tái sử dụng. No-op trong cùng binding giữ generation và không tạo hay ghi lại nội dung/FTS. Ca sửa một tệp kiểm lượng ghi nội dung và FTS chỉ thuộc phần thay đổi hoặc bắt buộc xác minh lại, có counter tách metadata Git, payload và overhead. Kết quả được đối chiếu toàn bộ với rebuild sạch.
- [x] Đặt `TestLargeIncrementalMatchesRebuild` cùng fixture AppContainer trong `tests/integration/platform_large_revision_windows_test.go`. Chạy `go test -count=1 -v ./tests/integration -run '^TestLargeIncrementalMatchesRebuild$'` trên Windows. Chạy tiếp `go test ./internal/indexer ./internal/compose ./internal/store/sqlite/index`. Lưu cả đối chiếu cold rebuild và log qua binary native.

**Qua bước khi** — Danh mục, hash, truy vấn và các trạng thái đúng bằng cold rebuild. Có bằng chứng ca no-op và sửa một tệp tránh ghi lại toàn bộ repo trong phạm vi thử. Cập nhật khi thay đổi rộng báo rõ công việc phải làm lại.

**Kết quả XL05** — PASS Windows native/NTFS trong `xl05-incremental-receipt.json`. Hai bản thử đều dẫn xuất từ bản sao Vittrade. So 4.182 mục, mọi hash, kết quả tìm chính xác và byte đọc mẫu giữa cập nhật và rebuild sạch. Ca thêm/xóa/đổi tên ghi 39 byte mới, bỏ đường dẫn cũ và dùng lại byte của tệp đổi tên. Đổi chính sách làm generation cũ hết quyền và dữ liệu mới khớp rebuild độc lập. Chuyển ngược revision dùng dựng sạch, thiếu commit giữ generation đang phục vụ. Watch working tree trên Windows kiểm lại nguồn mỗi lượt polling và đã công bố sửa đổi mà không cần tín hiệu từ hệ thống tệp. Giao diện kiểm working tree của snapshot commit trả `unknown`.

Biên nhận XL05 giữ SHA-256 và log của binary đã đo. Thư mục binary XL05 được dùng lại khi chuẩn bị pilot XL06. Để tái lập XL05, dựng từ commit `3cb7cd0` rồi chạy các lệnh trong biên nhận.

| Ca | Byte nguồn ghi | Hàng FTS mới | Lượt mở blob Git | Byte blob đưa vào bộ quét | Thời gian CLI |
|---|---:|---:|---:|---:|---:|
| Sửa một tệp | 54 | 1 | 91 | 2.935.529 | 3,75 giây |
| Dựng sạch | 36.494.795 | 4.075 | 8.275 | 75.925.011 | 3,71 giây |
| No-op | 0 | 0 | 0 | 0 | 188 ms |

Cập nhật dùng lại 4.092 tệp. Bản sao Git tạm vẫn là 220.621.134 byte ở cả ca sửa và dựng sạch. Danh mục stream 597.193 byte. Mẫu 200 ms ghi RAM cây tiến trình đỉnh 179.265.536 byte khi sửa, 196.726.784 byte khi dựng sạch. WAL đỉnh tương ứng 4.309.552 và 8.862.152 byte. Số I/O là mức tối thiểu quan sát được. Chênh lệch thời gian giữa hai lần chạy đơn lẻ còn chịu ảnh hưởng của cache hệ điều hành. Draft định dạng trước XL05 tiếp tục dựa vào SHA-256 của lô cũ. Tệp cũ thiếu OID được đọc và xác minh lại khi cần.

## XL06 — Đo 1 GB, trên một triệu dòng và 10 GB

**Nơi làm việc** — [harness fixture](../../../tools/bench/scale_fixture.py), [đo quy mô](../../../tools/bench/README.md), [quy tắc ổ đĩa](../../AI_RULES_STORAGE_SUPPLEMENT.md).

- [x] Mở rộng harness với fixture có seed tái lập, phân bố kích thước tệp và nội dung đa dạng, có oracle danh mục, hash và từ khóa. Dùng một tải **trên 1.000.000 dòng vật lý**, một tải **ít nhất 1.000.000.000 byte** và một tải **ít nhất 10.000.000.000 byte**. Dữ liệu phải được Git commit thực và có nội dung văn bản đa dạng. Ghi kích cỡ đã giải nén, byte vật lý và byte nguồn duy nhất để giải thích ảnh hưởng của dedup và nén.
- [x] Chạy pilot 1 GB rồi tính budget trên mỗi ổ trước mốc 10 GB. Tách đĩa đang dùng khỏi phần phát sinh đỉnh. Với từng volume, lượng cần có thêm gồm nguồn mới, index đang xây, WAL/scratch, bản phục hồi phát sinh và log, cộng phần job khác đã giữ và dung lượng dự phòng. Preflight đọc được dung lượng và đủ các phần này mới chạy tải nặng. Ghi rõ cold trên store mới, trạng thái cache hệ điều hành, warm, no-op, sửa một tệp, concurrent query, branch switch và pause/resume.
- [x] Đo theo từng pha inventory, hash, ghi nguồn/FTS, publish/checkpoint, truy vấn. Lấy ít nhất 30 lượt truy vấn warm đại diện trên mỗi cấu hình đo p95. Ghi p50/p95, số thành công trên tổng lần gọi và các lỗi/timeout/hủy. Báo latency theo nhóm trạng thái và giữ phép đo cold riêng. Ghi peak RSS cả cây tiến trình, I/O đọc/ghi, WAL/ảnh phục hồi đỉnh và dung lượng trên từng volume. Ghim chính sách cache, mức đồng thời và khoảng lấy mẫu tài nguyên trong receipt.
- [x] So kết quả với mục tiêu XL00. Chỉ ra nút thắt có bằng chứng và ước tính ngân sách cho 30 GB và 100 GB dựa trên số đo, tách phần tăng theo byte và theo số tệp.

**Qua bước khi** — Đạt kiểm đủ nội dung ở các mốc, hoặc ghi nguyên nhân và đặt `BLOCKED` khi chưa thể vượt. Có đủ chứng cứ để quyết định một kho hay tách vật lý.

**Kết quả chạy thử harness trước pilot** — `xl06-preview-receipt.json` xác nhận Windows đã công bố 68.497.998 byte nguồn tại 4.219 mục, gồm 32.000.000 byte tạo từ seed `250611` trên một clone của bản sao Vittrade. Tất cả mục và hash thuộc scope khớp oracle. Xây store mới 5,62 giây, RSS cây tiến trình đỉnh 314.269.696 byte, WAL đỉnh 13.933.872 byte. No-op 182 ms, giữ generation. Ca dò từ khóa hoàn thành 30/30 nhưng p95 **9,55 giây** qua 17 trang mỗi truy vấn, vượt mục tiêu 2 giây. Đây là ca thử harness, nhỏ hơn các mốc nghiệm thu 1 GB và 10 GB.

**Pilot 1 GB** — `xl06-pilot-1gb-receipt.json` xác nhận 1.036.497.998 byte nguồn trong 5.290 mục trên Windows/NTFS, gồm 1.000.000.000 byte sinh ở 1.108 tệp với 4.310.151 dòng vật lý. Khác biệt oracle ở revision gốc và revision sửa một tệp đều bằng 0. Nạp store mới mất 58,92 giây với cache hệ điều hành giữ nguyên, RSS cây tiến trình đỉnh 448.602.112 byte và WAL đỉnh 14.844.392 byte. Tạm dừng sau 96 đường dẫn, truy vấn đọc đúng generation trước, rồi CLI tiếp tục đúng job trong 4,78 giây. No-op 193 ms và chuyển về revision cha đã có kho 210 ms. Truy vấn đạt 30/30, p50 11,08 giây và p95 14,01 giây qua 17–23 trang. Số I/O kernel quan sát được là 13,11 GB đọc và 8,84 GB ghi, có thể gồm I/O qua cache.

**Ngân sách lượt 10 GB** — Pilot dùng thêm tối đa 4.707.762.176 byte trên volume `C:` từ lúc bắt đầu tạo fixture đến thời điểm đỉnh của lượt index lạnh, gồm cả nguồn, object Git, ảnh SQLite, WAL và scratch. Ước tính thận trọng cho tải x10 lấy 47,1 GB, cộng khoảng 25 GB cho dung lượng tương đương một ảnh khôi phục và làm tròn ngân sách việc chạy lên 90 GB. Giữ thêm 20 GiB dự phòng trên ổ. Go cache, thư mục tạm, fixture, bộ cài và log cùng volume NTFS. Trước lượt 10 GB còn 728.339.382.272 byte. Lượt thử dừng nếu dung lượng vượt ngân sách hoặc chạm dự phòng. Ước tính ở 30/100 GB cần dựa trên kết quả đo tiếp theo.

**Lượt 10 GB** — Log `xl06-scale-10gb.log` đã xác minh 10.036.497.998 byte nguồn, 15.158 tệp văn bản trong 15.247 mục, ở cùng một revision. Tệp sinh riêng có 43.090.069 dòng vật lý. Nạp lạnh 12 phút 51 giây, lượng dùng thêm trên volume ở đỉnh khoảng 39,50 GB từ đầu lượt, riêng trạng thái Maps đỉnh 25,50 GB và WAL đỉnh khoảng 16,39 MB. RSS toàn cây tiến trình đạt 2.967.162.880 byte, vượt mục tiêu 2 GiB. Git đã sao vào scratch 2.902.576.932 byte object. Tạm dừng, đọc generation cũ, tiếp tục và so oracle của revision chỉnh sửa đều đã qua. Cập nhật sau khi dừng mất 26,59 giây kể từ lúc chạy tiếp. CLI trả 30/30 truy vấn đúng, p50 32,66 giây, p95 59,64 giây, qua 17–77 trang. Nút thắt đã đo là độ trễ dò toàn bộ nguồn và RSS khi đọc pack lớn. Ca ngân sách 900 GB bị từ chối trước khi tạo fixture. Tác động của giới hạn ánh xạ pack và đường tìm kiếm mới thuộc XL07.

**Ước tính từ hai mốc** — Với phân bố nguồn của fixture, nội suy tuyến tính theo dung lượng tăng thêm khoảng 3,87 byte trên ổ cho mỗi byte nguồn và khoảng 79 giây nạp lạnh trên mỗi GB tăng thêm. Dự báo ngoài vùng đã đo là khoảng 117 GB đĩa đỉnh và 39 phút nạp ở 30 GB, khoảng 388 GB và 132 phút nạp ở 100 GB. Nếu cần giữ thêm ảnh có kích thước tương đương kho đã niêm phong thì cộng khoảng 67 GB và 224 GB tương ứng, rồi cộng phần dự phòng. Riêng ca sửa cùng một tệp ở hai mốc cho thấy phần state giữ lại chênh trung bình khoảng 496 byte mỗi đường dẫn tăng thêm. Đó là ước lượng phụ thuộc tập dữ liệu và phép đo, cần định lượng riêng bằng tải trên 100.000 tệp. Tỷ lệ nén, RAM, đọc/ghi và chi phí khôi phục cần đo lại ở 30 GB trước khi dùng dự báo để chạy 100 GB.

## XL07 — Quyết định phân vùng vật lý dựa trên số đo

**Nơi làm việc** — [S27 về partition](../../../Maps-Context-Engine-4D_SPEC.md#L4061), [snapshot kho Windows](../../../internal/store/sqlite/profile_index_snapshot_windows.go), [kế hoạch partition](../../../internal/indexer/partition.go).

- [x] Ghi lựa chọn và bằng chứng. Giữ một kho vật lý nếu XL06 cho thấy đáp ứng được ngân sách dự báo, khả năng phục hồi và mục tiêu truy vấn. Tách kho nếu sao ảnh/WAL, tranh chấp ghi, đĩa đỉnh hay thời gian phục hồi là nút thắt đã đo được. Dùng module hoặc nhóm module làm đơn vị ổn định, cho chia phần lớn hơn theo quy tắc tái lập.
- [x] Nếu tách, dùng catalog hiện có để công bố danh sách phân vùng đã xác thực theo một revision, kèm version và digest. Xác định nơi sở hữu manifest, source blob, liên kết xuyên phân vùng và GC. Ghi chi phí migration và cách quay lại kho cũ.
- [x] Nếu tách, thêm `TestLargeQueryPinsPartitionSet` trong `tests/integration/platform_large_revision_windows_test.go`. Kiểm thiếu/hỏng một phân vùng, query xuyên phân vùng, thứ tự và cursor, chuyển active khi đang đọc, GC và dừng ngay trước/sau commit catalog. Kết quả đầy đủ phải đi qua mọi phân vùng thuộc phạm vi, hoặc báo phần còn thiếu. Chạy `go test -count=1 -v ./tests/integration -run '^TestLargeQueryPinsPartitionSet$'` với fixture native của XL00.
- [x] Chạy lại cùng fixture XL06 trên cách đã chọn. So correctness trước, rồi đo truy vấn rộng, update, đĩa đỉnh và thời gian phục hồi. Với nhiều phân vùng, không trộn điểm xếp hạng cục bộ thành điểm toàn cục. Dùng thứ tự và cursor chung đã định nghĩa ở XL04. Ghi phép thử chỉ áp dụng khi tách kho là `NOT_RUN` cùng lý do nếu giữ một kho.

**Qua bước khi** — Có quyết định được chứng minh bằng số đo. Đường chọn qua oracle, khôi phục và kiểm hồi quy. Máy chuyên dụng hoặc dịch vụ từ xa chỉ trở thành một quyết định riêng khi tải thực vượt khả năng cấu hình máy cục bộ.

**Thay đổi đang kiểm ở XL07** — Tái dùng FTS5 hiện có để lọc các tệp có thể khớp khi chuỗi tìm tự chứng minh tiền tố token. Kiểm lại kết quả trên byte và hash gốc, giữ thứ tự đường dẫn và cursor. Nếu không suy ra token chắc chắn hoặc có quá nhiều ứng viên từ kho lịch sử, dùng đường đọc phân trang đầy đủ. Trong revision tăng dần, ánh xạ lại tệp nguồn đã mượn theo membership của revision đang phục vụ. Ca qua biên chunk, phân biệt hoa/thường, nhiều tài liệu FTS của một tệp và tệp sau đổi tên đã qua test Go. CLI/MCP/Explorer HTTP giữ kết quả đúng trên Vittrade. Đang đo lại hai mốc trước khi quyết định kho vật lý. [SQLite FTS5](https://sqlite.org/fts5.html#fts5_prefix_queries)

**Ngân sách RAM đã đo lại** — Giới hạn cửa sổ ánh xạ object pack trong tiến trình Git được Maps tạo ở 32 MiB, tổng phần pack được Git ánh xạ đồng thời ở 128 MiB mỗi tiến trình. Các giới hạn này áp dụng cho cửa sổ đọc, độc lập với dung lượng repo. Lượt 10 GB riêng dùng đúng revision và oracle của XL06. RSS đỉnh giảm từ 2.967.162.880 xuống 462.745.600 byte. Nạp lạnh từ 771,13 thành 771,36 giây. Đọc cây Git 54 ms, xác minh nguồn 383,62 giây, giao dịch SQLite gồm đọc lại và FTS 376,97 giây. Lượt này chỉ đo nạp và oracle. Xem `xl07-10gb-memory-receipt.json`. [Git config](https://git-scm.com/docs/git-config#Documentation/git-config.txt-corepackedGitLimit)

**Đo truy vấn FTS5 ở 1 GB** — `xl07-1gb-fts-receipt.json` ghi 30/30 truy vấn đúng trong một trang. p50 508 ms và p95 1,04 giây, giảm từ p95 14,01 giây trên cùng fixture. Ba lượt kiểm ở revision vừa sửa đều đúng, độ trễ lớn nhất 514 ms. Nạp lạnh lượt này 79,65 giây và chạy tiếp sửa một tệp 5,95 giây. Mốc 10 GB đang chạy để định lượng các từ khóa phổ biến và các khoản tăng thêm theo quy mô.

**Đọc ứng viên FTS5 bằng metadata nhỏ** — Kho mới giữ ánh xạ document ID đến tệp trong cùng giao dịch ghi FTS, tránh mở bản ghi văn bản FTS khi lấy danh sách ứng viên. Stage và kho cũ dùng phép chiếu FTS trước đây. Lượt 1 GB đạt 30/30, một trang mỗi truy vấn, p95 531 ms theo `xl07-1gb-compact-fts-receipt.json`. Lượt này chồng thời gian với lượt dựng 10 GB trên cùng volume nhưng ở state riêng. Test native Vittrade và test mở lại schema cũ đã qua. Lượt 10 GB dùng phép chiếu FTS cũ đạt 30/30 trong một trang và p50 524 ms, nhưng p95 7,44 giây vì ba truy vấn từ khóa chung mất 7,17–7,54 giây. Lượt đó chồng với phiên chuẩn bị/ghi state riêng. Log `xl07-scale-10gb.log` giữ số liệu. Lượt 10 GB dùng ánh xạ document ID đạt 30/30 trong một trang, p50 551 ms và p95 716 ms. Ba truy vấn ở revision vừa chỉnh sửa đúng, độ trễ lớn nhất 819 ms.

**Quyết định XL07** — Giữ một kho vật lý SQLite và công bố nguyên tử theo revision cho chuỗi thử tiếp theo. Lượt 10 GB cuối cùng đối chiếu 0 sai khác với oracle, đạt p95 716 ms và RAM đỉnh 337.121.280 byte. Số đo WAL chỉ khoảng 16,39 MB, tìm kiếm đã đạt mục tiêu với metadata nhỏ, và phục hồi lô chạy lại đúng job trong khi generation cũ vẫn đọc được. Hai ca dành riêng cho kho phân vùng là `NOT_RUN_SINGLE_STORE`. Lượt ghi lạnh 14 phút 47 giây chồng một phần với lần đo khác. Dùng số đo ổ độc lập của XL06 để dự báo dung lượng.

Cập nhật sau khi dừng ở lượt cuối mất 35,93 giây, vượt mục tiêu 30 giây. Ca trước chạy lại mất 26,59 giây. Tốc độ cập nhật còn phụ thuộc kích thước bản sao pack Git và số đường dẫn cần xác minh. Các từ khóa không có tiền tố token chắc chắn hoặc gặp quá nhiều ứng viên lịch sử vẫn dùng đọc phân trang. Hai giới hạn này được theo dõi trong XL08. [Biên nhận XL07](#bảng-theo-dõi)

## XL08 — Đo 30 GB và nghiệm thu văn bản ở 100 GB

**Nơi làm việc** — Tiếp tục harness XL06 và đường native đã chọn ở XL07.

- [x] Qua mốc **30.036.497.998 byte**. Kiểm quota, ngắt, phục hồi và truy vấn lúc nạp trên scope thử. Dùng số đĩa đỉnh đo thật để chốt preflight 100 GB.
- [x] Công bố **100.036.497.998 byte văn bản** trên tải theo byte. Tải nhiều tệp nhỏ độc lập có **104.193 tệp văn bản** trên 62.123.598 byte và 1.565 nhóm đường dẫn sinh. Các nhóm đường dẫn là phạm vi oracle văn bản. Package Dart phân giải thực ở XL09.
- [x] Đối chiếu toàn bộ đường dẫn, số byte và SHA-256 được phép của cả ba revision. Kiểm lượng tệp loại, danh mục và đổi namespace. CLI, MCP và Explorer HTTP đọc đúng đầu, giữa và cuối nhóm fixture.
- [x] Qua các ca sửa một tệp, đổi toàn bộ namespace, no-op, chuyển về revision cha, đọc đồng thời, dừng và tiếp tục. Đo từng pha, đĩa/RAM/WAL, p95 và số lỗi. Ảnh khôi phục tương đương được tính để dự phòng dung lượng. Restore thực tế kiểm ở scope rollback XL10.
- [x] Ghi Windows 11 Pro build 26300, NTFS NVMe, Go 1.27.4, Git 2.56.0.windows.2, số tệp và nhóm đường dẫn, byte nguồn sinh, kích thước pack và giới hạn phép thử. Resume lần nữa ở 30 GB và fixture nhỏ. Lượt Linux/WSL2 quy mô này `NOT_RUN`.

**Qua bước khi** — Đạt tất cả các điều kiện trong bảng dưới. Được ghi `PASS` cho workload synthetic 100 GB nếu input thực sự đạt 100 GB và đủ oracle. Khả năng trên repo người dùng 100 GB cần một ca tương ứng. Nếu chỉ hoàn thành mốc thấp hơn, ghi mốc đã kiểm và lý do dừng.

| Điều kiện của XL08 | Yêu cầu chứng minh |
|---|---|
| Dữ liệu | Tối thiểu 100.000.000.000 byte văn bản được publish ở cùng revision. Tập đủ điều kiện được xác định trước bằng oracle độc lập. Số mục thiếu, trùng, thừa, lỗi chưa giải quyết hay sai hash đều bằng 0 trong tập đó. Tổng byte và tệp đã công bố khớp tổng byte và tệp oracle trong phạm vi. Báo ngoại lệ ngoài tập với lý do. |
| Truy vấn | Kết quả CLI/MCP/Explorer giữ đúng generation, đường dẫn và byte range. Có từ khóa kiểm ở đầu, giữa và cuối scope. Ca nhiều tệp publish thành công và reporter ghi đúng số tệp vượt 100.000. |
| Hoạt động thường ngày | Có số đo copy/đọc/ghi khi no-op và sửa một tệp, truy vấn đồng thời, thay đổi phạm vi rộng, đổi revision và dừng/tiếp tục. Đối chiếu kết quả cập nhật với oracle. So số đo với mục tiêu XL00 và ghi chênh lệch. |
| Dự báo tài nguyên | Có số đo peak toàn cây tiến trình, WAL/scratch, dung lượng đỉnh và thời gian theo pha. Mô phỏng thiếu đĩa bằng quota trên state thử và có bản ghi job tiếp tục khi bổ sung dung lượng. |
| Quyết định công bố | So mục tiêu đo đã ghi tại XL00 với số thực trước khi ghi trạng thái. Nếu đúng nội dung nhưng độ trễ/tài nguyên chưa đạt, ghi riêng số đúng và nguyên nhân điều kiện vận hành chưa đạt. |

**Chuẩn bị XL08** — Phát sinh byte trực tiếp vào commit Git trong clone thử của bản sao Vittrade, giữ pack thay cho thêm một cây working tree lớn. Ngoại lệ duy nhất là tệp kiểm sửa được ghi vào clone vẫn thuộc scope test. Ca thử 64 MB đã dùng quota SQLite 128 KiB, bị từ chối trước lô đầu, không có head đã công bố. Sau khi tăng ngân sách cùng job, đã dừng sau lô đã ghi, tiếp tục và khớp oracle. Trên fixture đó, CLI/MCP/Explorer HTTP đọc đúng các dải byte đầu, giữa và cuối. Ca chuyển toàn bộ namespace nguồn sinh giữ đúng membership, nội dung, hash và truy vấn. Log `xl08-stream-recovery-smoke.log` và `xl08-surfaces-wide-smoke.log`.

**Tải độc lập nhiều tệp nhỏ** — 100.100 tệp Dart sinh 256 byte/tệp, 1.565 nhóm đường dẫn, độ sâu bốn thành phần. Kho công bố **104.193 tệp văn bản**, **104.282 mục** và **62.123.598 byte** tính cả bản sao Vittrade. Mọi đường dẫn, kích thước và hash thuộc scope đều khớp oracle. Phiên đầu dùng 37,05 giây nạp lạnh, 94,69 giây chạy lại sửa một tệp. Tăng SQLite pager cache giữ nguyên kiểm Merkle, giảm I/O kernel đọc quan sát từ 140,13 GB còn 1,61 GB và thời gian cập nhật còn 48,41 giây. Tra cứu và xác minh theo nhóm, ghi membership theo lô, rồi tăng lô metadata mới từ 96 lên 256 mục. Lượt cuối tiếp tục đúng job trong 32,12 giây, kiểm lại 0 sai khác trước và sau sửa. Draft tạo trước tiếp tục giữ cấu hình lô 96. Mục tiêu 30 giây còn vượt 2,12 giây ở fixture nhiều tệp. Xem `xl08-many-files-receipt.json`. Log `xl08-many-files.log`, `xl08-many-files-cache32.log`, `xl08-many-files-set-lookup.log`. Nhóm đường dẫn tổng hợp dùng cho kiểm membership, độ phủ phân giải package Dart thuộc XL09.

**Preflight 30 GB** — Volume `C:` còn 728.106.213.376 byte, dành ngân sách tăng thêm 220 GB và dự phòng 20 GiB. Dùng dự báo XL06 có chỗ cho phần nguồn phát sinh, kho, WAL, scratch và dung lượng khôi phục dự kiến. Fixture dùng pack tạo theo luồng, dự kiến giảm lượng đĩa so với phép đo có working tree đầy đủ. Fixture có 33.195 tệp sinh, 519 nhóm đường dẫn, 129.273.868 dòng vật lý, object Git đóng pack 8.265.665.714 byte. Thử thiếu quota SQLite trên đúng job đã chặn trước lô đầu. Tiếp tục với đủ dung lượng, dừng sau 269.729.697 byte đã staged rồi chạy lại cùng job. Ca 30 GB đã qua. Log `xl08-scale-30gb.log` và `xl08-30gb-receipt.json` giữ kết quả.

**Kết quả 30 GB** — 30.036.497.998 byte nguồn văn bản, 37.288 tệp nguồn và 37.377 mục khớp oracle trước và sau sửa. Chạy tiếp store lạnh 30 phút 37 giây với RSS đỉnh 464.494.592 byte và WAL đỉnh 19.409.352 byte. Số đĩa đỉnh toàn lượt gần 89,74 GB. Truy vấn đúng 30/30, p50 507 ms, p95 567 ms và một trang mỗi truy vấn. Cập nhật sau dừng 35,41 giây trên binary lô 96 mục. Lượt 100 GB dùng binary lô 256 mục đã qua oracle trên tải trên 100.000 tệp.

**Preflight 100 GB đạt** — Dựa trên đỉnh khi tạo store 30 GB, dự báo khoảng 299 GB đĩa tăng thêm. Dự trù phần tương đương một ảnh khôi phục 224,51 GB và cộng 20% biên dự báo, làm tròn ngân sách 629 GB và giữ riêng 20 GiB dự phòng. Ổ `C:` có trên 722 GB trống trước khi chạy. Lượt 100 GB dùng nguồn sinh thật, có seed và Git tree oracle. Logger ghi tiến độ tạo pack và lập chỉ mục từng phút. Xem `xl08-100gb-preflight.json` và `xl08-scale-100gb.log`.

**Fixture 100 GB** — Revision `c8552ef352211fafd5db3fa8f03ad563972a2993` từ bản sao Vittrade và seed `250611`. Sau 26 phút 39 giây, Git đã tạo và kiểm kê 110.648 tệp sinh, 1.729 nhóm đường dẫn, độ sâu bốn, 430.892.459 dòng vật lý và **100.000.000.000 byte nguồn sinh**. Pack và index của Git chiếm 27.036.945.092 byte. SHA-256 oracle sinh là `2a1ef41c5979e73d796756158d8b6c7c639eabd567b6e98f113d32966488233d`.

**Điểm chạy tiếp 100 GB** — Quota 131.072 byte từ chối trước lô đầu và giữ trạng thái chưa công bố. Sau khi tăng hạn mức, dừng ở 269.729.697 byte đã staged. Resume cold giữ job `70d55d58698875f62c892ce3d236bdd71ee1b554a8207d97f964440a22064c26`, đã staged 25.196.048.289 byte tại 32.017 mục được kiểm kê.

**Publication 100 GB** — Generation `c36aceff-f815-4287-bec8-03417a4b5824` công bố **100.036.497.998 byte văn bản** trên **114.741 tệp**. Oracle đối chiếu đủ 114.830 mục trong 9,33 giây, sai khác 0. Ngoại lệ gồm 83 mục nhị phân và 6 mục do chính sách nội dung. Chạy tiếp kho lạnh mất **2 giờ 3 phút 15 giây**, trung bình 13,53 MB/s trên tổng byte đã công bố, gồm khoảng bốn phút niêm phong. RAM đỉnh 530.018.304 byte và WAL đỉnh 27.311.512 byte. Toàn lượt gồm phát sinh fixture, hồi quy và dọn dữ liệu cùng scope thử mất 2 giờ 36 phút 57 giây. Đĩa tăng đỉnh đo từ lúc preflight qua các lệnh thử khoảng **264,76 GB**, riêng đỉnh state trong lệnh đổi namespace 251.159.014.676 byte.

**Đọc và cập nhật 100 GB** — CLI đúng 30/30 truy vấn, đều một trang, p50 0,512 giây và p95 **0,903 giây**. Ba probe CLI/MCP/Explorer HTTP xác minh đúng revision, SHA-256 và dải byte `[3,20)`. No-op giữ generation, đọc 0 byte từ Git và mất 854 ms. Khi sửa và dừng ở lô 256 mục, reader vẫn thấy generation cũ. Lượt chạy tiếp mất **113,39 giây**, gồm khoảng 59 giây trước inventory và Git shadow 27.036.880.249 byte. Chỉ đọc 3.461.757 byte blob ở lượt chạy tiếp. Chuyển về commit cũ khôi phục đúng generation. Di chuyển 110.648 tệp sinh sang namespace khác mất 115,06 giây, đọc 2.935.421 byte blob, đúng toàn bộ oracle và đúng 3/3 truy vấn tiếp theo.

**Quyết định XL08** — `PASS_SYNTHETIC_TEXT_WINDOWS` trong `xl08-100gb-receipt.json`. Qua mốc nguồn, hash, truy vấn, RSS và thời gian nạp lạnh. `SMALL_EDIT_TARGET_MISSED` ghi riêng mức vượt 30 giây. Giữ một SQLite cho workload đã đo. Kết quả p95 thuộc ba loại truy vấn đã thử trên cache OS đã làm ấm. Từ khóa phổ biến với tập ứng viên lớn hoặc truy vấn cần fallback có thể đọc nhiều hơn. Số RAM/đĩa/thời gian ở 100 GB thuộc binary lô 256 của `8039b1e`. Hồi quy sau rà soát chạy riêng trên binary bàn giao và fixture native nhỏ hơn. Kết quả trên repo người dùng 100 GB, trên Linux/WSL2 hoặc về ngữ nghĩa Dart ở 100 GB cần biên nhận độc lập.

Lệnh tái lập chạy trong worktree Maps trên Windows với thư mục fixture đã
đóng gói `mce4d.exe` và `state-profile.exe`. Chọn bản sao Git XL00 đã có
`source-oracle.ndjson` cùng cấp với thư mục `repo`. Chọn dung lượng từ
phép đo của volume đang dùng. Các giá trị dưới là lượt đã ghi log.

```powershell
$env:MCE4D_XL04_CLI_COPY = '<absolute-xl00-directory>\repo'
$env:MCE4D_XL04_GIT = '<absolute-approved-git-exe>'
$env:MCE4D_WIN_PACKAGE_FIXTURE = '<absolute-package-directory>'
$env:MCE4D_XL06_DECIMAL_BYTES = '100000000000'
$env:MCE4D_XL06_VOLUME_BUDGET = '629000000000'
$env:MCE4D_XL08_WINDOW = '6h'
go test -timeout 6h30m -count=1 -v ./tests/integration -run '^TestWindowsLargeRevisionScale$'
```

## XL09 — Nghiệm thu ngữ nghĩa Dart theo phạm vi đã phân tích

**Nơi làm việc** — [provider protocol](../../../internal/model/provider_stream.go), [mẫu provider TS/JS](../../../packages/ts-provider/provider.go), [plan phụ thuộc](../../../internal/indexer/partition.go).

- [x] Ghim Dart SDK 3.13.2, analyzer 10.2.0, digest dữ liệu SDK và executable AOT. Profile tạo package config trong bộ đọc ảo. Tệp Vittrade được đọc từ object Git của commit đã ghim rồi đối chiếu với byte trong generation. Phụ thuộc ngoài capture và đầu vào sinh bị thiếu có gap.
- [x] Oracle fixture đối chiếu phạm vi byte UTF-8, định nghĩa, tham chiếu, import, export, part, conditional import, tên trùng, alias và quan hệ qua hai package.
- [x] Tích hợp Windows owner với luồng ProviderStart, ProviderBatch, ProviderDone và bước seal SQLite hiện có. Dùng toàn bộ nhóm package đã chọn làm đơn vị phân tích. Lượt không đổi dùng lại facts khi snapshot, profile, policy digest và epoch khớp. Khi SDK, cấu hình, nguồn hoặc dependency trong nhóm đổi, phân tích lại nhóm có liên quan.
- [x] Đổi/xóa chữ ký dùng chung, đổi dependency và kiểm vòng import. Mọi package, symbol, relation, diagnostic của lượt cập nhật khớp dựng sạch. Kiểm Vittrade riêng trên đúng hai tệp package đã chọn.
- [x] `dart pub get --offline`, `dart analyze`, `dart test/resolve_fixture.dart`, `go test -p=2 -count=1 ./internal/model ./internal/indexer ./internal/compose ./internal/store/sqlite/index ./packages/dart-provider` và `go test -timeout 8m -count=1 -v ./tests/integration -run '^TestWindowsPackagedDartSemantics$'` đều đạt. Xem `xl09-dart-receipt.json`.

**Qua bước khi** — Đạt oracle phân giải ký hiệu và cập nhật đối chiếu cold rebuild trên phạm vi Dart đã công bố. Tuyên bố hỗ trợ ngữ nghĩa ở 100 GB cần một lượt đo ngữ nghĩa ở quy mô đó riêng.

**Kết quả XL09** — `PASS_SCOPED_WINDOWS` tại `7b6a56a`. Lượt native hết 14,52 giây. Hai tệp package `vittrade_lints` ở commit Vittrade đã ghim có 2.368 byte khớp toàn bộ, 17 ký hiệu, 18 quan hệ và 20 chẩn đoán. Dependency bên ngoài có gap. Fixture hai package với bảy tệp kiểm đủ ca trên. Trong lượt cập nhật, 17 ký hiệu và 14 quan hệ cùng mọi facts còn lại khớp dựng sạch. Lượt không đổi giữ generation khi tạm cất worker đã duyệt. Dựng đầy đủ khi thiếu worker bị từ chối. Phạm vi chạy là profile Dart theo capture working tree đã niêm phong, tối đa 16 MiB nguồn mỗi nhóm, lấy byte commit cho Vittrade ở clone thử. Lệnh `--revision` tiếp tục công bố văn bản. Dart toàn bộ Flutter, ngữ nghĩa ở 100 GB và Dart trên Linux/WSL2 chưa được đo.

## XL10 — Bàn giao, vận hành và khả năng quay lại

**Nơi làm việc** — [tài liệu state profile](../../../tools/state_profile/README.md), [vận hành kho](../../STORE_MAINTENANCE.md), [đặc tả](../../../Maps-Context-Engine-4D_SPEC.md).

- [x] Ghi hướng dẫn Windows nhận commit, theo dõi, chạy tiếp, cấp thêm dung lượng và đối chiếu kết quả. Ví dụ CLI cho index, status, locate, backup, restore và GC đã chạy bằng fixture bản đóng gói.
- [x] Thử nâng cấp và rollback trên hai bản sao. Restore báo bận khi writer còn giữ lease. Đã thử restore sau dừng và sau công bố, dựng lại cache đúng byte, giữ identity và epoch records trong quá trình dựng lại.
- [x] Đối chiếu bằng chứng theo từng scope. `go test -p=2 -count=1 ./...`, `go vet -p=2 ./...`, `go run ./tools/spec_check`, 10 ca Windows native và ca tải 100,50 MB sau rà soát đều đạt. Tách ca cần fixture opt-in trong Go suite và chạy nghiệm thu native riêng. Linux/WSL2, giao diện trình duyệt Explorer, power-loss vật lý và ngữ nghĩa Dart toàn Flutter thuộc phạm vi `NOT_RUN`.
- [x] Chốt số đo 100 GB và phạm vi Dart riêng. Cập nhật S27, S28, S43, tài liệu state profile và vận hành kho. Bàn giao trên nhánh Maps riêng với log, digest và commit từng phép đo.

**Qua bước khi** — Người khác có thể tái lập kết quả từ receipt và hướng dẫn. Kết quả phát hành chỉ bao gồm những khả năng và quy mô có bằng chứng.

**Rollback và dựng lại cache** — Binary mới đọc generation XL04. Restore bị chặn khi writer đang giữ lease. Restore qua CLI thành công sau khi dừng và sau khi công bố. Dựng lại đúng SHA-256, giữ identity và epoch records trong bước dựng cache. Binary XL04 từ chối head có `parent_binding`. Scope rollback độc lập giữ generation cũ. Bản mới trả `REVISION_INDEX_ACTIVE` cho index working tree và Watch trên profile đang phục vụ commit. GC theo job digest đã kiểm report-only, yêu cầu xác nhận khi apply và giữ job đang được tham chiếu. [Vận hành kho](../../STORE_MAINTENANCE.md#kho-văn-bản-theo-commit-trên-windows) · [Hướng dẫn profile](../../../tools/state_profile/README.md#windows-revision-indexing)

**Rà soát và hồi quy cuối** — Rà soát khác ngữ cảnh phát hiện bốn vấn đề cần sửa. Bản `ccb5d51` từ chối publish khi thiếu blob hoặc chỉ có LFS pointer, xác minh lại metadata Git rồi bỏ qua blob đã staged đủ, chạy tiếp phần tệp dang dở theo offset, từ chối draft đã mất head kỳ vọng và báo phục hồi khi artifact của head active biến mất. Có marker owner cho phép chủ động chọn lại revision từng active. Kho cha chỉ được mở cho đường tái sử dụng khi commit là Git parent. 10/10 ca native chạy trong 105,39 giây. Ca 100,50 MB, 4.254 mục sau sửa khớp oracle và qua quota, resume, đổi namespace cùng các probe CLI/MCP/Explorer HTTP. Lượt native này kiểm bộ sửa cuối. Số đo 100 GB nằm trong biên nhận của binary đo trước bộ sửa. Xem `xl10-handover-receipt.json`.

**Giới hạn bàn giao** — Tổng nguồn đi qua nhiều lô. Ngân sách kho/scratch, đĩa trống, deadline và hạn mức từng tệp quyết định điều kiện chạy. Hạn mức từng tệp được kiểm trước bước phân loại nội dung. Mode Git và OID trước admission được đối chiếu trong oracle Git, còn manifest SQLite của phép đo đối chiếu đường dẫn, số byte, SHA-256 và nguyên nhân loại. Tên chỉ khác hoa thường bị cản ở lớp kho Windows. Truy vấn dày hoặc thiếu tiền tố FTS có thể đọc nhiều hơn các mẫu p95. Dùng biên nhận 100 GB để dự toán cho fixture tương tự và đo riêng repo thực.

## Ma trận chống bỏ sót

| Yêu cầu | Bước kiểm | Bằng chứng cần có |
|---|---|---|
| Bỏ trần tổng repo, giữ tài nguyên theo lô | XL01, XL02, XL06, XL08 | Vượt trần cũ qua nhiều lô, số tệp/byte xử lý thực, đo RAM và đĩa |
| Đầy đủ nguyên byte, kể cả Dart và tệp lớn | XL01, XL02, XL04, XL08 | Toàn bộ danh mục/hash khớp, đoạn qua biên, lý do loại công khai theo quyền |
| Dừng/chạy tiếp, thu hồi policy, chống trùng | XL02, XL03, XL08 | Các điểm crash, resume, quota, kiểm source và dữ liệu truy vấn |
| Tính đúng qua CLI/MCP/Explorer | XL03, XL04, XL07, XL08 | Reader trên đĩa có ngân sách, source refs đúng revision/hash, thứ tự, cursor, truy vấn khi cập nhật |
| Sửa nhỏ chỉ xử lý phần liên quan | XL05, XL06, XL08 | So rebuild, byte/tệp đọc lại và lượng dữ liệu ghi |
| Phân tích Dart đúng phạm vi | XL09 | Oracle package và liên package, clean rebuild, coverage/gaps |
| Tương thích, bảo toàn repo gốc, khôi phục và vận hành | XL03, XL04, XL10 | Source/catalog/records, migration, rollback, release notes và tái lập |

## Nhật ký tiến độ

| Ngày | Mã | Trạng thái | Kết quả và bằng chứng | Bước tiếp theo |
|---|---|---|---|---|
| 25/11/2026 | XL00 | TODO | Đã lập tracker. Biên nhận lịch sử ở mục Baseline. | Đo lại baseline trên môi trường cô lập. |
| 25/11/2026 | Kế hoạch 1.1 | Đã rà soát | Bổ sung ranh giới CLI, kho, nguồn Git, chính sách trước lưu, giao tiếp đọc, tiêu chí 100 GB và lệnh bắt đầu. | Chạy XL00 theo thứ tự trong file. |
| 25/11/2026 | Kế hoạch 1.2 | Đã rà soát | Chốt mốc bàn giao, cách giữ schema v1, pilot đọc theo trang trên Windows, xử lý sự cố và bộ đếm tăng dần. | Chạy XL00, giữ kết quả của fixture nhỏ riêng với nghiệm thu bản mới. |
| 25/11/2026 | XL00 | DOING | Mở worktree Maps riêng trên "codex/maps-large-repo". Ghim bản thử Vittrade từ bản sao cũ ở "1814ac67". | Đo baseline Windows và đối chiếu Git. |
| 25/11/2026 | XL00 | DONE | Tái lập Vittrade trên bản sao. Kết quả và biên nhận ở mục XL00. | XL01. |
| 25/11/2026 | XL01 | DOING | Bắt đầu kiểm kê và đọc byte theo commit. | Viết test tái hiện thiếu đường đọc revision. |
| 25/11/2026 | XL01 | DONE | Kiểm kê khớp 4.182 mục. Dart 3.618 đúng hash, 6 bị chính sách nội dung chặn. | XL02. |
| 25/11/2026 | XL02 | DOING | Bắt đầu kiểm nguồn theo luồng trước khi ghi lô. | Test trước khi nối staging SQLite. |
| 25/11/2026 | XL02 | DONE | Staging đã kiểm trên bản sao Vittrade. 4.182 mục, tiếp tục ở lô 12, offset mẫu 607. | XL03. |
| 25/11/2026 | XL03 | DOING | Manifest Vittrade khớp oracle. Đã kiểm đọc theo block, thu hồi quyền trước đổi tên và kết thúc tiến trình hai phía của lần đổi con trỏ. | Nối owner Windows và kiểm chuỗi phục hồi. |
| 25/11/2026 | XL03 | DONE | Năm ca owner Windows đạt, gồm crash/retry, quota, đổi policy, cận đọc và backup/restore/GC. | XL04. |
| 25/11/2026 | XL04 | DOING | Đã kiểm parser, luồng Git có giới hạn và công bố bản sao Vittrade qua fixture owner. | Nối runner Git và CLI/MCP/Explorer. |
| 25/11/2026 | XL04 | DONE | CLI Git công bố bản sao, đối chiếu đủ 4.182 mục và đọc thống nhất ở CLI/MCP/Explorer HTTP. | XL05. |
| 25/11/2026 | XL05 | DOING | Bắt đầu kiểm sai khác giữa hai revision và lượng ghi khi chỉ sửa một tệp. | Tích hợp tái sử dụng nguồn và so cold rebuild. |
| 25/11/2026 | XL05 | DONE | Native hai bản sao khớp rebuild ở 4.182 mục. No-op giữ generation và không đọc Git. | xl05-incremental-receipt.json |
| 25/11/2026 | XL06 | DOING | Bắt đầu chuẩn bị nguồn sinh có seed và oracle cho pilot 1 GB. | Đo theo volume và so lại danh mục. |
| 25/11/2026 | XL06 | DOING | Chạy thử harness qua oracle. 30/30 truy vấn đúng, p95 9,55 giây ở 68,5 MB. | Pilot 1 GB cần đo đầy đủ và xác nhận nút thắt. |
| 25/11/2026 | XL06 | DOING | Pilot qua oracle trên 1,036 GB và 4,31 triệu dòng vật lý. Dừng, đọc đồng thời và tiếp tục đúng job. | Thu nốt 30 truy vấn và lập ngân sách cho 10 GB. |
| 25/11/2026 | XL06 | DOING | Pilot 1 GB hoàn thành 30/30 truy vấn, p95 14,01 giây. Preflight cho lượt 10 GB đạt. | `xl06-pilot-1gb-receipt.json`, `xl06-scale-10gb.log` |
| 25/11/2026 | XL06 | DONE | 1 GB và 10 GB khớp oracle. 10 GB đạt 30/30 truy vấn, vượt mục tiêu p95 và RAM. | `xl06-10gb-receipt.json` |
| 25/11/2026 | XL07 | DOING | Kiểm kích thước cửa sổ Git và đường đọc FTS trước khi quyết định kho vật lý. | So lại đúng dữ liệu, thời gian và RAM sau thay đổi. |
| 25/11/2026 | XL07 | DOING | Đo riêng 10 GB sau khi giới hạn ánh xạ Git, RSS còn khoảng 441 MiB và oracle khớp. | `xl07-10gb-memory-receipt.json`. Đang đo FTS5 đầy đủ. |
| 25/11/2026 | XL07 | DOING | FTS5 ở 1 GB có 30/30 đúng, p95 1,04 giây. Đang chạy kiểm 10 GB. | `xl07-1gb-fts-receipt.json` |
| 25/11/2026 | XL07 | DOING | Lượt 10 GB lọc FTS qua oracle, p95 7,44 giây do từ khóa phổ biến. | So với biến thể ánh xạ document ID. |
| 25/11/2026 | XL07 | DONE | Giữ một SQLite. 10 GB khớp oracle, p95 0,716 giây, RAM đỉnh 337 MB. | `xl07-layout-receipt.json` |
| 25/11/2026 | XL08 | DOING | Bắt đầu preflight cho 30 GB, tải nhiều tệp và quy trình ngắt thử. | Chốt số đo 30 GB trước khi quyết định budget 100 GB. |
| 25/11/2026 | XL08 | DOING | Qua ca 104.193 tệp văn bản và thử quota, resume, CLI/MCP/Explorer trên tải nhỏ. | Lượt 30 GB đang chạy. 100 GB chờ số đĩa đỉnh. |
| 25/11/2026 | XL08 | DOING | Lượt nhiều tệp khớp oracle và cập nhật sau resume 32,12 giây. 30 GB đang chạy lại từ điểm dừng. | `xl08-many-files-receipt.json`, `xl08-scale-30gb.log` |
| 25/11/2026 | XL08 | DOING | 30 GB qua quota, resume, oracle và 30/30 truy vấn. Lượt 100 GB đã vượt preflight và đang tạo pack. | `xl08-30gb-receipt.json`, `xl08-100gb-preflight.json` |
| 25/11/2026 | XL09 | DOING | Lượt 100 GB đã khởi chạy. Chuẩn bị bộ phân tích Dart độc lập vì phụ thuộc XL05 đã đạt. | Ghim SDK/analyzer và kiểm luồng native. |
| 25/11/2026 | XL09 | DONE | Hai package trong fixture khớp dựng sạch khi đổi dependency. Hai tệp Vittrade khớp byte Git, có 17 ký hiệu và 18 quan hệ. | `xl09-dart-receipt.json` |
| 25/11/2026 | XL10 | TODO | Diễn tập sẵn rollback và cache rebuild bằng hai binary. Năm ca native đạt, chờ số đo XL08 trước khi chốt. | `xl10-recovery-receipt.json` |
| 25/11/2026 | XL08 | DOING | Git tạo fixture 100 GB và xác minh cây với 110.648 tệp sinh. | Chờ quota, resume và xác minh toàn kho. |
| 25/11/2026 | XL08 | DOING | Quota từ chối trước lô đầu. Đã dừng và chạy tiếp đúng job, staged hơn 25 GB. | `xl08-scale-100gb.log` |
| 25/11/2026 | XL08 | DOING | Cùng job đã staged 50.174.081.953 byte trên 59.565 tệp nguồn. | Chờ niêm phong và oracle của toàn revision. |
| 25/11/2026 | XL08 | DOING | Revision 100 GB đã công bố và đối chiếu 114.830 mục, sai khác 0. | Tiếp tục các ca cập nhật và đọc. |
| 25/11/2026 | XL08 | DONE | Qua toàn bộ lượt 100 GB. 30/30 truy vấn đúng, p95 0,903 giây. Đổi namespace khớp oracle. Cập nhật sau dừng vượt mục tiêu 30 giây. | `xl08-100gb-receipt.json` |
| 25/11/2026 | XL10 | DOING | Rà soát toàn nhánh phát hiện mất proof có thể fallback, draft cũ có thể đổi head và resume đọc lại tệp đã ghi. Source thiếu hoặc LFS phải từ chối trước publish. | Sửa và chạy hồi quy sau rà soát. |
| 25/11/2026 | XL10 | DONE | Bốn vấn đề từ rà soát đã qua hồi quy. 10 ca native và lượt 100,50 MB đạt. Đặc tả và vận hành đã đối chiếu biên nhận 100 GB, Dart và rollback. | `xl10-handover-receipt.json` |
