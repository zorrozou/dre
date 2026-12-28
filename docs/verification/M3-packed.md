# FC04a　连续压缩流的恢复与校验

适用于 [F028–F031、F037–F040](../ACCEPTANCE.md)。默认扫描仍使用 Lucene 与 gzip。需要时在同一个计划上选择 `--driver gzip --driver bzip2 --driver zlib`。`--check-stream zlib` 等参数用于检查已选文件的逻辑内容，无权据此多交付一份文件。

## 切到哪里

- [gzip](M2-carving.md) 仍按单个成员计。zlib 的 [RFC 1950](https://www.rfc-editor.org/rfc/rfc1950.html) 头要求 32 KiB 窗口、无预设字典，对应 `7801`、`785e`、`789c`、`78da`。检查 [DEFLATE](https://www.rfc-editor.org/rfc/rfc1951.html) 首块参数、固定编码首次回溯距离或动态码长分配。经 [Go zlib](https://go.dev/src/compress/zlib/reader.go) 解码到流末并检查 Adler-32。
- [bzip2](https://sourceware.org/bzip2/manual/manual.html) 接受 1 到 9 九种块大小标志。标准库的 [bzip2 读取器](https://go.dev/src/compress/bzip2/bzip2.go) 会尝试接着读下一个流。这里扫描位级结束标记和其后的 32 位 CRC，向解码器提供单流边界。必须通过各块和总 CRC 才可交付。压缩数据内部伪造或偶然出现同一标记可能使探测提前停止。已废弃的随机化模式未支持。
- [预筛选](../../internal/carve/scan.go)允许 zlib 在 7 到 25 字节间检查前缀。仅在实际缺口或授权末端才缩短观察范围，普通窗口和批次切分不影响筛选范围。两种新增驱动均只导出压缩字节。`--max-record` 约束原始范围，`--max-expanded` 限制每条流允许的展开量。缺失结尾、预算不足、截短或校验矛盾时不根据填充、下一个文件头或盘块长度补齐。

## 指定远端 Linux amd64 复核

[压缩样本](../../test/compressed.py)包含 12 份 zlib、11 份 bzip2、3 份 gzip，原件共 367011 字节。每种布局使用相同镜像，旧工具在默认和五个块长下各执行一次。仅当压缩件整件与独立原件相同时记为命中。DRE 还要按预设起点、长度、驱动及摘要检查。

| 布局 | 旧工具六种配置的正确并集 | DRE | 目标 |
| --- | ---: | ---: | ---: |
| 4096 字节对齐 | 12 | 26 | 26 |
| 79 字节起点，间隔 1 字节 | 0 | 26 | 26 |

- 无间隔串联 26 件全部切准。另造覆盖末尾 0 至 7 个填充位的 8 个 bzip2 流，分别核对紧邻和错位。单块、多块、空流、坏校验、展开和压缩长度恰好或差一、授权末端、缺字节、无效后缀、扫描批次边界分别测试。
- 固定种子的 8388627 字节随机样本，初版的 232 条待核线索经首块筛选降为 16 条，两版均零交付。错位原件中的多余线索从 7 降至 0。仍需限制大盘上的弱签名数量。
- [逻辑流](../../test/streams.py)将同一组原件放入 SquashFS 内一个 507212 字节的文件。经解压视图按原件位置核对 26 条校验证据，只交付外层文件一次。
- [格式测试](../../internal/validate/binary/packed_test.go)和[扫描边界](../../internal/carve/probe_test.go)另有模糊测试。以上为受控样本，不计作生产恢复率。未覆盖字典、所有压缩格式或任意碎片重组。

在指定服务器按[接手步骤](../RESUME.md)设置环境，运行 `scripts/verify.sh` 和 `scripts/verify-filesystems.sh`。附加旧工具对照使用 `python3 test/compressed.py "$DRE" "$LEGACY_FILE_CARVER"`，两程序均用绝对路径，保留 Python 断言。
