# Hướng dẫn sửa mã nguồn

Ưu tiên **tính đúng đắn trước, tiết kiệm token sau**. Mọi nhiệm vụ sửa mã nguồn phải đi theo thứ tự dưới đây. Kiểm tra trạng thái Git trước khi bắt đầu và giữ các thay đổi sẵn có của người dùng.

## Trước khi sửa mã

1. **Dùng Graphify để xác định phạm vi ảnh hưởng.** Dùng đồ thị của đúng checkout. Bắt đầu bằng tên hàm,
   kiểu hoặc đường dẫn tệp cụ thể. Dùng `query_graph` ở độ sâu 1–2 và khoảng 800 token để xem các quan hệ
   gọi và phụ thuộc. Dùng `affected` để tìm hàm gọi, tệp import hoặc tệp sử dụng ký hiệu dự kiến sửa. Ghi
   ngắn gọn trong kế hoạch các tệp dự kiến sửa, các tệp cần kiểm tra ảnh hưởng và quan hệ khiến chúng liên
   quan. Đối chiếu những quan hệ quyết định bằng mã nguồn, nhất là cạnh `INFERRED` và chỗ đồ thị thiếu dữ
   liệu. Dùng lại kết quả trong cùng phạm vi. Truy vấn bổ sung khi phạm vi sửa mở rộng.
2. **Nạp skill `andrej-karpathy-skills:karpathy-guidelines` để chọn chỗ sửa.** Xác định hành vi mong muốn,
   giả định có ảnh hưởng, nơi sở hữu hành vi và cách kiểm chứng. Dựa trên phạm vi đã đối chiếu để chọn thay
   đổi nhỏ nhất giải quyết yêu cầu. Giữ các hành vi mà bên gọi hiện tại dựa vào và theo cấu trúc sẵn có của
   dự án.
3. **Dùng Superpowers để lập kế hoạch trước khi giao việc.** Dùng `superpowers:brainstorming` khi còn quyết
   định về hành vi hoặc phạm vi cần làm rõ. Dùng `superpowers:writing-plans` để ghi từng phần việc, tệp hoặc
   giao diện liên quan, thứ tự phụ thuộc, kết quả mong đợi và cách kiểm tra. Với việc nhỏ, lập kế hoạch ngắn
   gồm một phần và phép kiểm phù hợp.

## Giao việc và kiểm tra theo từng phần

- Thực hiện kế hoạch bằng `superpowers:subagent-driven-development`. Giao mỗi phần cho một subagent triển
  khai. Chỉ rõ phạm vi tệp, giao diện cần giữ, kết quả cần đạt và lệnh kiểm tra. Subagent tuân theo các bước
  Graphify và Karpathy ở trên trước khi sửa mã trong phạm vi của mình. Mỗi worktree chỉ có một subagent
  triển khai tại một thời điểm.
- Với lỗi có thể tái hiện, dùng kiểm thử hồi quy để tái hiện trước khi sửa, rồi chạy lại sau khi sửa. Với
  từng phần, xem diff, đối chiếu kết quả kiểm tra do subagent ghi và dùng reviewer độc lập kiểm cả yêu cầu
  lẫn chất lượng mã. Xử lý rồi kiểm tra lại các phát hiện quan trọng trước khi chuyển sang phần phụ thuộc.
- Cuối nhiệm vụ, dùng `superpowers:verification-before-completion` để kiểm tra cả luồng chính và các hành vi
  có thể bị ảnh hưởng bằng các phép kiểm phù hợp. Báo những gì đã sửa, lệnh và kết quả kiểm tra, cùng phần
  chưa kiểm chứng hoặc bị chặn. Chỉ báo một kiểm tra đạt khi có kết quả thực tế.

## Đồ thị Graphify

Nếu đồ thị thiếu hoặc mã liên quan đã thay đổi kể từ lần lập chỉ mục, tạo hoặc cập nhật từ gốc checkout:

```powershell
graphify extract . --code-only --out artifacts
```

Đồ thị nằm ở `artifacts/graphify-out/graph.json`, trong thư mục đã được Git bỏ qua. Khi dùng MCP, đặt `project_path` là đường dẫn tuyệt đối đến `artifacts` của checkout. Chế độ `--code-only` phân tích cấu trúc mã tại máy và bỏ qua bước phân tích ngữ nghĩa bằng mô hình.

Nếu MCP không dùng được, truy vấn cùng đồ thị bằng CLI, ví dụ:

```powershell
graphify query "FlowPanel calls" --graph artifacts/graphify-out/graph.json --seed 'FlowPanel()' --context call --depth 1 --budget 800
```

Nếu cả MCP và CLI đều không truy vấn được Graphify, báo lỗi và dừng trước khi sửa mã cho đến khi Graphify dùng được hoặc người dùng cho phép ngoại lệ.
