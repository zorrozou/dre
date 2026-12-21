# 从压缩单元恢复文件片段

实现入口为 [pkg/fsdriver](../pkg/fsdriver/units.go)。可直接编译[两个成员共享一个压缩单元的例子](../examples/units/units_test.go)。适用场景包括压缩 extent、压缩簇组以及一个压缩块被不同文件切片共享。每一段来源必须落在本次授权视图内。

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
- 驱动核实格式自己的分配、校验域、成员选择和文件长度。通用层负责映射、限额、完整性复读和交付。未知算法先用 `Missing` 标注对应范围，保留原因。不要把编码数据作为正文输出。

## 引擎如何验证

1. 通过 `Volume.MapObjectLimit` 校验所有单元，按每次引用的完整解码长度计入本文件预算。`--max-expanded` 默认 256 MiB。只引用一个字节也不能绕过限额。超过预算保留候选及原因，跳过正文。单元编码和解码长度各限 1 MiB，输入最多 256 段，来源证据有 1024 项的独立上限。当前支持单层变换。
2. 按整单元读齐来源，沿视图回溯直接字节和校验重建。缺成员、坏区、冲突或只能证明卷当前读值的历史输入均不能凭空生成旧正文。没有合法输入时，依赖该单元的文件段记缺口。其他单元仍独立处理。
3. zlib 校验终止、流校验值、长度和填充。[LZNT1](verification/M2-ntfs.md) 核验子块头、相对距离与长度、输出界限和填充，缺少独立内容校验。两种算法都在整单元检查后才返回切片。`layout.Trace` 的 `Decoded` 统计输出字节，不重复计入直接读取。`Decoding.Inputs` 的偏移基于完整编码流，`OutputOffset` 基于完整解码结果。两个 SHA-256 分别覆盖全部存储字节和全部实际解码字节。
4. 写出前对照本次候选的来源、偏移、算法、切片和两个摘要。任一不符拒绝交付。分片仍需显式 `--allow-partial`。这些检查说明本次恢复能够复现，不能单凭摘要确认它就是删除前的版本。

## 远端复现

在专用实验服务器执行 `DRE_REMOTE_LAB=1 scripts/verify-driver.sh`，再执行 `go test -count=1 ./internal/content ./internal/engine ./internal/export ./examples/units`。TR01a 在 Linux amd64 验证以下边界。

- 外部模块从两个不同成员读取同一压缩流。查询文件内偏移 1500、长度 99，解码起点为 1517。移除第二成员后 99 字节全部记缺失，来源仍保留。
- [七组中断恢复](../internal/engine/units_test.go)覆盖正常读取、缺输入、校验损坏、错误长度、非零填充、禁止分片和预算上限。两侧普通段不因中间压缩单元失效而移位。
- [交付反例](../internal/export/units_test.go)检查伪造来源或摘要。[解码反例](../internal/content/units_test.go)检查越界、尾部、输入类型和取消等条件。
- 该步骤以独立测试驱动验证接口。真实文件系统的启用与验收按各驱动版本单列。
