# FC03k　交叉核对 BIFF8 工作簿记录

## 如何判断结果

`--driver cfb` 继续使用[复合文档的调用方法](FC03-cfb.md)。`cfb/2` 还会在已经定界的容器内查找根目录下的 Workbook 流。升级后重建含 CFB 的旧计划与索引。在 `explain` 或逻辑流结果中查看 `codec` 与依据。

| 可见结果 | 支持的结论 | 后续核对 |
| --- | --- | --- |
| `xls-biff8` 和 `structured` | 一组工作表、记录和共享字符串引用相互吻合 | 在隔离环境复读关键行，核对原件摘要和业务总量 |
| `cfb-v3` 或 `cfb-v4` 和 `structured` | 可确定容器范围 | 可能是其他文档、暂不支持的工作簿或内容已损坏。保留原始字节 |
| `partial`、范围不明或预算不足 | 只能按已取得的证据判断 | 缺失区不能填零后重报完整。先核对读取范围、原件及访问授权 |

只提供结构证据。检查器不输出工作表名称或正文，不计算公式，不运行宏，不访问外部引用，也不修复表格。仍需防止在不可信环境中打开恢复件。用户授权的数据读取、输出过滤和最大记录限制继续适用。

要在已恢复的整件工作簿中按文字定位，请参见[共享字符串查询](RU04-biff-text.md)。普通容器检查不返回表格内容。

## 验证路径与范围

- [按流定位](../../internal/validate/cfb/workbook.go)从已经核对的 FAT 或短流链读取。允许逆序扇区和跨页的短流，合并物理相邻的读取。工作簿至多 64 MiB，超过时只保留容器结论。遇到用户预算错误向上返回，不能当成普通的格式不支持。
- [记录解析](../../internal/validate/biff/workbook.go)逐个读取 [BIFF 记录](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/170e90ce-87d7-4758-9331-dcf14cd72388)。检查[全局区](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/ca4c1748-8729-4a93-abb9-4602b3a01fb1)的起止、版本、代码页、格式表、至少一张可见工作表、工作表名称和偏移唯一性。[表目录](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/b9ec509a-235d-424e-871d-f8e721106501)中的每个起点都要与物理顺序上的一个子流相符，所有子流之后最多接受 4,096 字节的零填充。
- [工作表核对](../../internal/validate/biff/sheet.go)要求普通工作表标志与[行列范围](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/5fd3837c-9f3d-4952-8a85-ad93ddb37ced)。对支持的数字、布尔、错误、空白、共享文本与公式记录检查位置、长度和格式引用。处理连续多列的 RK 和空白记录，拒绝位置重复。只统计非空位置。未知记录只检查边界，不承诺验证所有记录的完整语义。
- [共享文本](../../internal/validate/biff/strings.go)核对[字符串表](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/b6231b92-d32e-4626-badd-c3310a672bab)的计数、[续接位置和编码宽度](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/173d9f51-e5d3-43da-8de2-be7f22e119b9)、UTF-16 代理对，以及[单元格引用](https://learn.microsoft.com/en-us/openspecs/office_file_formats/ms-xls/3f52609d-816f-44a7-aad1-e0fe2abccebd)的下标和总次数。避免按声明的字符串个数分配正文缓冲。
- 记录不超过 2,097,152 个，单条主体至多 8,224 字节，表数至多 4,096，共享字符串至多 1,048,576 个。仅识别受限的明文 BIFF8 工作表。遇到加密标志、图表或宏表、富文本、其他续接类型，以及部分非典型顺序时不提供工作簿结论。嵌套目录中的同名流不能代替根下的流。

## 独立样本

在远端 Linux 实验机用 xlwt 1.3.0 写出三份双表原件。另将同一工作簿流分别放入反向的 512 与 4,096 字节扇区。小文件还用反向短流和反向根扇区链存放。每一份都与输入逐字节相等。用 xlrd 2.0.2 读回两张表的名称、行数与每个非空单元格。该版本的 xlrd 按固定 512 字节头定位，V4 先用 olefile 0.47 复核分配并取出流，与原件流核对后再交给 xlrd。

| 每表行数 | 布局数 | 每份记录数 | 字符串续接数 | 交付字节合计 | 复读单元格（含重复布局） |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 2 | 4 | 128 | 0 | 40,960 | 24 |
| 600 | 3 | 3,118 | 0 | 196,608 | 5,400 |
| 2,400 | 3 | 12,121 | 3 | 715,776 | 21,600 |

[命令行实验](../../test/biff.py)还比较前后两版。相同布局下输出不变，额外读取量等于工作簿流长度。两份原始布局分别增加 4,096 与 57,344 字节。未把重排后的样本数当作独立原件数。

- 38 处人工构造记录异常和 38 处独立生成的工作簿变动均撤销表格判断，仍交付对应的完整容器。另有同名嵌套流、非目标名称和三个已声明的内容缺口。最后一字节缺失时仅交付缺口之前的部分。
- 旧计划与索引拒绝跨版本使用。三份新布局可在建索引后按摘要单独选出一份。四盘条带从偏移 513 读取，四个退出点各续跑两次，结果稳定。
- [记录测试](../../internal/validate/biff/workbook_test.go)覆盖每个字节边界的截断与读取错误，[流测试](../../internal/validate/cfb/workbook_test.go)核对不同读取窗口。通过竞态检查、200,000 次工作簿及 100,000 次容器变异。原有逻辑流回归保留。

```sh
export DRE_REMOTE_LAB=1
CGO_ENABLED=0 go build -trimpath -o "$LAB/dre" ./cmd/dre
CGO_ENABLED=0 go test -c -o "$LAB/restart" ./pkg/dre
python3 test/biff.py "$LAB/dre"
DRE_SHEETS=1 DRE_RESTART_TEST="$LAB/restart" python3 test/biff.py "$LAB/dre" "$DRE_CFB1"
go test -race ./internal/validate/biff ./internal/validate/cfb
go test -run '^$' -fuzz '^FuzzWorkbook$' -fuzztime=200000x -parallel=2 ./internal/validate/biff
```

`DRE_CFB1` 指向此前的 `cfb/1` 程序，只在前后对照时传入。普通回归与 DRE 本身无需上述 Python 扩展。
