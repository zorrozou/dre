# NT01、NT02、QA03 · NTFS 记录与流

后续 `ntfs/5` 的[属性列表、扩展记录、跨段和内核删除试验](M3-ntlist.md)单独判分。版本 6 的[备用引导、保留区域与交付核对](M3-ntboot.md)另列。以下为当轮实测边界。

2026-12-21。测试提交 [d599f5e](https://github.com/zorrozou/dre/commit/d599f5e)，Git tree `309776c92133f468d85bfa5783fb1b3422ebdd40`。远端 Linux amd64、Go 1.26.8、ntfs-3g 2022.10.3。纯 Go CLI 的 SHA-256 为 `40470892728b47f40486dd31d1f45141739c04f7a1d42e379985c4f4ccd80827`。

仅在指定远端执行 [文件系统实验](M2-ext4.md) 的复现命令。新增 [NTFS 判分器](../../test/ntfs.py) 调用 `--driver ntfs`，独立记录原始字节并逐件复读实物。用 `go test -fuzz=^FuzzMetadata$ -parallel=4 -fuzztime=8s ./internal/fs/ntfs` 在同一主机补做 2,625,489 次元数据变异执行，本轮未报错。次数反映本机本次运行，不是保证。

| 测试 | 验证结果 |
| --- | --- |
| 512 和 4096 字节扇区 | 两组均能正确复原跨更新序列尾的 400 字节驻留数据，分别交付 7 字节 notes 命名流 |
| 引导回退 | 破坏主 MFT 引导记录尾标记后，通过镜像记录找到主表，证据显示 mirror |
| 内核删除 | Linux NTFS3 创建、改名、增加链接、逐步删除。分别恢复 131,083 字节非驻留文件、3 字节驻留文件和空文件。默认没有交付存活文件 |
| 目录与别名 | 仅在明确授权时交付存活文件。两个硬链接保留为一组别名。更换父记录序列后限定目录不再放行。删除目录残留只作线索 |
| 中间簇重新分配 | 判分器用 ntfscluster 单独定位分配位图并在镜像副本中注入冲突。未知簇不读作原件，允许碎片时其余范围与原文一致 |
| 局部坏记录与非对齐切片 | 一个大文件的更新序列校验失败后，两个其他文件仍正确。513 字节偏移卷结果一致 |
| 其他回归 | 基础 94 次 CLI、教学模块、ext 造样、单元、竞态、vet 及五目标构建通过 |

实现依据 [Microsoft 主文件表](https://learn.microsoft.com/en-us/windows/win32/devnotes/master-file-table)、[多扇区保护](https://learn.microsoft.com/en-us/windows/win32/devnotes/multi-sector-header)、[属性与映射对](https://learn.microsoft.com/en-us/windows/win32/devnotes/attribute-record-header) 和 [文件引用序列](https://learn.microsoft.com/en-us/windows/win32/devnotes/file-record-segment-header)。解析器将更新序列替换区间重新指回盘面中的真实字节。负 LCN 增量、稀疏区间、初始化长度和越界反例另见 [单元测试](../../internal/fs/ntfs/record_test.go)。

**限制。** 仅测 Linux 创建的 NTFS 镜像，尚无 Windows 原生删除与设备验收。初始验证之后，LZNT1 增量见下节。多记录属性列表、其他压缩与加密流、完整目录索引、卷影副本、日志和多版本恢复待补。仅有主表镜像不能重建全部记录。目录松弛区不等同于最后名称。原文件曾经占用的簇现在空闲也不能排除中间被覆盖。不得把本轮结果等同于完整 NTFS 支持。

## TR01c / NT04 · 逐单元判断 LZNT1

`ntfs/2` 增加压缩数据流。涉及旧 NTFS 的计划需要重新生成。依据 [属性记录布局](https://learn.microsoft.com/en-us/windows/win32/devnotes/attribute-record-header)、[Linux 对压缩单元的分类](https://github.com/torvalds/linux/blob/master/fs/ntfs3/attrib.c)、[MS-XCA 块头](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-xca/124d9696-a69c-409a-a055-2562fbe255f9)和[解码规则](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-xca/b1ba6d34-499c-4017-ab0c-fe2daee93efc)。解码器为纯 Go，执行恢复不依赖造样工具。

**调用路径**　[记录和流](../../internal/fs/ntfs/driver.go) → [完整分配范围](../../internal/fs/ntfs/runs.go) → [按 16 簇分组](../../internal/fs/ntfs/compression.go) → [通用单元](../UNITS.md) → [LZNT1](../../internal/content/lznt1.go) → 候选与复核。先看完整映射对，再按有效长度截取。一个数据流可以同时包含以下三种单元。

| 组内分配状态 | 引擎处理 |
| --- | --- |
| 全部稀疏 | 文件逻辑零。大段连续稀疏只生成一个区间 |
| 全部分配 | 普通正文。复用按簇隔离，读错按实际缺口隔离 |
| 分配前缀和稀疏尾部 | 所有已分配簇依次共同构成编码输入。前缀可不连续。任一输入失效，受影响的整个解码单元记缺口 |
| 先稀疏、后分配 | 异常次序，仅隔离该单元。若属性本身不可信则拒绝该流 |

`InitializedSize` 至 `DataSize` 的尾部为已知零，不发布旧扇区字节。LZNT1 内部没有独立的原文摘要，结构和长度检查未发现错误也无法证明原始内容绝对正确。`mapped` 只表示映射完整。已释放的物理簇可能曾被覆盖，这项不确定性单独记录。

### 远端对照

在受控 Linux amd64 实验服务器执行 `DRE_REMOTE_LAB=1 DRE_PRIVATE_MOUNT=1 scripts/verify-filesystems.sh`。需要 `mkntfs`、`ntfscp`、`ntfscat`、`ntfscluster` 及内核 ntfs3。使用[判分脚本](../../test/ntfs.py)与[临时造样脚本](../../test/create-kernel-image.sh)，仅在新建的普通文件上操作。

| 输入 | 检查结果 |
| --- | --- |
| 512、1024、2048、4096 字节簇 | 同一文件包含压缩段、整组稀疏、原文、248 字节短尾。对照原件和 ntfscat。另有带压缩标志的驻留小文件 |
| 4096 字节簇的 75331 字节文件 | 尾段实际承载 12288 字节，包含未压缩的 4 KiB 子块，解出 9795 字节。原文段缺 1 字节只扣 1 字节 |
| Linux NTFS3 删除 | 删除前经 ntfscat 和内核复读。卸载后独立恢复三个压缩单元共 138916 字节，逐字节相同 |
| 人工分散第二个单元的两簇 | 通过负 LCN 增量回到尾段。整件恢复不变，来源分为两段 |
| 任一输入簇被复用、单字节缺口或错误块头 | 默认不交付整件。允许分片后失去 `[65536,131072)`，交付 65536 和 7844 字节两段，核对原件位置 |
| 缩短有效长度、非法属性 | 保留前 65667 字节并核对其后全零。另拒绝非法单元指数、分配长度、压缩长度、未知算法、加密标记和物理簇重叠 |

在同一远端执行以下命令。LZNT1 解码 2817155 次变异执行，压缩映射 2266205 次，未触发失败。这些计数仅描述本次测试强度。

```sh
go test -run '^$' -fuzz '^FuzzLZNT1$' -fuzztime=20s -parallel=4 ./internal/content
go test -run '^$' -fuzz '^FuzzNTFSCompression$' -fuzztime=20s -parallel=4 ./internal/fs/ntfs
```

当前范围为单记录、16 簇压缩单元、512 至 4096 字节簇。未实现跨记录属性列表、WOF、加密解密、Windows 本机删除与设备实测。N03 仍需单列扩展记录和组合流验证。

本轮远端基础、竞态、驱动、五目标纯 Go 构建与文件系统全套回归通过。两次 Linux amd64 CLI 构建 SHA-256 同为 `2e2593a19be09364758fb60fa6a4c7d84ef94fb391a89d90c74f3eaad720483f`。

## FS01b / NT05 · 位图按实际缺失字节降级

`ntfs/3` 使用[公共定宽表](../CLUSTER.md)，涉及 NTFS 的作业需重新计划。先前一次读取 4096 字节，遇到一个缺口可能连带拒绝整页。MFT 父目录收集也会因为缺位停止。现在按字节标记已知范围，不能确认的父项不提供目录授权，扫描仍可继续。

[独立测试](../../test/ntfs.py) 使用 17 件原件，以 ntfscluster 另行定位主表位图及卷位图。主表位图第 9 字节不可用时，只排除记录 72 至 79。记录 64 至 71 和 80 共 9 件均与原件匹配。卷位图一字节不可用时，24 簇非驻留文件只隔离 8 簇，剩余 16 簇共 65536 字节按原位置比对。两项均保留部分完成状态。

指定远端重新运行基础脚本和含私有命名空间的文件系统全套验证。两次 Linux amd64 构建 SHA-256 同为 `d4516a18ac92640788b5d5827dddcbb7a31fed70da80158047ecae028b9da680`。其余平台仍为交叉构建。
