# ER01 / ER02 · EROFS 目录、分块、外部正文和压缩簇

从已授权的离线镜像查找当前目录可达的普通文件。使用 [Linux 格式说明](https://docs.kernel.org/filesystems/erofs.html)、[盘面定义](https://github.com/torvalds/linux/blob/master/fs/erofs/erofs_fs.h)、[索引与设备寻址](https://github.com/torvalds/linux/blob/master/fs/erofs/data.c)核对实现。没有挂载镜像、打开外部标签指定的路径，也没有调用系统工具来执行恢复。

## 提交一次恢复计划

单文件使用 `dre plan --source "$IMAGE" --work "$WORK" --output "$OUT" --driver erofs --include-live`。仅看清单时使用 `--list-only`，省略输出目录。按已批准的计划 ID 执行，`dre query --tree` 查看对象、名称和交付关系。硬链接共享一份内容。

多成员时把主镜像作为 `target`。附加角色 `erofs-1` 到 `erofs-32` 按盘面编号一一对应，清单顺序不决定设备编号。以下例子把角色 1 对应到名为 `aux` 的逻辑成员。

```json
{
  "members":[
    {"id":"root","path":"volume.erofs"},
    {"id":"body","path":"chunks.bin"}
  ],
  "target":"root",
  "attachments":[{"id":"aux","role":"erofs-1","view":"body"}]
}
```

```sh
dre plan --storage devices.json --driver erofs --include-live --work "$WORK" --output "$OUT" --member-sha256 "aux=$ORIGINAL_SHA256" > "$PLAN"
dre run --plan "$PLAN" --approve "$PLAN_ID"
dre query --work "$WORK" --job "$PLAN_ID" --tree
```

**设备身份。** 上面的摘要应来自采集时留存的原始记录。盘面槽位和长度只说明输入能否映射，无法确认等长文件的身份。引擎在指定摘要时逐字节核对成员，记录 `verified_members`。没有提供摘要时，文件映射将明确列出这项限制。见[成员核验](../MEMBER_CHECKS.md)。

**缺盘。** 例如已知 81920 字节的正文文件不可得，将上述 `body` 的 `path` 改为 `"missing_bytes":81920`，同时移除对缺失成员的完整摘要要求。主镜像声明的设备数量和容量仍须一致。允许分片时显式加 `--allow-partial`。没有成员记录或大小错误会判定不能装配。正文数据不可得时，只交付有证据的片段。

## 公共方法和格式职责

- [探测](../../internal/fs/erofs/disk.go)校验超级块、存在的 CRC32C、块长、元数据基址、根节点范围和外部设备表。按角色约束授权，按盘面再次核定边界。
- [目录](../../internal/fs/erofs/tree.go)逐页检查名称索引、原始字节顺序、点目录、父目录和类型。使用 [names](../NAMES.md) 保留原始名字。比较可达引用数与硬链接数，目录循环或重叠的系统区会阻止使用不可信的目录。符号链接和特殊节点不会变成主机文件。
- [文件](../../internal/fs/erofs/inode.go)分别处理紧凑和扩展 inode、平坦连续块、内联尾部、4 字节块号和 8 字节设备索引。每个设备都有独立物理地址域。使用[分配冲突检查](../CLAIMS.md)隔离与系统区或独占区重叠的对象。按格式允许完全相同的分块索引重复引用，禁止任意平坦区间重叠。
- [cluster.MapChunks](../../pkg/cluster/chunks.go) 给定成员、设备编号、卷内字节上限和完整的定长逻辑块表，返回可直接提交的文件范围。不自动把缺块当空洞。只合并相同成员中真实连续、状态与依据相同的区间。上层驱动负责解读与验证具体格式。[仓库外示例](../../examples/chunks/chunks_test.go)覆盖乱序成员、独立数据源缺失、重复引用和尾块裁切。

## 远端实测

[独立样本及原件比对](../../test/erofs.py)随 `DRE_REMOTE_LAB=1 scripts/verify-filesystems.sh` 执行。加 `DRE_FLASH=1` 后使用 erofs-utils 1.9.1 制作并抽查工具镜像。命令行、清单、重放、拒绝错误授权和工程内外的纯 Go 接口在指定远端执行。

| 样本 | 验收结果 |
| --- | --- |
| 独立构造的 3 块镜像、双盘条带 | 12 个对象、13 条路径、末尾内联、空文件、子目录、硬链接、稀疏和复用。一个物理字节丢失时保留 2 处逻辑缺口，两侧可用片段逐段一致 |
| 紧凑与扩展 inode、无内联、8 KiB 块索引、1 KiB 文件系统块配 4 KiB 分块 | 5 份镜像各 286 个对象、287 条路径、107441 字节。全部与原件逐字节一致，包含跨多个块的目录与中文名字 |
| 独立数据文件 | 4096 字节主区加 81920 字节正文，6 个对象、7 条路径。验证缺失、大小错误、拒绝错误角色、单个无效设备编号、重复来源和等长替换 |
| 损坏和边界 | 26 组卷头、目录、父链、重叠、计数及块索引故障。块表与目录各 50 万次随机测试，32 轮竞态 |
| 全空洞文件 | 此外部卷上的 16384 字节文件，`fsck.erofs --extract` 导出长度为 0。原件、`dump.erofs` 的长度、`dump.erofs --cat` 和 DRE 导出均为 16384 字节全零。样本保留这一差异 |

ER01 不认定已恢复删除文件、属性、未知扩展位、压缩布局、48 位地址、元数据分区或打包碎片。只验证普通文件上的 Linux 运行。其他平台的交叉编译不代表本机运行验收。

## ER02 · 4 KiB 单块物理簇

[版本 2 驱动](../../internal/fs/erofs/compressed.go)根据[压缩索引定义](https://github.com/torvalds/linux/blob/master/fs/erofs/erofs_fs.h)和[地址转换逻辑](https://github.com/torvalds/linux/blob/master/fs/erofs/zmap.c)处理完整和紧凑索引。只接受有前置零填充能力、物理簇占一块、未共享的连续布局和 LZ4 算法。先读全索引，再校验逻辑块内起点、续接距离、末尾标记、数据块数量及边界。用相邻起点之差建立逻辑区间，一个文件可同时含明文和压缩区间。旧索引需重建。

- `cluster.ExtractBits` 从已经读全的记录提取 1 到 64 位的字段，支持两种位序。与 `cluster.Table` 共用解析方法。[独立例子](../../examples/chunks/packed_test.go)读取紧凑的 14 位字段。缺少最后一位时拒绝从后续物理指针借用字节。
- 完整索引的一些续接记录保留所引用首条记录在逻辑块内的偏移。初次实验把偏移限定为 0，导致 3 个混合明文和压缩区间的对象未通过。修正后要求非零值与相应首记录一致，原有 10 件样本在两种布局上均通过。另测错误偏移、无效前后向距离和地址冲突。
- [通用解码](../UNITS.md)校验完整压缩输入及上限，`prefix_padding` 保留前置零长度，输入摘要包括填充。压缩正文不带独立原件凭证。跨成员装配后仍可查每段物理来源。

[远端用例](../../test/erofscompressed.py)随 `DRE_REMOTE_LAB=1 DRE_FLASH=1 scripts/verify-filesystems.sh` 运行。完整索引采用 LZ4 高压缩，紧凑索引采用普通 LZ4，各用两种 inode 长度。每份 19 件、20 条路径、2201107 字节，事先留存原件和 `fsck.erofs` 导出逐字节核对。

1. 41288 字节混合文件的中间区间分别为 36122 或 36133 字节。使该区间对应的 4096 字节压缩块缺失一个字节或变为全零，保留前后两段正文。一个高度压缩的 262144 字节文件包含 4 个独立单元，损伤第二个单元的填充时只缺失对应的 65536 字节。
2. 双盘 512 字节条带上的单个压缩块追溯到 8 段存储证据。已保存清单可按对象与原件摘要复用。两种索引共 32 次修复超级块校验值后的结构改写，未受影响的明文文件保持可交付。
3. 两种打包索引与逐位解析各 50 万次随机对照，另有 32 轮竞态。尚未实现跨多物理块的压缩簇、部分引用、内联压缩尾、共享碎片、替代算法、压缩目录和扩展地址。

## ER03 · 可变物理簇与 Zstandard

`erofs/3` 从[压缩配置](https://github.com/erofs/erofs-utils/blob/master/include/erofs_fs.h)读取卷可用算法、LZ4 最大物理块数和 Zstandard 窗口。压缩配置加入卷身份和元数据占用范围。按[内核索引规则](https://github.com/torvalds/linux/blob/master/fs/erofs/zmap.c)解读完整与紧凑索引。多块布局由第一个续项给出物理块数。核对前后引用、相邻地址、总块数和占用冲突。跨打包边界的计数仍属于上一个簇。明文块、独立压缩单元和终止项分别处理。

- Zstandard 与 LZ4 使用相同的 [PrefixAlign 规则](../UNITS.md)。第一个非零字节必须位于首个 4096 字节物理块内。整簇包括前置填充都要可读，输入和展开上限各 1 MiB。另按卷配置约束[历史窗口](https://github.com/torvalds/linux/blob/master/fs/erofs/decompressor_zstd.c)。旧索引和计划需重建。
- 指定服务器使用 erofs-utils 1.9，按[脚本](../../test/erofsconfig.py)对比制作前原件、fsck.erofs 提取结果和 DRE。Zstandard、LZ4、LZ4HC 各验证完整和紧凑索引，物理簇上限依次 4、8、16、32、64、128 KiB。36 份镜像每份 20 件、21 条路径，合计 134112204 字节。另以 libzstd 核对 478 帧、liblz4 核对 952 个块。16 KiB 组的两种算法和两种索引与[前一版](https://github.com/zorrozou/dre/commit/8f5532e)同镜像对照，从不支持到完整交付。
- 首选生成工具使用逐路径压缩提示时异常退出。混合实验改用两份同时声明 LZ4 和 Zstandard 的镜像，在相同分配长度下替换一个文件的存储内容和算法号，保留地址与硬链接并重算超级块校验。fsck.erofs 和 DRE 分别读取这份合成镜像，20 件均与原件一致。未以此证明逐路径提示工具可用。
- 12 KiB 的存储单元经过 512 字节条带分布于两成员的 24 段，交付 41288 字节。对另一单元分别在首、中、尾缺读或清空首块。Zstandard 只缺 73567 字节，LZ4 只缺 73291 字节。完整和紧凑索引各自的结果一致。另测配置错误、压缩窗口过小、块数矛盾、算法声明和配置缺口、五处中断及按摘要定向交付。
- `DRE_REMOTE_LAB=1 DRE_FLASH=1 scripts/verify-filesystems.sh` 包含新旧验证。另设 `DRE_BEFORE_EROFS_CFG=/path/to/8f5532e/dre` 可重跑同镜像基线。原索引和带计数的索引各 50 万次随机核对，另有 16 轮竞态。仍只接收连续分配、4 KiB 块和可达的常规文件。未支持簇内部分引用、共享碎片、压缩目录及旧版本搜索。

## ER04 · DEFLATE 与版本 4 驱动

`erofs/4` 对算法 2 采用[裸 DEFLATE](../UNITS.md)，没有 zlib 外层。压缩配置记录长 6 字节，窗口位数为 8 至 15，保留位须全零。erofs-utils 1.9 的 libdeflate 样本将位数字段写为 0，本实现也接受这一组。1 至 7 和大于 15 的值不接受。解析顺序与[工具配置定义](https://github.com/erofs/erofs-utils/blob/master/include/erofs_fs.h)一致。

**校验边界。** [Linux 读取器](https://github.com/torvalds/linux/blob/v6.13/fs/erofs/decompressor_deflate.c)和[参考程序](https://github.com/erofs/erofs-utils/blob/master/lib/decompress.c)都使用完整的 32 KiB 解码窗口。DRE 同样使用这个上限，保留原字段并在 `EROFS DEFLATE window` 中报告。即使字段声明较小值，当前解码器也不逐条证明回指小于该声明。盘面没有独立内容校验时，需要另外取得原件摘要才能证实原件一致。

[测试脚本](../../test/erofsconfig.py)的 36 份新镜像由 deflate、libdeflate、窗口为 16 KiB 的 deflate 三种配置生成，另分两种索引和六种物理簇上限。每份 20 件 21 路径，合计 134112204 字节。逐件比对制作前原件、fsck.erofs 提取和 DRE，独立 zlib 验证 1588 个裸流的结束、输入输出和摘要。16 KiB 物理簇的 6 组还对照[上一版](https://github.com/zorrozou/dre/commit/dc3cd3c)，从不支持到每组 20 件均交付。

- 在首字节、第二块内或末尾制造缺读或清空首块，分别只缺 70550 或 73310 字节。两种索引结果吻合。12 KiB 物理簇经 512 字节条带映射到 24 段后交付 41288 字节。
- 检查所有 256 个窗口字段值和保留位。6 组各测 6 种配置损坏和 7 种索引改写。另在 libdeflate 完整索引镜像上核对五处退出、恢复、重开索引和定向交付。
- 按[接手说明](../RESUME.md)使用 `DRE_FLASH=1`，同镜像基线另设 `DRE_BEFORE_DEFLATE=/path/to/dc3cd3c/dre`。旧计划和索引需重建。此阶段没有放开需要部分解压的共享范围、LZMA 或目录压缩。
