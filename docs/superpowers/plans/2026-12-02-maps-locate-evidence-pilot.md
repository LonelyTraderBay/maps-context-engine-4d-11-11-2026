# Maps Locate Evidence Pilot Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal** — Cho `mce4d_locate` trả quan hệ tĩnh có nguồn kiểm chứng và đo tác dụng trên một bài sửa Explorer Watch của Maps.

**Architecture** — Mở rộng hợp đồng theo tùy chọn. Tái dùng tìm kiếm, index công bố, số dòng nguồn và ngân sách phản hồi của Maps. Dựng binary đối chứng và ứng viên riêng, cung cấp cho chúng cùng dữ liệu từ commit đích cố định. Chấm bản sửa Watch trên các bản sao cô lập.

**Tech Stack** — Go 1.27.4, SQLite, Go MCP SDK qua stdio, JSON Schema, TypeScript/React, Playwright, Python 3.10+ và Codex CLI.

**Spec** — [Thiết kế đã duyệt](../specs/2026-12-02-maps-locate-evidence-pilot-design.md), commit `e487fd0`.

## Ràng buộc chung

- Trước khi sửa mã, đọc `AGENTS.md`, nạp Karpathy Guidelines và dùng Graphify trên đúng checkout. Bắt đầu ở độ sâu 1–2 và khoảng 800 token. Đối chiếu bằng mã nguồn trước khi sửa. Áp dụng bước Graphify chung cho cả ba nhóm đo.
- Phạm vi là Windows native, index công bố thông thường và quan hệ tĩnh đã có cho Go và TypeScript/React. Provider, SQLite migrations, Dart/Vittrade, runtime trace và embeddings nằm ngoài phạm vi.
- Giữ sáu MCP tool, mặc định `mcp_dual`, hình dạng phản hồi cũ và đường `focus: "route"`. Bước thêm bằng chứng chỉ chạy theo yêu cầu `relation_focus`.
- Một cạnh đi kèm vị trí chính xác trong đoạn trích. Khớp worktree, profile, generation, path, byte range và content hash. Coverage chỉ mô tả phạm vi được phép đọc.
- Bài sửa Watch được tạo trong các bản sao thí nghiệm. Checkout thực hiện tính năng chứa thay đổi MCP, công cụ chấm và hướng dẫn đo.
- Khóa bản mã đích tại `d08c83c`. Chạy A–B–C, rồi C–B–A. Ưu tiên đúng, sau đó xét tổng token trên mỗi lượt đạt. Mốc thăm dò của C là tối đa 85% của A, đồng thời báo C/B.

## Trọng tâm review

| Tình huống | Mốc kiểm tra |
|---|---|
| Yêu cầu cũ hoặc gọi tính năng trên Windows revision | Task 1 giữ phản hồi cũ và kiểm `UNSUPPORTED_CAPABILITY` khi opt-in trên revision. |
| Nhiều ký hiệu trùng tên hoặc đoạn thân hàm Go thiếu ký hiệu đã index | Task 2 chỉ mở rộng từ đích đã phân giải chắc chắn và giữ dấu hiệu mơ hồ. |
| Cạnh có đầu mút hoặc vị trí chứng minh ngoài quyền đọc | Task 3 đối chiếu đầu ra công khai của đồ thị có và không có cạnh bị cấm, kể cả số đếm. |
| Cắt theo byte, ký tự UTF-8 hoặc source span vượt đoạn trích | Task 4 giữ nguyên cặp cạnh và bằng chứng, kiểm JSON thực nhận ở chế độ dual. |
| Watch đổi thế hệ trong lúc truy vấn hoặc người dùng vừa chọn ký hiệu khác | Task 5 kiểm nguồn mới và hành động mới nhất thắng. |

## Bản đồ tệp

| Phần | Tệp sở hữu |
|---|---|
| Hợp đồng, kiểm kiểu, revision | `contracts/mce4d.v1.schema.json`, `contracts/registry_test.go`, `internal/model/requests.go`, `internal/model/core_data.go`, `internal/model/locate_relation.go`, `internal/compose/native_revision_read_windows.go` |
| Tìm ký hiệu | `internal/search/search.go`, `internal/store/sqlite/index/search_question.go`, `internal/store/sqlite/index/search_read.go`, `internal/compose/core_locate_evidence.go`, `internal/compose/core_locate_go_question.go` |
| Đọc quan hệ đã được cấp quyền | `internal/store/sqlite/index/read_neighborhood.go`, `internal/store/sqlite/index/read_graph_test.go` |
| Dựng và gửi bằng chứng | `internal/compose/core_locate_relations.go`, `internal/compose/core_authority.go`, `internal/app/service_validation.go`, `internal/mcp/server.go` |
| Chấm Watch và đo | `tools/bench/locate_watch/README.md`, `tools/bench/locate_watch/watch_oracle.browser.mjs`, `tools/bench/locate_watch/report.py`, `tools/bench/locate_watch/test_report.py` |

---

### Task 1 — Hợp đồng yêu cầu và phản hồi

**Tệp.** Sửa các tệp thuộc hàng hợp đồng. Tạo `internal/model/locate_relation_test.go` và `internal/compose/native_revision_locate_windows_test.go`.

**Giao diện.** `LocateRequest.RelationFocus string` là `relation_focus,omitempty`. Chấp nhận `callers` và `dependencies` trong `mode: "evidence"` với `query` và `focus` vắng mặt. `match: "question"` hoặc tra tên chính xác dùng được với tùy chọn mới. `LocateData.Relations []LocateRelation` là `relations,omitempty`, tối đa bốn phần tử. `LocateRelation` gồm `From, To LocateRelationEndpoint`, `Kind, EvidenceKind string`, `Site SourceRef` và `ExcerptIndex int`. Tên JSON theo snake case. `LocateRelationEndpoint` có `Ref SymbolRef`, `QualifiedName string` và `SourceRef SourceRef` của khai báo.

- [ ] Viết `TestLocateRelationContract` với bảng sau. Dùng fixture `LocateData` cũ làm đối chứng và xác nhận marshal lời gọi cũ vắng `relation_focus` và `relations`.

  | Input | Assert |
  |---|---|
  | `{"mode":"evidence","query":"pollWorkspace","relation_focus":"callers"}` | decoder và schema nhận |
  | `dependencies` với `match: "question"` | decoder và schema nhận |
  | giá trị lạ, `null`, chuỗi rỗng, `mode: "symbol"` hoặc có `focus: "route"` | từ chối theo hợp đồng |
  | `excerpt_index` thiếu, âm, ngoài mảng, site khác path/hash/scope hoặc nằm ngoài range đoạn trích | từ chối |
  | endpoint phải là ký hiệu, loại cạnh ngoài tập `CALLS_DIRECT` / `CALLS_INTERFACE` / `REFERS_TO`, hoặc mức bằng chứng ngoài `syntax_exact` / `type_resolved` / `type_possible` | từ chối kiểu hoặc giá trị sai, nhận dữ liệu đúng |
- [ ] Viết `TestWindowsRevisionLocateRejectsRelationFocus`. Truyền yêu cầu opt-in và xác nhận `errors.Is(err, app.ErrCoreUnsupported)` trước khi mở dữ liệu revision. Chạy `go test ./internal/model ./contracts ./internal/compose -run 'TestLocateRelationContract|TestRegistryTransportBoundaries|TestWindowsRevisionLocateRejectsRelationFocus' -count=1`. Mong đợi đỏ ở case mới.
- [ ] Thêm kiểu và helper `decodeLocateRelationJSON(raw json.RawMessage, maxBytes int) (LocateRelation, error)` trong `locate_relation.go`. Dùng decoder `SymbolRef` và `SourceRef` hiện có. Sau khi giải mã cả `LocateData`, kiểm index và đảm bảo site nằm trọn trong đoạn trích, cùng path/hash/worktree/profile/generation. Đồng bộ `LocateRequest` và `LocateData` với schema đóng. Thêm nhánh trả `ErrCoreUnsupported` ở `windowsRevisionReads.Locate` trước xử lý cũ.
- [ ] Chạy lại lệnh đỏ. Chạy thêm `go test ./internal/model ./contracts ./internal/compose -count=1`. Mong đợi xanh, kể cả tests cũ.
- [ ] Commit một thay đổi `feat: define locate relation evidence contract`.

### Task 2 — Xác định đích có thể kiểm chứng

**Tệp.** `internal/search/search.go`, `internal/store/sqlite/index/search_question.go`, `internal/store/sqlite/index/search_read.go`, `internal/compose/core_locate_evidence.go` và `internal/compose/core_locate_go_question.go` cùng test tại hai package.

**Giao diện.** Thêm `QuestionPathHints bool` vào `search.Request`. Mở rộng `questionSymbolOrder(question string, pathHints bool) (predicate string, filterArgs []any, order string, orderArgs []any)`. `locateEvidence` giữ lối cũ khi thiếu `RelationFocus` và cung cấp `search.Result` có các `search.SymbolHit` đã phân giải cho Task 4. `resolveGoQuestionSymbol(ctx context.Context, request search.Request, section search.GoQuestionSection, file index.PublishedFile) (search.SymbolHit, bool, error)` là method của `*CoreBackend`.

- [ ] Viết `TestQuestionPathHintsFindsTitleAndKeepsFilter` với câu tiếng Việt có tên màn hình mang manh mối ở path, một decoy trùng từ và hai tệp trùng tên ký hiệu. Kiểm ứng viên có tên đầy đủ và đúng tệp lên trước, tie-break ổn định, `path` filter khóa đúng tệp và cờ tắt giữ hành vi cũ.
- [ ] Viết `TestLocateRelationRootsKeepAmbiguityAndRequirePublishedGoSymbol`. Tra tên trùng trả tối đa ba ứng viên, gắn `LOCATE_RELATION_AMBIGUOUS` khi còn nhiều khả năng và cho thu hẹp bằng tệp. Nguồn Go được xếp hạng chỉ tạo đích khi đoạn mã nằm trong một hàm hoặc phương thức và định danh khai báo của nó khớp duy nhất một ký hiệu đã index từ cùng nguồn hash/generation. Trường hợp không có hoặc có hai ký hiệu phù hợp giữ đoạn trích và ghi `LOCATE_RELATION_UNPROVEN`, không có bằng chứng quan hệ.
- [ ] Chạy `go test ./internal/search ./internal/store/sqlite/index ./internal/compose -run 'QuestionPathHints|LocateRelationRoots|RouteEvidence|VietnameseQuestion' -count=1`. Mong đợi đỏ ở case mới.
- [ ] Duy trì ưu tiên route literal. Ở nhánh mới, nhận manh mối tệp bằng term đủ đặc trưng hoặc tên màn hình có trong kết quả `QuestionTerms`. Giữ truy vấn tham số hóa, so tên chính xác trước manh mối đường dẫn và giới hạn tối đa ba ứng viên. Tìm tên đầy đủ bằng `search.Request.Qualified` khi tra theo tên đầy đủ. Xác định mơ hồ trên kết quả trước việc chọn cạnh. Với Go, giữ nguyên range xếp hạng, xác minh hàm hoặc phương thức trong AST chứa đoạn mã và dùng `Search` chế độ `position` tại byte đầu định danh khai báo. So tên, loại, range định danh, hash và generation. Trả nguyên kiểu đoạn trích cũ khi không phân giải được.
- [ ] Chạy lại lệnh đỏ rồi `go test ./internal/search ./internal/store/sqlite/index ./internal/compose -count=1`. Mong đợi xanh.
- [ ] Commit một thay đổi `feat: resolve locate relation anchors from indexed source`.

### Task 3 — Đọc lân cận một bước trong phạm vi đọc

**Tệp.** `internal/store/sqlite/index/read_neighborhood.go`, `internal/store/sqlite/index/read_graph_test.go`.

**Giao diện.** `NeighborhoodRequest.AuthorizedRelationsOnly bool` là tùy chọn nội bộ cho `ReadNeighborhood(ctx context.Context, r NeighborhoodRequest) (PublishedNeighborhood, error)`. Chỉ Task 4 bật với `Depth: 1`, hướng rõ, bốn cạnh công khai tối đa cho một đích.

- [ ] Viết `TestReadNeighborhoodAuthorizedRelationsOnlyDoesNotRevealDeniedEdges` với `publishedGraphFixture`. Thử cấm từng đầu mút và site. So các ký hiệu, cạnh, coverage và trạng thái giới hạn công khai với fixture vắng hẳn cạnh đó. Cạnh hợp lệ sau một cạnh bị từ chối vẫn xuất hiện. Thêm assert rằng nguồn hỏng và scope bị thu hồi trả lỗi qua đường hiện hành.
- [ ] Chạy `go test ./internal/store/sqlite/index -run 'TestReadNeighborhood' -count=1`. Mong đợi đỏ ở case mới.
- [ ] Tái dùng traversal/query, policy callback, kiểm hash và kiểm range hiện hành. Lọc cạnh theo quyền trên cả hai đầu và site trước khi đưa vào view, đếm hoặc cắt theo giới hạn công khai. Duy trì giới hạn công việc nội bộ của index. Biểu diễn độ đầy đủ chung là có giới hạn và chỉ báo chi tiết trần cạnh dựa trên dữ liệu đã được phép đọc. Lỗi integrity hoặc scope vẫn truyền qua đường hiện hành. Giữ nguyên cách đọc mặc định của Explorer.
- [ ] Chạy lại lệnh đỏ. Chạy thêm `go test ./internal/store/sqlite/index -count=1`. Mong đợi xanh.
- [ ] Commit một thay đổi `feat: project authorized locate relations`.

### Task 4 — Chọn, kiểm quyền và giao bằng chứng qua MCP

**Tệp.** Tạo `internal/compose/core_locate_relations.go` và `core_locate_relations_test.go` cùng thư mục. Sửa `core_locate_evidence.go`, `core_locate_go_question.go`, `core_authority.go`, `internal/app/service_validation.go`, `internal/app/service_test.go`, `internal/mcp/server.go` và `server_test.go` cùng thư mục.

**Giao diện.** `(*CoreBackend).locateRelations(ctx context.Context, request model.LocateRequest, response model.Response, scope ScopeObservation, base search.Request, roots []search.SymbolHit) ([][]byte, error)` nhận response ứng viên và trả block đã mã hóa. Giữ `encodeResponse(response)` và `ValidateDeliveredBytes` làm nguồn quyết định ngân sách. `callers` duyệt incoming `CALLS_DIRECT` / `CALLS_INTERFACE`. `dependencies` duyệt outgoing hai loại đó cùng `REFERS_TO`. Ưu tiên theo loại gọi, site và ID ổn định.

- [ ] Viết `TestLocateRelationEvidenceDirectionsAndBudget`. Khẳng định đúng hướng, chỉ có cạnh trong tập, call qua interface giữ loại nguồn, mỗi cạnh có đoạn trích bao trọn site. Với hai cạnh cùng site chỉ phát một đoạn trích. Với UTF-8 hoặc dòng dài, nguồn được cắt ở biên hợp lệ và cạnh thiếu bằng chứng bị loại. Với cap 4.096 byte, kiểm ngân sách hai block, ưu tiên đích và cạnh đầu còn đủ chỗ, mỗi `excerpt_index` hợp lệ và ghi `LOCATE_RELATION_LIMITED` khi phải bỏ bằng chứng được phép.
- [ ] Viết `TestCoreServiceRejectsForeignLocateRelationScope` cho endpoint/site thuộc thế hệ khác và `TestLocateRelationResponseRechecksEndpointPolicy` khi quyền mất sau đọc. Viết `TestSDKLocateRelationsDualCompatibility` để gọi qua stdio/SDK, xác nhận mô tả nhắc `match`/`relation_focus`, 6 tool, schema cũ hợp lệ, JSON text/structured cùng nội dung và request mới được parse đúng.
- [ ] Chạy `go test ./internal/compose ./internal/app ./internal/mcp ./contracts -run 'LocateRelation|SDKListsOnly|RawJSONRPCEmits' -count=1`. Mong đợi đỏ ở case mới.
- [ ] Gọi `locateRelations` từ nhánh opt-in của `locateEvidence` và đường Go có đích kiểm chứng. Dùng hướng và tập loại đã chốt, `AuthorizedRelationsOnly` và độ sâu một. Dùng `numberedSourceLines`, nhận tối đa bốn cạnh, tái dùng đoạn trích cùng span/hash và bỏ cả cạnh lẫn đoạn chỉ phục vụ nó khi cắt. Giữ `provider coverage` và thêm `LOCATE_RELATION_UNPROVEN` khi chưa có cạnh chứng minh trong phần đã duyệt. Đưa `source_ref` của cả hai đầu, site và đoạn trích qua kiểm tra ở compose lẫn app. Mô tả tool nêu cách thu hẹp bằng tệp/tên đầy đủ và cách mở rộng bằng `candidate.ref` qua `mce4d_context_pack` khi được hỗ trợ.
- [ ] Chạy lại lệnh đỏ, sau đó `go test ./internal/model ./contracts ./internal/search ./internal/store/sqlite/index ./internal/app ./internal/compose ./internal/mcp -count=1`. Mong đợi xanh. Chạy thêm `npm run test -w '@mce4d/explorer'` với dependency đã khóa để kiểm schema dùng chung.
- [ ] Commit một thay đổi `feat: return source-backed locate relations over MCP`.

### Task 5 — Tạo bài chấm Explorer Watch tách khỏi bản sao làm bài

**Tệp.** Tạo `tools/bench/locate_watch/watch_oracle.browser.mjs` và `tools/bench/locate_watch/README.md`. Dùng mẫu của `tests/acceptance/explorer_windows_watch.mjs`, `tests/acceptance/explorer_selection.test.mjs` và `tests/integration/platform_explorer_windows_test.go`.

**Giao diện.** Grader nhận binary Explorer/địa chỉ loopback/phiên từ fixture Windows hợp lệ, lưu `watch-cases.json` với từng ca và bằng chứng gồm scope/generation, định danh ký hiệu, trạng thái lựa chọn và hash nội dung. Bộ kiểm hiện có vẫn chạy riêng.

- [ ] Viết prompt chung bằng tiếng Việt mô tả hành vi trong spec. Đưa đúng mục tiêu, yêu cầu dẫn nguồn cho ba mốc và yêu cầu dùng kiểm thử hiện có. Để đường dẫn đáp án, từ khóa ký hiệu mồi và assertion cụ thể ngoài prompt và ngoài snapshot của các agent làm bài.
- [ ] Viết grader với asserts cho ký hiệu trong/ngoài **toàn bộ** tổng quan tự tải, ký hiệu trùng tên ở tệp khác, xóa thật, scope đổi/quyền đọc bị giới hạn và phản hồi cũ đến sau thao tác mới. Trường hợp không xác minh được phải đóng nguồn cũ và báo trạng thái khác xóa. Quan sát request và source hash để chắc nguồn của thế hệ mới. Chuẩn bị fixture có giới hạn tổng quan thực sự, kiểm điều kiện này trước khi chấm. Dùng lịch điều khiển request rõ ràng cho ca bất đồng bộ.
- [ ] Chạy grader trên `d08c83c`. Mong đợi tái hiện mất lựa chọn của ca ngoài tổng quan, vẫn qua tiền kiểm và các ca Watch cũ. Chạy một fixture dương của grader có đúng định danh và generation mới, cùng fixture âm dùng nguồn cũ. Mong đợi grader nhận fixture đúng và loại fixture sai.
- [ ] Chạy bộ Watch hiện có qua cửa sổ fixture Windows. Dùng bước Watch Windows trong [.github/workflows/ci.yml](../../../.github/workflows/ci.yml) khi có quyền chạy CI. `run_windows_restore_ci.ps1 -ExplorerWatchBrowser` chỉ dành cho GitHub-hosted Windows. Ở máy cục bộ, dùng profile Windows cô lập theo [hướng dẫn protected profile](../../../tools/state_profile/README.md) và chạy browser driver với bootstrap loopback hợp lệ. Ghi rõ phần nào chạy thật và phần nào mới thử bằng fixture. Đặt lệnh, cách đóng phiên và đầu ra vào README của thí điểm.
- [ ] Commit một thay đổi `test: add Maps Explorer Watch pilot grader`.

### Task 6 — Đo đối chứng thật và chấm điều kiện đạt

**Tệp.** Hoàn thiện `tools/bench/locate_watch/README.md`, tạo `report.py` và `test_report.py` cùng thư mục. Tái dùng định dạng `turn.completed.usage` đã thấy ở [S18](../../../tools/bench/s18_edit/runner.py#L272). Lưu log, patch và kết quả vào thư mục bị Git bỏ qua, hoặc vùng benchmark cô lập.

**Giao diện.** `summarize(runs: list[dict]) -> dict` nhận sáu biên nhận có group, pass/fail, cờ opt-in và có cạnh, usage theo lượt, số lượt tool và thời gian. CLI `python -B tools/bench/locate_watch/report.py --receipts <path>` đọc một JSON chứa sáu record, xuất JSON tóm tắt với `qualifies_correctness`, `relation_used_runs`, `tokens_per_accepted`, `ratio_C_A`, `ratio_C_B` và `meets_pilot_token_target`. Tỷ lệ thiếu số liệu là `null`.

- [ ] Viết `test_report_counts_failed_usage_and_refuses_missing_or_unused_relation`. Assert A có một lượt đạt với 90 token và một lượt trượt với 10 token nên chi phí mỗi lượt đạt là 100. C có hai lượt đạt, tổng 160 token nên chi phí là 80 và tỷ lệ C/A là 0,8. Thử đổi một lượt C thành fail, C có hai lượt đúng nhưng chỉ một lượt dùng quan hệ, mẫu thiếu usage, nhóm không có lượt đạt và mốc đúng 0,85. Xác nhận cache báo riêng, tổng không đếm cache thêm một lần.
- [ ] Chạy `python -B -m unittest discover -s tools/bench/locate_watch -p test_report.py`. Mong đợi đỏ. Implement `summarize`, CLI và assert đúng sáu record theo thứ tự đối chứng, giữ riêng cờ độ đúng và cờ dùng kết quả quan hệ. Chạy lại unittest và kiểm bằng biên nhận giả lập. Mong đợi xanh và có dấu rõ đây là dữ liệu giả.
- [ ] Dựng binary B từ `d08c83c` và C từ commit ứng viên vào thư mục cô lập. Chọn profile Windows đọc index công bố thường theo [hướng dẫn thiết lập](../../../tools/state_profile/README.md#L230). Tiền kiểm B/C qua MCP stdio thật cùng scope và nội dung index đích. C phải trả ít nhất một cạnh Watch có nguồn từ provider TypeScript, kiểm byte/hash từ snapshot và chạy ca kiểm Go ở profile phù hợp. Khi đường revision hoặc profile thiếu cạnh, ghi lỗi tiền kiểm và sửa cấu hình benchmark trước khi đo.
- [ ] Tạo sáu bản sao làm bài từ `d08c83c`. Đưa cùng `AGENTS.md` do người dùng đã đặt vào mỗi bản sao. Pin Graphify AST, model Codex, mức suy luận, cấu hình tool/quyền, phiên bản kiểm thử, prompt hash và binary. Dùng `codex exec --json --ephemeral` với profile MCP cô lập, chế độ cho sửa trong bản sao. Đặt prompt làm bài và bước Graphify chung giống nhau. Nhóm A có Graphify và `rg`. B/C có Graphify rồi gọi `mce4d_locate` phiên bản tương ứng trước fallback. Cho phép Graphify bổ sung cùng quy tắc, ghi mọi lượt. Đối chiếu log lời gọi với kết quả trả về để biết C thực sự nhận cạnh theo `relation_focus`. Nếu JSONL chỉ ghi tên tool, dùng lớp ghi nhận stdio cục bộ cho B/C để lưu ID lời gọi, `relation_focus`, số cạnh và số byte, giữ nguyên nội dung các khung MCP. Tiền kiểm trước để xác minh log ghép đúng request và response.
- [ ] Chạy A–B–C rồi C–B–A. Lưu patch, JSONL và biên nhận từng lượt. Sau mỗi lượt, chạy grader và regression trên bản sửa, lưu kết quả ba mốc truy vết và mọi lần làm lại. Tính usage từ mọi `turn.completed` của lượt, phân biệt các lần đọc/thử lại và hình thức tra cứu. Dùng report để công bố số lượt qua, trường hợp trượt, số lần tra cứu và đọc, byte phản hồi, token đầu vào/đầu ra/cache, tổng token trên lượt đạt, C/A và C/B. Chỉ xét mốc 85% khi cả hai lượt C đúng và có dùng bằng chứng quan hệ. Nếu môi trường thiếu fixture Windows thật, MCP thật hoặc usage, giữ kết quả ở trạng thái chưa xác minh tương ứng.
- [ ] Commit công cụ đo và cách tái lập `test: measure locate relation evidence on Maps Watch`. Giữ các patch làm bài và log trong đầu ra thí nghiệm. Báo giới hạn của một bài thử và hai lượt mỗi nhóm.

## Đối chiếu thiết kế

- Tương thích lời gọi cũ và revision đi qua Task 1 và Task 4.
- Tìm đúng đích, xếp hạng và xử lý mơ hồ đi qua Task 2.
- Phạm vi, cạnh, bằng chứng và hóa đơn byte hai bản đi qua Task 3 và Task 4.
- Ca Watch, chống hồi quy, ba nhóm, Graphify chung, thước đo độ đúng và token đi qua Task 5 và Task 6.
