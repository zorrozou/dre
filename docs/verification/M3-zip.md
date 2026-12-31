# FC03c.1 · 由末尾目录反推 ZIP 范围

2026-12-21，F012。仅在指定远端 Linux amd64 运行。显式选择 `--driver zip`，按原始字节交付归档。不解包到磁盘，不把成员名作为输出路径，不递归解压。本页的第一版对含 ZIP 的其他文件格式只给出 ZIP 这一层的判断。后续 `zip/2` 增加 [XLSX 结构检查](FC03-xlsx.md)。

找不到中央目录时，可另选[逐条抢救本地记录](FC03-zip-entry.md)。两类成果按不同单位计数。

## 恢复结果

[独立脚本](../../test/ziparchives.py)先用 Python 标准库生成 21 份原件并逐个成员读回，包括重名条目。每组 129682 字节。旧版取[默认和五种块大小的正确并集](M3-lengths.md)，两版使用同一只读镜像。按所有字节相同计分。

| 摆放 | 旧工具 | DRE | 差异 |
| --- | ---: | ---: | --- |
| 起点及间距对齐 4096 字节 | 18/21 | 21/21 | 空包、含注释空包、65535 字节注释 |
| 第一件偏移 79，间隔一字节 | 0/21 | 21/21 | 无块对齐要求 |

旧版默认配置交付长注释的归档时，原件和输出都是 71120 字节，但从偏移 6144 到最后 64976 字节变成了零。旧版 512 至 4096 字节的四种块大小分别有 65488、64976、64976、62928 个差异字节。该例展示了独立原件比对的必要性。DRE 另有反例，改变不参与 CRC 的可选字段编号，成员仍全部通过。只有独立的整件摘要能区分这两份样本。

- 17 件核对了每个成员的 CRC32 和解压长度，另四件为结构级，包括两个空包和使用 BZIP2、LZMA 的两个包。三个读取窗口和相邻包通过。四组扫描批次边缘覆盖 4 MiB 交界。
- 65537 个空成员的 ZIP64 占 7405779 字节，在 `--max-candidates 1` 下整件恢复。一个尾记录占一个候选。目录加成员数量不占签名预算。
- 另取 Apache Hadoop 3.5.0 的 client-api、client-runtime、hdfs，OpenJDK 21 的 jrt-fs 和 SLF4J 1.7.32 的 api 五个 JAR。原件合计 30836 条目、56506010 字节，逐件和逐成员核对通过。未运行包内代码。
- 49 次结构及数据变异，另外测试目录顺序、丢失段和错误并存、同名成员、假尾、内嵌真包、仅外层、坏外层、原件摘要、取消和授权边界。50 万次随机输入及 32 轮竞态检查通过。

## 验证逻辑

依据 [PKWARE APPNOTE](https://pkware.cachefly.net/webdocs/casestudies/APPNOTE.TXT) 第 4.3、4.5 节。[末尾解析](../../internal/validate/binary/zip.go)用中央目录位置、大小和 ZIP64 定位器推回起点。[共用裁决](../../internal/catalog/decide.go)再次检查候选的开始、签名位置、结束、授权视图与单件上限。核对每条目录与本地记录的名字原始字节、方法、标志、长度、偏移，按实际位置排序后要求首条偏移为零，记录之间无缺口与重叠。按相邻间距识别 12、16、20、24 字节的数据描述符。

[内容核验](../../internal/validate/binary/zipcheck.go)按每包 `--max-expanded` 累计约束 STORE 和 DEFLATE 的验证。检查成员长度、CRC32、压缩流实际消耗。未知方法、不透明载荷或额度不足最多标为 `structured`，仍只交付可读的整个原包。`verified` 只证明上述成员校验通过，元数据、注释和文件身份仍需独立证据。任何已知校验失败禁止交付。缺失段只能在有边界、允许分片时交付已知片段。

支持单卷、连续记录与固定 56 字节 ZIP64 结束记录，每包上限 131072 个成员。分卷、目录加密、签名块、损坏目录抢救、物理碎片重组、自解压前缀、任意对齐填充和 ZIP64 扩展结束记录尚未验证。只凭一个空包结束记录会产生歧义，故仅给结构级。部署中用 `--match-sha256` 复核有原件摘要的任务。

```sh
export DRE_REMOTE_LAB=1
scripts/verify.sh
DRE_ARCHIVE=1 DRE_JARS="$JAR_FIXTURES" python3 test/ziparchives.py "$DRE" "$LEGACY_FILE_CARVER" "$NEW_PRIVATE_EVIDENCE"
go test ./internal/validate/binary -run '^$' -fuzz '^FuzzZIP$' -parallel=8 -fuzztime=500000x
go test -race -count=32 ./internal/validate/binary ./internal/catalog ./internal/carve
```

`DRE_JARS` 可不设。指定时为只含公开测试依赖的目录树，以上五个同名 JAR 各一份。`DRE_ARCHIVE=1` 额外启用 65537 成员用例。对照证据目录必须全新。
