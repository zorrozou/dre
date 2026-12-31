# RU04b　旧版 XLS 的共享字符串定位

继续使用 [`filecheck.SearchWorkbook`](RU04-xlsx-text.md)。完整复合文档的头部决定进入旧版工作簿检查。只有容器、根目录下的 Workbook 流和 [BIFF8 记录](FC03-biff.md)都通过检查，查询才会返回 `xls-biff8` 和命中统计。没有文字命中和输入无法核验分别处理。

已有完整交付回执时，可直接[离线查询](RU04-workbook-receipt.md)。

## 从文件到坐标

1. [复合文档](../../internal/validate/cfb/search.go)核对分配表、目录、长短流的完整范围和最后使用的扇区。完整输入不得有多余前缀或后缀。只读取根目录下的目标流，不打开同名嵌套对象。
2. [工作簿记录](../../internal/validate/biff/workbook.go)先按声明记录工作表位置和可见性，随后按实际偏移逐表核对。工作表的物理顺序可以与声明顺序不同。隐藏和深度隐藏的表不参与匹配，编号仍保留。
3. [共享字符串](../../internal/validate/biff/strings.go)允许在继续记录处切换单字节和双字节字符宽度。每个窄字符是 Unicode 编码单元的低字节。代理对跨记录时保持前半个编码单元，缺少配对时拒绝该工作簿。只在显式查询时解码成 UTF-8，每个字符串只留下是否命中的标志。
4. 核对 [LabelSst 引用](../../internal/validate/biff/sheet.go)及所在单元格的维度、行列次序和格式引用。按一开始声明的工作表顺序和实际行列保留前若干位置，编号从 1 开始。尾部不一致时不返回此前的局部命中。

本项仅支持普通共享字符串。数值、公式和缓存结果不参与文字查询。显示格式、宏、外部引用及加密流均不执行或解密。文件仍需与原始摘要、交付回执或已知业务记录核对。查询上限和授权要求与 XLSX 共用。既有容器检查和文件雕刻不启用文字查找。

## 独立对照

- [合成记录](../../test/workbook_biff.py)组合 512 字节和 4 KiB 两种普通扇区及反序短流。12 组查询中，单字节开头的字符串后接拆成两段的代理对，精确及子串匹配均在预期位置。三种文件的普通雕刻、范围、回执摘要和结构统计与前版一致。
- 三张工作表按声明的逆序写入，第二张隐藏。在两种扇区布局和两种返回上限下均找到第一张表第一行、第三张表第三行第一列，返回上限只影响明细。14 份嵌套、截断、引用冲突或其他不适用输入返回空报告及错误。
- 独立写入 2、600 和 2,400 行的文件，读取根流后分别重排普通扇区和短流。依据独立 BIFF 读取器逐格生成真值，在十份整件输入上验证 50 组检索，包含总数、顺序、明细上限、空结果及整件摘要。
- [Go 测试](../../internal/validate/biff/search_test.go)另验证七种跨记录文字、逐字节读取和取消。对 15 万次变体比较检索与普通结构检查是否一致。复跑 10 万次整件输入、竞态检测、旧版工作簿恢复、XLSX 坐标检索和外部驱动检查。

```sh
CGO_ENABLED=0 go test -count=1 ./internal/validate/biff ./internal/validate/cfb ./pkg/filecheck
CGO_ENABLED=0 go test -c -o "$LAB/workbook" ./pkg/filecheck
DRE_REMOTE_LAB=1 DRE_SHEETS=1 python3 test/workbook_biff.py "$LAB/workbook" "$DRE" "$PREVIOUS"
go test -run '^$' -fuzz '^FuzzBIFFSearch$' -fuzztime=150000x -parallel=2 ./internal/validate/biff
```

在指定实验机执行。末尾对照程序可省略。生成旧版表格、读取复合文档和生成独立真值的工具限扩展测试使用，发行程序不依赖它们。
