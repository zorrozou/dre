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

## FC04b　Zstandard 独立帧 F034

`--driver zstd` 查找 [RFC 8878](https://www.rfc-editor.org/rfc/rfc8878.html) 标准帧，`--check-stream zstd` 使用相同判断。与 Btrfs、EROFS、SquashFS 共用[头和数据块解码](../../internal/zstd/frame.go)。文件系统单元仍限 1 MiB，独立帧用[流式检查](../../internal/zstd/stream.go)分块处理。保留最多 8 MiB 引用窗口，另外按约 1 MiB 一批清理历史。解码内存还包括当前块、临时表和 Go 切片容量。块数上限为 1048576。不会按磁盘自报的解压总长度直接分配内存。

- 有内容校验时，比对所有解码块的 XXH64 低 32 位，符合才标为 `verified`。没有内容校验时，需要解码到最后一块，并检查可用的声明长度，只标为 `structured`。可用原件摘要另加筛选。
- 在单帧末尾停止。相邻的标准帧分别计数。非零外部字典、超过窗口限制、授权末端截断、缺字节和展开预算不足时均不交付。未拼接多帧文件，也未恢复可跳过帧。
- [样本](../../test/zstandard.py)为 11 份手工结构和 11 份 libzstd 1.5.7 独立编码，全部用参考库解回预设原件。合计 2556747 字节。含空帧、无长度、全部长度宽度、多块、远距离引用，以及两份展开到 21562380 字节的帧。两个布局的旧工具六配置精确并集均为 0。对齐默认配置实际有 22 份输出，但长度与原件不一致。不能据此判断输出是否仍可部分使用。DRE 对齐、错位、紧邻各核对 22 份，8 份带内容校验、14 份只有结构依据。
- [独立对照](../../test/zstd.py)在 1482 帧、44408974 原字节上比较两套入口。16384 份单比特变异中，小单元入口接受 6620 份。其中正文改变且未带内容校验的有 6559 份，正文改变且带校验的为 0。参考库能解、该入口拒绝或未耗尽输入的另有 333 份。样本是人工变异统计，不能外推到真实盘。
- 常规 `scripts/verify.sh` 跑手工结构。指定远端提供 libzstd.so.1 并设置 `DRE_FRAME_LIBS=1` 后可扩展到全部 22 份。旧程序对照用 `DRE_FRAME_LIBS=1 python3 test/zstandard.py "$DRE" "$LEGACY_FILE_CARVER"`。仅造样与对照依赖外部库。
