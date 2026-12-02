# Thiết kế thí điểm mce4d_locate trả quan hệ có bằng chứng

Ngày 2026-12-02. Bản thiết kế để duyệt trước khi lập kế hoạch.

## Mục tiêu

Giúp Codex đi từ câu hỏi tự nhiên đến đúng ký hiệu, đúng quan hệ và đúng dòng mã khi phân tích một thay đổi ảnh hưởng nhiều tệp. Ưu tiên độ chính xác, sau đó mới giảm số lượt tra cứu và token.

Ca nghiệm thu đầu tiên là sửa hành vi giữ lựa chọn khi Explorer Watch cập nhật index. Cả ba nhóm thí nghiệm đều dùng Graphify trước khi sửa theo quy định dự án. Phạm vi thí điểm là Maps trên Windows native, với mã Go và TypeScript/React thực tế của Maps.

## Các hướng đã cân nhắc

- **A. Giữ hình dạng phản hồi hiện tại.** Cải thiện mô tả MCP, xếp hạng và thứ tự đoạn trích. Chi phí thay đổi thấp. Codex phải tự ghép quan hệ từ các đoạn trích.
- **B. Trả quan hệ có bằng chứng trong `mce4d_locate`.** Giữ phản hồi cũ cho lời gọi thông thường và bổ sung kết quả quan hệ khi được yêu cầu. Cần đồng bộ hợp đồng, kiểm tra quyền và ngân sách đầu ra. Từng quan hệ có thể được kiểm chứng từ nguồn.
- **Đã chọn B.** Người dùng chọn hướng này và ca Explorer Watch. Hình dạng trường cụ thể, số phần tử trả về và cách chạy đối chứng dưới đây là đề xuất kỹ thuật của Codex để duyệt cùng thiết kế.

Danh sách MCP tool và chế độ gửi mặc định được giữ theo hợp đồng hiện có. Phạm vi lần này là quan hệ tĩnh đã được index, chủ yếu nơi gọi, phụ thuộc trực tiếp và tham chiếu. Dart/Vittrade, truy vết runtime, embeddings và công cụ `impact`/`trace` riêng nằm ngoài phạm vi thí điểm.

## Hợp đồng và hành vi

### Lời gọi và chọn ứng viên

- Dùng lại `mode: "evidence"` và `match: "question"`. Mô tả tool cho biết khi nào hỏi tự nhiên, khi nào dùng tên chính xác và khi nào thu hẹp bằng tệp. Giữ hành vi tra tên chính xác, route và luồng mặc định.
- Đề xuất tham số tùy chọn `relation_focus` trong chế độ evidence. Giá trị `callers` ưu tiên lời gọi đi vào. Giá trị `dependencies` ưu tiên lời gọi và tham chiếu trực tiếp đi ra từ ký hiệu. Chế độ `focus: "route"` tiếp tục dùng hợp đồng riêng. Cú pháp cụ thể và thông báo lỗi sẽ được chốt tại bước lập kế hoạch.
- Tận dụng đường dẫn và tên màn hình làm manh mối chọn ứng viên khi câu hỏi mang tín hiệu đó. Dùng quy tắc xác định, có giới hạn. Các ứng viên trùng tên cần có tên đầy đủ và tệp để phân biệt. Nếu chưa có đủ căn cứ chọn, trả nhóm nhỏ ứng viên với dấu hiệu mơ hồ và cho Codex thu hẹp bằng tệp.
- Duyệt từ ứng viên thuộc thế hệ index đã khóa. Với Go, bước xếp hạng đoạn mã có thể tìm thấy một đoạn trong thân hàm. Chỉ dùng đoạn đó để lần quan hệ khi đã gắn được nó với ký hiệu định danh trong index.

### Kết quả quan hệ

Khi có yêu cầu quan hệ và bằng chứng, trả một tập cạnh nhỏ, có thứ tự ổn định. Mỗi cạnh có đích, nguồn, loại, mức bằng chứng và đoạn mã tại vị trí phát sinh quan hệ. Dùng tên và tham chiếu hiện có để phân biệt điểm đầu/cuối. Tái dùng kiểu tham chiếu và biểu diễn bằng chứng của Maps khi chúng giữ được các ràng buộc này.

- Khởi đầu với một bước từ ứng viên và giới hạn nhỏ cho cạnh/đoạn trích. Danh sách loại cạnh do intent quyết định, dựa trên quan hệ đã được provider công bố. Lời gọi qua interface được ghi theo loại đã được phân tích. Chỉ khẳng định đích triển khai khi index có bằng chứng tương ứng.
- Chỉ trả cạnh khi đoạn mã đi kèm bao phủ đúng vị trí chứng minh. Tái dùng đoạn trích nếu nhiều cạnh cùng vị trí. Khi cắt theo ngân sách, giữ nguyên cặp cạnh và bằng chứng, ưu tiên ứng viên chính và cạnh đúng mục đích. Ghi rõ khi kết quả bị giới hạn, coverage thiếu hoặc chưa có cạnh đủ bằng chứng. Phân biệt lookup mơ hồ với kết quả đã xác minh.
- Mở rộng khi cần bằng `candidate.ref` với `mce4d_context_pack` ở backend hỗ trợ, hoặc gọi lại `locate` với tên đầy đủ/tệp và xem nguồn. Kết quả đầu tiên phải để lộ đủ định danh để tiếp tục đúng chỗ. `mode: "evidence"` giữ cách gọi lại hiện có.
- Kiểm tra cả điểm đầu, điểm cuối và đoạn mã theo phạm vi cho phép, thế hệ index và chính sách nguồn. Tính coverage và số đếm trong phạm vi được phép đọc. Các trạng thái trả về phải tránh tiết lộ sự tồn tại, định danh hay số lượng cạnh ngoài phạm vi đó. Dùng ngân sách byte của cả phản hồi được gửi. Giữ phần văn bản và `structuredContent` mặc định cùng nội dung hợp lệ. Lời gọi cũ giữ nguyên hình dạng kết quả.

Đích thí điểm là backend `CoreBackend` trên index công bố thông thường. Trên Windows, đường đọc riêng của `index --revision` có thể được chọn trước `CoreBackend` và hiện xử lý truy vấn text. Cần xác minh đường phục vụ trước khi đo. Với yêu cầu quan hệ mới trên backend chưa hỗ trợ, trả trạng thái không hỗ trợ theo hợp đồng. Index của cả hai nhóm MCP phải có cùng dữ liệu nguồn, phạm vi và năng lực provider. Nếu thiếu quan hệ cần thử do profile, đánh dấu tiền kiểm chưa đạt và xử lý cấu hình thí nghiệm trước khi ghi số đo.

## Ca nghiệm thu Explorer Watch

Đề bài đưa cho Codex chỉ nêu hành vi mong muốn. Khi Explorer Watch áp dụng index mới, giữ ký hiệu đang mở nếu nó vẫn tồn tại và xác minh được dù không nằm trong phần đồ thị tổng quan vừa tải. Nguồn hiển thị phải thuộc thế hệ mới. Nếu xác nhận ký hiệu đã bị xóa, xóa lựa chọn và báo rõ. Nếu chưa xác định được do quyền truy cập hoặc giới hạn truy vấn, đóng lựa chọn và phần nguồn cũ, thông báo chưa xác minh được. Người dùng có thể chọn lại khi truy vấn được, theo cách tương tác hiện có. Thao tác mới của người dùng trong lúc cập nhật phải được tôn trọng.

`loadGraph` có thể tải nhiều trang với giới hạn. Vì vậy ca phải tạo tình huống **ký hiệu nằm ngoài toàn bộ phần tổng quan đã tải**, kể cả sau các trang tự tải. Phép chấm giữ riêng vị trí mã và kiểm thử kiểm chứng.

| Tình huống | Kết quả bắt buộc |
|---|---|
| Ký hiệu còn tồn tại và có trong phần đồ thị vừa tải | Giữ đúng lựa chọn và sử dụng nguồn của thế hệ mới. |
| Ký hiệu còn tồn tại ngoài phần đồ thị vừa tải | Giữ đúng ký hiệu đã chọn bằng định danh và nguồn đã kiểm tra, kể cả khi có tên trùng. |
| Ký hiệu bị xóa | Xóa lựa chọn, thông báo rõ, ngừng hiển thị nguồn cũ. |
| Phạm vi đọc thay đổi hoặc yêu cầu cũ hoàn tất muộn | Giữ đúng ràng buộc phạm vi và hành động mới nhất của người dùng. |
| Các hành vi thêm, sửa, xóa tệp trong cùng tab | Bộ kiểm thử Watch hiện có vẫn đạt. |

Bản sửa Explorer do từng lượt Codex tạo trong bản sao cô lập là kết quả thí nghiệm. Phiên bản server ứng viên được dựng riêng và phục vụ bản mã nguồn cố định của ca. Mỗi lượt bắt đầu từ cùng commit của Maps. Đề xuất dùng `d08c83c`, là commit được khảo sát và có trước bản thiết kế, để tài liệu thiết kế và đáp án không xuất hiện trong nguồn đang được tra cứu. Cả ba nhóm dùng cùng hướng dẫn Graphify của repo và cùng bộ kiểm thử hành vi. Bài chấm và log được lưu ngoài các bản sao làm việc.

## Thiết kế đo và điều kiện đạt

| Nhóm | Tra cứu sau bước Graphify chung |
|---|---|
| A | `rg` và đọc tệp có chọn lọc. |
| B | MCP của Maps hiện tại theo lời gọi hợp lệ, có thể dùng `rg` và đọc phần còn thiếu. |
| C | MCP của Maps cải tiến theo hợp đồng mới, có thể dùng `rg` và đọc phần còn thiếu. |

- Cố định commit đích, Graphify phiên bản/cấu hình và truy vấn ban đầu, model, thiết lập suy luận, prompt, quyền đọc, phiên bản kiểm thử và cấu hình MCP ngoài thay đổi đang đo. Dùng phiên Codex riêng, khôi phục trạng thái trước mỗi lượt, ghi commit binary, phạm vi index và hash của prompt. Cho phép truy vấn Graphify bổ sung khi phạm vi sửa mở rộng theo cùng quy định cho cả ba nhóm. Ghi toàn bộ các lượt Graphify, MCP, công cụ tìm tệp, đọc mã và lần làm lại. B và C phải có ít nhất một lời gọi `mce4d_locate` khi tra cứu. Ghi riêng lượt C có dùng `relation_focus` và nhận được cạnh có bằng chứng. Lượt C không chạm tính năng mới vẫn được ghi số liệu và cho biết Codex chưa dùng được đường tra cứu mới.
- Đề xuất hai lượt mỗi nhóm cho thí điểm, trên các bản sao riêng, theo thứ tự A–B–C rồi C–B–A. Giữ mọi lượt trong số liệu. Nếu thiếu biên nhận `usage`, đánh dấu phép so token tương ứng chưa đủ dữ liệu.
- Một lượt đạt khi bản sửa qua cả bảng kiểm hành vi và bộ kiểm thử Watch hiện có, với mọi thay đổi truy được về yêu cầu. Chấm riêng phần truy vết theo ba mốc có nguồn: xử lý refresh và chuyển thế hệ, so khớp lựa chọn, lấy nguồn từ thế hệ mới. Chấp nhận các đường xử lý tương đương có dẫn chứng. Để kết luận đạt cả mục tiêu đúng và tiết kiệm, C cần đạt cả hai lượt và dùng được kết quả quan hệ trong cả hai. Báo số lượt đạt, số lần tra cứu và đọc thêm, độ trễ, token đầu vào, đầu ra, cache và tổng token trên mỗi lượt đạt, kể cả chi phí lượt thất bại. Nếu một nhóm không có lượt đạt, báo chỉ số đó chưa xác định.
- Mốc thăm dò là tổng token đầu vào và đầu ra trên mỗi lượt đạt của C bằng tối đa 85% của A. Báo cả tỷ lệ C/B để đo giá trị của thay đổi MCP. Mốc token chỉ được xét sau khi đạt yêu cầu đúng. Một bài sửa trên Maps chỉ cho phép kết luận trong phạm vi ca này.
- Trước khi chấp nhận bản thí điểm, kiểm tra hợp đồng và dữ liệu cũ, thứ tự và ngân sách cắt, quyền trên hai đầu cạnh và nguồn, trạng thái coverage, từ chối backend chưa hỗ trợ, tương thích MCP và kiểm thử Watch trên Windows. Dữ liệu phần trăm S18 nguồn Go dùng để tham khảo phương pháp đo.

## Điểm tựa trong mã

- [Mô tả và cách gửi MCP](../../../internal/mcp/server.go#L59), [hợp đồng JSON](../../../contracts/mce4d.v1.schema.json) và [kiểm tra quyền đầu ra](../../../internal/compose/core_authority.go#L284).
- [Xếp hạng câu hỏi](../../../internal/store/sqlite/index/search_question.go#L40), [trích bằng chứng hiện có](../../../internal/compose/core_locate_evidence.go#L24) và [đọc lân cận](../../../internal/store/sqlite/index/read_neighborhood.go#L39).
- [Bộ đọc thông thường của Windows](../../../internal/compose/native_inspection_windows.go#L23) và [đường đọc revision](../../../internal/compose/native_revision_read_windows.go#L159).
- [Watch cập nhật](../../../web/explorer/src/shell/App.tsx#L385), [giới hạn phần tổng quan](../../../web/explorer/src/shell/map.ts#L27), [nhận diện lại lựa chọn](../../../web/explorer/src/shell/selection.ts#L69) và [kiểm thử cửa sổ Watch](../../../tests/acceptance/explorer_windows_watch.mjs).
- [Đối chứng và biên nhận S18](../../../tools/bench/s18_edit/README.md#L92).
