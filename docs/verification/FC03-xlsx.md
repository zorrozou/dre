# FC03l　XLSX 包与单元格引用

## 结果怎么看

`--driver zip` 扫描归档，`--check-stream zip` 检查已由文件系统拼好的逻辑文件。两种方式都保留原有 ZIP 交付范围。升级 `zip/2` 后须重建含 ZIP 的旧计划和索引。

- `zip-xlsx` 和 `zip64-xlsx` 表示各成员压缩校验及长度均吻合，并且工作簿结构通过下述检查。可以在 `explain` 中查到工作表数、单元格记录数、共享字符串数和引用数。
- 只有 `zip` 或 `zip64` 时，仍可保留归档。它可能属于其他格式，也可能包含此处未覆盖的结构。原有 `verified` 针对 ZIP 成员的 CRC32 及展开长度。成员名、目录及整件内容需要独立核验。
- 不计算公式，不解析样式的显示语义，不请求外部数据，不执行文件或宏。单元格计数不能证明业务数据齐全。交付后仍应在隔离环境中与独立原件、表头、行数及业务合计核对。

要在完整原件中查询已知文字及单元格坐标，请使用独立的[工作簿查询](RU04-xlsx-text.md)。普通雕刻和逻辑流检查不会启用文字查找。

## 数据如何流过引擎

[中央目录和本地记录](../../internal/validate/binary/zip.go)先核对文件布局，再把有限的部件名称和大小登记给[包检查器](../../internal/validate/xlsx/package.go)。[成员校验](../../internal/validate/binary/zipcheck.go)沿用同一轮解压、长度和 CRC，临时缓存当前待查的一个 XML 部件。无需二次解压或解包写盘。仅当全部 ZIP 成员校验通过且关系可对应时才给出工作簿结论。

1. 依据 [ECMA-376](https://ecma-international.org/publications-and-standards/standards/ecma-376/) 和[工作簿结构](https://learn.microsoft.com/en-us/office/open-xml/spreadsheet/structure-of-a-spreadsheetml-document)核对包内容类型、根入口、工作簿和工作表关系。约束为约定的内部相对路径或以根开头的部件路径。拒绝重复名称、同名大小写变体、路径回退、外部关系与重复 ID。不会把部件名映射为本地路径。
2. [工作簿与字符串表](../../internal/validate/xlsx/workbook.go)检查工作表编号、名称、可见性、关系引用及[共享文本](https://learn.microsoft.com/en-us/office/open-xml/spreadsheet/working-with-the-shared-string-table?tabs=cs)的声明数与实际记录。每张表必须恰好对应一个工作表部件。
3. [工作表](../../internal/validate/xlsx/worksheet.go)检查行列坐标、可选声明范围、重复单元格、共享文本下标、简单内嵌文本以及部分数值、布尔、错误和公式缓存的封装。核对所有共享文本引用和最大索引，检查时不收集正文。
4. 支持常规 ASCII 部件路径和受限的 UTF-8 XML。最多 4,096 个部件、1,024 张表，单个待检部件最多 8 MiB，待检内容合计最多 32 MiB。[解析器](../../internal/validate/xlsx/xml.go)限制标签、属性、深度与事件数量，不接收 DTD。用户授予的读取和解压限制继续有效。边界不足时不增加表格判断。暂不覆盖严格命名空间、富文本、超大工作表、任意扩展和公式语义。
5. 外部链接、格式扩展及非目标部件未做全量语义检查。该结果不能作为文档安全认定。其他恢复路径仍可[抢救独立 ZIP 成员](FC03-zip-entry.md)。ext4 的 ZIP 前缀检查只使用原有 ZIP 证据。

## 合成验证

[命令行用例](../../test/xlsx.py)对六种物理布局分别检查首尾无关字节、17 字节窗口和准确范围。覆盖目录顺序变化、未压缩、DEFLATE、流式描述符以及 ZIP64。合计 10,585 字节，均与独立原件一致。六份相邻放置后，按摘要直接选择与复用索引的结果相同。

| 样本 | 每表行数 | 单元格数 | 共享文本条数 | 引用次数 |
| --- | ---: | ---: | ---: | ---: |
| XlsxWriter 3.1.9 | 2 | 8 | 2 | 2 |
| XlsxWriter 3.1.9 | 3,200 | 12,800 | 17 | 3,200 |
| openpyxl 3.1.5 | 2 | 8 | 0 | 0 |
| openpyxl 3.1.5 | 3,200 | 12,800 | 0 | 0 |

每份含两张表。四份全部逐字节找回，openpyxl 复读所有 25,616 个单元格。两份由 openpyxl 写出的样本另与构造前的已知值逐格对照。六组基础样本和四组写入器样本的引擎读取字节数分别与 `zip/1` 一致，额外 XML 处理仍有 CPU 和内存开销。

- 重建 37 份基础包和 16 份独立写入器包的目录及 CRC，使 ZIP 层仍然有效。包关系、类型、路径、坐标、声明值或引用等变化后均未得到 XLSX 标注。
- 校验了两个缺口用例、一次内容损坏、三个展开预算和三个范围或摘要限制。非连续的 4,197 字节 ISO 9660 文件内，偏移 1,536 的 1,697 字节表格可识别，只交付一次原始文件。
- 旧计划和索引均拒绝跨版本执行。四盘条带中从偏移 513 恢复 1,923 字节的流式 ZIP64，四个退出点各续跑两次。结果与连续执行相同，源分片保持不变。
- [单元测试](../../internal/validate/xlsx/package_test.go)覆盖边界和取消。另通过竞态检查、150,000 次模糊测试，以及原有 21 份 ZIP、65,537 成员 ZIP64、五个 JAR、ZIP 片段、离线复核、ext4 前缀和逻辑流回归。

```sh
export DRE_REMOTE_LAB=1
CGO_ENABLED=0 go build -trimpath -o "$LAB/dre" ./cmd/dre
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
python3 test/xlsx.py "$LAB/dre"
DRE_SHEETS=1 DRE_RESTART_TEST="$LAB/restart" python3 test/xlsx.py "$LAB/dre" "$DRE_ZIP1"
go test -race ./internal/validate/xlsx ./internal/validate/binary
go test -run '^$' -fuzz '^FuzzSpreadsheet$' -fuzztime=150000x -parallel=2 ./internal/validate/xlsx
```

`DRE_ZIP1` 是用于对照的旧程序。两个 Excel 写入器只在扩展测试时使用，不增加引擎运行依赖。
