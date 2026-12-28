# 从压缩单元恢复文件片段

实现入口为 [pkg/fsdriver](../pkg/fsdriver/units.go)。可直接编译[两个成员共享一个压缩单元的例子](../examples/units/units_test.go)。适用场景包括压缩 extent、压缩簇组以及一个压缩块被不同文件切片共享。每一段来源必须落在本次授权视图内。

## 分开处理封装和逻辑切片

[SliceEncoded](../pkg/fsdriver/encoded.go) 用在解码前。驱动先选择副本，校验封装头、段长、填充和顺序，按顺序提交至多 256 个物理区间，累计不超过 1 MiB。传入的 `Span` 是从串联输入起点计算的区间。方法检查整个列表，返回独立副本并修正每段的物理起点。[Btrfs 示例](verification/BT-btrfs.md)先逐扇区选择有效副本，再按段头裁出每条 LZO1X 流。驱动要确认选中的字节恰好构成完整、可独立解码的流，不能跳过缺失输入后拼接。授权、成员长度等仍由 `MapObject` 或 `PageReader` 校验。

[SliceRun](../pkg/fsdriver/slice.go) 用于选取流展开后的文件区间，保留全部压缩输入和展开预算。[三成员示例](../examples/units/lzo1x_test.go)从两个流里取第二个，再从解码结果里取两个字节。只要流内任何一个必需字节丢失，该单元的局部读取也要标出缺口。

## 驱动提交什么

假定压缩数据依次存于两个成员，解码后共 33600 字节，文件从该单元的第 17 字节开始使用 2100 字节。下面假定 `leftLen` 与 `rightLen` 已从盘面验证。

```go
r := f.Run{
    Span: f.Span{Offset: 0, Length: 2100}, State: f.Decoded,
    Unit: &f.Unit{
        Codec: "zlib", DecodedSize: 33600, Skip: 17,
        Inputs: []f.EncodedRange{
            {Member: "left", Physical: 2, Length: leftLen},
            {Member: "right", Physical: 7, Length: rightLen},
        },
    },
}
```

- `Span` 是该段在文件中的位置。`Inputs` 按压缩流顺序排列，`Physical` 是各成员视图内的字节偏移。成员可能已经由分区、快照或阵列重组而来。
- `DecodedSize` 默认要求完整解码长度精确相等。`Skip` 在解码后应用。相邻单元即使算法相同也要分别提交。`Run.Member`、`Run.Physical` 与 `Run.Unit` 不混用。
- 若格式明确记录了对齐后的最大长度，`MinDecoded` 可指定最小实际长度，必须覆盖 `Skip + Span.Length`。无论查询多小的片段都不能越过实际解码末端。`ZeroTail` 再把合法结果限制为恰好到达最小长度，或完整解出最大长度且尾部全零。`Decoding.ActualSize` 给出实测长度，预算始终按最大值计。参见 [Btrfs 的两种尾段](verification/BT-btrfs.md)。
- `Align` 默认禁止流后附加数据。有确切格式依据时，设置为 2 至 65536 之间的二次幂。此时总输入长度必须对齐，尾部仅允许小于一个对齐单位的零填充。它不允许补写缺少的文件正文。
- `PrefixAlign` 只用于带前置零填充的 LZ4 块、[Zstandard 帧](../examples/units/zstd_test.go)和 [DEFLATE 裸流](../examples/units/deflate_test.go)，与 `Align` 互斥。它要求输入长度为相应对齐单位的整倍数。第一个单位必须出现非零字节，实际前缀小于一个单位。前缀缺字节时不跳过它。`Decoding.PrefixPadding` 记录被跳过的字节数，完整输入仍参与摘要。详见[两成员和元数据缓存示例](../examples/units/lz4_test.go)。
- 驱动核实格式自己的分配、校验域、成员选择和文件长度。通用层负责映射、限额、完整性复读和交付。未知算法先用 `Missing` 标注对应范围，保留原因。不要把编码数据作为正文输出。

## 引擎如何验证

1. 通过 `Volume.MapObjectLimit` 校验所有单元，按每次引用的完整解码长度计入本文件预算。`--max-expanded` 默认 256 MiB。只引用一个字节也不能绕过限额。超过预算保留候选及原因，跳过正文。单元编码和解码长度各限 1 MiB，输入最多 256 段，来源证据有 1024 项的独立上限。当前支持单层变换。
2. 按整单元读齐来源，沿视图回溯直接字节和校验重建。缺成员、坏区、冲突或只能证明卷当前读值的历史输入均不能凭空生成旧正文。没有合法输入时，依赖该单元的文件段记缺口。其他单元仍独立处理。
3. zlib 校验终止、流校验值、长度和填充。[LZNT1](verification/M2-ntfs.md) 核验子块头、相对距离与长度、输出界限和填充，缺少独立内容校验。[JFFS2 RTIME](verification/FS-jffs2.md) 校验字面量与复制长度配对、引用边界及展开长度，驱动先核对存储节点 CRC。[LZ4](verification/SQ-squashfs.md) 核验字面量、历史引用、末尾序列和展开界限，不假设有数据校验和。[LZJB](POINTERS.md) 要求独立可信的准确输出大小，校验距离、复制长度和末尾填充。[LZO1X](../internal/content/lzo1x.go) 核对版本、历史距离和结束位置。[Zstandard](../internal/zstd/frame.go) 核对单帧和可选的内容校验。各算法在整单元检查后才返回切片。`layout.Trace` 的 `Decoded` 统计输出字节，不重复计入直接读取。`Decoding.Inputs` 的偏移基于完整编码流，`OutputOffset` 基于完整解码结果。两个 SHA-256 分别覆盖全部存储字节和全部实际解码字节。
4. 写出前对照本次候选的来源、偏移、算法、切片和两个摘要。任一不符拒绝交付。分片仍需显式 `--allow-partial`。这些检查说明本次恢复能够复现，不能单凭摘要确认它就是删除前的版本。

## 远端复现

在专用实验服务器执行 `DRE_REMOTE_LAB=1 scripts/verify-driver.sh`，再执行 `go test -count=1 ./internal/content ./internal/engine ./internal/export ./examples/units`。TR01a 在 Linux amd64 验证以下边界。

- 外部模块从两个不同成员读取同一压缩流。查询文件内偏移 1500、长度 99，解码起点为 1517。移除第二成员后 99 字节全部记缺失，来源仍保留。
- [七组中断恢复](../internal/engine/units_test.go)覆盖正常读取、缺输入、校验损坏、错误长度、非零填充、禁止分片和预算上限。两侧普通段不因中间压缩单元失效而移位。
- [交付反例](../internal/export/units_test.go)检查伪造来源或摘要。[解码反例](../internal/content/units_test.go)检查越界、尾部、输入类型和取消等条件。
- 该步骤以独立测试驱动验证接口。真实文件系统的启用与验收按各驱动版本单列。

## 压缩的目录和索引页

当驱动需要先解压元数据才能读取下一条记录时，用 [PageReader](../pkg/fsdriver/metadata.go)。它在已授权的 `Volume` 上建立一份只读的解码视图。未压缩页可直接用 `Slice`。实际文件的压缩正文仍通过 `Run.Unit` 提交，交付时独立解码与复核。

```go
reader, err := fsdriver.NewPageReader(vol, fsdriver.PageLimits{
    Units: 4096, Expansion: 32 << 20, Retain: 4 << 20,
})
if err != nil { return err }
page, err := reader.Open(ctx, "inode-table/commit-4", fsdriver.Unit{
    Codec: "zlib", DecodedSize: 8192, MinDecoded: 1,
    Inputs: []fsdriver.EncodedRange{{Member: "data", Physical: offset, Length: stored}},
}, false)
if err != nil { return err }
actual := page.Descriptor().Read.Length
```

[独立示例](../examples/metadata/metadata_test.go) 使用两个成员。一个条目只读后四字节，`Read` 回调仍带有完整的编码前输入区间、各自物理贡献和两端摘要。`Exact` 适合只要确定字节的解析步骤。

- 传入卷内已经核对过的完整压缩单元。`Skip` 必须为零。要求精确长度时不填 `MinDecoded`。允许短末页时声明下界，视图终点止于解码器实际输出。结构解析器负责自身魔数、指针、范围、校验算法及跨页记录边界。
- 一个读取器只绑定一个版本固定的卷。`scope` 传对应根、表或事务标识。不同历史约束、成员、偏移、编码、填充、大小限制或范围列表不能共享成功结果。`historical=true` 会把历史读取限制传到底层。一个卷的页不能跨作业当作来源证明。
- 缺段返回 `ErrGap`，无效流或超出解压长度返回 `ErrCorrupt`，超出页数或累计解码预算返回 `ErrBudget`。错误不写入缓存，失败的实际尝试仍按解压上界占用预算。解码器与[正文](../internal/content/units.go)共用，支持 zlib、LZNT1、RTIME、LZ4 裸块、LZJB、LZO1X、Zstandard 和 DEFLATE。
- `Retain` 按解码字节、序列化的证据和标识开销计量，超限时淘汰最近最少使用的记录。0 关闭留存。调用方仍持有的视图、并发解码临时空间和 Go 对象开销另外计算。`Stats()` 可查解码次数、命中、预留量和淘汰。给定足够留存预算，并发请求同一页时等待同一次解码，可以单独取消等待。

[远端验证 612c7a7](https://github.com/zorrozou/dre/commit/612c7a7) 覆盖 50 轮专项竞态、32 个请求只解码一次、30 万次随机输入、双来源 16 字节短页、尾部超界、损坏、输入缺失、调用方修改回调缓冲区、版本隔离与淘汰后仍持有视图。Linux amd64 CLI SHA-256 为 `e73d03ba9c3682d912ccba97c93c8e366fa1df03da715c3be44d5c6409f3d771`。实际卷格式的支持范围另见[矩阵](FILESYSTEMS.md)。

[SquashFS 实验](verification/SQ-squashfs.md) 把同一页读取器用于 inode、目录和尾片表。文件尾数据由通用的正文单元截取。跨页索引、两个小文件共用同一压缩单元、新增缺口和不支持的编码各有独立样本。

## FS08f 独立 LZO1X 流

`Codec: "lzo1x"` 只收无版本前缀、以标准结束标志结尾的单个非空裸流。前后均不允许填充，不接收 lzop 文件、外部字典、LZO-RLE 或串接流。格式自身的扇区边界、段长和校验仍归驱动。解码成功不能证明文件未被覆盖。依据 [Linux LZO 格式说明](https://docs.kernel.org/staging/lzo.html) 实现纯 Go 解码，运行时无需共享库。

- [独立对照](../test/lzo1x.py)在指定 Linux 测试机调用 liblzo2 2.10 的两种压缩器和独立解压器，另构造不同历史窗口与尾部字面量组合。2188 份流还原 39104764 字节，与原件逐字节一致。每份都复核减少一个字节的展开预算和额外输入，均拒绝。另有 50 万次模糊测试，覆盖重叠复制、扩展长度和不完整输入。
- [物理区间对照](../pkg/fsdriver/encoded_test.go)按逐字节位置核对 10000 组随机跨成员区间，检查无效尾段、越界和返回值独立性。[外部驱动示例](../examples/units/lzo1x_test.go)把 9 字节流拆在 8 种位置，再逐字节制造缺口或损坏结尾。文件和元数据证据均按整流判断，失败不缓存。
- 在指定服务器执行 `DRE_REMOTE_LAB=1 python3 test/lzo1x.py` 和 `go test -run '^$' -fuzz '^FuzzLZO1X$' -fuzztime=500000x -parallel=4 ./internal/content`。独立库只用于测试。各文件系统接受哪些封装，以[实际驱动声明](FILESYSTEMS.md)和对应验收记录为准。

## XZ 的压缩单元

`Codec: "xz"` 只接收一个完整 XZ 流，不能带前缀、尾部填充或相邻流。输入和展开各限 1 MiB。选择局部范围也要核对所有块、可选内容校验、索引、页尾和实际长度。见[压缩件边界](verification/M3-xz.md)。格式未提供内容校验时，单独核对交付摘要及来源，仍需外部依据确认版本。

- `MaxWindow` 为 0 时使用[解码器](../internal/lzma/window.go)的默认历史预算。驱动若提供窗口，取 4096 到 1048576 字节，逐块核对 LZMA2 字典声明。收紧窗口后重新判定，不能复用旧页缓存。
- [双成员示例](../examples/units/xz_test.go)在 79 个边界拆分压缩流，从偏移 71 读取 17 字节。源输入任一字节缺失均不能交付这个切片。失败页不进缓存，成功页也要核对窗口。
- [SquashFS](verification/SQ-xz.md)负责计算上限、核对表位置与输入区间、区分未压缩块和带依据的零区间。元数据页和文件尾片都通过相同解码入口。

## Zstandard 的单帧边界

`Codec: "zstd"` 使用[纯 Go 解码器](../internal/zstd/frame.go)。格式依据为 [RFC 8878](https://www.rfc-editor.org/rfc/rfc8878.html) 和 [Zstandard 格式说明](https://github.com/facebook/zstd/blob/dev/doc/zstd_compression_format.md)。驱动只提交一个独立、非空、无需字典的标准帧。输入和展开各限 1 MiB，声明窗口最多 8 MiB，每帧最多 4096 个块，单块不超过窗口和 128 KiB 中的较小值。禁止非零字典编号、跳过帧和串接帧。若容器明确允许末尾零填充，用 `Align` 提交。若格式限制历史窗口，用 `MaxWindow` 收紧上限，单位为字节。该字段为 0 时使用默认 8 MiB。窗口、展开尺寸和存储对齐各自核验，调整窗口后不能复用旧元数据页。[窗口限制示例](../examples/units/zstd_test.go)对同一帧验证 131072 与 131071 字节两种策略。仅 Zstandard 和 XZ 允许设置这一字段。没有外部字典时不能借用另一个文件或上一帧的状态。

- 检查内容长度、块边界、字面量、Huffman 权重、熵编码表、回指距离、重叠复制和每条反向位流的结束位置。若帧声明内容校验则核对 XXH64 低 32 位。未声明内容校验的帧仍可解码。驱动须单列盘面校验范围、缺失和冲突情况。重新计算输出摘要可以检查重放，不能证明原始版本正确。
- [仓库外示例](../examples/units/zstd_test.go)将 23 字节帧按 16 字节对齐到 32 字节，遍历 31 个成员分界。分别检查从偏移 17 取 7 字节、元数据页读取、成功缓存、任意单字节缺失、尾部校验损坏和非零填充。即使只有填充处缺读，也不交付受影响单元。
- [独立对照程序](../test/zstd.py)在指定 Linux 测试服务器使用 libzstd 1.5.7 生成 1482 帧，10123581 字节输入还原 44408974 字节，与原件逐字节相同。有无声明长度及有无内容校验四种组合分别覆盖。每件减少一个字节预算或截去末字节均拒绝。另跑 100 万次原始输入与压缩块随机测试。
- 对 128 个帧各作 128 次单比特扰动。16384 次中 6620 次被本解码器完整接受，输出全部与独立库相同。其中 6559 次已改变正文，都来自无内容校验的帧。另有 333 次独立库有输出而本实现拒绝。检查发现 326 次未通过字面量解析且独立库输出已偏离原件，7 次在头部超过窗口限制。该试验用于验证边界，不能据此推断实际损坏率或未检测概率。

复核命令为 `DRE_REMOTE_LAB=1 python3 test/zstd.py` 和 `go test ./internal/zstd -run '^$' -fuzz '^FuzzFrame$' -fuzztime=1000000x -parallel=6`。`DRE_FLASH=1` 组包含独立库验证。运行 DRE 不需要 libzstd。各文件系统的封装支持仍以[能力声明](FILESYSTEMS.md)和专门样本为准。

## DEFLATE 裸流

`Codec: "deflate"` 表示一个独立的 [RFC 1951](https://www.rfc-editor.org/rfc/rfc1951.html) 数据流。`zlib` 仍用于带 zlib 包装的内容。驱动显式选择算法，不能在校验失败后去掉外层重新尝试。[Go 标准库](https://pkg.go.dev/compress/flate#NewReader)负责解码，公共单元验证全部输出长度、尾部和预算。没有外部字典和内容校验。以第一个非零字节定位的 `PrefixAlign` 只适用于能证明有这种封装的盘面，例如 [EROFS](verification/ER-erofs.md)。普通裸流首字节本身可以为零，见[独立示例](../examples/units/deflate_test.go)。

[独立压缩器](../test/deflate.py)生成 1048 份裸流，10353083 字节还原 17815040 字节，首块分别为 236 个原样块、259 个固定码块、553 个动态码块。每条都复核输入缺末字节和输出预算少一字节。另验包装不符、串接流、填充、取消及 25 万次随机输入。指定服务器运行 `DRE_REMOTE_LAB=1 python3 test/deflate.py` 及 `go test ./internal/content -run '^$' -fuzz '^FuzzDeflateUnit$' -fuzztime=250000x -parallel=4`。
